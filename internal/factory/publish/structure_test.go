package publish

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/steps"
)

// The three failures of the feature-intake run that #184 reports: a plan's
// unnumbered production criteria, a phase none applies to, and a repository
// that lacks the release label.

// #184 (1): a production criterion of a plan's Production criteria sections
// that doesn't start with its own **P<n>, or repeats another's, is named by
// its line, and the plan stops before the drafter runs.
func TestUnnumberedCriteriaRefused(t *testing.T) {
	t.Parallel()
	text := "# A plan\n\n## User guide\n\n- **Path:** `docs/user-guide.md`.\n\n## Phase 1\n\n#### Production criteria:\n" +
		"- [ ] Deployment, the migration chain replays. Threshold: every migration. Verification: a test. Owner: operator. Timing: PR checks.\n" + // line 10
		"- [ ] **P2 (latency).** Threshold: 1 s.\n" + // line 11
		"  - Verification: a test, as in **P1**.\n" +
		"\n## Phase 2\n\n#### Production criteria:\n" +
		"- [ ] **P2 (errors).** Threshold: none. Verification: a test. Owner: operator. Timing: PR checks.\n" + // line 17
		"None apply here, said in prose, is no criterion.\n"
	got := CriteriaProblems(text)
	want := []string{`line 10: production criterion "Deployment, the migration chain replays. Threshold: every m…" has no **P<n>`,
		"line 17: P2 is the number of line 11 too"}
	if !slices.Equal(got, want) {
		t.Errorf("CriteriaProblems = %q; want %q", got, want)
	}

	f := setup(t)
	f.writePlan(t, text, "pass")
	res := f.run(t, PrefetchName)
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "line 10:") || !strings.Contains(res.Outcome.Reason, "line 17:") ||
		!strings.Contains(res.Outcome.Next, NumberedCriterion) || !strings.Contains(res.Outcome.Next, "review it again") {
		t.Fatalf("prefetch of an unnumbered plan: %+v; want blocked, naming lines 10 and 17, with the numbering and a new review as its fix", res.Outcome)
	}
	if res := f.run(t, StructureName); res.Outcome.Status != steps.StatusBlocked {
		t.Errorf("publish.structure of an unnumbered plan: %+v; want blocked before any write", res.Outcome)
	}
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("an unnumbered plan wrote %v", w)
	}

	// As the fix says: numbered, and reviewed again, it goes on.
	f.writePlan(t, strings.Replace(strings.Replace(text, "- [ ] Deployment,", "- [ ] **P1 (deployment).** Deployment,", 1), "**P2 (errors)", "**P3 (errors)", 1), "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
}

