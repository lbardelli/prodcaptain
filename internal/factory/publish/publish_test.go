package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// crashEnv makes the test binary a driver that runs the built-in it names, on
// the input on stdin, and is killed right after the built-in's first external
// write.
const crashEnv = "PRODCAPTAIN_TEST_PUBLISH_CRASH"

func TestMain(m *testing.M) {
	if name := os.Getenv(crashEnv); name != "" {
		var in steps.Input
		if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
			panic(err)
		}
		p := Publisher{Pacer: &ghx.Pacer{Clock: ghtest.NewClock()}, wrote: func() {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}}
		res, err := p.builtins()[name](context.Background(), in)
		fmt.Printf("%s was not killed: %+v, %v\n", name, res, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

const (
	planPath   = "docs/plans/plan.md"
	reviewPath = "docs/plans/plan.review.md"
	guide      = "docs/user-guide.md"
)

// plan is a plan with a user guide and production criteria.
const plan = `# A plan

## User guide

- **Path:** ` + "`docs/user-guide.md`" + `.

## Phase 1

#### Production criteria:
- [ ] **P15 (no repeated writes).**
  - Threshold: exactly one issue per marker.
`

// fixture is a run of the project demo, whose profile publishes to o/r and
// its Project 3, and whose gh is the recording stub.
type fixture struct {
	worktree, home, runDir string
	gh                     *ghtest.Stub
	p                      Publisher
}

func setup(t *testing.T) fixture {
	t.Helper()
	worktree, _ := gittest.Clone(t)
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	f := fixture{worktree: worktree, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1"), gh: ghtest.New(t)}
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main", "project": {"owner": "o", "number": 3}},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	f = f.newRun(t, "run-1")
	f.writePlan(t, plan, "pass")
	f.stubDefaults(t)
	f.p = Publisher{Env: append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home, f.gh.Env()), Pacer: &ghx.Pacer{Clock: ghtest.NewClock()}}
	return f
}

// stubDefaults are the stub's labels and milestones of o/r, and an empty
// open issue for every issue view.
func (f fixture) stubDefaults(t *testing.T) {
	t.Helper()
	f.gh.On(t, "api --include --paginate repos/o/r/labels", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"name":"core"},{"name":"release"}]`})
	f.gh.On(t, "api --include --paginate repos/o/r/milestones", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"title":"Stage 4"}]`})
	f.gh.On(t, "issue view", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})
}

// view is a stub reply to gh issue view of an open issue with body.
func view(t *testing.T, body string) ghtest.Reply {
	t.Helper()
	data, err := json.Marshal(map[string]string{"body": body, "state": "OPEN"})
	if err != nil {
		t.Fatal(err)
	}
	return ghtest.Reply{Stdout: string(data)}
}

// withViews is the fixture with a new stub, whose rules first are those
// rules adds, then the defaults: the stub answers with the first rule that
// matches, so a test's own issue views go first.
func (f fixture) withViews(t *testing.T, rules func(gh *ghtest.Stub)) fixture {
	t.Helper()
	f.gh = ghtest.New(t)
	rules(f.gh)
	f.stubDefaults(t)
	f.p.Env = append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+f.home, f.gh.Env())
	return f
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writePlan writes the plan and a review of it at its sha256, with verdict.
func (f fixture) writePlan(t *testing.T, text, verdict string) string {
	t.Helper()
	writeFile(t, filepath.Join(f.worktree, planPath), text)
	sum := contract.SHA256([]byte(text))
	writeFile(t, filepath.Join(f.worktree, reviewPath), "---\nplan_sha256: "+sum+"\nverdict: "+verdict+"\n---\n\n# Review\n")
	return sum
}

// issues makes the stub list these issues of o/r, the next time it lists
// them.
func (f fixture) issues(t *testing.T, list ...issue) { f.listings(t, 1, list...) }

// listings makes the stub list these issues of o/r the next n times it lists
// them: publish.issues lists them for each item it publishes.
func (f fixture) listings(t *testing.T, n int, list ...issue) {
	t.Helper()
	data, err := json.Marshal(nonNil(list))
	if err != nil {
		t.Fatal(err)
	}
	for range n {
		f.gh.Once(t, "api --include --paginate repos/o/r/issues", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: string(data)})
	}
}

// creates makes the stub create issues numbered from first, one per call.
func (f fixture) creates(t *testing.T, first, n int) {
	t.Helper()
	for i := range n {
		f.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: fmt.Sprintf("https://github.com/o/r/issues/%d\n", first+i)})
	}
}

func (f fixture) input(with ...string) steps.Input {
	in := steps.Input{StepID: "step", RunDir: f.runDir, ProjectRoot: f.worktree, WorkingDir: f.worktree,
		With: map[string]string{"plan": planPath, "review": reviewPath}}
	for i := 0; i < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	return in
}

func (f fixture) run(t *testing.T, name string, with ...string) steps.Result {
	t.Helper()
	res, err := f.p.builtins()[name](context.Background(), f.input(with...))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func (f fixture) ok(t *testing.T, name string, with ...string) map[string]string {
	t.Helper()
	res := f.run(t, name, with...)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s: %+v; want ok", name, res.Outcome)
	}
	return res.Captures
}

// stops runs a built-in that must end with status, a reason that holds each
// of says, and a next action.
func (f fixture) stops(t *testing.T, name string, status steps.Status, says ...string) {
	t.Helper()
	res := f.run(t, name)
	if res.Outcome.Status != status || res.Outcome.Next == "" {
		t.Fatalf("%s: %+v; want %s with a next action", name, res.Outcome, status)
	}
	for _, s := range says {
		if !strings.Contains(res.Outcome.Reason, s) {
			t.Errorf("%s: reason %q lacks %q", name, res.Outcome.Reason, s)
		}
	}
}

// draft is a delivery item of the plan.
func draft(id string, deps ...string) draftItem {
	ms := "Stage 4"
	return draftItem{ItemID: id, Kind: "issue", Repo: "o/r", Title: "Do " + id, Body: "## Context\nWork " + id + ".",
		Labels: []string{"core"}, Milestone: &ms, DependsOn: nonNil(deps), SourceRefs: []string{planPath + "#phase-1"},
		Acceptance: []string{"It works.", GuideCriterion(guide) + ".", "Delivers journey steps J7.1 (`docs/journeys.md`).",
			"**P15 (no repeated writes).** Threshold: exactly one issue per marker. Verification: `TestCrash`. Owner: operator. Timing: PR checks."},
		Evidence: []string{}, ContractRefs: []contractRef{}}
}

// release is the plan's release-readiness item, blocked by deps.
func release(deps ...string) draftItem {
	ms := "Stage 4"
	return draftItem{ItemID: "release-1-0", Kind: "issue", Repo: "o/r", Title: "Verify release readiness",
		Body: "## Context\nClosed by hand by the release owner.", Labels: []string{"release"}, Milestone: &ms,
		DependsOn: nonNil(deps), SourceRefs: []string{planPath}, Acceptance: []string{"The release owner approved the candidate."},
		Evidence: []string{}, ContractRefs: []contractRef{}}
}

// drafts writes the drafter's answer: these items, from the plan at its
// current revision.
func (f fixture) drafts(t *testing.T, items ...draftItem) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(f.worktree, planPath))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(drafts{Source: source{Kind: KindPlan, Path: planPath, SHA256: contract.SHA256(text)}, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.runDir, prompt.AnswersDir, DraftsFile), string(data))
}

// good is a publication the checks accept: a, b blocked by a, and the
// release-readiness item blocked by both.
func good() []draftItem {
	return []draftItem{draft("a"), draft("b", "a"), release("a", "b")}
}

// writes are the stub's calls that write to GitHub.
func (f fixture) writes(t *testing.T) []ghtest.Call {
	t.Helper()
	var out []ghtest.Call
	for _, c := range f.gh.Calls(t) {
		if len(c.Args) > 1 && (c.Args[1] == "create" || c.Args[1] == "edit" || c.Args[1] == "item-add" || c.Args[1] == "item-edit") {
			out = append(out, c)
		}
	}
	return out
}

// created are the markers of the issues the stub was asked to create.
func (f fixture) created(t *testing.T) []string {
	t.Helper()
	var markers []string
	for _, c := range f.writes(t) {
		if c.Args[1] == "create" {
			markers = append(markers, strings.SplitN(c.Stdin, "\n", 2)[0])
		}
	}
	return markers
}

// published validates and publishes good() with a first listing of list,
// and creates numbered from 101.
func (f fixture) published(t *testing.T, list ...issue) map[string]string {
	t.Helper()
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.listings(t, 3, list...)
	f.creates(t, 101, 3)
	return f.ok(t, IssuesName)
}

