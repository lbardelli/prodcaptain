package intake

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// Brief is a feature brief, per schemas/feature-brief.json.
type Brief struct {
	Slug   string `json:"slug"`
	Goal   string `json:"goal"`
	Source struct {
		Kind string  `json:"kind"`
		Ref  *string `json:"ref"`
	} `json:"source"`
	Personas       []string `json:"personas"`
	JourneyChanges []struct {
		Role        string  `json:"role"`
		Path        string  `json:"path"`
		Section     *string `json:"section"`
		Step        string  `json:"step"`
		Change      string  `json:"change"`
		Description string  `json:"description"`
	} `json:"journey_changes"`
	ArchitectureAreas []struct {
		Path        *string `json:"path"`
		Section     *string `json:"section"`
		Description string  `json:"description"`
		NewBoundary bool    `json:"new_boundary"`
	} `json:"architecture_areas"`
	Acceptance []string `json:"acceptance"`
	// CheckPlan maps each testing criterion to the check that verifies it,
	// and the test the delivery writes for it (#329).
	CheckPlan      []publish.CheckPlan `json:"check_plan"`
	NonGoals       []string            `json:"non_goals"`
	OpenQuestions  []string            `json:"open_questions"`
	MissingRoles   []string            `json:"missing_roles"`
	Recommendation struct {
		Path      string `json:"path"`
		Rationale string `json:"rationale"`
	} `json:"recommendation"`
}

// readBrief reads the brief at the worktree path rel.
func (n *intake) readBrief(rel string) (Brief, []byte, error) {
	data, err := os.ReadFile(n.abs(rel)) // #nosec G304 -- a worktree file
	if err != nil {
		return Brief{}, nil, err
	}
	var b Brief
	if err := json.Unmarshal(data, &b); err != nil {
		return Brief{}, nil, fmt.Errorf("%s: %w", rel, err)
	}
	return b, data, nil
}

// brief is intake.brief, after each draft (J2.2). With: answer, the
// drafter's answer in the run's answers folder. The draft must satisfy
// schemas/feature-brief.json, and cite only the profile's documents, each
// under its role. ProdCaptain records the source, so an issue's number is the
// one the run started from, and the first draft's slug names the brief for
// the whole run. The brief goes to <plans_dir>/<slug>.brief.json, with its
// rendering at .brief.md; a file there that this run did not write is
// never replaced.
//
// Then the research loop: while the brief recommends research_first and
// the pinned research budget has passes left, the next research document's
// path is reserved and research is true. With the budget spent, the run
// fails with the open questions, whatever path the launch form preset
// (P17). Captures: research (true, false, or "" when the step fails), brief,
// recommended, research_path and args (the research pass's).
func (n *intake) brief() (steps.Result, error) {
	s, err := n.state()
	if err != nil {
		return steps.Result{}, err
	}
	name := n.in.With["answer"]
	if name == "" || name != filepath.Base(name) || !filepath.IsLocal(name) {
		return steps.Result{}, fmt.Errorf("with.answer %q must be a file name in the run's %s folder", name, prompt.AnswersDir)
	}
	file := filepath.Join(n.in.RunDir, prompt.AnswersDir, name)
	data, err := os.ReadFile(file) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fail("the drafter left no feature brief at "+file, n.afresh(n.in.AbandonThenRerun()))
	}
	if err != nil {
		return steps.Result{}, err
	}
	schemas, err := handoff.Content(n.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if err := schema.Validate(schemas, "feature-brief", data); err != nil {
		return steps.Result{}, fail("the drafter's brief "+file+" does not satisfy schemas/feature-brief.json: "+err.Error(), n.afresh(n.in.AbandonThenRerun()))
	}
	var b Brief
	if err := json.Unmarshal(data, &b); err != nil {
		return steps.Result{}, err
	}
	problems, err := n.citations(b)
	if err != nil {
		return steps.Result{}, err
	}
	if len(problems) > 0 {
		return steps.Result{}, fail("the drafter's brief "+file+" cites documents the profile doesn't give it: "+strings.Join(problems, "; "), n.afresh(n.in.AbandonThenRerun()))
	}
	if s.Slug == "" {
		s.Slug = b.Slug
	}
	list, err := n.profile.Checks()
	if err != nil {
		return steps.Result{}, err
	}
	text, err := n.recorded(data, s, list)
	if err != nil {
		return steps.Result{}, err
	}
	if err := json.Unmarshal(text, &b); err != nil {
		return steps.Result{}, err
	}
	jsonRel := n.project.PlansDir + s.Slug + ".brief.json"
	mdRel := n.project.PlansDir + s.Slug + ".brief.md"
	files := map[string][]byte{jsonRel: text, mdRel: []byte(Markdown(b, jsonRel))}
	for _, rel := range []string{jsonRel, mdRel} {
		if err := n.writeOwn(&s, rel, files[rel]); err != nil {
			return steps.Result{}, err
		}
	}
	s.Brief = jsonRel
	if err := n.save(s); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"research": "false", "brief": jsonRel, "recommended": b.Recommendation.Path, "research_path": "", "args": ""}
	if b.Recommendation.Path != PathResearchFirst {
		// The check plan's outstanding requirements show before anything is
		// published (#329).
		var output any
		if outstanding := Outstanding(b); len(outstanding) > 0 {
			out := map[string]any{"outstanding": outstanding}
			for k, v := range captures {
				out[k] = v
			}
			output = out
		}
		return ok(captures, output), nil
	}
	budget, err := n.budget()
	if err != nil {
		return steps.Result{}, err
	}
	if len(s.Research) >= budget {
		reason := fmt.Sprintf("%s: %d of %d research passes ran, and the brief %s still recommends research first; open questions: %s",
			ResearchBudgetExhausted, len(s.Research), budget, jsonRel, orNone(b.OpenQuestions))
		next := n.exhaustedNext(s)
		captures["research"] = "" // not false: the failure must not end the drafts as a success
		return steps.Result{Outcome: steps.Failed(reason, next), Captures: captures,
			Output: map[string]any{"unresolved": nonNil(b.OpenQuestions), "budget": budget, "research": s.Research}}, nil
	}
	if s.Pending == "" {
		if s.Pending, err = n.nextResearch(s); err != nil {
			return steps.Result{}, err
		}
		if err := n.save(s); err != nil {
			return steps.Result{}, err
		}
	}
	captures["research"], captures["research_path"] = "true", s.Pending
	captures["args"] = "Research the open questions of the feature brief " + jsonRel + " for its goal, and write the research document to " +
		s.Pending + ", and no other file."
	return ok(captures, nil), nil
}