// #184 (1): the plan template of the implementation-plan skill numbers each
// production criterion with its own **P<n>, so a plan written from it passes
// the check; its review checks the numbers, and plan-to-issues copies them.
func TestTemplateNumbersCriteria(t *testing.T) {
	t.Parallel()
	read := func(name string) string {
		data, err := fs.ReadFile(prodcaptain.Content, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	skill := read("skills/implementation-plan/SKILL.md")
	start := strings.Index(skill, "#### Production criteria:")
	if start < 0 {
		t.Fatal("the implementation-plan template has no Production criteria section")
	}
	section := skill[start:]
	section = section[:strings.Index(section, "#### Usability acceptance:")]
	// Two phases from the template: their numbers must differ.
	phase1 := strings.ReplaceAll(section, "P<n>", "P1")
	phase2 := strings.ReplaceAll(section, "P<n>", "P2")
	plan := "# A plan\n\n## Phase 1\n\n" + phase1 + "\n## Phase 2\n\n" + phase2
	if !strings.Contains(section, "**P<n> (") {
		t.Errorf("the template's production criterion has no **P<n> (<name>):\n%s", section)
	}
	// #260: the template lists a requirement that doesn't apply in the form
	// the check accepts.
	if !strings.Contains(section, "\n- Not applicable — [") {
		t.Errorf("the template lists no requirement that doesn't apply as %s:\n%s", NotApplicableRequirement, section)
	}
	if !strings.Contains(skill, "`"+NotApplicableRequirement+"`") {
		t.Errorf("the implementation-plan skill doesn't say how a requirement that doesn't apply is written: %s", NotApplicableRequirement)
	}
	if problems := CriteriaProblems(plan); len(problems) > 0 {
		t.Errorf("a plan written from the template is refused: %q\n%s", problems, plan)
	}
	if review := read("skills/implementation-plan-review/SKILL.md"); !strings.Contains(review, "**P<n>") {
		t.Error("implementation-plan-review doesn't check the production criteria's **P<n>")
	}
	if drafter := read("skills/plan-to-issues/SKILL.md"); !strings.Contains(drafter, "No production criterion applies: <reason>") {
		t.Error("plan-to-issues doesn't say how an item no production criterion applies to says so")
	}
}

// #184 (2): a plan with a phase none applies to, and one with criteria,
// publishes: the first phase's items say why none applies, and carry none.
// An item that leaves its criterion out without a reason is still refused.
func TestNoneApplyPhasePublishes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writePlan(t, "# A plan\n\n## User guide\n\n- **Path:** `docs/user-guide.md`.\n\n## Phase 1\n\n#### Production criteria:\nNone apply — the phase changes only wording.\n\n"+
		"## Phase 2\n\n#### Production criteria:\n- [ ] **P15 (no repeated writes).** Threshold: exactly one issue per marker. Verification: a test. Owner: operator. Timing: PR checks.\n", "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	quiet := draft("quiet")
	quiet.Acceptance = []string{GuideCriterion(guide), "Delivers journey steps J7.1 (`docs/journeys.md`).",
		"No production criterion applies: phase 1 changes only wording, as the plan says."}
	f.drafts(t, quiet, draft("b", "quiet"), release("quiet", "b"))
	f.ok(t, ValidateName)
	for _, it := range f.record(t).Items {
		if it.ItemID == "quiet" && strings.Contains(it.Body, "**P") {
			t.Errorf("the None apply phase's item carries a production criterion:\n%s", it.Body)
		}
	}

	bare := draft("bare")
	bare.Acceptance = []string{GuideCriterion(guide)}
	blank := draft("blank")
	blank.Acceptance = []string{GuideCriterion(guide), "No production criterion applies: —"}
	both := draft("both")
	both.Acceptance = append(slices.Clone(both.Acceptance), "No production criterion applies: none touched.")
	f.drafts(t, quiet, bare, blank, both, release("quiet", "bare", "blank", "both"))
	f.stops(t, ValidateName, steps.StatusFailed, "bare: no production criterion, and the plan has production criteria",
		"`No production criterion applies: <reason>`", "blank: it says no production criterion applies, and gives no reason",
		"both: it carries a production criterion and says none applies")
}

// #260: a plan that lists the production requirements that don't apply to a
// phase, each as "Not applicable — <requirement>: <reason>", passes the
// numbering check and publishes, with the items carrying only the numbered
// criteria. Listed as bare bullets, as the release acceptance's plan did,
// they park the run, naming each line, with that form as the fix; a "Not
// applicable" with no requirement or reason is refused too.
func TestNotApplicableRequirementsPublish(t *testing.T) {
	t.Parallel()
	head := "# A plan\n\n## User guide\n\n- **Path:** `docs/user-guide.md`.\n\n## Phase 1\n\n#### Production criteria:\n" +
		"- [ ] **P15 (no repeated writes).** Threshold: exactly one issue per marker. Verification: a test. Owner: operator. Timing: PR checks.\n" + // line 10
		"Not applicable to this increment, as `docs/architecture.md#production-requirements` states:\n"
	bare := head + "- Reliability: availability (no service).\n" + // line 12
		"- [ ] Not applicable:\n" + // line 13
		"* Security: no network surface.\n" + // line 14
		"- Not applicable — Reliability: availability:\n" + // line 15
		"- Not applicable to this phase.\n" + // line 16
		"- Not applicable — the product runs no service.\n" // line 17
	got := CriteriaProblems(bare)
	refused := func(n int, text string) string {
		return fmt.Sprintf("line %d: %q doesn't name a requirement and its reason: write %s", n, text, NotApplicableRequirement)
	}
	want := []string{`line 12: production criterion "Reliability: availability (no service)." has no **P<n>`,
		refused(13, "Not applicable:"),
		`line 14: production criterion "Security: no network surface." has no **P<n>`,
		refused(15, "Not applicable — Reliability: availability:"),
		refused(16, "Not applicable to this phase."),
		refused(17, "Not applicable — the product runs no service.")}
	if !slices.Equal(got, want) {
		t.Errorf("CriteriaProblems = %q; want %q", got, want)
	}
	f := setup(t)
	f.writePlan(t, bare, "pass")
	res := f.run(t, PrefetchName)
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "line 12:") || !strings.Contains(res.Outcome.Next, NotApplicableRequirement) {
		t.Fatalf("prefetch of bare not-applicable bullets: %+v; want blocked, naming line 12, with the Not applicable form as its fix", res.Outcome)
	}

	// As the fix says: each written in that form, the plan goes on.
	listed := head + "- Not applicable — Reliability: availability: the product runs no service.\n" +
		"- [ ] Not applicable — Security: network exposure: the product listens on no port.\n"
	if got := CriteriaProblems(listed); len(got) > 0 {
		t.Fatalf("CriteriaProblems of listed requirements = %q; want none", got)
	}
	f.writePlan(t, listed, "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, draft("a"), release("a"))
	f.ok(t, ValidateName)
}

// structured is a fixture whose profile names the labels core and bug, the
// docs label docs, the milestones Stage 4 and Stage 5, and Project 3 of o
// with Status Backlog; o/r has only the label core, the milestone Stage 4,
// and its Project's Status options Todo and Done, until the reads after.
func structured(t *testing.T) fixture {
	t.Helper()
	return structuredAfter(t, `{"id":"O1","name":"Todo","color":"GREEN","description":"Ready"},{"id":"O2","name":"Done","color":"PURPLE","description":""},{"id":"O3","name":"Backlog","color":"GRAY","description":""}`)
}

// structuredAfter is structured, whose Status field has the options after,
// a JSON list's items, once the option is added. The stub replies with the
// rules first, before the fixture's own.
func structuredAfter(t *testing.T, after string, rules ...func(gh *ghtest.Stub)) fixture {
	t.Helper()
	f := setup(t)
	w, _ := json.Marshal(f.worktree)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main", "labels": {"type": ["core", "bug"]}, "docs_label": "docs",
  "milestones": ["Stage 4", "Stage 5"], "project": {"owner": "o", "number": 3, "status": "Backlog"}},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	f = f.withViews(t, func(gh *ghtest.Stub) {
		for _, r := range rules {
			r(gh)
		}
		page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
		gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
		gh.Once(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Stage 4"}]`))
		gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"release"},{"name":"bug"},{"name":"docs"}]`))
		gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Stage 4"},{"title":"Stage 5"}]`))
		gh.On(t, "project view 3 --owner o", ghtest.Reply{Stdout: `{"id":"P1"}`})
		gh.Once(t, "api --include graphql -f query=query", page(`{"data":{"node":{"field":{"id":"F1","options":[`+
			`{"id":"O1","name":"Todo","color":"GREEN","description":"Ready"},{"id":"O2","name":"Done","color":"PURPLE","description":""}]}}}}`))
		gh.On(t, "api --include graphql -f query=query", page(`{"data":{"node":{"field":{"id":"F1","options":[`+after+`]}}}}`))
		gh.Once(t, "api --include graphql --input -", page(`{"data":{"updateProjectV2Field":{"projectV2Field":{"id":"F1"}}}}`))
	})
	return f
}