func (f fixture) ledger(t *testing.T) Ledger {
	t.Helper()
	l, err := ReadLedger(f.runDir)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (f fixture) record(t *testing.T) record {
	t.Helper()
	var r record
	if err := readJSON(filepath.Join(f.runDir, Dir, PublicationFile), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// J7.2: each item is created once, with its marker, Source line, labels,
// milestone and checkbox criteria, and the dependencies are linked after.
func TestPublishIssues(t *testing.T) {
	t.Parallel()
	f := setup(t)
	clock := ghtest.NewClock()
	f.p.Pacer = &ghx.Pacer{Gap: ghx.WriteGap, Clock: clock}
	got := f.published(t)
	// One write at a time, at least 1 s apart: three creates and two edits
	// wait out the gap four times.
	if slept := clock.Slept(); len(slept) != 4 || slices.ContainsFunc(slept, func(d time.Duration) bool { return d != ghx.WriteGap }) {
		t.Errorf("the writes waited %v; want four gaps of %v", slept, ghx.WriteGap)
	}
	if got["created"] != "3" || got["reused"] != "0" || got["linked"] != "2" {
		t.Errorf("captures = %v; want 3 created, none reused, 2 linked", got)
	}
	sha := short(f.record(t).Source.SHA256)
	if want := []string{"<!-- factory-item: " + sha + "/a -->", "<!-- factory-item: " + sha + "/b -->", "<!-- factory-item: " + sha + "/release-1-0 -->"}; !slices.Equal(f.created(t), want) {
		t.Errorf("created %q; want %q", f.created(t), want)
	}
	var creates, edits []ghtest.Call
	for _, c := range f.writes(t) {
		if c.Args[1] == "create" {
			creates = append(creates, c)
		} else {
			edits = append(edits, c)
		}
	}
	args := strings.Join(creates[0].Args, " ")
	if !strings.Contains(args, "--title Do a") || !strings.Contains(args, "--label core") || !strings.Contains(args, "--milestone Stage 4") {
		t.Errorf("create args = %q; want the title, label and milestone", args)
	}
	body := creates[0].Stdin
	for _, want := range []string{"\nSource: " + planPath + "\n", "\n## Acceptance criteria\n- [ ] It works\n", "- [ ] " + GuideCriterion(guide) + "\n", "\n## Sources\n- " + planPath + "#phase-1\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("body of a lacks %q:\n%s", want, body)
		}
	}
	if len(edits) != 2 || !strings.Contains(edits[0].Stdin, "## Dependencies\n- Blocked by #101\n") ||
		!strings.Contains(edits[1].Stdin, "- Blocked by #101\n- Blocked by #102\n") || edits[1].Args[2] != "103" {
		t.Errorf("edits = %+v; want b blocked by #101, and the release #103 by #101 and #102", edits)
	}
	l := f.ledger(t)
	if l.Partial || len(l.Items) != 3 || l.Items[2].Status != StatusCreated || *l.Items[2].URL != "https://github.com/o/r/issues/103" {
		t.Errorf("ledger = %+v; want three created items, complete", l)
	}
}

// J7.1: a plan edited after its review is blocked as stale, at validation
// and at every write, and so is one whose review did not pass; nothing is
// written to GitHub.
func TestStalePlanRefused(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)

	writeFile(t, filepath.Join(f.worktree, planPath), plan+"\nAn edit after the review.\n")
	f.stops(t, ValidateName, steps.StatusBlocked, "stale", planPath, "changed after its review")
	f.stops(t, IssuesName, steps.StatusBlocked, "stale")
	f.stops(t, PrefetchName, steps.StatusBlocked, "stale")

	// A new review of the edit passes the binding, but the publication was
	// validated from the earlier revision: it is refused, not published.
	f.writePlan(t, plan+"\nAn edit after the review.\n", "pass")
	f.stops(t, IssuesName, steps.StatusFailed, "stale", "validated from")

	// A malformed review frontmatter is no pass, and a well-formed review
	// of the plan clears it.
	for review, says := range map[string]string{
		"---\nplan_sha256: " + contract.SHA256([]byte(plan)) + "\nverdict: pass\nverdict: blocker\n---\n":       reviewPath + ": malformed frontmatter: it names verdict more than once",
		"---\nplan_sha256: " + contract.SHA256([]byte(plan)) + "\nverdict: pass\nverdict : blocker\n---\n":      reviewPath + ": malformed frontmatter: it names verdict more than once",
		"---\nplan_sha256: " + contract.SHA256([]byte(plan)) + "\n'verdict': blocker\nverdict: pass\n---\n":     reviewPath + ": malformed frontmatter: it names verdict more than once",
		"---\nplan_sha256: " + contract.SHA256([]byte(plan)) + "\n? &v verdict\n: pass\n? *v\n: blocker\n---\n": reviewPath + `: malformed frontmatter: its key "v" is not a plain name`,
		"---\nplan_sha256: " + contract.SHA256([]byte(plan)) + "\nverdict: pass\n...\nverdict: blocker\n---\n":  reviewPath + ": malformed frontmatter: it holds more than one YAML document",
		"---\nplan_sha256: " + contract.SHA256([]byte(plan)) + "\nverdict: pass\n":                              reviewPath + ": malformed frontmatter: no --- closes it",
	} {
		writeFile(t, filepath.Join(f.worktree, planPath), plan)
		writeFile(t, filepath.Join(f.worktree, reviewPath), review)
		f.stops(t, ValidateName, steps.StatusBlocked, says)
		f.writePlan(t, plan, "pass")
		f.ok(t, ValidateName)
	}

	f.writePlan(t, plan, "blocked")
	f.stops(t, ValidateName, steps.StatusBlocked, `verdict "blocked"`)
	if err := os.Remove(filepath.Join(f.worktree, reviewPath)); err != nil {
		t.Fatal(err)
	}
	f.stops(t, ValidateName, steps.StatusBlocked, "no review")
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("a stale plan wrote to GitHub: %+v", w)
	}
}

// J7.1: duplicates, unknown dependencies, missing acceptance criteria,
// repositories not in the profile and unknown labels are refused together,
// before any write, and no publication record is written.
func TestDuplicateRefused(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	dup := draft("a")
	dup.Title = "Another a"
	sameTitle := draft("c")
	sameTitle.Title = "do  A"
	noCriteria := draft("d", "ghost")
	noCriteria.Acceptance = []string{}
	elsewhere := draft("e")
	elsewhere.Repo = "x/y"
	unlabelled := draft("f")
	unlabelled.Labels = []string{"core", "nope"}
	forged := draft("g")
	forged.Body = "## Context\nx\n\n## Acceptance criteria\n- [ ] y"
	blank := draft("h")
	blank.Acceptance = append(blank.Acceptance, "", " \n", "- [ ] .")
	marked := draft("i")
	section := "<!-- factory-covers: abcdef0/x -->"
	marked.Acceptance = append(marked.Acceptance, "See <!-- factory-item: abcdef0/a -->.")
	marked.Evidence = []string{"<!-- factory-doc: abcdef0 -->"}
	marked.SourceRefs = []string{planPath, "<!-- factory-intake: abcdef0 -->"}
	marked.ContractRefs = []contractRef{{Role: "user_journey", Path: "docs/journeys.md", Section: &section, SHA256: strings.Repeat("0", 64)}}
	broken := draft("j")
	broken.Acceptance = append(broken.Acceptance, "It works\n## Sources")
	broken.Evidence = []string{"line one\r\nline two"}
	spaced := draft("delivery one")
	// The body is published trimmed: a first line's indentation hides neither
	// a heading nor a fence.
	indented := draft("k")
	indented.Body = " \t## Acceptance criteria\n- [ ] y"
	fence := draft("l")
	fence.Body = "\n    ```\nx"
	// An open HTML comment would hide the sections ProdCaptain adds after it.
	comment := draft("m")
	comment.Body = "## Context\nx\n<!-- unfinished comment\ny"
	f.drafts(t, draft("a"), dup, sameTitle, noCriteria, elsewhere, unlabelled, forged, blank, marked, broken, spaced, indented, fence, comment,
		release("a", "c", "d", "e", "f", "g", "h", "i", "j", "delivery one", "k", "l", "m"))
	f.stops(t, ValidateName, steps.StatusFailed, "duplicate item_id a", `duplicate title: a and c`, "d: unknown dependency ghost",
		"d: no acceptance criteria", "e: repository x/y is not in the profile", `f: o/r has no label "nope"`, "g: the body carries a section",
		"h: acceptance criterion 5 is blank", "h: acceptance criterion 6 is blank", "h: acceptance criterion 7 is blank",
		"i: its acceptance carries a factory marker", "i: its evidence carries a factory marker", "i: its source_refs carries a factory marker",
		"i: its contract_refs carries a factory marker", "j: its acceptance has a line break", "j: its evidence has a line break",
		"delivery one: an item_id is letters, digits", "k: the body carries a section", "l: the body leaves a code fence open",
		"m: the body leaves an HTML comment open")
	if _, err := os.Stat(filepath.Join(f.runDir, Dir, PublicationFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused drafts left a publication record: %v", err)
	}
	f.stops(t, IssuesName, steps.StatusFailed, "no publication record")
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("refused drafts wrote to GitHub: %+v", w)
	}
	// Fixed as the refusal says, the drafts pass: a closed comment stays.
	closed := draft("a")
	closed.Body = comment.Body + " -->\n```\n<!-- in a fence\n```"
	f.drafts(t, closed, draft("b", "a"), release("a", "b"))
	f.ok(t, ValidateName)
}

