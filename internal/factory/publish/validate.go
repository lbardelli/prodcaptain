package publish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// contractRef is one of a draft's contract refs.
type contractRef struct {
	Role    string  `json:"role"`
	Path    string  `json:"path"`
	Section *string `json:"section"`
	SHA256  string  `json:"sha256"`
}

// line is the ref as an issue's Contract refs section gives it, which
// contract.Refs reads.
func (c contractRef) line() string {
	target := c.Path
	if c.Section != nil && *c.Section != "" {
		target += "#" + *c.Section
	}
	return fmt.Sprintf("- %s `%s` sha256:%s", c.Role, target, c.SHA256)
}

// draftItem is one item of the drafts, per schemas/backlog.json.
type draftItem struct {
	ItemID       string        `json:"item_id"`
	Kind         string        `json:"kind"`
	Repo         string        `json:"repo"`
	Title        string        `json:"title"`
	Body         string        `json:"body"`
	Labels       []string      `json:"labels"`
	Milestone    *string       `json:"milestone"`
	DependsOn    []string      `json:"depends_on"`
	SourceRefs   []string      `json:"source_refs"`
	Acceptance   []string      `json:"acceptance"`
	Evidence     []string      `json:"evidence"`
	ContractRefs []contractRef `json:"contract_refs"`
}

// source is what the drafts were drafted from.
type source struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type drafts struct {
	Source source      `json:"source"`
	Items  []draftItem `json:"items"`
}

// item is one issue of the publication record, as it is published.
type item struct {
	ItemID    string   `json:"item_id"`
	Repo      string   `json:"repo"`
	Marker    string   `json:"marker"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Labels    []string `json:"labels"`
	Milestone *string  `json:"milestone"`
	DependsOn []string `json:"depends_on"`
}

// record is the publication record, PublicationFile: what publish.issues
// publishes, and nothing else.
type record struct {
	Source  source   `json:"source"`
	Binding *binding `json:"binding"`
	Items   []item   `json:"items"`
}

// DraftsFile is the drafter's answer, in the run's answers folder, unless
// with.drafts names another.
const DraftsFile = "drafts.json"

// DefaultDocTriageMaxItems is doc triage's limit on items when the profile
// sets no doc_triage_max_items.
const DefaultDocTriageMaxItems = 20

// GuideCriterion is the guide-review acceptance criterion every item of a
// plan carries but its release-readiness one (OldFactory #124), for the guide at
// path: the plan's ## User guide section names it.
func GuideCriterion(path string) string {
	return "`" + path + "` is updated for this change, or the PR body says why it needs no change"
}

var (
	// releaseID is a release-readiness item's ID.
	releaseID = regexp.MustCompile(`^release-[a-z0-9]+(?:-[a-z0-9]+)*$`)
	// A production criterion names a threshold, or starts with its P-number
	// in bold, as the plan writes them. It must also name its verification,
	// owner and timing.
	productionLine = regexp.MustCompile(`(?i)\bthreshold\s*:|^\*\*P[0-9]+\b`)
	productionPart = map[string]*regexp.Regexp{
		"threshold":    regexp.MustCompile(`(?i)\bthreshold\s*:`),
		"verification": regexp.MustCompile(`(?i)\bverification\s*:`),
		"owner":        regexp.MustCompile(`(?i)\bowner\s*:`),
		"timing":       regexp.MustCompile(`(?i)\btiming\s*:`),
	}
	productionHeading = regexp.MustCompile(`(?i)^#{2,6}\s+production criteria:?\s*$`)
	anyHeading        = regexp.MustCompile(`^#{1,6}\s`)
)