// setupWrites are the stub's calls that create a label, a milestone or a
// Status option.
func (f fixture) setupWrites(t *testing.T) []ghtest.Call {
	t.Helper()
	var out []ghtest.Call
	for _, c := range f.gh.Calls(t) {
		line := strings.Join(c.Args, " ")
		if strings.HasPrefix(line, "label create") || strings.HasPrefix(line, "api --include --method POST") || strings.HasPrefix(line, "api --include graphql --input") {
			out = append(out, c)
		}
	}
	return out
}

// #184 (3): before the drafter, publish.structure creates what publication
// needs and the repository lacks: the release label, the profile's labels
// and milestones, and the configured Status option, which keeps every
// existing option with its ID. It records what it created. Run again, it
// creates nothing; and the plan then publishes with no action from the
// operator.
func TestStructureCreatesWhatPublicationNeeds(t *testing.T) {
	t.Parallel()
	f := structured(t)
	res := f.run(t, StructureName)
	if res.Outcome.Status != steps.StatusOK || res.Captures["created"] != "5" {
		t.Fatalf("publish.structure: %+v, captures %v; want ok with five items created", res.Outcome, res.Captures)
	}
	var got []string
	var mutation string
	for _, c := range f.setupWrites(t) {
		line := strings.Join(c.Args, " ")
		if strings.Contains(line, "graphql") {
			mutation = c.Stdin
			line = "api graphql"
		}
		got = append(got, line)
	}
	want := []string{
		"label create --repo o/r --color ededed --description Release readiness -- release",
		"label create --repo o/r --color ededed --description  -- bug",
		"label create --repo o/r --color ededed --description  -- docs",
		"api --include --method POST repos/o/r/milestones -f title=Stage 5 -f description=",
		"api graphql",
	}
	if !slices.Equal(got, want) {
		t.Errorf("writes %q; want %q: only the missing items", got, want)
	}
	var body struct {
		Variables struct {
			Field   string         `json:"field"`
			Options []statusOption `json:"options"`
		} `json:"variables"`
	}
	if err := json.Unmarshal([]byte(mutation), &body); err != nil {
		t.Fatalf("the Status mutation %q: %v", mutation, err)
	}
	wantOptions := []statusOption{{ID: "O1", Name: "Todo", Color: "GREEN", Description: "Ready"}, {ID: "O2", Name: "Done", Color: "PURPLE"}, {Name: "Backlog", Color: "GRAY"}}
	if body.Variables.Field != "F1" || !slices.Equal(body.Variables.Options, wantOptions) {
		t.Errorf("the Status mutation sets %+v of %q; want the existing options with their IDs, then Backlog, of F1", body.Variables.Options, body.Variables.Field)
	}
	out, _ := json.Marshal(res.Output)
	for _, s := range []string{`label \"release\" in o/r`, `milestone \"Stage 5\" in o/r`, `Status option \"Backlog\" in Project 3 of o`} {
		if !strings.Contains(string(out), s) {
			t.Errorf("the step's output %s doesn't show %s", out, s)
		}
	}
	var rec struct {
		Created []string `json:"created"`
	}
	if err := readJSON(filepath.Join(f.runDir, Dir, StructureFile), &rec); err != nil || len(rec.Created) != 5 {
		t.Errorf("%s records %q (%v); want the five items", StructureFile, rec.Created, err)
	}

	// Run again, it finds them all and creates nothing.
	before := len(f.setupWrites(t))
	if got := f.ok(t, StructureName); got["created"] != "0" || len(f.setupWrites(t)) != before {
		t.Errorf("publish.structure again: created %s, %d writes; want none", got["created"], len(f.setupWrites(t))-before)
	}

	// The plan then publishes, its release-readiness item with the label
	// the step created.
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
}

