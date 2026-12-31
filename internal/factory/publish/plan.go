package publish

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/contract"
)

// binding is the plan revision a publication is bound to: the plan at its
// sha256, which the review at Review passed, and the approved contract
// manifest it cites, if any. The plan review binds it; there is no plan
// approval.
type binding struct {
	Plan     string  `json:"plan"`
	SHA256   string  `json:"sha256"`
	Review   string  `json:"review"`
	Manifest *string `json:"manifest"`
	// Guide is the user guide's path, from the plan's ## User guide section.
	Guide string `json:"guide"`
	// Project is the GitHub Project the plan's frontmatter names with
	// github_project: <owner>/<number>, the operator's choice for this run;
	// nil when it names none, and the profile's github.project applies.
	Project *projectChoice `json:"project,omitempty"`

	docs []contract.ManifestDoc // the manifest's documents
	text string                 // the plan
}

// localPath is a worktree-relative path in slash form; it refuses one outside
// the worktree.
func localPath(p string) (string, bool) {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
	return clean, p != "" && filepath.IsLocal(clean)
}

// bind checks that with.plan publishes at its current revision: its review,
// with.review, names that sha256 with verdict pass, and the contract
// manifest its frontmatter cites is approved at the contracts gate, with
// every document it lists, and its brief, unchanged. Anything else parks the
// run: J7.1's plan edited after its review is blocked as stale.
func (p *publication) bind() (binding, error) {
	plan, ok := localPath(p.in.With["plan"])
	if !ok {
		return binding{}, p.again("with.plan %q must be the plan's path inside the worktree", p.in.With["plan"])
	}
	review, ok := localPath(p.in.With["review"])
	if !ok {
		return binding{}, p.again("with.review %q must be the path of the plan's review inside the worktree", p.in.With["review"])
	}
	text, err := os.ReadFile(p.abs(plan)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return binding{}, p.again("there is no plan %s", plan)
	}
	if err != nil {
		return binding{}, err
	}
	b := binding{Plan: plan, SHA256: contract.SHA256(text), Review: review, text: string(text)}
	reviewAgain := "review " + plan + " again with implementation-plan-review in a fresh session and save the review to " + review
	reviewed, err := os.ReadFile(p.abs(review)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return binding{}, &parked{p.blocked("there is no review of "+plan+" at "+review, reviewAgain)}
	}
	if err != nil {
		return binding{}, err
	}
	sum, err := contract.Frontmatter(string(reviewed), "plan_sha256")
	switch {
	case err != nil:
		return binding{}, &parked{p.blocked("the review "+review+": "+err.Error(), reviewAgain)}
	case sum == "":
		return binding{}, &parked{p.blocked("the review "+review+" names no plan_sha256 in its frontmatter", reviewAgain)}
	case sum != b.SHA256:
		return binding{}, &parked{p.blocked(fmt.Sprintf("the plan is stale: %s changed after its review (reviewed at sha256 %s, now %s)", plan, short(sum), short(b.SHA256)), reviewAgain)}
	}
	if v, err := contract.Frontmatter(string(reviewed), "verdict"); err != nil {
		return binding{}, &parked{p.blocked("the review "+review+": "+err.Error(), reviewAgain)}
	} else if v != "pass" {
		return binding{}, &parked{p.blocked(fmt.Sprintf("the review %s has verdict %q, not pass: a plan with a Blocker is not published", review, v),
			"fix the plan until no Blocker remains, then "+reviewAgain)}
	}
	if err := p.bindManifest(&b); err != nil {
		return binding{}, err
	}
	b.Guide = guidePath(b.text)
	if b.Project, err = p.bindProject(b); err != nil {
		return binding{}, err
	}
	return b, nil
}

// projectChoice is a Project chosen for a run.
type projectChoice struct {
	Owner  string `json:"owner"`
	Number int    `json:"number"`
	// Status is the Status option the issues get: the profile's
	// github.project.status when the plan was bound, Backlog by default.
	// Every step and the Output tab read it from here, so they agree.
	Status string `json:"status"`
}

// DefaultStatus is the Status publish.place gives an item with none, when
// the profile names none.
const DefaultStatus = "Backlog"

