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
	"unicode"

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
	// productionID is a production criterion's P-number, in bold, as the
	// plan's Production criteria sections and the items write it.
	productionID = regexp.MustCompile(`\*\*(P[0-9]+)\b`)
	// closeoutID is a phase closeout item's ID, or its follow-up's.
	closeoutID = regexp.MustCompile(`^closeout-[a-z0-9]+(?:-[a-z0-9]+)*-(?:docs|tests|overview)(?:-[0-9]+)?$`)
	// htmlComment opens an HTML comment block, as Markdown reads one.
	htmlComment = regexp.MustCompile(`^ {0,3}<!--`)
	// itemID is an item ID, as its marker carries it.
	itemID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// journeyRef is a journey or step ID: J7, J1b, J7.2.
	journeyRef = regexp.MustCompile(`\bJ[0-9]+[a-z]?(?:\.[0-9]+)?\b`)
	// noProduction is the acceptance criterion of an item no production
	// criterion applies to, with the reason: its phase's "None apply", or
	// its own (#184).
	noProduction = regexp.MustCompile(`(?i)^no production criterion applies\s*:(.*)$`)
	// criterionHead starts a criterion in a Production criteria section: a
	// list item, or a line naming a threshold, at the margin. An indented
	// line continues the one before it.
	criterionHead = regexp.MustCompile(`^(?:[-*+]|[0-9]+[.)])\s|(?i)^\S.*\bthreshold\s*:`)
	// leadingID is a criterion's own P-number, in bold, at its start.
	leadingID = regexp.MustCompile(`^\*\*(P[0-9]+)\b`)
	// noneApply is a phase's "None apply", with its reason.
	noneApply = regexp.MustCompile(`(?i)^\[?none apply\b`)
	// notApplicable is a production requirement that doesn't apply to the
	// phase's increment, listed with its reason (#260): no criterion.
	notApplicable = regexp.MustCompile(`(?i)^not applicable\b(.*)$`)
	// notApplicableForm is what follows a "Not applicable" in the form
	// NotApplicableRequirement: a dash, the requirement, up to the last
	// colon, and the reason.
	notApplicableForm = regexp.MustCompile(`^\s*[—–-]+(.+):(.*)$`)
)

// NumberedCriterion is the form of a plan's production criterion (#184),
// which plan-to-issues copies into the items.
const NumberedCriterion = "**P<n> (<name>).** Threshold: … Verification: … Owner: … Timing: …"

// NotApplicableRequirement is the form of a production requirement that
// doesn't apply to a phase's increment, in its Production criteria section
// (#260): no criterion, so it has no **P<n>, and no item carries it.
const NotApplicableRequirement = "Not applicable — <requirement>: <reason>"

// CriteriaFix is the next action for the CriteriaProblems of the plan at
// path.
func CriteriaFix(path string) string {
	return "number each production criterion of " + path + " as " + NumberedCriterion +
		", unique across the plan, and write each production requirement that doesn't apply as " + NotApplicableRequirement
}