// J7.4: when the Status options read after the write are not the earlier
// ones with their IDs, as when GitHub made the options anew and the items
// that used them lost their Status, the step fails before any issue is
// created, naming the Project.
func TestStructureRefusesChangedStatusOptions(t *testing.T) {
	t.Parallel()
	f := structuredAfter(t, `{"id":"O7","name":"Todo","color":"GREEN","description":"Ready"},{"id":"O8","name":"Done","color":"PURPLE","description":""},{"id":"O9","name":"Backlog","color":"GRAY","description":""}`)
	res := f.run(t, StructureName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "Project 3 of o's Status options are not its earlier ones") ||
		!strings.Contains(res.Outcome.Next, "check the Status field of Project 3 of o") {
		t.Fatalf("publish.structure with the options made anew: %+v; want failed, naming the Project", res.Outcome)
	}
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "issue create") {
			t.Errorf("an issue was created: %q", c.Args)
		}
	}
	// R2-1: what the attempt created before the check, the option included,
	// is recorded and shown.
	if !strings.Contains(res.Outcome.Reason, `this attempt created label "release" in o/r,`) ||
		!strings.Contains(res.Outcome.Reason, `Status option "Backlog" in Project 3 of o first, which publish/structure.json records`) {
		t.Errorf("the failure %q doesn't name what the attempt created", res.Outcome.Reason)
	}
	if got := f.recorded(t); len(got) != 5 || got[4] != `Status option "Backlog" in Project 3 of o` {
		t.Errorf("%s records %q; want the four labels and milestones, then the Status option", StructureFile, got)
	}
}