var projectRef = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)/([1-9][0-9]*)$`)

// bindProject reads the plan's `github_project: <owner>/<number>`; none, or
// no such line, chooses nothing.
func (p *publication) bindProject(b binding) (*projectChoice, error) {
	v, present, err := contract.FrontmatterValue(b.text, "github_project")
	if err != nil {
		return nil, &parked{p.blocked(fmt.Sprintf("the plan %s: %v", b.Plan, err), "fix its frontmatter, then review it again")}
	}
	if !present {
		return nil, nil
	}
	// YAML reads `github_project :` and `'github_project':` as the key too;
	// only the plain spelling is the choice, so any other is malformed.
	if !frontmatterWrites(b.text, "github_project") {
		return nil, &parked{p.blocked("the plan's frontmatter names github_project in a spelling other than `github_project:`",
			"write github_project: <owner>/<number> (or none) in the frontmatter of "+b.Plan+", then review it again with implementation-plan-review in a fresh session and save the review to "+b.Review)}
	}
	if v == "none" {
		return nil, nil
	}
	m := projectRef.FindStringSubmatch(v)
	if m == nil {
		return nil, &parked{p.blocked(fmt.Sprintf("the plan's github_project %q is not <owner>/<number> or none", v),
			"write github_project: <owner>/<number> in the frontmatter of "+b.Plan+", then review it again with implementation-plan-review in a fresh session and save the review to "+b.Review)}
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return nil, &parked{p.blocked(fmt.Sprintf("the plan's github_project %q has a number that is not a whole number from 1 that fits", v),
			"write github_project: <owner>/<number> with the Project's number in the frontmatter of "+b.Plan+", then review it again with implementation-plan-review in a fresh session and save the review to "+b.Review)}
	}
	status := DefaultStatus
	if p.github.Project != nil && p.github.Project.Status != "" {
		status = p.github.Project.Status
	}
	return &projectChoice{Owner: m[1], Number: n, Status: status}, nil
}

// bindNumbered is bind, for the steps before the drafter: it also refuses a
// plan whose production criteria are not numbered, each with its own
// **P<n> (CriteriaProblems), so no drafter has to make the numbers up (#184).
func (p *publication) bindNumbered() (binding, error) {
	b, err := p.bind()
	if err != nil {
		return b, err
	}
	if problems := CriteriaProblems(b.text); len(problems) > 0 {
		return b, &parked{p.blocked("the plan "+b.Plan+" has production criteria without their own **P<n>: "+strings.Join(problems, "; "),
			CriteriaFix(b.Plan)+", then review it again with implementation-plan-review in a fresh session and save the review to "+b.Review)}
	}
	return b, nil
}

// bindManifest checks the manifest the plan's frontmatter cites as
// `contract_manifest: <path>@<sha256>`; `none`, or no such line, cites none.
// With with.manifest, a design's publication, the plan must cite that
// manifest: on every publish step, whatever happened to the plan since the
// design checked it.
func (p *publication) bindManifest(b *binding) error {
	approve := "approve the contracts at the contracts gate, or cite the approved manifest in the plan and review it again"
	cited, err := contract.Frontmatter(b.text, "contract_manifest")
	if err != nil {
		return &parked{p.blocked(fmt.Sprintf("the plan %s: %v", b.Plan, err), approve)}
	}
	if want := p.in.With["manifest"]; want != "" {
		manifest, ok := localPath(want)
		if !ok {
			return p.again("with.manifest %q must be the contract manifest's path inside the worktree", want)
		}
		if path, _, _ := strings.Cut(cited, "@"); path != manifest {
			return &parked{p.blocked(fmt.Sprintf("the plan %s cites contract_manifest %q, not the design's approved manifest %s", b.Plan, cited, manifest),
				"write contract_manifest: "+manifest+"@<its sha256> in the frontmatter of "+b.Plan+
					", then review it again with implementation-plan-review in a fresh session and save the review to "+b.Review)}
		}
	}
	if cited == "" || cited == "none" {
		return nil
	}
	path, sum, found := strings.Cut(cited, "@")
	manifest, ok := localPath(path)
	if !found || !ok {
		return &parked{p.blocked(fmt.Sprintf("the plan's contract_manifest %q is not <path>@<sha256> or none", cited), approve)}
	}
	data, err := os.ReadFile(p.abs(manifest)) // #nosec G304 -- a worktree file
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err != nil || contract.SHA256(data) != sum {
		return &parked{p.blocked("the plan cites "+manifest+" at sha256 "+short(sum)+", which it no longer is", approve)}
	}
	m, ok, err := contract.ApprovedManifest(p.schemas, contract.ApprovalsDir(p.home, p.profile.ID), manifest, data)
	if err != nil {
		return &parked{p.blocked(err.Error(), approve)}
	}
	if !ok {
		return &parked{p.blocked("the contract manifest "+manifest+" has no contracts approval at sha256 "+short(sum), approve)}
	}
	for _, d := range append(slices.Clone(m.Docs), contract.ManifestDoc{Path: m.Brief.Path, SHA256: m.Brief.SHA256}) {
		data, err := os.ReadFile(p.abs(d.Path)) // #nosec G304 -- a contract document of the worktree
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil || contract.SHA256(data) != d.SHA256 {
			return &parked{p.blocked("contract document changed after approval: "+d.Path,
				"restore the approved "+d.Path+", or approve the change at the contracts gate and cite the new manifest in the plan")}
		}
	}
	b.Manifest, b.docs = &manifest, m.Docs
	return nil
}

// guideLine finds the guide's path on its line of the plan's ## User guide
// section, as implementation-plan writes it: "- Path: `<path>`", or
// "- **Path:** `<path>`".
var guideLine = regexp.MustCompile("^\\s*[-*]\\s+(?:\\*\\*)?Path:?(?:\\*\\*)?:?\\s+`([^`]+)`")

// guidePath is the user guide's path that the plan's ## User guide section
// names, or "" when it names none.
func guidePath(plan string) string {
	for _, line := range section(plan, "User guide") {
		if m := guideLine.FindStringSubmatch(line); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

// section is the lines of text's "## <title>" section, up to the next
// heading of the same level or above, outside code fences.
func section(text, title string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	fenced, _ := FencedLines(lines)
	var out []string
	in := false
	for i, line := range lines {
		if !fenced[i] && (strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ")) {
			in = strings.TrimSpace(strings.TrimPrefix(line, "##")) == title
			continue
		}
		if in {
			out = append(out, line)
		}
	}
	return out
}

func short(sum string) string { return sum[:min(len(sum), 7)] }

// frontmatterWrites says whether a line of text's frontmatter, between its
// first two --- lines, starts with key and a colon, as plain YAML writes it.
func frontmatterWrites(text, key string) bool {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return false
	}
	for _, l := range lines[1:] {
		if l == "---" {
			return false
		}
		if strings.HasPrefix(l, key+":") {
			return true
		}
	}
	return false
}