// validate is publish.validate (J7.1; ports OldFactory publish.go:633-841): it reads
// the drafter's drafts, and writes the publication record, with each item's
// marker, title, labels, milestone and fully rendered body, only when
// nothing is wrong. It refuses, before any write to GitHub:
//
//   - drafts that are not schemas/backlog.json, or of another kind of source;
//   - for a plan, drafts of another revision than the reviewed one (bind);
//   - duplicate item IDs, and two items with one title in one repository;
//   - an unknown dependency, a dependency cycle, an item without acceptance
//     criteria (any item of a plan) or source references, an item_id that
//     isn't letters, digits, '.', '_' and '-', a value with a line break, a
//     blank acceptance criterion, a body that carries a section or marker
//     ProdCaptain renders from the item's fields or leaves a code fence or an
//     HTML comment open, and a factory marker in any other field rendered
//     into the body;
//   - two items that would be published with one marker (a follow-up's), or
//     with one title in a repository (cut to GitHub's limit, or a follow-up's,
//     the repository's name in any case);
//   - a body over GitHub's limit once its Dependencies section is added;
//   - an item with the title of an issue already published from the same
//     plan revision under another item ID, which would duplicate it;
//   - a repository not in the profile, and a label or milestone the
//     repository lacks;
//   - a contract ref that the plan's approved manifest doesn't list;
//   - a check plan line of the feature brief, or of the plan's Check plan
//     section, that no item carries word for word, and an item's check plan
//     line that differs from its source's or that its source doesn't list
//     (#329);
//   - for a plan: an item without the guide-review criterion; in a plan with
//     production criteria, a delivery item that carries none; a production
//     criterion that names no P-number of the plan, or no value for its
//     threshold, verification, owner or timing; when the profile has a
//     journey document, an item that cites no journey or step ID; and
//     anything but one release-readiness item, labelled release, that every
//     other item blocks (OldFactory #124 and #128).
//
// An item with check plan lines is published with a Required checks line
// naming their checks, so its delivery runs them.
//
// A refusal of the drafts is recorded in RefusalFile, which the drafter
// reads when it drafts again. With drafter, the ID of the drafter's step in
// this step's scope, the refusal's next action is a resume from that step,
// which keeps the run's finished work (#184); without it, a new run.
//
// With: kind (plan by default), plan and review for a plan, drafts and
// drafter. Captures: items, and publication, the record's path.
func (p *publication) validate(ctx context.Context) (steps.Result, error) {
	kind, err := p.kind()
	if err != nil {
		return steps.Result{}, err
	}
	if kind == KindTestAudit {
		return p.validateTestAudit(ctx)
	}
	// The label must exist in each repository and in what the drafter read:
	// a new run creates it (publish.structure) and reads it again.
	if err := p.noDocsLabel(kind, p.in.AbandonThenRerun()); err != nil {
		return steps.Result{}, err
	}
	// ProdCaptain, not the drafter, adds the docs label, so no redraft can
	// clear its absence from what publish.prefetch read, as after the
	// profile's label changed: a new run creates it and reads it again.
	if kind == KindDocs {
		for _, repo := range p.github.repos() {
			g, err := p.prefetched(repo)
			if err != nil {
				return steps.Result{}, err
			}
			if _, ok := p.docsLabelIn(g.Labels); !ok {
				return steps.Result{}, &refusal{
					reason: fmt.Sprintf("%s had no label %q, the profile's docs label, when publish.prefetch read it, so nothing was created", repo, strings.TrimSpace(p.github.DocsLabel)),
					next:   p.in.AbandonThenRerun()}
			}
		}
	}
	d, err := p.readDrafts(kind)
	if err != nil {
		return steps.Result{}, err
	}
	rec := record{Source: d.Source, Items: []item{}}
	// The brief's check plan, by T-number, which its issue carries (#329).
	var briefPlan map[string]string
	switch kind {
	case KindPlan:
		b, err := p.bind()
		if err != nil {
			return steps.Result{}, err
		}
		if d.Source.Path != b.Plan || d.Source.SHA256 != b.SHA256 {
			return steps.Result{}, p.redraft("the drafts are of %s at sha256 %s, not of the reviewed plan %s at sha256 %s",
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
		entries, err := BriefCheckPlan(data)
		if err != nil {
			return steps.Result{}, p.again("the feature brief %s is not JSON: %v", d.Source.Path, err)
		}
		briefPlan = map[string]string{}
		for _, e := range entries {
			briefPlan[e.ID] = listText(e.Line())
		}
	}
	problems, err := p.check(d, rec.Binding)
	if err != nil {
		return steps.Result{}, err
	}
	if briefPlan != nil {
		problems = append(problems, carriedProblems(d.Items, briefPlan, "the feature brief")...)
	}
	if len(problems) == 0 {
		rec.Items, problems, err = p.render(d)
		if err != nil {
			return steps.Result{}, err
		}
	}
	if len(problems) == 0 {
		for _, it := range rec.Items {
			g, err := p.prefetched(it.Repo)
			if err != nil {
				return steps.Result{}, err
			}
			if is, other := sameWork(g.Issues, it); is != nil {
				problems = append(problems, fmt.Sprintf("%s: #%d in %s, published from this plan revision as %s, has its title %q: draft it as %s, or give it another title",
					it.ItemID, is.Number, it.Repo, other, it.Title, other))
			}
		}
	}
	if len(problems) > 0 {
		return steps.Result{}, p.redraft("the drafts can't be published: %s", strings.Join(problems, "; "))
	}
	if err := p.clearRefusal(); err != nil {
		return steps.Result{}, err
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
		return drafts{}, p.redraft("the drafter left no drafts at %s", file)
	}
	if err != nil {
		return drafts{}, err
	}
	if err := schema.Validate(p.schemas, "backlog", data); err != nil {
		return drafts{}, p.redraft("the drafts %s do not satisfy schemas/backlog.json: %v", file, err)
	}
	var d drafts
	if err := readJSON(file, &d); err != nil {
		return drafts{}, err
	}
	if d.Source.Kind != kind {
		return drafts{}, p.redraft("the drafts are of a %s, and this run publishes from a %s", d.Source.Kind, kind)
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
		if !itemID.MatchString(it.ItemID) {
			bad("%s: an item_id is letters, digits, '.', '_' and '-', starting with a letter or digit", it.ItemID)
		}
		key := strings.ToLower(it.Repo) + "\n" + normalTitle(it.Title)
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
		if (it.Kind != KindDocs || d.Source.Kind == KindPlan) && len(it.Acceptance) == 0 {
			bad("%s: no acceptance criteria", it.ItemID)
		}
		for i, a := range it.Acceptance {
			if listText(a) == "" {
				bad("%s: acceptance criterion %d is blank", it.ItemID, i+1)
			}
		}
		for _, f := range renderedFields(it) {
			if factoryMarker.MatchString(f.text) {
				bad("%s: its %s carries a factory marker: ProdCaptain adds the markers", it.ItemID, f.name)
			}
			if strings.ContainsAny(f.text, "\r\n") {
				bad("%s: its %s has a line break: each value is one line of the issue", it.ItemID, f.name)
			}
		}
		if (it.Kind == KindDocs || d.Source.Kind == KindDocs) && len(it.Evidence) == 0 {
			bad("%s: no evidence", it.ItemID)
		}
		if len(it.SourceRefs) == 0 {
			bad("%s: no source_refs", it.ItemID)
		}
		// The body is checked as render writes it: trimmed, so a first line's
		// indentation can't hide a heading or a fence.
		body := strings.TrimSpace(it.Body)
		if found := forgedSections(body); len(found) > 0 {
			bad("%s: the body carries a section or marker ProdCaptain renders (%s): move its lines into the item's fields", it.ItemID, strings.Join(found, ", "))
		}
		if _, open := FencedLines(strings.Split(body, "\n")); open {
			bad("%s: the body leaves a code fence open", it.ItemID)
		}
		if openComment(strings.Split(body, "\n")) {
			bad("%s: the body leaves an HTML comment open: close it with -->", it.ItemID)
		}
		if b != nil && b.Manifest != nil {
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
		for _, l := range p.labels(d.Source.Kind, it, g.Labels) {
			if !slices.Contains(g.Labels, l) {
				bad("%s: %s has no label %q", it.ItemID, it.Repo, l)
			}
		}
		if it.Milestone != nil && *it.Milestone != "" && !slices.Contains(g.Milestones, *it.Milestone) {
			bad("%s: %s has no milestone %q", it.ItemID, it.Repo, *it.Milestone)
		}
	}
	for _, c := range cycles(d.Items) {
		bad("dependency cycle: %s", strings.Join(c, " -> "))
	}
	if d.Source.Kind == KindPlan && b != nil {
		pr, err := p.profile.Project()
		if err != nil {
			return nil, err
		}
		_, user := pr.Doc("user_journey")
		_, customer := pr.Doc("customer_journey")
		problems = append(problems, planProblems(d, *b, user || customer)...)
	}
	return problems, nil
}

// field is a drafter-supplied string ProdCaptain renders into an issue's body,
// and its name.
type field struct{ name, text string }

// renderedFields are the item's strings that reach its issue's body besides
// its body, which forgedSections checks: its ID, in its marker, its
// acceptance criteria, evidence and source references, and its contract
// refs.
func renderedFields(it draftItem) []field {
	fields := []field{{"item_id", it.ItemID}}
	for _, list := range []struct {
		name  string
		lines []string
	}{{"acceptance", it.Acceptance}, {"evidence", it.Evidence}, {"source_refs", it.SourceRefs}} {
		for _, l := range list.lines {
			fields = append(fields, field{list.name, l})
		}
	}
	for _, c := range it.ContractRefs {
		section := ""
		if c.Section != nil {
			section = *c.Section
		}
		fields = append(fields, field{"contract_refs", c.Role + " " + c.Path + " " + section + " " + c.SHA256})
	}
	return fields
}

// cycles are the dependency cycles among items, each as the IDs along it,
// back to its first. Unknown and self dependencies are left to check.
func cycles(items []draftItem) [][]string {
	deps := map[string][]string{}
	for _, it := range items {
		deps[it.ItemID] = append(deps[it.ItemID], it.DependsOn...)
	}
	const (
		open = 1
		seen = 2
	)
	state := map[string]int{}
	var path []string
	var found [][]string
	var visit func(id string)
	visit = func(id string) {
		state[id] = open
		path = append(path, id)
		for _, d := range deps[id] {
			if _, known := deps[d]; !known || d == id {
				continue
			}
			switch state[d] {
			case 0:
				visit(d)
			case open:
				found = append(found, append(slices.Clone(path[slices.Index(path, d):]), d))
			}
		}
		path = path[:len(path)-1]
		state[id] = seen
	}
	for _, it := range items {
		if state[it.ItemID] == 0 {
			visit(it.ItemID)
		}
	}
	return found
}

// planProblems are the rules a plan's publication adds (OldFactory #124 and #128).
// journeys says whether the profile has a journey document, which every item
// but the release-readiness one cites.
func planProblems(d drafts, b binding, journeys bool) []string {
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
	planIDs, hasProduction := productionCriteria(b.text)
	carried := false
	for _, it := range d.Items {
		isRelease := slices.Contains(it.Labels, ReleaseLabel)
		if journeys && !isRelease && !slices.ContainsFunc(it.Acceptance, journeyRef.MatchString) {
			bad("%s: no acceptance criterion cites the journey or step IDs it delivers, such as J7.2", it.ItemID)
		}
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
		own := false
		for _, a := range it.Acceptance {
			text := listText(a)
			if _, isCheckPlan := parseCheckPlan(text); isCheckPlan || !productionLine.MatchString(text) {
				continue
			}
			carried, own = true, true
			if m := productionID.FindStringSubmatch(text); m == nil {
				bad("%s: production criterion %q names no **P<n> of the plan", it.ItemID, cut(text, 60))
			} else if !planIDs[m[1]] {
				bad("%s: production criterion %q names %s, which no Production criteria section of the plan lists", it.ItemID, cut(text, 60), m[1])
			}
			var missing []string
			values := productionValues(text)
			for _, part := range []string{"threshold", "verification", "owner", "timing"} {
				if values[part] == "" {
					missing = append(missing, part)
				}
			}
			if len(missing) > 0 {
				bad("%s: production criterion %q names no %s", it.ItemID, cut(text, 60), strings.Join(missing, ", "))
			}
		}
		none, reason := false, false
		for _, a := range it.Acceptance {
			if m := noProduction.FindStringSubmatch(listText(a)); m != nil {
				none = true
				reason = reason || strings.TrimFunc(m[1], func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) }) != ""
			}
		}
		switch {
		case none && own:
			bad("%s: it carries a production criterion and says none applies: keep one of them", it.ItemID)
		case none && !reason:
			bad("%s: it says no production criterion applies, and gives no reason: write `No production criterion applies: <reason>`, with its phase's None apply reason or its own", it.ItemID)
		case hasProduction && !own && !none && !isRelease && !closeoutID.MatchString(it.ItemID):
			bad("%s: no production criterion, and the plan has production criteria: carry those of its phase that its change touches, or say why none applies with `No production criterion applies: <reason>`", it.ItemID)
		}
	}
	if b.Guide == "" {
		bad("the plan names no user guide path in its ## User guide section, so no item can carry the guide-review criterion")
	}
	if !carried && hasProduction {
		bad("the plan has production criteria, and no item carries one")
	}
	// #329: each testing criterion's check plan reaches the issue that
	// delivers it, word for word.
	checkPlan, twice := PlanCheckPlan(b.text)
	problems = append(problems, twice...)
	problems = append(problems, carriedProblems(d.Items, checkPlan, "the plan")...)
	return problems
}

// productionCriteria are the P-numbers the plan's sections headed
// "Production criteria" list, and whether one names a threshold: a section
// that says none apply has none.
func productionCriteria(plan string) (ids map[string]bool, has bool) {
	ids = map[string]bool{}
	in := false
	for _, line := range strings.Split(plan, "\n") {
		switch {
		case productionHeading.MatchString(strings.TrimSpace(line)):
			in = true
		case anyHeading.MatchString(line):
			in = false
		case in:
			for _, m := range productionID.FindAllStringSubmatch(line, -1) {
				ids[m[1]] = true
			}
			has = has || productionPart["threshold"].MatchString(line)
		}
	}
	return ids, has
}

// CriteriaProblems are the production criteria of a plan's sections headed
// "Production criteria" that don't start with their own **P<n>, unique across
// the plan (#184), each with its line: plan-to-issues copies a criterion with
// its P-number, and publish.validate refuses one that names no P-number of
// the plan. A phase's "None apply", with its reason, has none, and nor has a
// requirement listed as "Not applicable", which must give the requirement
// and its reason in the form NotApplicableRequirement (#260).
func CriteriaProblems(plan string) []string {
	var problems []string
	first := map[string]int{}
	in := false
	lines := strings.Split(plan, "\n")
	fenced, _ := FencedLines(lines)
	for i, line := range lines {
		n := i + 1
		switch {
		case fenced[i]:
		case productionHeading.MatchString(strings.TrimSpace(line)):
			in = true
		case anyHeading.MatchString(line):
			in = false
		case in && criterionHead.MatchString(line):
			text := strings.TrimSpace(listItemPrefix.ReplaceAllString(line, ""))
			if noneApply.MatchString(text) {
				continue
			}
			if na := notApplicable.FindStringSubmatch(text); na != nil {
				blank := func(s string) bool {
					return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) }) == ""
				}
				if f := notApplicableForm.FindStringSubmatch(na[1]); f == nil || blank(f[1]) || blank(f[2]) {
					problems = append(problems, fmt.Sprintf("line %d: %q doesn't name a requirement and its reason: write %s", n, cut(text, 60), NotApplicableRequirement))
				}
				continue
			}
			m := leadingID.FindStringSubmatch(text)
			switch {
			case m == nil:
				problems = append(problems, fmt.Sprintf("line %d: production criterion %q has no **P<n>", n, cut(text, 60)))
			case first[m[1]] > 0:
				problems = append(problems, fmt.Sprintf("line %d: %s is the number of line %d too", n, m[1], first[m[1]]))
			default:
				first[m[1]] = n
			}
		}
	}
	return problems
}