// recorded is what StructureFile records.
func (f fixture) recorded(t *testing.T) []string {
	t.Helper()
	var rec struct {
		Created []string `json:"created"`
	}
	if err := readJSON(filepath.Join(f.runDir, Dir, StructureFile), &rec); err != nil {
		t.Errorf("%s: %v", StructureFile, err)
	}
	return rec.Created
}

// R2-1, J7.4: when GitHub refuses a write after the attempt created an
// item, the failure names that item and the run records it; once the
// operator fixes the refusal, the resume finds it existing, and the record
// and the output keep it with what the resume created.
func TestStructureRecordsWhatAFailedAttemptCreated(t *testing.T) {
	t.Parallel()
	f := structuredAfter(t, `{"id":"O1","name":"Todo","color":"GREEN","description":"Ready"},{"id":"O2","name":"Done","color":"PURPLE","description":""},{"id":"O3","name":"Backlog","color":"GRAY","description":""}`,
		func(gh *ghtest.Stub) {
			gh.Once(t, "label create --repo o/r --color ededed --description  -- bug", ghtest.Reply{Code: 1,
				Stderr: "HTTP 403: Resource not accessible by integration (https://api.github.com/repos/o/r/labels)\n"})
		})
	res := f.run(t, StructureName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, `GitHub refused to create label "bug" in o/r`) ||
		!strings.Contains(res.Outcome.Reason, `this attempt created label "release" in o/r first, which publish/structure.json records`) {
		t.Fatalf("publish.structure refused after a write: %+v; want failed, naming the refused label and the one it created", res.Outcome)
	}
	if got := f.recorded(t); !slices.Equal(got, []string{`label "release" in o/r`}) {
		t.Errorf("after the failure, %s records %q; want the release label", StructureFile, got)
	}
	// The operator creates the label; the stub now lists every one, and the
	// resume creates only the Status option.
	res = f.run(t, StructureName)
	if res.Outcome.Status != steps.StatusOK || res.Captures["created"] != "1" {
		t.Fatalf("the resume: %+v, created %s; want ok, the Status option alone", res.Outcome, res.Captures["created"])
	}
	both := []string{`label "release" in o/r`, `Status option "Backlog" in Project 3 of o`}
	if got := f.recorded(t); !slices.Equal(got, both) {
		t.Errorf("after the resume, %s records %q; want %q", StructureFile, got, both)
	}
	out, _ := json.Marshal(res.Output)
	want, _ := json.Marshal(both)
	if !strings.Contains(string(out), `"created_by_this_run":`+string(want)) {
		t.Errorf("the output %s; want created_by_this_run %s", out, want)
	}
}