// validate is publish.validate (J7.1; ports OldFactory publish.go:633-841): it reads
// the drafter's drafts, and writes the publication record, with each item's
// marker, title, labels, milestone and fully rendered body, only when
// nothing is wrong. It refuses, before any write to GitHub:
//
//   - drafts that are not schemas/backlog.json, or of another kind of source;
//   - for a plan, drafts of another revision than the reviewed one (bind);
//   - duplicate item IDs, and two items with one title in one repository;
//   - an unknown dependency, an item without acceptance criteria or source
//     references, and a body that carries a section or marker ProdCaptain
//     renders from the item's fields;
//   - a repository not in the profile, and a label or milestone the
//     repository lacks;
//   - a contract ref that the plan's approved manifest doesn't list;
//   - for a plan: an item without the guide-review criterion; a production
//     criterion without its threshold, verification, owner and timing; a plan
//     with production criteria whose items carry none; and anything but one
//     release-readiness item, labelled release, that every other item
//     blocks (OldFactory #124 and #128).
//
// With: kind (plan by default), plan and review for a plan, and drafts.
// Captures: items, and publication, the record's path.
func (p *publication) validate(context.Context) (steps.Result, error) {
	kind, err := p.kind()
	if err != nil {
		return steps.Result{}, err
	}
	d, err := p.readDrafts(kind)
	if err != nil {
		return steps.Result{}, err
	}
	rec := record{Source: d.Source, Items: []item{}}
	switch kind {
	case KindPlan:
		b, err := p.bind()
		if err != nil {
			return steps.Result{}, err
		}
		if d.Source.Path != b.Plan || d.Source.SHA256 != b.SHA256 {
			return steps.Result{}, p.again("the drafts are of %s at sha256 %s, not of the reviewed plan %s at sha256 %s",
				d.Source.Path, short(d.Source.SHA256), b.Plan, short(b.SHA256))
		}
		rec.Binding = &b
	case KindFeatureBrief:
		brief, ok := localPath(d.Source.Path)
		data, err := os.ReadFile(p.abs(brief)) // #nosec G304 -- a worktree file
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, err
		}
		if !ok || err != nil || contract.SHA256(data) != d.Source.SHA256 {
			return steps.Result{}, p.again("the feature brief %s changed after drafting (drafted at sha256 %s)", d.Source.Path, short(d.Source.SHA256))
		}
	}
	problems, err := p.check(d, rec.Binding)
	if err != nil {
		return steps.Result{}, err
	}
	if len(problems) == 0 {
		rec.Items, problems, err = p.render(d)
		if err != nil {
			return steps.Result{}, err
		}
	}
	if len(problems) > 0 {
		return steps.Result{}, p.again("the drafts can't be published: %s", strings.Join(problems, "; "))
	}
	if err := stateio.WriteJSONDurable(p.path(PublicationFile), rec); err != nil {
		return steps.Result{}, err
	}
	var titles []string
	for _, it := range rec.Items {
		titles = append(titles, it.ItemID+": "+it.Title)
	}
	captures := map[string]string{"items": strconv.Itoa(len(rec.Items)), "publication": p.path(PublicationFile)}
	return ok(captures, map[string]any{"items": titles, "publication": p.path(PublicationFile)}), nil
}

// readDrafts reads the drafter's answer, which must be schemas/backlog.json
// drafts of a kind source.
func (p *publication) readDrafts(kind string) (drafts, error) {
	name := p.in.With["drafts"]
	if name == "" {
		name = DraftsFile
	}
	if name != filepath.Base(name) || name == "." || name == ".." {
		return drafts{}, fmt.Errorf("with.drafts %q must be a file name in the run's %s folder", name, prompt.AnswersDir)
	}
	file := filepath.Join(p.in.RunDir, prompt.AnswersDir, name)
	data, err := os.ReadFile(file) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return drafts{}, p.again("the drafter left no drafts at %s", file)
	}
	if err != nil {
		return drafts{}, err
	}
	if err := schema.Validate(p.schemas, "backlog", data); err != nil {
		return drafts{}, p.again("the drafts %s do not satisfy schemas/backlog.json: %v", file, err)
	}
	var d drafts
	if err := readJSON(file, &d); err != nil {
		return drafts{}, err
	}
	if d.Source.Kind != kind {
		return drafts{}, p.again("the drafts are of a %s, and this run publishes from a %s", d.Source.Kind, kind)
	}
	return d, nil
}