// productionValues are the values a production criterion gives after each
// of its labels, up to the next label: "" for a label it lacks, or one with
// nothing but whitespace, line breaks included, punctuation and symbols
// after it.
func productionValues(text string) map[string]string {
	type label struct {
		part       string
		start, end int
	}
	var labels []label
	for part, re := range productionPart {
		if at := re.FindStringIndex(text); at != nil {
			labels = append(labels, label{part, at[0], at[1]})
		}
	}
	slices.SortFunc(labels, func(a, b label) int { return a.start - b.start })
	values := map[string]string{}
	for i, l := range labels {
		end := len(text)
		if i+1 < len(labels) {
			end = labels[i+1].start
		}
		values[l.part] = strings.TrimFunc(text[l.end:end], func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
		})
	}
	return values
}

// labels are the labels an item is published with. In doc triage's
// publication, every label that is the profile's docs_label by the rule
// docsLabelIn applies, whoever wrote it, is the docs label as have, its
// repository's labels as publish.prefetch read them, spells it, once; and a
// docs item gets it when its drafter left it out.
func (p *publication) labels(kind string, it draftItem, have []string) []string {
	want := strings.TrimSpace(p.github.DocsLabel)
	if kind != KindDocs || want == "" {
		return nonNil(slices.Clone(it.Labels))
	}
	docs, ok := p.docsLabelIn(have)
	if !ok {
		docs = want
	}
	var labels []string
	found := false
	for _, l := range it.Labels {
		if strings.EqualFold(strings.TrimSpace(l), want) {
			if !found {
				labels, found = append(labels, docs), true
			}
			continue
		}
		labels = append(labels, l)
	}
	if !found && it.Kind == KindDocs {
		labels = append(labels, docs)
	}
	return nonNil(labels)
}