// R2-1, J7.4: a failure after a write that is no refusal, a rate limit on a
// later write or a gh error on a later read, also names what the attempt
// created, which the run records, and keeps its own next action. After the
// rate limit, the resume keeps the record and adds what it creates.
func TestStructureNamesWhatItCreatedOnAnyFailure(t *testing.T) {
	t.Parallel()
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	all := `{"id":"O1","name":"Todo","color":"GREEN","description":"Ready"},{"id":"O2","name":"Done","color":"PURPLE","description":""},{"id":"O3","name":"Backlog","color":"GRAY","description":""}`
	for _, tc := range []struct {
		name, reason, next string
		rules              func(gh *ghtest.Stub)
		resumed            []string
	}{
		{"rate limit on a write", "GitHub rate limit", "wait for GitHub's rate limit to reset",
			func(gh *ghtest.Stub) {
				gh.Once(t, "api --include --method POST repos/o/r/milestones", ghtest.Reply{Code: 1,
					Header: ghtest.Head("429 Too Many Requests", "Retry-After: 3600"), Stdout: "{}", Stderr: "gh: Too Many Requests (HTTP 429)\n"})
			},
			[]string{`label "release" in o/r`, `label "bug" in o/r`, `label "docs" in o/r`, `Status option "Backlog" in Project 3 of o`}},
		{"gh error on a read", "HTTP 502", "fix what it reports, such as the network or a sign-in",
			func(gh *ghtest.Stub) {
				gh.Once(t, "api --include graphql -f query=query", page(`{"data":{"node":{"field":{"id":"F1","options":[`+
					`{"id":"O1","name":"Todo","color":"GREEN","description":"Ready"},{"id":"O2","name":"Done","color":"PURPLE","description":""}]}}}}`))
				gh.Once(t, "api --include graphql -f query=query", ghtest.Reply{Code: 1,
					Header: ghtest.Head("502 Bad Gateway"), Stderr: "gh: Bad Gateway (HTTP 502)\n"})
			}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := structuredAfter(t, all, tc.rules)
			res := f.run(t, StructureName)
			if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, tc.reason) ||
				!strings.Contains(res.Outcome.Reason, `(this attempt created label "release" in o/r, `) ||
				!strings.Contains(res.Outcome.Reason, "first, which publish/structure.json records)") ||
				!strings.HasPrefix(res.Outcome.Next, tc.next) {
				t.Fatalf("publish.structure, %s after a write: %+v; want failed with %q, naming what it created, next %q", tc.name, res.Outcome, tc.reason, tc.next)
			}
			if got := f.recorded(t); len(got) < 3 || got[0] != `label "release" in o/r` {
				t.Errorf("after the failure, %s records %q; want the labels the attempt created", StructureFile, got)
			}
			if tc.resumed == nil {
				return
			}
			// GitHub's limit resets: the resume finds the labels, creates the
			// rest, and the record keeps both attempts' items.
			res = f.run(t, StructureName)
			if res.Outcome.Status != steps.StatusOK {
				t.Fatalf("the resume: %+v; want ok", res.Outcome)
			}
			if got := f.recorded(t); !slices.Equal(got, tc.resumed) {
				t.Errorf("after the resume, %s records %q; want %q", StructureFile, got, tc.resumed)
			}
		})
	}
}

// #184 (3): when GitHub refuses to create an item, the step fails before
// any issue is created, naming the item and its fix; once it is fixed, a
// resume goes on.
func TestStructureRefusedWrite(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f = f.withViews(t, func(gh *ghtest.Stub) {
		page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
		gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
		gh.Once(t, "label create --repo o/r", ghtest.Reply{Code: 1,
			Stderr: "HTTP 403: Resource not accessible by integration (https://api.github.com/repos/o/r/labels)\n"})
		gh.On(t, "project view 3 --owner o", ghtest.Reply{Stdout: `{"id":"P1"}`})
		gh.On(t, "api --include graphql -f query=query", page(`{"data":{"node":{"field":{"id":"F1","options":[{"id":"O1","name":"Backlog","color":"GRAY","description":""}]}}}}`))
	})
	res := f.run(t, StructureName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, `GitHub refused to create label "release" in o/r, so no issue was created`) ||
		!strings.Contains(res.Outcome.Next, "gh label create --repo o/r -- 'release'") || !strings.Contains(res.Outcome.Next, "prodcaptain resume") {
		t.Fatalf("publish.structure on a refused write: %+v; want failed, naming the label, its fix and a resume", res.Outcome)
	}
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "issue create") {
			t.Errorf("an issue was created: %q", c.Args)
		}
	}
	// The operator creates it; the stub now lists it, and the resume goes on.
	if got := f.ok(t, StructureName); got["created"] != "0" {
		t.Errorf("the resumed step created %s items; want none, the label existing", got["created"])
	}
}