// P28: every item but the release-readiness one carries the
// guide-review criterion for the plan's guide, every production criterion
// names its threshold, verification, owner and timing, and a plan with
// production criteria has them carried.
func TestGuideCriterionRequired(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	noGuide := draft("b")
	noGuide.Acceptance = []string{"It works.", "**P15.** Threshold: one. Verification: a test. Owner: operator. Timing: PR checks."}
	otherGuide := draft("c")
	otherGuide.Acceptance = []string{"`README.md` is updated for this change, or the PR body says why it needs no change."}
	partial := draft("d")
	partial.Acceptance = []string{GuideCriterion(guide), "**P19 (lost run state).** Threshold: not applicable. Owner: operator."}
	f.drafts(t, draft("a"), noGuide, otherGuide, partial, release("a", "b", "c", "d"))
	f.stops(t, ValidateName, steps.StatusFailed, "b: no guide-review criterion", "c: no guide-review criterion",
		"d: production criterion", "names no verification, timing")

	// Each delivery item carries a production criterion the plan lists, with
	// a value for each of its parts; the release-readiness item and a
	// closeout need none.
	plain := draft("b")
	plain.Acceptance = []string{GuideCriterion(guide)}
	unknown := draft("c")
	unknown.Acceptance = []string{GuideCriterion(guide), "**P99 (made up).** Threshold: one. Verification: a test. Owner: operator. Timing: PR checks."}
	empty := draft("d")
	empty.Acceptance = []string{GuideCriterion(guide), "**P15 (no repeated writes).** Threshold: . Verification: a test. Owner:. Timing: PR checks."}
	lines := draft("e")
	lines.Acceptance = []string{GuideCriterion(guide), "**P15 (no repeated writes).** Threshold:\r\n  \nVerification: a test. Owner: operator. Timing:\n\t"}
	marks := draft("f")
	marks.Acceptance = []string{GuideCriterion(guide), "**P15 (no repeated writes).** Threshold: ! Verification: a test. Owner: ~ Timing: PR checks."}
	closeout := draft("closeout-phase-1-docs")
	closeout.Acceptance = []string{GuideCriterion(guide)}
	f.drafts(t, draft("a"), plain, unknown, empty, lines, marks, closeout, release("a", "b", "c", "d", "e", "f", "closeout-phase-1-docs"))
	f.stops(t, ValidateName, steps.StatusFailed, "b: no production criterion, and the plan has production criteria",
		"names P99, which no Production criteria section of the plan lists", "names no threshold, owner", "names no threshold, timing",
		"e: its acceptance has a line break", "Threshold: ! Verification: a …\" names no threshold, owner")
	if _, err := os.Stat(filepath.Join(f.runDir, Dir, PublicationFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused drafts left a publication record: %v", err)
	}
	// As the refusal says: each carries the criteria of its phase.
	f.drafts(t, draft("a"), draft("b"), closeout, release("a", "b", "closeout-phase-1-docs"))
	f.ok(t, ValidateName)

	// When no item carries one, the plan's production criteria are lost.
	a := draft("a")
	a.Acceptance = []string{GuideCriterion(guide)}
	f.drafts(t, a, plain, release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "the plan has production criteria, and no item carries one")

	// A plan whose ## User guide section names no path can't be published.
	f.writePlan(t, "# A plan\n\n## User guide\n\nNone yet.\n", "pass")
	f.drafts(t, draft("a"), release("a"))
	f.stops(t, ValidateName, steps.StatusFailed, "the plan names no user guide path")
}

// #329: a plan's Check plan section reaches its issues word for word. Drafts
// that drop a line, change one, or carry one the plan doesn't list are
// refused before anything is published; a line listed twice in the plan is
// refused too. The issue that carries a line shows it unticked, as planned,
// and requires its check, so its delivery runs it.
func TestCheckPlanCarried(t *testing.T) {
	t.Parallel()
	seeded := CheckPlan{ID: "T1", Criterion: "The import keeps every row.", Check: "db-test",
		TestPlan:    &TestPlan{Runner: "scripts/dev.sh test, in the project VM", Setup: "the local database stack", Data: "the rows of the test seed", DataSource: DataFixture},
		Outstanding: []string{"the project VM needs the runtime permission"}}
	line := seeded.Line()
	f := setup(t)
	f.writePlan(t, plan+"\n## Check plan\n\n- "+line+"\n", "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	carrier := func(id string, l string) draftItem {
		it := draft(id)
		it.Acceptance = append(it.Acceptance, l)
		return it
	}
	f.drafts(t, draft("a"), draft("b"), release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "no item carries the plan's check plan T1")
	f.drafts(t, carrier("a", strings.Replace(line, "the test seed", "production", 1)), draft("b"), release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "a: its T1 check plan line differs from the plan's")
	other := seeded
	other.ID = "T2"
	f.drafts(t, carrier("a", line), carrier("b", other.Line()), release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "b: its check plan line names T2, which the plan doesn't list")

	// As the refusals say: the item that delivers the criterion carries it.
	f.drafts(t, carrier("a", line), draft("b"), release("a", "b"))
	f.ok(t, ValidateName)
	var body string
	for _, it := range f.record(t).Items {
		if it.ItemID == "a" {
			body = it.Body
		} else if strings.Contains(it.Body, "Required checks") {
			t.Errorf("%s requires checks it plans none of:\n%s", it.ItemID, it.Body)
		}
	}
	for _, want := range []string{"\nRequired checks: `db-test`\n", "- [ ] " + strings.TrimSuffix(line, "."),
		"Outstanding requirements: the project VM needs the runtime permission.", "Status: planned, not run"} {
		if !strings.Contains(body, want) {
			t.Errorf("a's body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "- [x]") {
		t.Errorf("a's body shows a criterion as met:\n%s", body)
	}
	if got := checks.RequiredByIssue(body); !slices.Equal(got, []string{"db-test"}) {
		t.Errorf("the delivery of a would require %v; want db-test", got)
	}

	// A plan that lists a T-number twice is refused.
	f.writePlan(t, plan+"\n## Check plan\n\n- "+line+"\n- "+line+"\n", "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, carrier("a", line), draft("b"), release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "T1 is listed twice in the Check plan")
}

// #329: a plan carries its feature brief's check plan word for word in its
// Check plan section, as design.plan and `prodcaptain plan check --brief`
// check: a missing or changed line is named, with the line to copy.
func TestBriefCheckPlanProblems(t *testing.T) {
	t.Parallel()
	c := CheckPlan{ID: "T1", Criterion: "It works.", Check: "go-test", Outstanding: []string{}}
	brief, _ := json.Marshal(map[string]any{"check_plan": []CheckPlan{c}})
	for name, tc := range map[string]struct{ plan, says string }{
		"carried":   {"# Plan\n\n## Check plan\n\n- " + c.Line() + "\n", ""},
		"missing":   {"# Plan\n\n## Phase 1\n\n- " + c.Line() + "\n", "the Check plan section lacks T1 of the brief"},
		"changed":   {"# Plan\n\n## Check plan\n\n- " + strings.Replace(c.Line(), "go-test", "e2e", 1) + "\n", "the Check plan section's T1 differs from the brief's"},
		"in fences": {"# Plan\n\n## Check plan\n\n```\n- " + c.Line() + "\n```\n", "lacks T1"},
	} {
		problems, err := BriefCheckPlanProblems(tc.plan, brief)
		switch {
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.says == "" && len(problems) > 0:
			t.Errorf("%s: problems %q; want none", name, problems)
		case tc.says != "" && (len(problems) != 1 || !strings.Contains(problems[0], tc.says) || !strings.Contains(problems[0], listText(c.Line()))):
			t.Errorf("%s: problems %q; want one naming %q and the line to copy", name, problems, tc.says)
		}
	}
	// A brief without a check plan, as an earlier one, needs none.
	if problems, err := BriefCheckPlanProblems("# Plan\n", []byte(`{"slug": "s"}`)); err != nil || len(problems) > 0 {
		t.Errorf("a brief without a check plan: %q, %v; want no problem", problems, err)
	}
}

// P28: a plan publishes exactly one release-readiness item,
// labelled release and blocked by every other item; it is published with
// the label, and its issue lists every other issue as a blocker. The shipped
// skill drafts it.
func TestReleaseReadinessDrafted(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, draft("a"), draft("b"))
	f.stops(t, ValidateName, steps.StatusFailed, "one release-readiness item", "the drafts have 0")
	second := release("a", "b", "release-1-0")
	second.ItemID, second.Title = "release-2-0", "Verify the second release"
	f.drafts(t, draft("a"), draft("b"), release("a", "b"), second)
	f.stops(t, ValidateName, steps.StatusFailed, "the drafts have 2")
	f.drafts(t, draft("a"), draft("b"), release("a"))
	f.stops(t, ValidateName, steps.StatusFailed, "release-1-0: the release-readiness item is not blocked by b")
	badID := release("a", "b")
	badID.ItemID = "readiness"
	f.drafts(t, draft("a"), draft("b"), badID)
	f.stops(t, ValidateName, steps.StatusFailed, "readiness: a release-readiness item's ID is release-<slug>")
	// Every item of a plan has acceptance criteria, whatever its kind.
	docs := release("a", "b")
	docs.Kind, docs.Acceptance, docs.Evidence = KindDocs, []string{}, []string{"The release has no criteria."}
	f.drafts(t, draft("a"), draft("b"), docs)
	f.stops(t, ValidateName, steps.StatusFailed, "release-1-0: no acceptance criteria")

	f.published(t)
	var create, edit ghtest.Call
	for _, c := range f.writes(t) {
		switch {
		case c.Args[1] == "create" && strings.Contains(c.Stdin, "/release-1-0 -->"):
			create = c
		case c.Args[1] == "edit" && c.Args[2] == "103":
			edit = c
		}
	}
	if !slices.Contains(create.Args, "release") || !strings.Contains(create.Stdin, "Closed by hand") {
		t.Errorf("the release-readiness issue was created with %q:\n%s", create.Args, create.Stdin)
	}
	if !strings.Contains(edit.Stdin, "## Dependencies\n- Blocked by #101\n- Blocked by #102\n") {
		t.Errorf("the release-readiness issue's dependencies are:\n%s", edit.Stdin)
	}

	skill, err := fs.ReadFile(prodcaptain.Content, "skills/plan-to-issues/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := fs.ReadFile(prodcaptain.Content, "skills/plan-to-issues/references/release-readiness-issue.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"references/release-readiness-issue.md", "`release-<slug>`", "`" + ReleaseLabel + "`"} {
		if !strings.Contains(string(skill), want) {
			t.Errorf("the plan-to-issues skill does not name %s", want)
		}
	}
	if !strings.Contains(string(ref), "closed by hand") || !strings.Contains(string(ref), "every delivery and closeout item") {
		t.Errorf("the release-readiness reference does not say who closes it and what blocks it:\n%s", ref)
	}
}

// P15: a driver killed right after an issue is created, before the ledger
// records it, never creates it again: the resumed step finds it by its
// marker, and creates only the rest.
func TestCrashAfterIssueCreate(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.issues(t)
	f.creates(t, 101, 1)
	f.crash(t, IssuesName)
	if l := f.ledger(t); l.Items[0].Status != StatusPending || !l.Partial {
		t.Fatalf("the ledger recorded %+v before the kill; want a, pending", l)
	}
	first := f.created(t)
	if len(first) != 1 {
		t.Fatalf("the killed driver created %q; want a only", first)
	}
	// GitHub now has a's issue.
	f.listings(t, 3, issue{Number: 101, URL: "https://github.com/o/r/issues/101", State: "OPEN", Body: first[0] + "\nSource: " + planPath + "\n"})
	f.creates(t, 102, 2)
	got := f.ok(t, IssuesName)
	if got["created"] != "2" || got["reused"] != "1" {
		t.Errorf("captures = %v; want a reused, and b and the release created", got)
	}
	markers := f.created(t)
	for _, m := range markers {
		if n := strings.Count(strings.Join(markers, "\n"), m); n != 1 {
			t.Errorf("%s was created %d times; want once", m, n)
		}
	}
	if len(markers) != 3 {
		t.Errorf("created %q; want three issues in all", markers)
	}
	if l := f.ledger(t); l.Partial || l.Items[0].Status != StatusReused || *l.Items[0].URL != "https://github.com/o/r/issues/101" {
		t.Errorf("ledger = %+v; want a reused as #101, complete", l)
	}
}

// crash runs a built-in in a driver that is killed after its first write.
func (f fixture) crash(t *testing.T, name string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(f.input())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env, cmd.Stdin = append(slices.Clone(f.p.Env), crashEnv+"="+name), bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("the driver ended with %v, %s; want it killed after the write", err, out)
	}
}

// P19: a new run, without the first one's folder, finds every issue by its
// marker, and creates none.
func TestNewRunFindsIssuesByMarker(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.published(t)
	var existing []issue
	for _, c := range f.writes(t) {
		if c.Args[1] == "create" {
			n := 101 + len(existing)
			existing = append(existing, issue{Number: n, URL: fmt.Sprintf("https://github.com/o/r/issues/%d", n), State: "OPEN", Body: c.Stdin})
		}
	}
	before := len(f.created(t))
	if err := os.RemoveAll(f.runDir); err != nil {
		t.Fatal(err)
	}
	g := f.newRun(t, "run-2")
	g.issues(t, existing...)
	g.ok(t, PrefetchName)
	g.drafts(t, good()...)
	g.ok(t, ValidateName)
	g.listings(t, 3, existing...)
	got := g.ok(t, IssuesName)
	if got["created"] != "0" || got["reused"] != "3" {
		t.Errorf("captures = %v; want all three reused", got)
	}
	if after := len(f.created(t)); after != before {
		t.Errorf("the new run created %d issues; want none", after-before)
	}
	for _, li := range g.ledger(t).Items {
		if li.Status != StatusReused || li.URL == nil {
			t.Errorf("ledger item %+v; want reused, with its issue", li)
		}
	}
}

// newRun is a new run of the same project, worktree and GitHub.
func (f fixture) newRun(t *testing.T, id string) fixture {
	t.Helper()
	f.runDir = filepath.Join(f.home, "runs", "demo", id)
	for _, name := range []string{"backlog", "ledger", "approval", "contract-manifest"} {
		data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name+".json")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(f.runDir, stateio.SnapshotDir, "schemas", name+".json"), string(data))
	}
	run, _ := json.Marshal(runs.Run{ID: id, Workflow: "plan-to-issues", Project: "demo", Worktree: f.worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	return f
}

// A plan that cites a contract manifest publishes only while the manifest is
// approved at the cited sha256 with its documents unchanged, and each
// item's contract refs are refs the manifest lists.
func TestPlanManifestBound(t *testing.T) {
	t.Parallel()
	f := setup(t)
	const journeys = "docs/journeys.md"
	writeFile(t, filepath.Join(f.worktree, journeys), "# Journeys\n")
	writeFile(t, filepath.Join(f.worktree, "docs/brief.md"), "# Brief\n")
	docSum := contract.SHA256([]byte("# Journeys\n"))
	zero := strings.Repeat("0", 40)
	manifest := `{"feature_slug": "x", "brief": {"path": "docs/brief.md", "sha256": "` + contract.SHA256([]byte("# Brief\n")) + `"},
  "docs": [{"role": "user_journey", "path": "` + journeys + `", "section": null, "sha256": "` + docSum + `", "git_sha": "` + zero + `", "changed": true}],
  "base_git_sha": "` + zero + `", "created_at": "2026-12-01T00:00:00Z"}`
	const manifestPath = "docs/plans/x.contracts.json"
	writeFile(t, filepath.Join(f.worktree, manifestPath), manifest)
	mSum := contract.SHA256([]byte(manifest))
	// A plan citing the manifest twice, or never closing its frontmatter,
	// cites none it may be read as: it is refused, not published as citing
	// none.
	f.writePlan(t, "---\ncontract_manifest: none\ncontract_manifest: "+manifestPath+"@"+mSum+"\n---\n"+plan, "pass")
	f.stops(t, PrefetchName, steps.StatusBlocked, planPath+": malformed frontmatter: it names contract_manifest more than once")
	f.writePlan(t, "---\ncontract_manifest: none\n'contract_manifest': "+manifestPath+"@"+mSum+"\n---\n"+plan, "pass")
	f.stops(t, PrefetchName, steps.StatusBlocked, "it names contract_manifest more than once")
	f.writePlan(t, "---\n? &m contract_manifest\n: none\n? *m\n: "+manifestPath+"@"+mSum+"\n---\n"+plan, "pass")
	f.stops(t, PrefetchName, steps.StatusBlocked, planPath+`: malformed frontmatter: its key "m" is not a plain name`)
	f.writePlan(t, "---\ncontract_manifest: none\n...\ncontract_manifest: "+manifestPath+"@"+mSum+"\n---\n"+plan, "pass")
	f.stops(t, PrefetchName, steps.StatusBlocked, planPath+": malformed frontmatter: it holds more than one YAML document")
	f.writePlan(t, "---\ncontract_manifest: none\n"+plan, "pass")
	f.stops(t, PrefetchName, steps.StatusBlocked, "malformed frontmatter: no --- closes it")
	f.writePlan(t, "---\ncontract_manifest: "+manifestPath+"@"+mSum+"\n---\n"+plan, "pass")

	f.issues(t)
	f.stops(t, PrefetchName, steps.StatusBlocked, "has no contracts approval")
	run := "run-0"
	writeFile(t, filepath.Join(contract.ApprovalsDir(f.home, "demo"), mSum+".contracts.json"), `{"gate": "contracts", "artifact": "`+manifestPath+`",
  "sha256": "`+mSum+`", "git_blob": "`+zero+`", "git_sha": "`+zero+`", "decision": "approve", "decided_at": "2026-12-01T00:00:00Z",
  "run_id": "`+run+`", "choice": null, "global": true}`)
	f.ok(t, PrefetchName)

	ref := contractRef{Role: "user_journey", Path: journeys, SHA256: docSum}
	a, b := draft("a"), draft("b")
	a.ContractRefs = []contractRef{ref}
	b.ContractRefs = []contractRef{{Role: "user_journey", Path: journeys, SHA256: strings.Repeat("1", 64)}}
	rel := release("a", "b")
	rel.ContractRefs = []contractRef{ref}
	f.drafts(t, a, b, rel)
	f.stops(t, ValidateName, steps.StatusFailed, "b: contract ref user_journey `docs/journeys.md` sha256:1111111111111111111111111111111111111111111111111111111111111111 is not in the approved manifest")
	b.ContractRefs = []contractRef{ref}
	// An item with no relevant manifest entry has no contract refs, as the
	// skill drafts it.
	c := draft("c")
	rel = release("a", "b", "c")
	rel.ContractRefs = []contractRef{ref}
	f.drafts(t, a, b, c, rel)
	f.ok(t, ValidateName)
	items := f.record(t).Items
	if body := items[0].Body; !strings.HasSuffix(body, "\n## Contract refs\n- user_journey `"+journeys+"` sha256:"+docSum+"\n") {
		t.Errorf("the body does not end with its contract refs:\n%s", body)
	}
	if body := items[2].Body; strings.Contains(body, "## Contract refs") {
		t.Errorf("an item without contract refs has a Contract refs section:\n%s", body)
	}

	// A design's publication, with.manifest, takes only a plan citing that
	// manifest, at every publish step: one that cites none, or another
	// manifest, after its design review is refused, and publishes once it
	// cites the manifest again and is reviewed again.
	other := "docs/plans/y.contracts.json"
	writeFile(t, filepath.Join(f.worktree, other), manifest)
	for _, front := range []string{"", "---\ncontract_manifest: none\n---\n", "---\ncontract_manifest: " + other + "@" + mSum + "\n---\n"} {
		f.writePlan(t, front+plan, "pass")
		for _, step := range []string{PrefetchName, ValidateName, IssuesName, PlaceName} {
			res := f.run(t, step, "manifest", manifestPath)
			if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "not the design's approved manifest "+manifestPath) ||
				!strings.Contains(res.Outcome.Next, "write contract_manifest: "+manifestPath+"@<its sha256> in the frontmatter of "+planPath) ||
				!strings.Contains(res.Outcome.Next, "save the review to "+reviewPath) {
				t.Errorf("%s of a plan beginning %q: %+v; want blocked as not citing %s", step, front, res.Outcome, manifestPath)
			}
		}
	}
	f.writePlan(t, "---\ncontract_manifest: "+manifestPath+"@"+mSum+"\n---\n"+plan, "pass")
	f.ok(t, ValidateName, "manifest", manifestPath)

	writeFile(t, filepath.Join(f.worktree, journeys), "# Journeys, edited\n")
	f.stops(t, ValidateName, steps.StatusBlocked, "contract document changed after approval: "+journeys)
}

// J7.2: with a journey document in the profile, every item but the
// release-readiness one cites the journey or step IDs it delivers.
func TestJourneyRefsRequired(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w, _ := json.Marshal(f.worktree)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	f.issues(t)
	f.ok(t, PrefetchName)
	noJourney := draft("b")
	noJourney.Acceptance = slices.DeleteFunc(slices.Clone(noJourney.Acceptance), func(a string) bool { return strings.Contains(a, "J7.1") })
	f.drafts(t, draft("a"), noJourney, release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "b: no acceptance criterion cites the journey or step IDs it delivers")
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
}

// J7.1: a dependency cycle, such as a delivery item that depends on the
// release-readiness item, is refused before any write, naming its items.
func TestDependencyCycleRefused(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, draft("a", "b"), draft("b", "a"), release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "dependency cycle: a -> b -> a")
	f.drafts(t, draft("a", "release-1-0"), draft("b"), release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "dependency cycle: a -> release-1-0 -> a")
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("validation wrote to GitHub: %+v", w)
	}
}