// docsLabelIn is the profile's docs label as have, a repository's labels,
// spells it, and whether have has it. A repository has the docs label by
// the rule publish.structure applies: the trimmed name, in any case, as
// GitHub matches label names.
func (p *publication) docsLabelIn(have []string) (string, bool) {
	want := strings.TrimSpace(p.github.DocsLabel)
	for _, l := range have {
		if want != "" && strings.EqualFold(strings.TrimSpace(l), want) {
			return l, true
		}
	}
	return "", false
}

// render is the publication's items, each with its marker and body. A
// revision-stable item (a closeout or the release-readiness item) whose
// issue was completed for an earlier revision is published as its
// follow-up.
func (p *publication) render(d drafts) ([]item, []string, error) {
	var items []item
	var problems []string
	repoOf := map[string]string{}
	for _, it := range d.Items {
		repoOf[it.ItemID] = it.Repo
	}
	for _, it := range d.Items {
		var have []string
		if d.Source.Kind == KindDocs {
			g, err := p.prefetched(it.Repo)
			if err != nil {
				return nil, nil, err
			}
			have = g.Labels
		}
		out := item{ItemID: it.ItemID, Repo: it.Repo, Marker: marker(d.Source, it), Title: issueTitle(it.Title, ""),
			Labels: p.labels(d.Source.Kind, it, have), DependsOn: nonNil(it.DependsOn)}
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
		// #329: the checks its check plan lines name, which its delivery
		// then runs and must pass (J3.1).
		if planned := plannedChecks(it); len(planned) > 0 {
			body.WriteString("\nRequired checks: `" + strings.Join(planned, "`, `") + "`\n")
		}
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
		if n := len([]rune(out.Body)) + linkedLength(out, repoOf); n > maxBody {
			problems = append(problems, fmt.Sprintf("%s: the body would be up to %d characters with its Dependencies section, over GitHub's %d", it.ItemID, n, maxBody))
		}
		items = append(items, out)
	}
	// A follow-up's marker and every title are rendered, so two items of
	// different IDs and titles can get one marker, or one title in a
	// repository: their issue would be one, or a duplicate.
	byMarker, byTitle := map[string]string{}, map[string]string{}
	for _, it := range items {
		if other, dup := byMarker[it.Marker]; dup {
			problems = append(problems, fmt.Sprintf("%s and %s would both be published as %s: give the follow-up item another ID", other, it.ItemID, strings.TrimSuffix(strings.TrimPrefix(it.Marker, "<!-- "), " -->")))
		}
		byMarker[it.Marker] = it.ItemID
		key := strings.ToLower(it.Repo) + "\n" + normalTitle(it.Title)
		if other, dup := byTitle[key]; dup {
			problems = append(problems, fmt.Sprintf("%s and %s would both be published in %s as %q: give one of them a title that differs within its first 256 characters", other, it.ItemID, it.Repo, it.Title))
		}
		byTitle[key] = it.ItemID
	}
	return items, problems, nil
}