// check is every problem of the drafts, before anything is rendered.
func (p *publication) check(d drafts, b *binding) ([]string, error) {
	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	switch d.Source.Kind {
	case KindFeatureBrief:
		if len(d.Items) != 1 {
			bad("a feature brief publishes one item, not %d", len(d.Items))
		}
	case KindDocs:
		limit, err := p.docTriageMaxItems()
		if err != nil {
			return nil, err
		}
		if len(d.Items) > limit {
			bad("%d documentation items exceed doc_triage_max_items %d: triage a narrower scope, or raise the limit in the profile", len(d.Items), limit)
		}
	}
	if len(d.Items) == 0 {
		bad("there are no items")
	}
	ids := map[string]bool{}
	titles := map[string]string{}
	for _, it := range d.Items {
		if ids[it.ItemID] {
			bad("duplicate item_id %s", it.ItemID)
		}
		ids[it.ItemID] = true
		key := it.Repo + "\n" + strings.ToLower(strings.Join(strings.Fields(it.Title), " "))
		if other, dup := titles[key]; dup {
			bad("duplicate title: %s and %s are both %q in %s", other, it.ItemID, it.Title, it.Repo)
		}
		titles[key] = it.ItemID
	}
	repos := p.github.repos()
	known := map[string]github{}
	for _, it := range d.Items {
		for _, dep := range it.DependsOn {
			if !ids[dep] || dep == it.ItemID {
				bad("%s: unknown dependency %s", it.ItemID, dep)
			}
		}
		if it.Kind != KindDocs && len(it.Acceptance) == 0 {
			bad("%s: no acceptance criteria", it.ItemID)
		}
		if (it.Kind == KindDocs || d.Source.Kind == KindDocs) && len(it.Evidence) == 0 {
			bad("%s: no evidence", it.ItemID)
		}
		if len(it.SourceRefs) == 0 {
			bad("%s: no source_refs", it.ItemID)
		}
		if found := forgedSections(it.Body); len(found) > 0 {
			bad("%s: the body carries a section or marker ProdCaptain renders (%s): move its lines into the item's fields", it.ItemID, strings.Join(found, ", "))
		}
		if _, open := fencedLines(strings.Split(it.Body, "\n")); open {
			bad("%s: the body leaves a code fence open", it.ItemID)
		}
		if b != nil && b.Manifest != nil {
			if len(it.ContractRefs) == 0 {
				bad("%s: no contract_refs, and the plan cites the manifest %s", it.ItemID, *b.Manifest)
			}
			for _, c := range it.ContractRefs {
				if !slices.ContainsFunc(b.docs, func(m contract.ManifestDoc) bool {
					return m.Role == c.Role && m.Path == c.Path && m.SHA256 == c.SHA256 && sameSection(m.Section, c.Section)
				}) {
					bad("%s: contract ref %s is not in the approved manifest", it.ItemID, strings.TrimPrefix(c.line(), "- "))
				}
			}
		}
		if !slices.Contains(repos, it.Repo) {
			bad("%s: repository %s is not in the profile", it.ItemID, it.Repo)
			continue
		}
		g, ok := known[it.Repo]
		if !ok {
			var err error
			if g, err = p.prefetched(it.Repo); err != nil {
				return nil, err
			}
			known[it.Repo] = g
		}
		for _, l := range p.labels(d.Source.Kind, it) {
			if !slices.Contains(g.Labels, l) {
				bad("%s: %s has no label %q", it.ItemID, it.Repo, l)
			}
		}
		if it.Milestone != nil && *it.Milestone != "" && !slices.Contains(g.Milestones, *it.Milestone) {
			bad("%s: %s has no milestone %q", it.ItemID, it.Repo, *it.Milestone)
		}
	}
	if d.Source.Kind == KindPlan && b != nil {
		problems = append(problems, planProblems(d, *b)...)
	}
	return problems, nil
}