// J7.2: an item drafted again under another ID, with the title of an issue
// already published from the same plan revision, is refused at validation
// and, when that issue appears after validation, at publish.issues, with
// nothing created; drafted under the issue's own ID, it is reused.
func TestRedraftedItemRefused(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.published(t)
	var existing []issue
	for _, c := range f.writes(t) {
		if c.Args[1] == "create" {
			n := 101 + len(existing)
			title := c.Args[slices.Index(c.Args, "--title")+1]
			existing = append(existing, issue{Number: n, Title: title, URL: fmt.Sprintf("https://github.com/o/r/issues/%d", n), State: "OPEN", Body: c.Stdin})
		}
	}
	renamed := draft("a2")
	renamed.Title = "Do a"
	redrafted := []draftItem{renamed, draft("b", "a2"), release("a2", "b")}

	g := f.newRun(t, "run-2")
	g.issues(t, existing...)
	g.ok(t, PrefetchName)
	g.drafts(t, redrafted...)
	g.stops(t, ValidateName, steps.StatusFailed, "a2: #101 in o/r, published from this plan revision as a, has its title", "draft it as a")
	g.drafts(t, good()...)
	g.ok(t, ValidateName)
	g.listings(t, 3, existing...)
	if got := g.ok(t, IssuesName); got["created"] != "0" || got["reused"] != "3" {
		t.Errorf("captures = %v; want all three reused", got)
	}

	// The issue appears after validation: publish.issues refuses.
	before := len(f.created(t))
	h := f.newRun(t, "run-3")
	h.issues(t)
	h.ok(t, PrefetchName)
	h.drafts(t, redrafted...)
	h.ok(t, ValidateName)
	h.issues(t, existing...)
	h.stops(t, IssuesName, steps.StatusFailed, "#101 in o/r, published from this plan revision as a, has the title of a2", "would duplicate it")
	if after := len(f.created(t)); after != before {
		t.Errorf("publish.issues created %d issues; want none", after-before)
	}
}