// maxBody is the most characters GitHub takes in an issue's body.
const maxBody = 65536

// linkedLength is the most characters publish.issues adds to the item's
// body: its Dependencies section, with a repository and a ten-digit number
// on each line, and, for a revision-stable item, a covers line.
func linkedLength(it item, repoOf map[string]string) int {
	n := 0
	if len(it.DependsOn) > 0 {
		n += len("\n\n## Dependencies\n")
		for _, d := range it.DependsOn {
			n += len([]rune("- Blocked by "+repoOf[d]+"#")) + 10 + 1
		}
	}
	if stableID(it.Marker) != "" {
		n += len([]rune(coversLine(it.Marker))) + 1
	}
	return n
}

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

// openComment reports whether lines open an HTML comment, outside code
// fences, that no later "-->" closes: it would run on over the sections
// render adds after them.
func openComment(lines []string) bool {
	fenced, _ := FencedLines(lines)
	for i := 0; i < len(lines); i++ {
		if fenced[i] || !htmlComment.MatchString(lines[i]) {
			continue
		}
		rest := lines[i][strings.Index(lines[i], "<!--")+len("<!--"):]
		for !strings.Contains(rest, "-->") {
			if i++; i == len(lines) {
				return true
			}
			rest = lines[i]
		}
	}
	return false
}

// FencedLines reports which lines lie in a fenced code block, fence lines
// included, and whether the last fence is left open. Every reader of an
// issue body's sections skips them.
func FencedLines(lines []string) ([]bool, bool) {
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
	fenced, _ := FencedLines(lines)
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