// #184: refused drafts are drafted again by a resume from the drafter's
// step, which keeps the run's earlier work: the refusal says so, and records
// its problems, which publish.prefetch gives the new drafter; accepted
// drafts clear them.
func TestRefusedDraftsDraftedAgain(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, draft("a"))
	in := f.input("drafter", "drafter")
	in.Path = "architecture/design/plan-to-issues/validate"
	res, err := f.p.builtins()[ValidateName](t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "--from architecture/design/plan-to-issues/drafter") ||
		strings.Contains(res.Outcome.Next, "abandon") {
		t.Fatalf("validate: %+v; want failed, with a resume from the drafter and no abandon", res.Outcome)
	}
	refused, err := os.ReadFile(filepath.Join(f.runDir, Dir, RefusalFile))
	if err != nil || !strings.Contains(string(refused), "a plan publishes one release-readiness item") {
		t.Fatalf("%s = %q (%v); want the refusal's problems", RefusalFile, refused, err)
	}

	f.issues(t)
	inputs := strings.Split(f.ok(t, PrefetchName)["input"], ",")
	given := filepath.Join(filepath.Dir(handoff.Rel(in.RunID())), Dir, RefusalFile)
	if !slices.Contains(inputs, given) || mustRead(t, filepath.Join(f.worktree, given)) != string(refused) {
		t.Errorf("prefetch's inputs %q; want the refused drafts' problems at %s", inputs, given)
	}

	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	if _, err := os.Stat(filepath.Join(f.runDir, Dir, RefusalFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("accepted drafts left %s: %v", RefusalFile, err)
	}

	// Without with.drafter, as a publication with no drafter step, a
	// refusal still asks for a new run.
	f.drafts(t, draft("a"))
	f.stops(t, ValidateName, steps.StatusFailed, "release-readiness")
	if res := f.run(t, ValidateName); !strings.Contains(res.Outcome.Next, "abandon") {
		t.Errorf("validate without a drafter: next %q; want abandon and rerun", res.Outcome.Next)
	}
}

// #65: the Status option check reads and changes the Project the plan chose,
// never the profile's: its queries match on the chosen Project's node ID, and
// the mutation must name that Project's Status field.
func TestStructureChosenProject(t *testing.T) {
	t.Parallel()
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	// Both Status reads must name the chosen Project's node, P7.
	query := "api --include graphql -f query=" + statusFieldQuery + " -f id=P7"
	options := func(backlog bool) string {
		o := `{"id":"O1","name":"Todo","color":"GREEN","description":""}`
		if backlog {
			o += `,{"id":"O3","name":"Backlog","color":"GRAY","description":""}`
		}
		return `{"data":{"node":{"field":{"id":"F7","options":[` + o + `]}}}}`
	}
	f := structuredAfter(t, "", func(gh *ghtest.Stub) {
		gh.On(t, "project view 7 --owner other", ghtest.Reply{Stdout: `{"id":"P7"}`})
		gh.Once(t, query, page(options(false)))
		gh.On(t, query, page(options(true)))
	})
	f.writePlan(t, chosenPlan, "pass")
	_ = f.ok(t, StructureName)
	var mutations int
	for _, c := range f.gh.Calls(t) {
		line := strings.Join(c.Args, " ")
		if len(c.Args) > 2 && c.Args[0] == "project" {
			if i := slices.Index(c.Args, "--owner"); c.Args[2] != "7" || i < 0 || c.Args[i+1] != "other" {
				t.Errorf("gh %q names another Project; want 7 --owner other", line)
			}
		}
		if strings.HasPrefix(line, "project view 3") || strings.Contains(line, "id=P1") {
			t.Errorf("gh %q reads the profile's Project; want Project 7 of other", line)
		}
		// The stub matches by prefix, so each node ID is checked exactly.
		for _, a := range c.Args {
			if id, ok := strings.CutPrefix(a, "id="); ok && id != "P7" {
				t.Errorf("gh %q names the node %q; want exactly P7", line, id)
			}
		}
		if strings.HasPrefix(line, "api --include graphql --input") {
			mutations++
			if !strings.Contains(c.Stdin, `"field":"F7"`) {
				t.Errorf("the Status mutation %s; want it to target the chosen Project's field F7", c.Stdin)
			}
		}
	}
	if mutations != 1 {
		t.Errorf("%d Status mutations; want 1", mutations)
	}
	if got := f.recorded(t); !slices.Contains(got, `Status option "Backlog" in Project 7 of other`) {
		t.Errorf("%s records %q; want the Status option in Project 7 of other", StructureFile, got)
	}
}