// J7.2: an issue whose marker carries an item ID with a space, as an earlier
// format allowed, is still recognized as the same work.
func TestRedraftedItemOfSpacedID(t *testing.T) {
	t.Parallel()
	f := setup(t)
	sha := short(contract.SHA256([]byte(plan)))
	spaced := issue{Number: 120, Title: "Do a", URL: "https://github.com/o/r/issues/120", State: "OPEN",
		Body: "<!-- factory-item: " + sha + "/delivery one -->\nSource: " + planPath + "\n"}
	f.issues(t, spaced)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.stops(t, ValidateName, steps.StatusFailed, "a: #120 in o/r, published from this plan revision as delivery one, has its title")
}

// J7.2: publish.issues lists the issues again before each item, so an issue
// of the same work that appears after an earlier item's create is seen, and
// nothing is created for it.
func TestRedraftedItemAppearsBetweenCreates(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	sha := short(f.record(t).Source.SHA256)
	other := issue{Number: 90, Title: "Do b", URL: "https://github.com/o/r/issues/90", State: "OPEN",
		Body: "<!-- factory-item: " + sha + "/b2 -->\nSource: " + planPath + "\n"}
	f.issues(t)
	f.issues(t, other)
	f.creates(t, 101, 1)
	f.stops(t, IssuesName, steps.StatusFailed, "#90 in o/r, published from this plan revision as b2, has the title of b", "would duplicate it")
	if want := []string{"<!-- factory-item: " + sha + "/a -->"}; !slices.Equal(f.created(t), want) {
		t.Errorf("created %q; want a only", f.created(t))
	}
}

// J7.2: two items that a follow-up would publish with one marker are
// refused; under another ID, the follow-up item passes.
func TestFollowUpMarkerUnique(t *testing.T) {
	t.Parallel()
	f := setup(t)
	closed := issue{Number: 40, Title: "Do closeout-phase-1-docs", URL: "https://github.com/o/r/issues/40", State: "CLOSED",
		Body: "<!-- factory-item: aaaaaaa/closeout-phase-1-docs -->\nSource: " + planPath + "\n"}
	f.issues(t, closed)
	f.ok(t, PrefetchName)
	first, second := draft("closeout-phase-1-docs"), draft("closeout-phase-1-docs-2")
	f.drafts(t, draft("a"), first, second, release("a", "closeout-phase-1-docs", "closeout-phase-1-docs-2"))
	sha := short(contract.SHA256([]byte(plan)))
	f.stops(t, ValidateName, steps.StatusFailed, "closeout-phase-1-docs and closeout-phase-1-docs-2 would both be published as factory-item: "+sha+"/closeout-phase-1-docs-2")
	second = draft("closeout-phase-1-tests")
	f.drafts(t, draft("a"), first, second, release("a", "closeout-phase-1-docs", "closeout-phase-1-tests"))
	f.ok(t, ValidateName)
}

// J7.1: two items whose titles differ only past GitHub's 256-character limit
// would publish one title: they are refused before any write, and pass once
// they differ within it.
func TestRenderedTitleUnique(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	long := strings.Repeat("word ", 60)
	a, b := draft("a"), draft("b")
	a.Title, b.Title = long+"one", long+"two"
	f.drafts(t, a, b, release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "a and b would both be published in o/r as", "differs within its first 256 characters")
	if _, err := os.Stat(filepath.Join(f.runDir, Dir, PublicationFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused drafts left a publication record: %v", err)
	}
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("refused drafts wrote to GitHub: %+v", w)
	}
	b.Title = "two " + long
	f.drafts(t, a, b, release("a", "b"))
	f.ok(t, ValidateName)
}