// planProblems are the rules a plan's publication adds (OldFactory #124 and #128).
func planProblems(d drafts, b binding) []string {
	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	var release []draftItem
	for _, it := range d.Items {
		if slices.Contains(it.Labels, ReleaseLabel) {
			release = append(release, it)
		}
	}
	if len(release) != 1 {
		bad("a plan publishes one release-readiness item, labelled %s and blocked by every other item; the drafts have %d", ReleaseLabel, len(release))
	}
	carried := false
	for _, it := range d.Items {
		isRelease := slices.Contains(it.Labels, ReleaseLabel)
		if isRelease {
			if !releaseID.MatchString(it.ItemID) {
				bad("%s: a release-readiness item's ID is release-<slug>", it.ItemID)
			}
			var unblocked []string
			for _, other := range d.Items {
				if other.ItemID != it.ItemID && !slices.Contains(it.DependsOn, other.ItemID) {
					unblocked = append(unblocked, other.ItemID)
				}
			}
			if len(unblocked) > 0 {
				bad("%s: the release-readiness item is not blocked by %s", it.ItemID, strings.Join(unblocked, ", "))
			}
		} else if b.Guide != "" && !slices.ContainsFunc(it.Acceptance, func(a string) bool { return listText(a) == GuideCriterion(b.Guide) }) {
			bad("%s: no guide-review criterion %q", it.ItemID, GuideCriterion(b.Guide))
		}
		for _, a := range it.Acceptance {
			text := listText(a)
			if !productionLine.MatchString(text) {
				continue
			}
			carried = true
			var missing []string
			for _, part := range []string{"threshold", "verification", "owner", "timing"} {
				if !productionPart[part].MatchString(text) {
					missing = append(missing, part)
				}
			}
			if len(missing) > 0 {
				bad("%s: production criterion %q names no %s", it.ItemID, cut(text, 60), strings.Join(missing, ", "))
			}
		}
	}
	if b.Guide == "" {
		bad("the plan names no user guide path in its ## User guide section, so no item can carry the guide-review criterion")
	}
	if !carried && hasProductionCriteria(b.text) {
		bad("the plan has production criteria, and no item carries one")
	}
	return problems
}

// hasProductionCriteria reports whether a section of the plan headed
// "Production criteria" names a threshold: one that says none apply has none.
func hasProductionCriteria(plan string) bool {
	in := false
	for _, line := range strings.Split(plan, "\n") {
		switch {
		case productionHeading.MatchString(strings.TrimSpace(line)):
			in = true
		case anyHeading.MatchString(line):
			in = false
		case in && productionPart["threshold"].MatchString(line):
			return true
		}
	}
	return false
}

// labels are the labels an item is published with: a docs item of doc triage
// gets the profile's docs_label too.
func (p *publication) labels(kind string, it draftItem) []string {
	labels := slices.Clone(it.Labels)
	if kind == KindDocs && it.Kind == KindDocs && p.github.DocsLabel != "" && !slices.Contains(labels, p.github.DocsLabel) {
		labels = append(labels, p.github.DocsLabel)
	}
	return nonNil(labels)
}

// render is the publication's items, each with its marker and body. A
// revision-stable item (a closeout or the release-readiness item) whose
// issue was completed for an earlier revision is published as its
// follow-up.
func (p *publication) render(d drafts) ([]item, []string, error) {
	var items []item
	var problems []string
	for _, it := range d.Items {
		out := item{ItemID: it.ItemID, Repo: it.Repo, Marker: marker(d.Source, it), Title: issueTitle(it.Title, ""),
			Labels: p.labels(d.Source.Kind, it), DependsOn: nonNil(it.DependsOn)}
		if it.Milestone != nil && *it.Milestone != "" {
			out.Milestone = it.Milestone
		}
		follows := ""
		if id := stableID(out.Marker); id != "" {
			g, err := p.prefetched(it.Repo)
			if err != nil {
				return nil, nil, err
			}
			n, closed := followUp(g.Issues, id, d.Source.Path, short(d.Source.SHA256))
			if n > 1 {
				out.Marker = fmt.Sprintf("<!-- factory-item: %s/%s-%d -->", short(d.Source.SHA256), id, n)
				out.Title = issueTitle(it.Title, fmt.Sprintf(" (follow-up %d)", n))
				follows = fmt.Sprintf("Follow-up to the completed #%d: it takes this plan revision's work.\n\n", closed)
			}
		}
		var body strings.Builder
		body.WriteString(out.Marker + "\n")
		if d.Source.Kind == KindPlan {
			// The contract check and a later revision's closeouts find the
			// plan through this line.
			body.WriteString("Source: " + d.Source.Path + "\n")
		}
		body.WriteString("\n" + follows + strings.TrimSpace(it.Body) + "\n")
		if len(it.Acceptance) > 0 {
			body.WriteString("\n## Acceptance criteria\n")
			for _, a := range it.Acceptance {
				body.WriteString("- [ ] " + listText(a) + "\n")
			}
		}
		for _, sec := range []struct {
			head  string
			lines []string
		}{{"Evidence", it.Evidence}, {"Sources", it.SourceRefs}} {
			if len(sec.lines) > 0 {
				body.WriteString("\n## " + sec.head + "\n")
				for _, l := range sec.lines {
					body.WriteString("- " + listText(l) + "\n")
				}
			}
		}
		if len(it.ContractRefs) > 0 {
			body.WriteString("\n## Contract refs\n")
			for _, c := range it.ContractRefs {
				body.WriteString(c.line() + "\n")
			}
		}
		out.Body = body.String()
		if n := len([]rune(out.Body)); n > maxBody {
			problems = append(problems, fmt.Sprintf("%s: the body is %d characters, over GitHub's %d", it.ItemID, n, maxBody))
		}
		items = append(items, out)
	}
	return items, problems, nil
}