// #65: a plan revised after publish.structure to name another Project is
// refused by publish.issues before any issue is created, naming both
// Projects and the way back to the setup, and the setup clears the refusal.
func TestIssuesRefuseProjectNotPrepared(t *testing.T) {
	t.Parallel()
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	status := `{"data":{"node":{"field":{"id":"F7","options":[{"id":"O1","name":"Todo","color":"GREEN","description":""},{"id":"O3","name":"Backlog","color":"GRAY","description":""}]}}}}`
	f := structuredAfter(t, "", func(gh *ghtest.Stub) {
		for _, n := range []string{"7", "8"} {
			gh.On(t, "project view "+n+" --owner other", ghtest.Reply{Stdout: `{"id":"P` + n + `"}`})
			gh.On(t, "api --include graphql -f query="+statusFieldQuery+" -f id=P"+n, page(status))
			gh.On(t, "api --include graphql -f query="+viewerCanUpdateQuery+" -f id=P"+n, page(`{"data":{"node":{"viewerCanUpdate":true}}}`))
		}
	})
	f.writePlan(t, chosenPlan, "pass")
	f.ok(t, StructureName)
	// The plan is revised to another Project and reviewed again.
	f.writePlan(t, strings.Replace(chosenPlan, "other/7", "other/8", 1), "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.listings(t, 3)
	f.creates(t, 101, 3)
	res := f.run(t, IssuesName)
	// The setup writes to GitHub, which resume doesn't go back to: the way
	// out is the run ended and run again, and the new run's setup is
	// checked below to clear the refusal.
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "prepared Project 7 of other (Status Backlog)") ||
		!strings.Contains(res.Outcome.Reason, "targets Project 8 of other (Status Backlog)") ||
		!strings.Contains(res.Outcome.Next, "prodcaptain abandon run-1") || !strings.Contains(res.Outcome.Next, "prodcaptain rerun run-1") {
		t.Fatalf("issues after the plan changed Project: %+v; want a refusal naming both Projects and the way back", res.Outcome)
	}
	for _, c := range f.gh.Calls(t) {
		if len(c.Args) > 1 && c.Args[0] == "issue" && c.Args[1] == "create" {
			t.Errorf("gh %q created an issue on an unprepared Project", c.Args)
		}
	}
	// The recovery, a new run, whose setup prepares Project 8, and issues goes on.
	g := f.newRun(t, "run-2")
	g.ok(t, StructureName)
	g.issues(t)
	g.ok(t, PrefetchName)
	g.drafts(t, good()...)
	g.ok(t, ValidateName)
	g.listings(t, 3)
	g.creates(t, 101, 3)
	g.ok(t, IssuesName)
}

// #65: a plan that chose a Project needs the record of what publish.structure
// prepared: a run without it, as an earlier build's, is refused before any
// issue, with the recovery the CLI accepts.
func TestIssuesRefuseChosenProjectWithoutRecord(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writePlan(t, chosenPlan, "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.listings(t, 3)
	f.creates(t, 101, 3)
	for _, record := range []string{"", `{"created": []}`} {
		if record != "" {
			writeFile(t, filepath.Join(f.runDir, Dir, StructureFile), record)
		}
		res := f.run(t, IssuesName)
		if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "plan chose Project 7 of other") ||
			!strings.Contains(res.Outcome.Next, "prodcaptain abandon run-1") || !strings.Contains(res.Outcome.Next, "prodcaptain rerun run-1") {
			t.Errorf("issues with record %q: %+v; want a refusal that names the Project and the abandon and rerun recovery", record, res.Outcome)
		}
		for _, c := range f.gh.Calls(t) {
			if len(c.Args) > 1 && c.Args[0] == "issue" && c.Args[1] == "create" {
				t.Errorf("gh %q created an issue without a setup record", c.Args)
			}
		}
	}
}

// #65: publish.structure does not overwrite a setup record the typed readers
// refuse.
func TestStructureKeepsUnreadableRecord(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writePlan(t, chosenPlan, "pass")
	bad := `{"created": "invalid"}`
	writeFile(t, filepath.Join(f.runDir, Dir, StructureFile), bad)
	if err := (&publication{Publisher: f.p, in: f.input()}).recordPrepared(&projectConfig{Owner: "other", Number: 7}, true); err == nil {
		t.Fatal("recordPrepared accepted a record whose created field is not a list")
	}
	if got := mustRead(t, filepath.Join(f.runDir, Dir, StructureFile)); got != bad {
		t.Errorf("the record became %s; want it left as it was", got)
	}
}