// J7.1: GitHub reads a repository's name in any case, so two items in the
// profile's o/r and O/R, one repository, with one title are refused before
// any write, as drafted or as published.
func TestTitleUniqueAcrossRepoCase(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w, _ := json.Marshal(f.worktree)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "repos": [{"repo": "O/R"}], "base_branch": "main", "project": {"owner": "o", "number": 3}},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	f.gh.On(t, "api --include --paginate repos/O/R/labels", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"name":"core"},{"name":"release"}]`})
	f.gh.On(t, "api --include --paginate repos/O/R/milestones", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"title":"Stage 4"}]`})
	f.gh.On(t, "api --include --paginate repos/O/R/issues", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[]`})
	f.issues(t)
	f.ok(t, PrefetchName)
	a, b := draft("a"), draft("b")
	b.Repo, b.Title = "O/R", a.Title
	f.drafts(t, a, b, release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "duplicate title: a and b")
	long := strings.Repeat("word ", 60)
	a.Title, b.Title = long+"one", long+"two"
	f.drafts(t, a, b, release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "a and b would both be published in O/R as")
	if _, err := os.Stat(filepath.Join(f.runDir, Dir, PublicationFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused drafts left a publication record: %v", err)
	}
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("refused drafts wrote to GitHub: %+v", w)
	}
	b.Title = "Do b"
	f.drafts(t, a, b, release("a", "b"))
	f.ok(t, ValidateName)
}

// J7.2: an open revision-stable issue reused for a new plan revision takes
// that revision's acceptance criteria and contract refs, keeping the tick of
// an unchanged criterion, with its Dependencies section and covers line.
func TestStableIssueTakesRevision(t *testing.T) {
	t.Parallel()
	zero, two := strings.Repeat("0", 64), strings.Repeat("2", 64)
	old := "<!-- factory-item: aaaaaaa/release-1-0 -->\nSource: " + planPath + "\n\nClosed by hand by the release owner.\n\n" +
		"## Acceptance criteria\n- [x] The release owner approved the candidate\n- [ ] An old criterion\n\n## Sources\n- " + planPath + "\n\n" +
		"## Contract refs\n- user_journey `docs/journeys.md` sha256:" + zero + "\n"
	f := setup(t).withViews(t, func(gh *ghtest.Stub) { gh.On(t, "issue view 50 ", view(t, old)) })
	existing := issue{Number: 50, Title: "Verify release readiness", URL: "https://github.com/o/r/issues/50", State: "OPEN", Body: old}
	f.issues(t, existing)
	f.ok(t, PrefetchName)
	rel := release("a", "b")
	rel.Acceptance = []string{"The release owner approved the candidate.", "A new criterion."}
	rel.ContractRefs = []contractRef{{Role: "user_journey", Path: "docs/journeys.md", SHA256: two}}
	f.drafts(t, draft("a"), draft("b", "a"), rel)
	f.ok(t, ValidateName)
	f.listings(t, 3, existing)
	f.creates(t, 101, 2)
	if got := f.ok(t, IssuesName); got["created"] != "2" || got["reused"] != "1" {
		t.Fatalf("captures = %v; want a and b created, the release reused", got)
	}
	var edit string
	for _, c := range f.writes(t) {
		if c.Args[1] == "edit" && c.Args[2] == "50" {
			edit = c.Stdin
		}
	}
	sha := short(f.record(t).Source.SHA256)
	for _, want := range []string{
		"<!-- factory-covers: " + sha + "/release-1-0 -->\n",
		"## Acceptance criteria\n- [x] The release owner approved the candidate\n- [ ] A new criterion\n",
		"## Dependencies\n- Blocked by #101\n- Blocked by #102\n",
	} {
		if !strings.Contains(edit, want) {
			t.Errorf("the reused issue lacks %q:\n%s", want, edit)
		}
	}
	if strings.Contains(edit, "An old criterion") || strings.Contains(edit, zero) || !strings.HasSuffix(edit, "## Contract refs\n- user_journey `docs/journeys.md` sha256:"+two+"\n") {
		t.Errorf("the reused issue keeps the earlier revision's criteria or contract refs:\n%s", edit)
	}
}

// J7.2: an open revision-stable issue filed from this revision, and since
// given another revision's criteria (A, then B, then A again), takes this
// revision's criteria and contract refs back.
func TestStableIssueReturnsToRevision(t *testing.T) {
	t.Parallel()
	sha, two := short(contract.SHA256([]byte(plan))), strings.Repeat("2", 64)
	cur := "<!-- factory-item: " + sha + "/release-1-0 -->\nSource: " + planPath + "\n<!-- factory-covers: bbbbbbb/release-1-0 -->\n\n" +
		"Closed by hand by the release owner.\n\n## Acceptance criteria\n- [x] The release owner approved the candidate\n- [ ] B's criterion\n\n" +
		"## Sources\n- " + planPath + "\n\n## Contract refs\n- user_journey `docs/journeys.md` sha256:" + two + "\n"
	f := setup(t).withViews(t, func(gh *ghtest.Stub) { gh.On(t, "issue view 50 ", view(t, cur)) })
	existing := issue{Number: 50, Title: "Verify release readiness", URL: "https://github.com/o/r/issues/50", State: "OPEN", Body: cur}
	f.issues(t, existing)
	f.ok(t, PrefetchName)
	rel := release("a", "b")
	rel.Acceptance = []string{"The release owner approved the candidate.", "A's criterion."}
	f.drafts(t, draft("a"), draft("b", "a"), rel)
	f.ok(t, ValidateName)
	f.listings(t, 3, existing)
	f.creates(t, 101, 2)
	f.ok(t, IssuesName)
	var edit string
	for _, c := range f.writes(t) {
		if c.Args[1] == "edit" && c.Args[2] == "50" {
			edit = c.Stdin
		}
	}
	if !strings.Contains(edit, "## Acceptance criteria\n- [x] The release owner approved the candidate\n- [ ] A's criterion\n") ||
		strings.Contains(edit, "B's criterion") || strings.Contains(edit, "## Contract refs") {
		t.Errorf("the issue keeps revision B's criteria or contract refs:\n%s", edit)
	}
}

// No issue body over GitHub's limit is sent: one that fits only without its
// Dependencies section is refused at validation, and an edit that would go
// over it is refused with nothing written, and goes through once the issue
// is shortened, as the refusal says.
func TestBodyLimit(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	b := draft("b", "a")
	f.drafts(t, draft("a"), b, release("a", "b"))
	f.ok(t, ValidateName)
	rest := len([]rune(f.record(t).Items[1].Body)) - len([]rune(strings.TrimSpace(b.Body)))
	b.Body = strings.Repeat("x", maxBody-10-rest)
	f.drafts(t, draft("a"), b, release("a", "b"))
	f.stops(t, ValidateName, steps.StatusFailed, "b: the body would be up to", "with its Dependencies section, over GitHub's 65536")
	b.Body = strings.Repeat("x", maxBody-100-rest)
	f.drafts(t, draft("a"), b, release("a", "b"))
	f.ok(t, ValidateName)

	// A reused release-readiness issue that grew near the limit by hand.
	long := "<!-- factory-item: aaaaaaa/release-1-0 -->\nSource: " + planPath + "\n\n" + strings.Repeat("y", maxBody-80) + "\n"
	short := "<!-- factory-item: aaaaaaa/release-1-0 -->\nSource: " + planPath + "\n\nShortened.\n"
	g := f.withViews(t, func(gh *ghtest.Stub) {
		gh.Once(t, "issue view 50 ", view(t, long))
		gh.On(t, "issue view 50 ", view(t, short))
	})
	existing := issue{Number: 50, Title: "Verify release readiness", URL: "https://github.com/o/r/issues/50", State: "OPEN", Body: long}
	g.issues(t, existing)
	g.ok(t, PrefetchName)
	g.drafts(t, good()...)
	g.ok(t, ValidateName)
	g.listings(t, 3, existing)
	g.creates(t, 101, 2)
	g.stops(t, IssuesName, steps.StatusFailed, "#50, the issue of release-1-0, would be", "over GitHub's 65536")
	edited := func() bool {
		return slices.ContainsFunc(g.writes(t), func(c ghtest.Call) bool { return c.Args[1] == "edit" && c.Args[2] == "50" })
	}
	if edited() {
		t.Error("an edit over the limit was sent")
	}
	g.ok(t, IssuesName)
	if !edited() {
		t.Error("the shortened issue was not linked on resume")
	}
}

// One publication per project at a time: a second one is refused while the
// lock is held.
func TestPublishLock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	pb, err := f.p.open(f.input())
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := pb.lock()
	if err != nil {
		t.Fatal(err)
	}
	f.stops(t, IssuesName, steps.StatusFailed, "another run is publishing to project demo")
	unlock()
	f.stops(t, IssuesName, steps.StatusFailed, "no publication record")
}

// J7.3: every published issue is added to the Project with its Status set,
// once; a ledger that isn't complete places nothing, and a profile without
// a Project skips placement.
func TestPlace(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.stops(t, PlaceName, steps.StatusFailed, "the ledger is partial")
	f.listings(t, 3)
	f.creates(t, 101, 3)
	f.ok(t, IssuesName)

	f.gh.On(t, "project item-list 3 --owner o", ghtest.Reply{Stdout: `{"items":[{"id":"I1","status":"Todo","content":{"url":"https://github.com/o/r/issues/101"}}]}`})
	for _, n := range []string{"102", "103"} {
		f.gh.On(t, "project item-add 3 --owner o --url https://github.com/o/r/issues/"+n+" ", ghtest.Reply{Stdout: `{"id":"I` + n + `"}`})
	}
	f.gh.On(t, "project view 3 --owner o", ghtest.Reply{Stdout: `{"id":"P1","url":"https://github.com/users/o/projects/3"}`})
	f.gh.On(t, "project field-list 3 --owner o", ghtest.Reply{Stdout: `{"fields":[{"id":"F1","name":"Status","options":[{"id":"O1","name":"Backlog"}]}]}`})
	got := f.ok(t, PlaceName)
	// #190: what the Output tab shows of it, from the run folder.
	res, ok, err := ReadResult(f.runDir)
	if err != nil || !ok {
		t.Fatalf("ReadResult: ok %v, %v", ok, err)
	}
	wantProject := Placement{Owner: "o", Number: 3, URL: "https://github.com/users/o/projects/3", Status: "Backlog", Added: 2, StatusSet: 2}
	if res.Project == nil || *res.Project != wantProject || res.Placed != "placed" {
		t.Errorf("project %+v, placed %q; want %+v", res.Project, res.Placed, wantProject)
	}
	if res.Created != 3 || len(res.Issues) != 3 || res.Issues[0].Number != 101 || res.Issues[0].URL != "https://github.com/o/r/issues/101" || res.Issues[0].Title == "" {
		t.Errorf("issues %+v; want the three created, each with its number, link and title", res.Issues)
	}
	if got["added"] != "2" || got["status_set"] != "2" || got["result"] != "placed" {
		t.Errorf("captures = %v; want two added and their Status set", got)
	}
	adds, sets := 0, map[string]int{}
	for _, c := range f.writes(t) {
		switch c.Args[1] {
		case "item-add":
			adds++
		case "item-edit":
			sets[c.Args[slices.Index(c.Args, "--id")+1]]++
			if !slices.Contains(c.Args, "O1") {
				t.Errorf("item-edit %q; want the Backlog option", c.Args)
			}
		}
	}
	if adds != 2 || len(sets) != 2 || sets["I102"] != 1 || sets["I103"] != 1 {
		t.Errorf("%d adds and Status edits %v; want 2 adds, and each added item's Status set once, the issue in the Project kept", adds, sets)
	}

	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), strings.Replace(mustRead(t, filepath.Join(f.home, "projects", "demo.json")),
		`, "project": {"owner": "o", "number": 3}`, "", 1))
	if got := f.ok(t, PlaceName); got["result"] != "skipped" {
		t.Errorf("without a Project, captures = %v; want skipped", got)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A revision-stable item (a closeout or the release-readiness item) is
// reused at another revision of the same plan, filed as a follow-up once
// its issue is completed, and never matched to another plan's.
func TestStableItems(t *testing.T) {
	t.Parallel()
	body := func(sha, id, src string) string {
		return "<!-- factory-item: " + sha + "/" + id + " -->\nSource: " + src + "\n"
	}
	for _, tc := range []struct {
		name         string
		issues       []issue
		n, closedNum int
	}{
		{"new", nil, 1, 0},
		{"open at an earlier revision", []issue{{Number: 5, State: "OPEN", Body: body("aaaaaaa", "release-1-0", planPath)}}, 1, 0},
		{"another plan's", []issue{{Number: 5, State: "CLOSED", Body: body("aaaaaaa", "release-1-0", "docs/plans/other.md")}}, 1, 0},
		{"completed", []issue{{Number: 5, State: "CLOSED", Body: body("aaaaaaa", "release-1-0", planPath)}}, 2, 5},
		{"completed after taking this revision", []issue{{Number: 5, State: "CLOSED", Body: body("bbbbbbb", "release-1-0", planPath)}}, 1, 0},
	} {
		n, closed := followUp(tc.issues, "release-1-0", planPath, "bbbbbbb")
		if n != tc.n || closed != tc.closedNum {
			t.Errorf("%s: follow-up %d of #%d; want %d of #%d", tc.name, n, closed, tc.n, tc.closedNum)
		}
	}
	for marker, want := range map[string]string{
		"<!-- factory-item: abcdef0/closeout-stage-4-docs -->":    "closeout-stage-4-docs",
		"<!-- factory-item: abcdef0/closeout-stage-4-tests-2 -->": "closeout-stage-4-tests-2",
		"<!-- factory-item: abcdef0/release-1-0 -->":              "release-1-0",
		"<!-- factory-item: abcdef0/core-a -->":                   "",
		"<!-- factory-doc: abcdef0 -->":                           "",
	} {
		if got := stableID(marker); got != want {
			t.Errorf("stableID(%s) = %q; want %q", marker, got, want)
		}
	}
}

// The Dependencies section is set in place, before Contract refs, outside
// code fences, keeping the prose around it; setting it again changes nothing.
func TestSetDependencies(t *testing.T) {
	t.Parallel()
	body := "<!-- m -->\n\n## Context\nx\n\n## Contract refs\n- a `b` sha256:c\n"
	once := setDependencies(body, "## Dependencies\n- Blocked by #1\n")
	want := "<!-- m -->\n\n## Context\nx\n\n## Dependencies\n- Blocked by #1\n\n## Contract refs\n- a `b` sha256:c\n"
	if once != want {
		t.Errorf("set:\n%s\nwant:\n%s", once, want)
	}
	if twice := setDependencies(once, "## Dependencies\n- Blocked by #1\n"); twice != once {
		t.Errorf("set again:\n%s", twice)
	}
	if moved := setDependencies(once, "## Dependencies\n- Blocked by o/x#2\n"); !strings.Contains(moved, "- Blocked by o/x#2\n") || strings.Contains(moved, "#1\n") {
		t.Errorf("replaced:\n%s", moved)
	}
	fenced := "x\n```\n## Dependencies\n- Blocked by #9\n```\n"
	if got := setDependencies(fenced, "## Dependencies\n- Blocked by #1\n"); !strings.Contains(got, "- Blocked by #9\n```\n\n## Dependencies\n- Blocked by #1\n") {
		t.Errorf("a fenced section was taken for the generated one:\n%s", got)
	}
}