// maxBody is the most characters GitHub takes in an issue's body.
const maxBody = 65536

// docTriageMaxItems is the profile's doc_triage_max_items, or
// DefaultDocTriageMaxItems.
func (p *publication) docTriageMaxItems() (int, error) {
	var shape struct {
		Max *int `json:"doc_triage_max_items"`
	}
	if err := json.Unmarshal(p.profile.Doc, &shape); err != nil {
		return 0, fmt.Errorf("profile %s: %w", p.profile.Path, err)
	}
	if shape.Max == nil {
		return DefaultDocTriageMaxItems, nil
	}
	return *shape.Max, nil
}

// marker is the item's marker, by which its issue is found again: of a
// plan's item, the plan's revision and the item ID; of a feature brief, the
// brief's revision; of a documentation item, its title and sources.
func marker(src source, it draftItem) string {
	switch src.Kind {
	case KindFeatureBrief:
		return "<!-- factory-intake: " + short(src.SHA256) + " -->"
	case KindDocs:
		refs := slices.Clone(it.SourceRefs)
		sort.Strings(refs)
		title := strings.ToLower(strings.Join(strings.Fields(it.Title), " "))
		sum := sha256.Sum256([]byte(title + "\n" + strings.Join(refs, "\n")))
		return "<!-- factory-doc: " + short(hex.EncodeToString(sum[:])) + " -->"
	}
	return "<!-- factory-item: " + short(src.SHA256) + "/" + it.ItemID + " -->"
}

// issueTitle is the title followed by the suffix, with the title cut at a word
// so that the whole fits GitHub's 256-character limit.
func issueTitle(title, suffix string) string {
	const limit = 256
	title = strings.Join(strings.Fields(title), " ")
	r, room := []rune(title), limit-len([]rune(suffix))
	if len(r) <= room {
		return title + suffix
	}
	cut := string(r[:room-1])
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return cut + "…" + suffix
}

func sameSection(a, b *string) bool {
	if a == nil || *a == "" {
		return b == nil || *b == ""
	}
	return b != nil && *a == *b
}

// cut is s, at most n runes of it.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var (
	reservedHeading = regexp.MustCompile(`^## (Contract refs|Dependencies|Acceptance criteria|Evidence|Sources)[ \t\r]*$`)
	factoryMarker   = regexp.MustCompile(`<!-- factory-(?:item|doc|intake|covers):`)
	listItemPrefix  = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?`)
	markdownFence   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
)

// fencedLines reports which lines lie in a fenced code block, fence lines
// included, and whether the last fence is left open.
func fencedLines(lines []string) ([]bool, bool) {
	in := make([]bool, len(lines))
	var fence string
	for i, line := range lines {
		match := markdownFence.FindStringSubmatch(line)
		if fence != "" {
			in[i] = true
			if match != nil && strings.HasPrefix(match[1], fence) && strings.TrimSpace(match[2]) == "" {
				fence = ""
			}
			continue
		}
		if match != nil && (match[1][0] == '~' || !strings.ContainsRune(match[2], '`')) {
			fence = match[1]
			in[i] = true
		}
	}
	return in, fence != ""
}

// forgedSections names the reserved headings outside code fences, and a
// factory marker anywhere, in a draft's body: ProdCaptain renders them.
func forgedSections(body string) []string {
	var found []string
	if factoryMarker.MatchString(body) {
		found = append(found, "factory marker")
	}
	lines := strings.Split(body, "\n")
	fenced, _ := fencedLines(lines)
	for i, l := range lines {
		if !fenced[i] && reservedHeading.MatchString(l) {
			found = append(found, strings.TrimSpace(l))
		}
	}
	return found
}

// listText is a line without its list marker or checkbox, trimmed at both
// ends and without a final period.
func listText(s string) string {
	return strings.TrimSuffix(strings.TrimSpace(listItemPrefix.ReplaceAllString(s, "")), ".")
}