// recorded is the drafter's brief as the run records it: with the run's
// source and slug, and, in its check plan, an outstanding requirement for
// each planned check that list, the profile's checks, can't run (#329);
// indented, ending in a line break.
func (n *intake) recorded(data []byte, s State, list []profile.Check) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var ref any
	if s.Source.Ref != nil {
		ref = *s.Source.Ref
	}
	doc["slug"] = s.Slug
	doc["source"] = map[string]any{"kind": s.Source.Kind, "ref": ref}
	plan, _ := doc["check_plan"].([]any)
	for _, e := range plan {
		entry, _ := e.(map[string]any)
		check, _ := entry["check"].(string)
		need := CheckNeed(check, list)
		if need == "" {
			continue
		}
		have, _ := entry["outstanding"].([]any)
		if !slices.Contains(have, any(need)) {
			entry["outstanding"] = append(have, need)
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CheckNeed is the outstanding requirement of a planned check that list, the
// profile's checks, can't run: one it doesn't have, or marks not
// applicable; "" when it can run it. The issue's delivery runs the check
// (#329; J3.1), which must be in the profile by then.
func CheckNeed(id string, list []profile.Check) string {
	i := slices.IndexFunc(list, func(c profile.Check) bool { return c.ID == id })
	switch {
	case id == "":
		return ""
	case i < 0:
		return "the check `" + id + "` is not in the profile: add it with `prodcaptain profile add-check " + id +
			" --command=<command>` before this issue's delivery, which runs it"
	case list[i].NotApplicableReason != nil:
		return "the profile marks the check `" + id + "` not applicable (" + oneLine(*list[i].NotApplicableReason) +
			"): make it applicable before this issue's delivery, which runs it"
	}
	return ""
}

// Outstanding are the check plan's outstanding requirements, each with the
// T-number that needs it.
func Outstanding(b Brief) []string {
	var out []string
	for _, c := range b.CheckPlan {
		for _, o := range c.Outstanding {
			out = append(out, c.ID+": "+oneLine(o))
		}
	}
	return out
}

// citations are the brief's citations of documents the profile doesn't give
// it: a journey change's path must be a contract document's path of the same
// role, and an architecture area's, when it names one, a contract document's
// path. The contract documents are those of the project that holds them: the
// linked project's, when the profile links one (ADR-018), which are the ones
// the drafter's prompt lists.
func (n *intake) citations(b Brief) ([]string, error) {
	home, err := profile.Home(n.getenv)
	if err != nil {
		return nil, err
	}
	src, err := contract.SourceOf(home, n.profile, n.project)
	if err != nil {
		return nil, err
	}
	docs := src.Project().Docs
	var problems []string
	for i, c := range b.JourneyChanges {
		if !slices.ContainsFunc(docs, func(d profileDoc) bool { return d.Role == c.Role && d.Path == c.Path }) {
			problems = append(problems, fmt.Sprintf("journey_changes[%d] cites %s as %s", i, c.Path, c.Role))
		}
	}
	for i, a := range b.ArchitectureAreas {
		if a.Path != nil && !slices.ContainsFunc(docs, func(d profileDoc) bool { return d.Path == *a.Path }) {
			problems = append(problems, fmt.Sprintf("architecture_areas[%d] cites %s", i, *a.Path))
		}
	}
	return problems, nil
}

// writeOwn writes the worktree file rel, unless it holds content this run
// did not write: an existing brief of the same slug, or an edit made since
// the run wrote it.
func (n *intake) writeOwn(s *State, rel string, data []byte) error {
	sum := contract.SHA256(data)
	cur, err := os.ReadFile(n.abs(rel)) // #nosec G304 -- a worktree file
	switch {
	case err == nil:
		if have := contract.SHA256(cur); have != sum && have != s.Written[rel] {
			return fail(rel+" exists, and this run did not write it, so feature intake does not replace it",
				n.resume("move "+rel+" out of the way, or remove it"))
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(n.abs(rel)), 0o755); err != nil { // #nosec G301 -- a project folder
		return err
	}
	if err := stateio.WriteFileDurable(n.abs(rel), data); err != nil {
		return err
	}
	s.Written[rel] = sum
	return nil
}

// exhaustedNext is the next action of a spent research budget, followed
// as written in the same worktree (afresh): the open questions are answered
// where the next run reads them (the issue, which a rerun reads again, or a
// new goal, which a rerun would not take), or the budget is raised, which a
// rerun takes from the profile.
func (n *intake) exhaustedNext(s State) string {
	in := n.in
	answer := "answer the open questions in the goal: end the run with `prodcaptain abandon " + in.RunID() +
		"`, then start `prodcaptain run feature-intake goal=\"<the goal, with the answers>\""
	if s.Preset != PathAuto {
		answer += " path=" + s.Preset
	}
	answer += "`"
	if s.Source.Kind == "issue" && s.Source.Ref != nil {
		answer = "answer the open questions in issue " + *s.Source.Ref + ", then " + in.AbandonThenRerun()
	}
	return n.afresh(answer + "; or raise budgets.research in the profile (at most " + strconv.Itoa(schema.Budgets["research"].Ceiling) + "), then " + in.AbandonThenRerun())
}

// budget is the run's pinned research budget (P17): its passes, from 0 to
// the ceiling.
func (n *intake) budget() (int, error) {
	limits := schema.Budgets["research"]
	b, set := n.pins.Effective().Budgets["research"]
	if !set {
		return limits.Default, nil
	}
	if b < 0 || b > limits.Ceiling {
		return 0, fail(fmt.Sprintf("the research budget must be from 0 to %d, not %d", limits.Ceiling, b),
			n.afresh("set budgets.research from 0 to "+strconv.Itoa(limits.Ceiling)+", then "+n.in.AbandonThenRerun()))
	}
	return b, nil
}

// nextResearch is the next research document's path,
// <research_dir>/<date>-<slug>-r<n>.md, with n past every document there.
func (n *intake) nextResearch(s State) (string, error) {
	date := time.Now().UTC().Format("2006-01-02")
	for i := len(s.Research) + 1; ; i++ {
		rel := fmt.Sprintf("%s%s-%s-r%d.md", n.ctxDocs.ResearchDir, date, s.Slug, i)
		if slices.Contains(s.Research, rel) {
			continue
		}
		_, err := os.Lstat(n.abs(rel))
		if errors.Is(err, fs.ErrNotExist) {
			return rel, nil
		}
		if err != nil {
			return "", err
		}
	}
}

// researchDone is intake.research_done, after a research pass: the
// document it was given must exist and hold something; it is recorded, and
// the next draft reads it. Captures: research, the documents recorded.
func (n *intake) researchDone() (steps.Result, error) {
	s, err := n.state()
	if err != nil {
		return steps.Result{}, err
	}
	if s.Pending != "" {
		info, err := os.Lstat(n.abs(s.Pending))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, err
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return steps.Result{}, fail("the research pass wrote no research document at "+s.Pending,
				n.resume("write the research to "+s.Pending))
		}
		s.Research = append(s.Research, s.Pending)
		s.Pending = ""
		if err := n.save(s); err != nil {
			return steps.Result{}, err
		}
	}
	return ok(map[string]string{"research": strconv.Itoa(len(s.Research))}, map[string]any{"research": s.Research}), nil
}

// path is intake.path (J2.3): the path the run follows, the one the launch
// form preset, or else the brief's recommendation. The brief must be as the
// run wrote it. Its output shows the path and where the brief is.
// Captures: path and brief.
func (n *intake) path() (steps.Result, error) {
	s, err := n.state()
	if err != nil {
		return steps.Result{}, err
	}
	if s.Brief == "" {
		return steps.Result{}, fmt.Errorf("there is no brief: intake.brief writes it first")
	}
	b, data, err := n.readBrief(s.Brief)
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fail("the brief "+s.Brief+" is gone", n.afresh(n.in.AbandonThenRerun()))
	}
	if err != nil {
		return steps.Result{}, err
	}
	if contract.SHA256(data) != s.Written[s.Brief] {
		return steps.Result{}, fail("the brief "+s.Brief+" changed after the run wrote it", n.resume("restore "+s.Brief))
	}
	chosen := b.Recommendation.Path
	if s.Preset != PathAuto {
		chosen = s.Preset
	}
	if chosen == PathResearchFirst {
		return steps.Result{}, fail("the brief "+s.Brief+" still recommends research first", n.afresh(n.in.AbandonThenRerun()))
	}
	s.Path = chosen
	if err := n.save(s); err != nil {
		return steps.Result{}, err
	}
	var next string
	switch chosen {
	case PathDirect:
		next = "one issue is drafted from the brief and published"
	case PathStop:
		next = "nothing is published: the brief stays at " + s.Brief
	default:
		next = "the " + strings.ReplaceAll(chosen, "_", "-") + " path designs from the brief at " + s.Brief
	}
	captures := map[string]string{"path": chosen, "brief": s.Brief}
	return ok(captures, map[string]any{"path": chosen, "recommended": b.Recommendation.Path, "rationale": b.Recommendation.Rationale,
		"preset": s.Preset, "brief": s.Brief, "research": s.Research, "next": next}), nil
}

// Markdown is the brief people read, <slug>.brief.md: a heading per field,
// the recommendation last.
func Markdown(b Brief, rel string) string {
	var md strings.Builder
	fmt.Fprintf(&md, "# Feature brief: %s\n\nThe rendering of `%s`, which feature intake wrote.\n\n## Goal\n\n%s\n\n## Source\n\n", b.Slug, rel, oneLine(b.Goal))
	if b.Source.Ref != nil {
		fmt.Fprintf(&md, "Issue %s.\n", *b.Source.Ref)
	} else {
		md.WriteString("A goal.\n")
	}
	list := func(title string, items []string) {
		fmt.Fprintf(&md, "\n## %s\n\n", title)
		if len(items) == 0 {
			md.WriteString("None.\n")
		}
		for _, it := range items {
			fmt.Fprintf(&md, "- %s\n", oneLine(it))
		}
	}
	list("Personas", b.Personas)
	md.WriteString("\n## Journey changes\n\n")
	if len(b.JourneyChanges) == 0 {
		md.WriteString("None.\n")
	} else {
		md.WriteString("| Role | Path | Step | Change | Description |\n| --- | --- | --- | --- | --- |\n")
		for _, c := range b.JourneyChanges {
			target := c.Path
			if c.Section != nil && *c.Section != "" {
				target += "#" + *c.Section
			}
			fmt.Fprintf(&md, "| %s | %s | %s | %s | %s |\n", c.Role, cell(target), cell(c.Step), c.Change, cell(c.Description))
		}
	}
	md.WriteString("\n## Architecture areas\n\n")
	if len(b.ArchitectureAreas) == 0 {
		md.WriteString("None.\n")
	}
	for _, a := range b.ArchitectureAreas {
		where := "no architecture document"
		if a.Path != nil {
			where = *a.Path
			if a.Section != nil && *a.Section != "" {
				where += "#" + *a.Section
			}
		}
		boundary := ""
		if a.NewBoundary {
			boundary = " New boundary."
		}
		fmt.Fprintf(&md, "- %s: %s%s\n", where, oneLine(a.Description), boundary)
	}
	list("Acceptance", b.Acceptance)
	// #329: each line as the plan and the issues copy it, word for word.
	md.WriteString("\n## Check plan\n\n")
	if len(b.CheckPlan) == 0 {
		md.WriteString("None.\n")
	} else {
		md.WriteString("Each testing criterion's check, planned and not run: a design path's plan copies each line word for word into its `## Check plan` section, and the issue that delivers the criterion into its acceptance criteria.\n\n")
	}
	for _, c := range b.CheckPlan {
		fmt.Fprintf(&md, "- %s\n", c.Line())
	}
	list("Non-goals", b.NonGoals)
	list("Open questions", b.OpenQuestions)
	list("Missing roles", b.MissingRoles)
	fmt.Fprintf(&md, "\n## Recommendation\n\n%s: %s\n", b.Recommendation.Path, oneLine(b.Recommendation.Rationale))
	return md.String()
}

// cell is s as one table cell.
func cell(s string) string { return strings.ReplaceAll(oneLine(s), "|", `\|`) }