// chosenPlan is plan with the frontmatter that chooses Project 7 of another
// for the run (#65).
const chosenPlan = "---\ngithub_project: other/7\n---\n\n" + plan

// #65: a plan that names a Project places every issue there and none on the
// profile's; the Output tab names it before placement; and the Status option
// check reads the same Project.
func TestPlaceChosenProject(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writePlan(t, chosenPlan, "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	if b := f.record(t).Binding; b == nil || b.Project == nil || *b.Project != (projectChoice{Owner: "other", Number: 7, Status: "Backlog"}) {
		t.Fatalf("binding %+v; want the plan's Project other/7 recorded", b)
	}
	f.listings(t, 3)
	f.creates(t, 101, 3)
	f.chosenProject(t, true)
	f.prepared(t, "other", 7, "Backlog")
	f.ok(t, IssuesName)
	if res, ok, err := ReadResult(f.runDir); err != nil || !ok || res.Project == nil || res.Project.Owner != "other" || res.Project.Number != 7 || res.Project.Status != "Backlog" {
		t.Errorf("before placement the result shows %+v (%v, %v); want Project 7 of other", res.Project, ok, err)
	}
	f.gh.On(t, "project item-list 7 --owner other", ghtest.Reply{Stdout: `{"items":[]}`})
	for _, n := range []string{"101", "102", "103"} {
		f.gh.On(t, "project item-add 7 --owner other --url https://github.com/o/r/issues/"+n+" ", ghtest.Reply{Stdout: `{"id":"I` + n + `"}`})
	}
	f.gh.On(t, "project field-list 7 --owner other", ghtest.Reply{Stdout: `{"fields":[{"id":"F1","name":"Status","options":[{"id":"O1","name":"Backlog"}]}]}`})
	if got := f.ok(t, PlaceName); got["added"] != "3" || got["result"] != "placed" {
		t.Errorf("captures = %v; want the three issues added", got)
	}
	edits := 0
	for _, c := range f.gh.Calls(t) {
		if slices.Contains(c.Args, "3") && c.Args[0] == "project" {
			t.Errorf("gh %q reads the profile's Project 3; want only the chosen one", c.Args)
		}
		// Every read and write of a Project names exactly Project 7 of other.
		if len(c.Args) > 2 && c.Args[0] == "project" && c.Args[1] != "item-edit" {
			if i := slices.Index(c.Args, "--owner"); c.Args[2] != "7" || i < 0 || c.Args[i+1] != "other" {
				t.Errorf("gh %q names another Project; want 7 --owner other", c.Args)
			}
		}
		if len(c.Args) > 1 && c.Args[0] == "project" && c.Args[1] == "item-edit" {
			edits++
			if i := slices.Index(c.Args, "--project-id"); i < 0 || c.Args[i+1] != "P7" {
				t.Errorf("gh %q edits an item of another Project; want --project-id P7", c.Args)
			}
		}
	}
	if edits != 3 {
		t.Errorf("%d item-edit calls; want one for each of the three issues", edits)
	}
	res, _, _ := ReadResult(f.runDir)
	if res.Project == nil || res.Project.Owner != "other" || res.Project.Number != 7 || res.Placed != "placed" {
		t.Errorf("result project %+v, placed %q; want Project 7 of other, placed", res.Project, res.Placed)
	}
}

// prepared writes the record publish.structure leaves of the Project it
// prepared, as a run that went through the setup has.
func (f fixture) prepared(t *testing.T, owner string, number int, status string) {
	t.Helper()
	writeFile(t, filepath.Join(f.runDir, Dir, StructureFile),
		fmt.Sprintf(`{"created": [], "project": {"owner": %q, "number": %d, "status": %q, "chosen": true}}`, owner, number, status))
}

// chosenProject stubs Project 7 of other as the chosen Project, writable or not.
func (f fixture) chosenProject(t *testing.T, writable bool) {
	t.Helper()
	f.gh.On(t, "project view 7 --owner other", ghtest.Reply{Stdout: `{"id":"P7","url":"https://github.com/orgs/other/projects/7"}`})
	f.gh.On(t, "api --include graphql -f query=query($id: ID!) { node(id: $id) { ... on ProjectV2 { viewerCanUpdate } } } -f id=P7",
		ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: fmt.Sprintf(`{"data":{"node":{"viewerCanUpdate":%v}}}`, writable)})
}

