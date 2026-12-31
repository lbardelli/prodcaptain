package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/gitx"
	journeydraft "prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"

	"gopkg.in/yaml.v3"
)

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// list is a with: value of paths separated by commas.
func list(text string) []string {
	var out []string
	for _, p := range strings.Split(text, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// abs is the worktree file at the worktree-relative path p.
func (r *run) abs(p string) string { return filepath.Join(r.in.ProjectRoot, filepath.FromSlash(p)) }

// changedSince are the worktree's paths changed since base (ChangedSince).
func (r *run) changedSince(ctx context.Context, base string) ([]string, error) {
	return ChangedSince(ctx, r.git, base)
}

// ChangedSince are the paths of the worktree git holds changed since base,
// committed or not, and its untracked files, outside the agents' run
// folders: what contract.manifest lists and checks.
func ChangedSince(ctx context.Context, git gitx.Repo, base string) ([]string, error) {
	diff, err := git.Run(ctx, "diff", "--name-only", "--no-renames", "-z", base, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := git.Run(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(diff+untracked, "\x00") {
		if p != "" && !strings.HasPrefix(p, ".prodcaptain/") && !strings.HasPrefix(p, ".factory/") && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// manifest is contract.manifest, after the contract-doc update. Its inputs:
// base_git_sha, the commit the design run started from; brief, the feature
// brief's worktree path (<plans_dir>/<slug>.brief.json or .md); slug
// (optional, by default the brief's name); and prior_outputs (optional), the
// worktree paths the run's earlier steps wrote, separated by commas.
//
// Every path changed since base_git_sha must be a contract document, a file
// under the adr_dir folder, one of the feature's own plan files
// (<plans_dir>/<slug>.{brief.json,brief.md,contracts.md,contracts.json}) or a
// prior output; any other fails the step. The one exception is the
// journeys.json beside the user_journey document, which ProdCaptain writes
// from a changed document (syncJourneys, #248). The manifest lists every contract
// document (changed or not) and each changed file under adr_dir, and goes to
// <plans_dir>/<slug>.contracts.json, with a copy at
// <run>/contract-manifest.json. In inception, the slug is the profile's ID,
// the brief is the brief role's document, and every document must exist.
//
// In inception, a setup's one gate approves the project's earlier ADRs too
// (J1b.6), so the manifest lists every file under adr_dir, changed or not.
//
// With.chosen=true writes the manifest of chosen documents of an active
// project instead (manifestChosen, J9.7, J11).
//
// The explanation of what the changes mean for the operator, when an earlier
// step wrote one at ExplanationRel, as a milestone round's lists step does
// (J3b.8, #321), is kept beside the manifest, bound to its sha256, for the
// gate to show above the diffs.
//
// Captures: manifest (its path), sha256, changed and unchanged.
func (r *run) manifest(ctx context.Context) (steps.Result, error) {
	if err := r.local(); err != nil {
		return steps.Result{}, err
	}
	if r.in.With["chosen"] == "true" {
		number, err := r.prNumber()
		if err != nil {
			return steps.Result{}, err
		}
		if number > 0 {
			return r.manifestPR(ctx, number)
		}
		return r.manifestChosen(ctx)
	}
	base := r.in.With["base_git_sha"]
	if base == "" {
		return steps.Result{}, fmt.Errorf("with.base_git_sha is required")
	}
	baseSHA, err := r.git.Run(ctx, "rev-parse", "--verify", "--quiet", base+"^{commit}")
	if err != nil {
		return steps.Result{}, r.refuse("record base_git_sha before the contract-doc update", "base_git_sha %s is not a commit", base)
	}
	adr := ""
	if d, ok := r.project.Doc("adr_dir"); ok {
		adr = strings.TrimRight(d.Path, "/") + "/"
	}
	var brief, slug string
	if r.project.Lifecycle == profile.LifecycleInception {
		slug = r.profile.ID
		d, ok := r.project.Doc("brief")
		if !ok {
			return steps.Result{}, r.refuse("add the brief role to context.docs in "+r.profile.Path, "the profile has no brief role")
		}
		brief = d.Path
		for _, d := range r.project.Docs {
			info, err := os.Stat(r.abs(d.Path))
			switch {
			case err != nil && d.Role == "adr_dir" && errors.Is(err, fs.ErrNotExist):
				// No ADR yet: the folder comes with the first one (#191).
			case err != nil:
				return steps.Result{}, r.refuse("run contract-doc-update to create it", "inception doc not created: %s", d.Path)
			case d.Role == "adr_dir" && !info.IsDir():
				return steps.Result{}, r.refuse("make it the folder of the ADRs, or correct its path under context.docs in "+r.profile.Path, "the adr_dir %s is not a folder", d.Path)
			}
		}
	} else {
		brief, slug = r.in.With["brief"], r.in.With["slug"]
		if brief == "" {
			return steps.Result{}, fmt.Errorf("with.brief is required")
		}
		if slug == "" {
			slug = path.Base(brief)
			for _, ext := range []string{".json", ".md", ".brief"} {
				slug = strings.TrimSuffix(slug, ext)
			}
		}
	}
	if !slugRe.MatchString(slug) {
		return steps.Result{}, r.refuse("name the brief <plans_dir>/<slug>.brief.json", "invalid feature slug %s", slug)
	}
	if b, ok := localPath(brief); !ok {
		return steps.Result{}, fmt.Errorf("the brief %q must be a path inside the worktree", brief)
	} else {
		brief = b
	}
	briefSHA, err := fileSHA256(r.abs(brief))
	if err != nil {
		return steps.Result{}, err
	}
	if briefSHA == "" {
		return steps.Result{}, r.refuse("pass the feature brief's path", "there is no brief %s", brief)
	}
	own := r.project.PlansDir + slug
	out := own + ".contracts.json"
	allowed := list(r.in.With["prior_outputs"])
	for _, ext := range []string{".brief.json", ".brief.md", ".contracts.md", ".contracts.json"} {
		allowed = append(allowed, own+ext)
	}
	for _, d := range r.project.Docs {
		if d.Role != "adr_dir" {
			allowed = append(allowed, d.Path)
		}
	}

	changed, err := r.changedSince(ctx, strings.TrimSpace(baseSHA))
	if err != nil {
		return steps.Result{}, err
	}
	companion, err := r.syncJourneys(ctx, strings.TrimSpace(baseSHA), changed, allowed)
	if err != nil {
		return steps.Result{}, err
	}
	if companion != "" {
		allowed = append(allowed, companion)
	}
	for _, p := range changed {
		if !slices.Contains(allowed, p) && (adr == "" || !strings.HasPrefix(p, adr)) {
			if d, ok := r.project.Doc("user_journey"); ok && p == journeydraft.JSONBeside(d.Path) {
				return steps.Result{}, r.refuse("revert "+p+": ProdCaptain writes it from "+d.Path+" once the document changes",
					"contract-doc-update edited %s, which only the journey builder and ProdCaptain write", p)
			}
			return steps.Result{}, r.refuse("revert "+p+", or move the change to its own issue", "contract-doc-update edited %s outside context.docs", p)
		}
	}

	m := Manifest{FeatureSlug: slug, Brief: ManifestBrief{Path: brief, SHA256: briefSHA}, Docs: []ManifestDoc{},
		BaseGitSHA: strings.TrimSpace(baseSHA), CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	entry := func(role, p string, section *string, isChanged bool) error {
		sum, err := fileSHA256(r.abs(p))
		if err != nil || sum == "" {
			return err
		}
		blob, err := r.git.Run(ctx, "hash-object", "--", p)
		if err != nil {
			return err
		}
		m.Docs = append(m.Docs, ManifestDoc{Role: role, Path: p, Section: section, SHA256: sum, GitSHA: strings.TrimSpace(blob), Changed: isChanged})
		return nil
	}
	for _, d := range r.project.Docs {
		if d.Role == "adr_dir" {
			continue
		}
		var section *string
		if d.Section != "" {
			section = &d.Section
		}
		if err := entry(d.Role, d.Path, section, slices.Contains(changed, d.Path)); err != nil {
			return steps.Result{}, err
		}
	}
	adrs := []string{}
	for _, p := range changed {
		if adr != "" && strings.HasPrefix(p, adr) {
			adrs = append(adrs, p)
		}
	}
	if adr != "" && r.project.Lifecycle == profile.LifecycleInception {
		files, err := adrFiles(r.in.ProjectRoot, adr)
		if err != nil {
			return steps.Result{}, err
		}
		for _, p := range files {
			if !slices.Contains(adrs, p) {
				adrs = append(adrs, p)
			}
		}
		slices.Sort(adrs)
	}
	for _, p := range adrs {
		if err := entry("adr_dir", p, nil, slices.Contains(changed, p)); err != nil {
			return steps.Result{}, err
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return steps.Result{}, err
	}
	data = append(data, '\n')
	if _, err := decodeManifest(r.schemas, data); err != nil {
		return steps.Result{}, r.refuse("check the profile's context.docs", "the manifest does not satisfy schemas/contract-manifest.json: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(r.abs(out)), 0o755); err != nil { // #nosec G301 -- a folder of the project
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(r.abs(out), data); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(filepath.Join(r.in.RunDir, ManifestFile), data); err != nil {
		return steps.Result{}, err
	}
	if err := r.keepExplanation(SHA256(data)); err != nil {
		return steps.Result{}, err
	}
	n := 0
	for _, d := range m.Docs {
		if d.Changed {
			n++
		}
	}
	captures := map[string]string{"manifest": out, "sha256": SHA256(data), "changed": strconv.Itoa(n), "unchanged": strconv.Itoa(len(m.Docs) - n)}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// runApproval is the run's own contracts approval of the manifest at its
// current sha256. It parks the run when there is none, or it approved
// another revision.
func (r *run) runApproval(manifest string) (Approval, []byte, *steps.Outcome, error) {
	data, err := os.ReadFile(r.abs(manifest)) // #nosec G304 -- a worktree file
	if err != nil {
		return Approval{}, nil, nil, r.refuse("write the manifest with contract.manifest first", "cannot read the manifest %s: %v", manifest, err)
	}
	sum := SHA256(data)
	a, err := readApproval(r.schemas, filepath.Join(r.in.RunDir, RunApproval))
	if err != nil || a.Gate != Gate || a.Decision != "approve" || a.Artifact != manifest {
		o := r.blocked([]string{"no approval of " + manifest + " at the contracts gate"}, []string{"approve it at the contracts gate"})
		return a, data, &o, nil
	}
	if a.SHA256 != sum {
		o := r.blocked([]string{"approval stale: " + manifest + " changed after its approval"}, []string{"approve " + manifest + " again at the contracts gate"})
		return a, data, &o, nil
	}
	return a, data, nil, nil
}

// requireManifest is contract.require_manifest: before a step relies on the
// approved manifest with.manifest, the run's contracts approval must be of
// its current sha256, and every document it lists, and its brief, must still
// be at the sha256 it gives. A changed document parks the run as blocked.
// With.plan (optional), the plan's frontmatter line
// `contract_manifest: <manifest>@<sha256>` must name this manifest at its
// current sha256.
func (r *run) requireManifest(_ context.Context) (steps.Result, error) {
	manifest, ok := localPath(r.in.With["manifest"])
	if !ok {
		return steps.Result{}, fmt.Errorf("with.manifest %q must be a path inside the worktree", r.in.With["manifest"])
	}
	_, data, parked, err := r.runApproval(manifest)
	if err != nil || parked != nil {
		return outcome(parked), err
	}
	m, err := decodeManifest(r.schemas, data)
	if err != nil {
		return steps.Result{}, r.refuse("rebuild the manifest and approve it again", "%s does not satisfy schemas/contract-manifest.json: %v", manifest, err)
	}
	for _, d := range append(slices.Clone(m.Docs), ManifestDoc{Path: m.Brief.Path, SHA256: m.Brief.SHA256}) {
		sum, err := fileSHA256(r.abs(d.Path))
		if err != nil {
			return steps.Result{}, err
		}
		if sum != d.SHA256 {
			return outcome(new(r.blocked([]string{"contract doc changed after approval: " + d.Path},
				[]string{"restore the approved " + d.Path + ", or rebuild the manifest and approve it again"}))), nil
		}
	}
	sum := SHA256(data)
	if plan := r.in.With["plan"]; plan != "" {
		text, err := os.ReadFile(r.abs(plan)) // #nosec G304 -- a worktree file
		if err != nil {
			return steps.Result{}, r.refuse("write the plan first", "cannot read the plan %s: %v", plan, err)
		}
		cited, err := Frontmatter(string(text), "contract_manifest")
		if err != nil {
			return steps.Result{}, r.refuse("set contract_manifest: "+manifest+"@"+sum+" once in the plan's frontmatter, closed by ---", "the plan %s: %v", plan, err)
		}
		if want := manifest + "@" + sum; cited != want {
			return steps.Result{}, r.refuse("set contract_manifest: "+want+" in the plan's frontmatter", "the plan %s cites a different manifest revision", plan)
		}
	}
	captures := map[string]string{"manifest": manifest, "sha256": sum}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// Frontmatter is FrontmatterValue's value alone: "" for a key that is absent
// and for one with an empty value.
func Frontmatter(text, key string) (string, error) {
	v, _, err := FrontmatterValue(text, key)
	return v, err
}

// FrontmatterValue is the value of key in the YAML frontmatter that opens text,
// as the scalar text it holds, or "" when text opens no frontmatter or the
// frontmatter doesn't name key. A frontmatter that is never closed by ---,
// holds more than one YAML document, is not a YAML mapping, has a key that is not a plain string (an alias,
// such as *v for an anchored verdict, or the merge key <<, either of which
// could name a key a second time), names a key more than once under any
// spelling YAML allows ("verdict :", "'verdict'"), or gives key a value
// that is not a scalar is malformed: its value is no answer, and the error
// says why. It also says whether the frontmatter names key, as it does for a
// key with an empty value (#65).
func FrontmatterValue(text, key string) (string, bool, error) {
	e, err := FrontmatterEntry(text, key)
	return e.Value, e.Present, err
}

// Entry is a frontmatter key as FrontmatterEntry reads it.
type Entry struct {
	Value   string
	Present bool
	// Plain is true when the key is written unquoted with its colon right
	// after it, as `key:`; YAML also reads `key :` and `'key':` as the key.
	Plain bool
	// Quoted is true when the value is written in quotes or as a block
	// scalar, not plain.
	Quoted bool
}

// FrontmatterEntry is FrontmatterValue that also says whether the key is
// written plainly (`key:`) and whether its value is quoted, judged on the
// key's own place in the source, not on any other text of the frontmatter
// (#65).
func FrontmatterEntry(text, key string) (Entry, error) {
	lines := strings.Split(text, "\n")
	if strings.TrimRight(lines[0], "\r") != "---" {
		return Entry{}, nil
	}
	for i, line := range lines[1:] {
		if strings.TrimRight(line, "\r") != "---" {
			continue
		}
		// The node keeps each value's text as written, so a sha256 of
		// digits stays text; keys compare as YAML reads them.
		// One document, read whole: another after it, behind a "...", would
		// leave its keys unread.
		var doc, more yaml.Node
		body := strings.Join(lines[1:i+1], "\n")
		dec := yaml.NewDecoder(strings.NewReader(body))
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return Entry{}, nil
		} else if err != nil {
			return Entry{}, fmt.Errorf("malformed frontmatter: %v", err)
		}
		if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
			return Entry{}, errors.New("malformed frontmatter: it holds more than one YAML document")
		}
		if len(doc.Content) == 0 {
			return Entry{}, nil
		}
		m := doc.Content[0]
		if m.Kind != yaml.MappingNode {
			return Entry{}, errors.New("malformed frontmatter: it is not a YAML mapping")
		}
		var value, keyNode *yaml.Node
		seen := map[string]bool{}
		for k := 0; k+1 < len(m.Content); k += 2 {
			name := m.Content[k].Value
			if n := m.Content[k]; n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
				return Entry{}, fmt.Errorf("malformed frontmatter: its key %q is not a plain name", name)
			}
			if seen[name] {
				return Entry{}, fmt.Errorf("malformed frontmatter: it names %s more than once", name)
			}
			seen[name] = true
			if name == key {
				value, keyNode = m.Content[k+1], m.Content[k]
			}
		}
		switch {
		case value == nil:
			return Entry{}, nil
		case value.Kind != yaml.ScalarNode:
			return Entry{}, fmt.Errorf("malformed frontmatter: %s is not a single value", key)
		}
		// The key is plain when it is written unquoted with its colon right
		// after it, as `key:`; YAML also reads `key :` and `'key':` as the key.
		// The line is found with the line breaks YAML counts, which include a
		// bare CR, so the key's reported line is the one read here.
		var line []rune
		if bodyLines := yamlLines(body); keyNode.Line >= 1 && keyNode.Line <= len(bodyLines) {
			line = []rune(bodyLines[keyNode.Line-1])
		}
		plain := keyNode.Style == 0 && keyNode.Column >= 1 && keyNode.Column-1 <= len(line) &&
			strings.HasPrefix(string(line[keyNode.Column-1:]), key+":")
		quoted := value.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0
		return Entry{Value: value.Value, Present: true, Plain: plain, Quoted: quoted}, nil
	}
	return Entry{}, errors.New("malformed frontmatter: no --- closes it")
}

func outcome(o *steps.Outcome) steps.Result {
	if o == nil {
		return steps.Result{}
	}
	return steps.Result{Outcome: *o}
}

// requireOnBase is contract.require_on_base, before publication: with.plan,
// the approved manifest with.manifest and every document it lists must be on
// origin/<base> at their approved sha256, after a fetch of the base. The
// manifest's comes from the run's contracts approval, the documents' from the
// manifest, and the plan's from with.plan_sha256, the revision the plan
// review passed (by default, the plan as the worktree holds it). Otherwise the
// run parks as blocked until the contract-doc pull request is merged.
func (r *run) requireOnBase(ctx context.Context) (steps.Result, error) {
	manifest, ok := localPath(r.in.With["manifest"])
	if !ok {
		return steps.Result{}, fmt.Errorf("with.manifest %q must be a path inside the worktree", r.in.With["manifest"])
	}
	plan, ok := localPath(r.in.With["plan"])
	if !ok {
		return steps.Result{}, fmt.Errorf("with.plan %q must be a path inside the worktree", r.in.With["plan"])
	}
	_, base, err := r.profile.GitHub()
	if err != nil {
		return steps.Result{}, err
	}
	if base == "" {
		return steps.Result{}, r.refuse("set github.base_branch in "+r.profile.Path, "the profile has no github.base_branch")
	}
	if _, err := r.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":refs/remotes/origin/"+base); err != nil {
		return steps.Result{}, err
	}
	a, data, parked, err := r.runApproval(manifest)
	if err != nil || parked != nil {
		return outcome(parked), err
	}
	m, err := decodeManifest(r.schemas, data)
	if err != nil {
		return steps.Result{}, r.refuse("rebuild the manifest and approve it again", "%s does not satisfy schemas/contract-manifest.json: %v", manifest, err)
	}
	planSHA := r.in.With["plan_sha256"]
	if planSHA == "" {
		if planSHA, err = fileSHA256(r.abs(plan)); err != nil {
			return steps.Result{}, err
		}
		if planSHA == "" {
			return steps.Result{}, r.refuse("write the plan first", "there is no plan %s", plan)
		}
	}
	want := []ManifestDoc{{Path: plan, SHA256: planSHA}, {Path: manifest, SHA256: a.SHA256}}
	want = append(want, m.Docs...)
	for _, d := range want {
		// The full name: a tag or branch called origin/<base> is not origin's.
		text, err := r.git.Run(ctx, "cat-file", "blob", "refs/remotes/origin/"+base+":"+d.Path)
		if err != nil || SHA256([]byte(text)) != d.SHA256 {
			return outcome(new(r.blocked([]string{"not merged to " + base + ": " + d.Path}, []string{"merge the contract-doc pull request to " + base}))), nil
		}
	}
	captures := map[string]string{"base": base, "docs": strconv.Itoa(len(m.Docs))}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// yamlLines splits text at every line break YAML reads: LF, CRLF, a bare CR,
// NEL, LS and PS.
func yamlLines(text string) []string {
	var lines []string
	start := 0
	rs := []rune(text)
	for i := 0; i < len(rs); i++ {
		switch rs[i] {
		case '\r':
			lines = append(lines, string(rs[start:i]))
			if i+1 < len(rs) && rs[i+1] == '\n' {
				i++
			}
			start = i + 1
		case '\n', 0x85, 0x2028, 0x2029:
			lines = append(lines, string(rs[start:i]))
			start = i + 1
		}
	}
	return append(lines, string(rs[start:]))
}