// #65: a chosen Project that can't be read, or that the account can't write
// to, stops publication before any issue is created, naming the Project,
// and never falls back to the profile's. Each case lists the repository
// and stubs the creates as a normal run does, so only the guard stops it.
func TestChosenProjectRefusesBeforeIssues(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		stub  func(f fixture, t *testing.T)
		wants string
	}{
		{"unreadable", func(f fixture, t *testing.T) {
			f.gh.Once(t, "project view 7 --owner other", ghtest.Reply{Stderr: "could not resolve to a ProjectV2", Code: 1})
		}, "could not resolve to a ProjectV2"},
		{"read only", func(f fixture, t *testing.T) {
			f.gh.On(t, "project view 7 --owner other", ghtest.Reply{Stdout: `{"id":"P7"}`})
			f.gh.Once(t, "api --include graphql -f query=query($id: ID!) { node(id: $id) { ... on ProjectV2 { viewerCanUpdate } } } -f id=P7",
				ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"data":{"node":{"viewerCanUpdate":false}}}`})
		}, "can't add items to Project 7 of other"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.writePlan(t, chosenPlan, "pass")
			f.issues(t)
			f.ok(t, PrefetchName)
			f.drafts(t, good()...)
			f.ok(t, ValidateName)
			f.listings(t, 3)
			f.creates(t, 101, 3)
			f.prepared(t, "other", 7, "Backlog")
			c.stub(f, t)
			res, err := f.p.builtins()[IssuesName](context.Background(), f.input())
			got := fmt.Sprintf("%v %+v", err, res.Outcome)
			if (err == nil && res.Outcome.Status == steps.StatusOK) || !strings.Contains(got, c.wants) {
				t.Fatalf("issues: %s; want a refusal that says %q", got, c.wants)
			}
			if got := f.created(t); len(got) != 0 {
				t.Errorf("created %q; want no issue before the Project can be written", got)
			}
			if c.name == "read only" && (!strings.Contains(res.Outcome.Next, "prodcaptain resume run-1") ||
				!strings.Contains(res.Outcome.Next, "prodcaptain abandon run-1") || !strings.Contains(res.Outcome.Next, "prodcaptain rerun run-1") ||
				strings.Contains(res.Outcome.Next, "name another Project in the plan")) {
				t.Errorf("next %q; want to resume after access, or review the plan then abandon and rerun for another Project", res.Outcome.Next)
			}
			for _, call := range f.gh.Calls(t) {
				if len(call.Args) > 1 && call.Args[0] == "issue" && call.Args[1] == "create" {
					t.Errorf("gh %q created an issue", call.Args)
				}
			}
			f.gh.On(t, "project view 7 --owner other", ghtest.Reply{Stdout: `{"id":"P7"}`})
			f.gh.On(t, "api --include graphql -f query=query($id: ID!) { node(id: $id) { ... on ProjectV2 { viewerCanUpdate } } } -f id=P7",
				ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"data":{"node":{"viewerCanUpdate":true}}}`})
			f.ok(t, IssuesName) // the recovery clears the refusal
		})
	}
}

// #65: a plan that names no Project, or a malformed one.
func TestChosenProjectMalformed(t *testing.T) {
	t.Parallel()
	f := setup(t)
	// A blank value, however the key is spelled, is a value that is not a Project.
	for _, line := range []string{"github_project: not a project", "github_project: other/999999999999999999999999", "github_project:", "github_project :", "'github_project':", `"github_project": ""`,
		// Another spelling of the key is the key to YAML, but not the plain one: with a valid
		// reference or with none, it is refused, not read as the profile's.
		"github_project : other/7", "'github_project': other/7", "github_project : none", "'github_project': none", "github_project: 'none'", `github_project: "none"`,
		// A line of another value can't lend the key its plain spelling.
		"note: \"a\n  github_project: unused/1\"\n'github_project': none"} {
		f.writePlan(t, "---\n"+line+"\n---\n\n"+plan, "pass")
		f.issues(t)
		f.stops(t, PrefetchName, steps.StatusBlocked, "github_project")
	}
}

// #65: a run whose plan never chose a Project publishes to the profile's
// current Project, whatever the profile says after setup; a chosen Project
// that the plan then drops is still caught.
func TestIssuesUnchosenProjectFollowsProfile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	writeFile(t, filepath.Join(f.runDir, Dir, StructureFile), `{"created": [], "project": {"owner": "o", "number": 3, "status": "Backlog"}}`)
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	// The profile's Project changes after the setup.
	profile := filepath.Join(f.home, "projects", "demo.json")
	writeFile(t, profile, strings.Replace(mustRead(t, profile), `"number": 3`, `"number": 4, "status": "Todo"`, 1))
	f.listings(t, 3)
	f.creates(t, 101, 3)
	f.ok(t, IssuesName)

	// The setup used a chosen Project, and the revised plan chooses none.
	g := setup(t)
	g.prepared(t, "other", 7, "Backlog")
	g.issues(t)
	g.ok(t, PrefetchName)
	g.drafts(t, good()...)
	g.ok(t, ValidateName)
	g.stops(t, IssuesName, steps.StatusFailed, "prepared Project 7 of other", "targets Project 3 of o")
}

// #65: a setup record that doesn't decode whole proves nothing, even when
// the part that decoded names the chosen Project.
func TestIssuesRefuseUnreadablePreparedRecord(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writePlan(t, chosenPlan, "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.listings(t, 3)
	f.creates(t, 101, 3)
	for _, record := range []string{
		`{"created": [], "project": {"owner": "other", "number": 7, "status": "Backlog", "chosen": true, "number": "seven"}}`,
		// ReadResult refuses this one too: every reader decodes the same type.
		`{"created": "invalid", "project": {"owner": "other", "number": 7, "status": "Backlog", "chosen": true}}`,
	} {
		writeFile(t, filepath.Join(f.runDir, Dir, StructureFile), record)
		f.stops(t, IssuesName, steps.StatusFailed, "can't be read", "plan chose Project 7 of other")
	}
}

// #65: when the chosen Project's Status option is gone at placement, the
// refusal says to restore it on that Project, since a resume reads the Status
// the plan was bound with, not the profile's.
func TestPlaceChosenProjectStatusGone(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writePlan(t, chosenPlan, "pass")
	f.issues(t)
	f.ok(t, PrefetchName)
	f.drafts(t, good()...)
	f.ok(t, ValidateName)
	f.listings(t, 3)
	f.creates(t, 101, 3)
	f.chosenProject(t, true)
	f.prepared(t, "other", 7, "Backlog")
	f.ok(t, IssuesName)
	f.gh.On(t, "project item-list 7 --owner other", ghtest.Reply{Stdout: `{"items":[]}`})
	for _, n := range []string{"101", "102", "103"} {
		f.gh.On(t, "project item-add 7 --owner other --url https://github.com/o/r/issues/"+n+" ", ghtest.Reply{Stdout: `{"id":"I` + n + `"}`})
	}
	f.gh.On(t, "project field-list 7 --owner other", ghtest.Reply{Stdout: `{"fields":[{"id":"F1","name":"Status","options":[{"id":"O1","name":"Todo"}]}]}`})
	f.stops(t, PlaceName, steps.StatusFailed, `Project 7 of other has no Status option "Backlog"`)
	res := f.run(t, PlaceName)
	if !strings.Contains(res.Outcome.Next, "restore the Status option") || strings.Contains(res.Outcome.Next, "github.project.status") {
		t.Errorf("next %q; want to restore the option on the chosen Project, not to change the profile's Status", res.Outcome.Next)
	}
}

// #65: the gh token's project scope is checked before any issue is created
// for a chosen Project: a token that lists its scopes without project is
// refused with the way to add it, one that lists it, or lists none, passes.
func TestChosenProjectNeedsProjectScope(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, header string
		refused      bool
	}{
		{"without the scope", "X-Oauth-Scopes: repo, read:project", true},
		{"with the scope", "X-Oauth-Scopes: repo, project", false},
		{"fine-grained, no list", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.writePlan(t, chosenPlan, "pass")
			f.issues(t)
			f.ok(t, PrefetchName)
			f.drafts(t, good()...)
			f.ok(t, ValidateName)
			f.listings(t, 3)
			f.creates(t, 101, 3)
			f.prepared(t, "other", 7, "Backlog")
			f.chosenProject(t, true)
			heads := []string{"200 OK"}
			if c.header != "" {
				heads = append(heads, c.header)
			}
			f.gh.On(t, "api --include user", ghtest.Reply{Header: ghtest.Head(heads[0], heads[1:]...), Stdout: `{"login":"me"}`})
			res := f.run(t, IssuesName)
			if c.refused {
				if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "lacks the project scope") || !strings.Contains(res.Outcome.Next, "gh auth refresh -s project") {
					t.Fatalf("issues: %+v; want a refusal naming the scope and `gh auth refresh -s project`", res.Outcome)
				}
				for _, call := range f.gh.Calls(t) {
					if len(call.Args) > 1 && call.Args[0] == "issue" && call.Args[1] == "create" {
						t.Errorf("gh %q created an issue without the scope", call.Args)
					}
				}
				return
			}
			if res.Outcome.Status != steps.StatusOK {
				t.Fatalf("issues: %+v; want ok", res.Outcome)
			}
		})
	}
}

// #65: an environment token overrides gh's stored credentials, so refreshing
// them is no recovery; the refusal says to replace the token.
func TestScopeNextForEnvironmentToken(t *testing.T) {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_HOST", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(k, "")
	}
	if got := scopeNext("run-1"); !strings.Contains(got, "gh auth refresh -s project") {
		t.Errorf("stored credential: %q; want the refresh", got)
	}
	t.Setenv("GITHUB_TOKEN", "x")
	if got := scopeNext("run-1"); strings.Contains(got, "gh auth refresh") || !strings.Contains(got, "replace GITHUB_TOKEN") || !strings.Contains(got, "prodcaptain resume run-1") {
		t.Errorf("environment token: %q; want to replace the token, then resume", got)
	}
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GH_ENTERPRISE_TOKEN", "x")
	if got := scopeNext("run-1"); !strings.Contains(got, "replace GH_ENTERPRISE_TOKEN") {
		t.Errorf("enterprise host: %q; want to replace GH_ENTERPRISE_TOKEN", got)
	}
}
