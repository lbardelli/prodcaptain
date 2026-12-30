package intake

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

const (
	guide    = "docs/user-guide.md"
	journeys = "docs/journeys.md"
	arch     = "docs/architecture.md"
)

// fixture is a run of feature-intake for the project demo, whose profile
// publishes to o/r, has a user guide among its canonical documents, and
// whose gh is the recording stub.
type fixture struct {
	worktree, home, runDir string
	gh                     *ghtest.Stub
	env                    []string
}

// setup is the fixture, with the profile's context given as JSON, or the
// default one when context is "".
func setup(t *testing.T, context string) fixture {
	t.Helper()
	worktree, _ := gittest.Clone(t)
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	f := fixture{worktree: worktree, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1"), gh: ghtest.New(t)}
	if context == "" {
		context = `{"docs": [{"role": "user_journey", "path": "` + journeys + `"}, {"role": "architecture", "path": "` + arch + `"}],
  "canonical_docs": ["README.md", "` + guide + `"], "plans_dir": "docs/plans", "research_dir": "docs/research"}`
	}
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": `+context+`, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	schemas, err := fs.Glob(prodcaptain.Content, "schemas/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range schemas {
		data, err := fs.ReadFile(prodcaptain.Content, name)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(f.runDir, stateio.SnapshotDir, name), string(data))
	}
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "feature-intake", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	f.env = append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home, f.gh.Env())
	return f
}

// budget pins the run's research budget.
func (f fixture) budget(t *testing.T, n int) {
	t.Helper()
	if err := profile.WritePins(f.runDir, profile.Pins{Budgets: map[string]int{"research": n}}); err != nil {
		t.Fatal(err)
	}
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

// run runs the built-in name, of this package or of publish, with the with
// values given as pairs.
func (f fixture) run(t *testing.T, name string, with ...string) steps.Result {
	t.Helper()
	in := steps.Input{StepID: "step", RunDir: f.runDir, ProjectRoot: f.worktree, WorkingDir: f.worktree, With: map[string]string{}}
	for i := 0; i < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	fn := Intaker{Env: f.env}.Builtins()[name]
	if fn == nil {
		fn = publish.Publisher{Env: f.env, Pacer: &ghx.Pacer{Clock: ghtest.NewClock()}}.Builtin(name)
	}
	if fn == nil {
		t.Fatalf("no built-in %s", name)
	}
	res, err := fn(context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// ok runs a built-in that must succeed, and gives its captures.
func (f fixture) ok(t *testing.T, name string, with ...string) map[string]string {
	t.Helper()
	res := f.run(t, name, with...)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s: %+v; want ok", name, res.Outcome)
	}
	return res.Captures
}

// fails runs a built-in that must fail, with a reason that holds each of
// says and a next action, and gives its result.
func (f fixture) fails(t *testing.T, name string, with []string, says ...string) steps.Result {
	t.Helper()
	res := f.run(t, name, with...)
	if res.Outcome.Status != steps.StatusFailed || res.Outcome.Next == "" {
		t.Fatalf("%s: %+v; want failed with a next action", name, res.Outcome)
	}
	for _, s := range says {
		if !strings.Contains(res.Outcome.Reason, s) {
			t.Errorf("%s: reason %q lacks %q", name, res.Outcome.Reason, s)
		}
	}
	return res
}

// brief is a drafter's answer recommending path, with the source it
// claims: a goal.
func brief(path string, edit func(map[string]any)) map[string]any {
	b := map[string]any{
		"slug": "export-summary", "goal": "Let operators export a run's summary.",
		"source":   map[string]any{"kind": "goal", "ref": nil},
		"personas": []string{"experienced engineer"}, "journey_changes": []any{}, "architecture_areas": []any{},
		"acceptance": []string{"`prodcaptain summary <run> --export` writes the summary.", "The export holds every finding."},
		"check_plan": []any{},
		"non_goals":  []string{"Exporting to PDF."}, "open_questions": []string{}, "missing_roles": []string{},
		"recommendation": map[string]any{"path": path, "rationale": "Rule 5: no journey or architecture impact, and small."},
	}
	if path == PathResearchFirst {
		b["open_questions"] = []string{"Which format do operators read?"}
		b["recommendation"] = map[string]any{"path": path, "rationale": "Rule 1: the format is open."}
	}
	if edit != nil {
		edit(b)
	}
	return b
}

// answer saves the drafter's answer of a turn, and gives its file name.
func (f fixture) answer(t *testing.T, turn string, b map[string]any) string {
	t.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	name := "brief-" + turn + ".json"
	writeFile(t, filepath.Join(f.runDir, prompt.AnswersDir, name), string(data))
	return name
}

// draft starts the intake from a goal, with the preset path given, and
// records the drafter's brief, recommending path.
func (f fixture) draft(t *testing.T, preset, path string) map[string]string {
	t.Helper()
	f.ok(t, RequestName, "goal", "Let operators export a run's summary", "path", preset)
	return f.ok(t, BriefName, "answer", f.answer(t, "0", brief(path, nil)))
}

func (f fixture) state(t *testing.T) State {
	t.Helper()
	s, ok, err := ReadState(f.runDir)
	if err != nil || !ok {
		t.Fatalf("intake record: %v, found %v", err, ok)
	}
	return s
}

// drafted is the direct path's drafts.
func (f fixture) drafted(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.runDir, prompt.AnswersDir, DraftsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func strs(v any) []string {
	var out []string
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

// issue7 is the open issue o/r#7, with a comment, as gh issue view gives it.
const issue7 = `{"number": 7, "title": "Export a run's summary", "body": "Operators want the summary as a file.", "url": "https://github.com/o/r/issues/7",
  "state": "OPEN", "comments": [{"author": {"login": "ana"}, "body": "JSON would do.", "createdAt": "2026-12-20T10:00:00Z"}]}`

// J2.1: intake from an issue reads its title, body and comments through gh,
// gives them to the drafter, and the brief records the issue as its source,
// whatever the drafter claims. A closed issue, both a goal and an issue, or
// neither, refuse the run.
func TestIntakeFromIssue(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.gh.On(t, "issue view 7 --repo o/r --json number,title,body,url,state,comments", ghtest.Reply{Stdout: issue7})
	c := f.ok(t, RequestName, "issue", "#7", "path", "")
	if c["source"] != "issue" || c["number"] != "7" {
		t.Fatalf("captures = %v; want the issue's source and number", c)
	}
	request, err := os.ReadFile(filepath.Join(f.worktree, c["request"]))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"o/r#7: Export a run's summary", "Operators want the summary as a file.", "### ana", "JSON would do."} {
		if !strings.Contains(string(request), want) {
			t.Errorf("request lacks %q:\n%s", want, request)
		}
	}
	if in := f.ok(t, InputsName); in["input"] != c["request"] {
		t.Errorf("first draft's inputs = %q; want the request alone", in["input"])
	}

	got := f.ok(t, BriefName, "answer", f.answer(t, "0", brief(PathDirect, nil)))
	data, err := os.ReadFile(filepath.Join(f.worktree, got["brief"]))
	if err != nil {
		t.Fatal(err)
	}
	var written Brief
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	if got["brief"] != "docs/plans/export-summary.brief.json" || written.Source.Kind != "issue" || written.Source.Ref == nil || *written.Source.Ref != "o/r#7" {
		t.Errorf("brief %s has source %+v; want the issue o/r#7", got["brief"], written.Source)
	}
	if _, err := os.Stat(filepath.Join(f.worktree, "docs/plans/export-summary.brief.md")); err != nil {
		t.Errorf("no rendering beside the brief: %v", err)
	}
	if in := f.ok(t, InputsName); in["input"] != c["request"]+","+got["brief"] {
		t.Errorf("next draft's inputs = %q; want the request and the brief", in["input"])
	}

	closed := setup(t, "")
	closed.gh.On(t, "issue view 8", ghtest.Reply{Stdout: strings.NewReplacer(`"number": 7`, `"number": 8`, "OPEN", "CLOSED").Replace(issue7)})
	closed.fails(t, RequestName, []string{"issue", "8"}, "issue #8 of o/r is closed")
	closed.fails(t, RequestName, []string{"issue", "8", "goal", "Do it"}, "given both")
	closed.fails(t, RequestName, []string{"path", "auto"}, "given neither")
	closed.fails(t, RequestName, []string{"goal", "Do it", "path", "research_first"}, `path "research_first"`)
}

// OldFactory #125: the direct path's issue carries the brief's acceptance criteria,
// then the guide-review criterion for the profile's user guide, as the issue
// template words it. Without one user guide, nothing is drafted.
func TestBriefToIssueAppendsGuideReview(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.draft(t, "", PathDirect)
	f.ok(t, PathName)
	if c := f.ok(t, BriefToIssueName); c["drafts"] != DraftsFile {
		t.Fatalf("captures = %v; want the drafts' file", c)
	}
	doc := f.drafted(t)
	item := doc["items"].([]any)[0].(map[string]any)
	want := []string{"`prodcaptain summary <run> --export` writes the summary.", "The export holds every finding.", publish.GuideCriterion(guide) + "."}
	if got := strs(item["acceptance"]); !slices.Equal(got, want) {
		t.Errorf("acceptance = %q; want the brief's, then the guide review %q", got, want)
	}
	src := doc["source"].(map[string]any)
	data, _ := os.ReadFile(filepath.Join(f.worktree, "docs/plans/export-summary.brief.json"))
	if src["kind"] != publish.KindFeatureBrief || src["sha256"] != contract.SHA256(data) || item["title"] != "Let operators export a run's summary." {
		t.Errorf("drafts = %v; want one item from the brief at its sha256", doc)
	}

	for name, docs := range map[string]string{
		"no guide":     `["README.md"]`,
		"two guides":   `["docs/user-guide.md", "docs/style-guide.md"]`,
		"no canonical": `[]`,
	} {
		g := setup(t, `{"docs": [], "canonical_docs": `+docs+`}`)
		g.draft(t, "", PathDirect)
		g.fails(t, BriefToIssueName, nil, "user guide")
		if _, err := os.Stat(filepath.Join(g.runDir, prompt.AnswersDir, DraftsFile)); err == nil {
			t.Errorf("%s: drafts were written", name)
		}
	}
}

// stubPublication makes the stub give o/r's labels and milestones, list the
// issues given, create issue 31, and view it as open.
func (f fixture) stubPublication(t *testing.T, listed string) {
	t.Helper()
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	f.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
	f.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[]`))
	f.gh.On(t, "api --include --paginate repos/o/r/issues", page(listed))
	f.gh.On(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/31\n"})
	f.gh.On(t, "issue view 31", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})
}

// publishDirect runs the direct path after intake.path: the drafts, then
// publication, as the workflow runs them.
func (f fixture) publishDirect(t *testing.T) map[string]string {
	t.Helper()
	drafts := f.ok(t, BriefToIssueName)["drafts"]
	f.ok(t, "publish.prefetch", "kind", publish.KindFeatureBrief)
	f.ok(t, "publish.validate", "kind", publish.KindFeatureBrief, "drafts", drafts)
	return f.ok(t, "publish.issues", "kind", publish.KindFeatureBrief)
}

// created are the stub's issue creates, each as the body it was given.
func (f fixture) created(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "issue create") {
			out = append(out, c.Stdin)
		}
	}
	return out
}

// J2.4: the direct path publishes exactly one issue, through
// publish.validate and publish.issues, with its marker and the brief's
// acceptance criteria; a second publication of the same brief finds it by
// its marker and creates none (P15).
func TestDirectPathPublishesOneIssue(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.draft(t, "", PathDirect)
	if c := f.ok(t, PathName); c["path"] != PathDirect {
		t.Fatalf("path = %v; want direct, the recommendation", c)
	}
	f.stubPublication(t, `[]`)
	if c := f.publishDirect(t); c["created"] != "1" || c["reused"] != "0" {
		t.Errorf("publish.issues = %v; want one issue created", c)
	}
	created := f.created(t)
	if len(created) != 1 {
		t.Fatalf("created %d issues; want one", len(created))
	}
	body := created[0]
	data, _ := os.ReadFile(filepath.Join(f.worktree, "docs/plans/export-summary.brief.json"))
	for _, want := range []string{"<!-- factory-intake: " + contract.SHA256(data)[:7] + " -->", "## Acceptance criteria",
		"- [ ] The export holds every finding", "- [ ] `" + guide + "` is updated for this change", "Feature brief: `docs/plans/export-summary.brief.json`."} {
		if !strings.Contains(body, want) {
			t.Errorf("issue body lacks %q:\n%s", want, body)
		}
	}

	// The issue now exists: the same brief publishes nothing new.
	again := setup(t, "")
	again.draft(t, "", PathDirect)
	again.ok(t, PathName)
	listed, _ := json.Marshal([]map[string]any{{"number": 31, "title": "Let operators export a run's summary.", "body": body,
		"html_url": "https://github.com/o/r/issues/31", "state": "open", "labels": []any{}}})
	again.stubPublication(t, string(listed))
	if c := again.publishDirect(t); c["created"] != "0" || c["reused"] != "1" {
		t.Errorf("second publication = %v; want the issue reused", c)
	}
	if n := len(again.created(t)); n != 0 {
		t.Errorf("the second publication created %d issues; want none", n)
	}
}

// J2.4: the issue carries the brief it was validated from. A brief edited
// between publish.validate and publish.issues, as across a stop and a
// resume, publishes nothing; the brief as validated publishes.
func TestDirectPathRefusesEditedBrief(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.draft(t, "", PathDirect)
	f.ok(t, PathName)
	f.stubPublication(t, `[]`)
	drafts := f.ok(t, BriefToIssueName)["drafts"]
	f.ok(t, "publish.prefetch", "kind", publish.KindFeatureBrief)
	f.ok(t, "publish.validate", "kind", publish.KindFeatureBrief, "drafts", drafts)

	path := filepath.Join(f.worktree, "docs/plans/export-summary.brief.json")
	validated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(validated), "The export holds every finding.", "The export holds no finding.", 1))
	f.fails(t, "publish.issues", []string{"kind", publish.KindFeatureBrief}, "the feature brief docs/plans/export-summary.brief.json changed after the publication was validated")
	if n := len(f.created(t)); n != 0 {
		t.Fatalf("an edited brief created %d issues; want none", n)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.fails(t, "publish.issues", []string{"kind", publish.KindFeatureBrief}, "changed after the publication was validated")

	writeFile(t, path, string(validated))
	if c := f.ok(t, "publish.issues", "kind", publish.KindFeatureBrief); c["created"] != "1" {
		t.Errorf("the brief as validated: publish.issues = %v; want its issue created", c)
	}
}

// J2.4: when intake started from an issue, the direct path's issue links to
// it, in its body and its sources.
func TestDirectIssueLinksSourceIssue(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.gh.On(t, "issue view 7 --repo o/r --json", ghtest.Reply{Stdout: issue7})
	f.ok(t, RequestName, "issue", "7")
	f.ok(t, BriefName, "answer", f.answer(t, "0", brief(PathDirect, nil)))
	f.ok(t, PathName)
	f.stubPublication(t, `[]`)
	f.publishDirect(t)
	created := f.created(t)
	if len(created) != 1 {
		t.Fatalf("created %d issues; want one", len(created))
	}
	for _, want := range []string{"Source issue: https://github.com/o/r/issues/7", "## Sources\n- docs/plans/export-summary.brief.json\n- o/r#7\n"} {
		if !strings.Contains(created[0], want) {
			t.Errorf("issue body lacks %q:\n%s", want, created[0])
		}
	}

	// From a goal, there is no source issue to link.
	g := setup(t, "")
	g.draft(t, "", PathDirect)
	g.ok(t, PathName)
	g.ok(t, BriefToIssueName)
	item := g.drafted(t)["items"].([]any)[0].(map[string]any)
	if strings.Contains(item["body"].(string), "Source issue") || !slices.Equal(strs(item["source_refs"]), []string{"docs/plans/export-summary.brief.json"}) {
		t.Errorf("a goal's issue = %v; want no source issue", item)
	}
}

// The plan review binds the plan: intake.check_review passes only a review
// whose frontmatter names the plan's current sha256 with verdict pass.
func TestCheckReviewRequiresPass(t *testing.T) {
	t.Parallel()
	const plan, review = "docs/plans/p.md", "docs/plans/p.review.md"
	text := "# A plan\n"
	sum := contract.SHA256([]byte(text))
	for name, tc := range map[string]struct {
		review string // "" writes none
		says   string
	}{
		"pass":              {"---\nplan_sha256: " + sum + "\nverdict: pass\n---\n", ""},
		"blocker":           {"---\nplan_sha256: " + sum + "\nverdict: blocked\n---\n", `verdict "blocked", not pass`},
		"no verdict":        {"---\nplan_sha256: " + sum + "\n---\n", `verdict "", not pass`},
		"another revision":  {"---\nplan_sha256: " + strings.Repeat("0", 64) + "\nverdict: pass\n---\n", "the plan changed after its review"},
		"no plan_sha256":    {"---\nverdict: pass\n---\n", "names no plan_sha256"},
		"no frontmatter":    {"plan_sha256: " + sum + "\nverdict: pass\n", "names no plan_sha256"},
		"unterminated":      {"---\nplan_sha256: " + sum + "\nverdict: pass\n", "malformed frontmatter: no --- closes it"},
		"two verdicts":      {"---\nplan_sha256: " + sum + "\nverdict: pass\nverdict: blocker\n---\n", review + ": malformed frontmatter: it names verdict more than once"},
		"spaced verdict":    {"---\nplan_sha256: " + sum + "\nverdict: pass\nverdict : blocked\n---\n", "it names verdict more than once"},
		"quoted verdict":    {"---\nplan_sha256: " + sum + "\nverdict: pass\n\"verdict\": blocked\n---\n", "it names verdict more than once"},
		"verdict after end": {"---\nplan_sha256: " + sum + "\nverdict: pass\n...\nverdict: blocker\n---\n", "more than one YAML document"},
		"alias verdict":     {"---\nplan_sha256: " + sum + "\n? &v verdict\n: pass\n? *v\n: blocked\n---\n", "is not a plain name"},
		"not a mapping":     {"---\n- verdict: pass\n---\n", "it is not a YAML mapping"},
		"two plan_sha256":   {"---\nplan_sha256: " + sum + "\nplan_sha256: " + strings.Repeat("0", 64) + "\nverdict: pass\n---\n", "names plan_sha256 more than once"},
		"no review at all":  {"", "there is no review"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, "")
			writeFile(t, filepath.Join(f.worktree, plan), text)
			if tc.review != "" {
				writeFile(t, filepath.Join(f.worktree, review), tc.review)
			}
			with := []string{"plan", plan, "review", review}
			if tc.says == "" {
				if c := f.ok(t, CheckReviewName, with...); c["pass"] != "true" || c["plan_sha256"] != sum {
					t.Errorf("captures = %v; want pass at the plan's sha256", c)
				}
				return
			}
			res := f.fails(t, CheckReviewName, with, tc.says)
			if res.Captures["pass"] != "false" || !strings.Contains(res.Outcome.Next, "implementation-plan-review") {
				t.Errorf("result = %+v; want pass false and a new review as the next action", res)
			}
		})
	}
}

// P17: the research loop runs one pass per research_first draft, within the
// pinned budgets.research. Once the budget is spent with research still
// recommended, the run fails with the open questions, whatever path the
// launch form preset.
func TestResearchBudgetExhausted(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.budget(t, 1)
	c := f.draft(t, "", PathResearchFirst)
	if c["research"] != "true" || !strings.HasPrefix(c["research_path"], "docs/research/") || !strings.HasSuffix(c["research_path"], "-export-summary-r1.md") ||
		!strings.Contains(c["args"], c["research_path"]) {
		t.Fatalf("captures = %v; want a research pass into docs/research/<date>-export-summary-r1.md", c)
	}
	f.fails(t, ResearchDoneName, nil, "no research document at "+c["research_path"])
	writeFile(t, filepath.Join(f.worktree, c["research_path"]), "# Research\n")
	f.ok(t, ResearchDoneName)
	if in := f.ok(t, InputsName)["input"]; !strings.HasSuffix(in, ","+c["research_path"]) {
		t.Errorf("next draft's inputs = %q; want the research", in)
	}

	res := f.fails(t, BriefName, []string{"answer", f.answer(t, "1", brief(PathResearchFirst, nil))},
		ResearchBudgetExhausted, "1 of 1 research passes", "Which format do operators read?")
	// research is not false: the drafts loop's break_if reads it on a
	// failure too, and would end the loop as a success.
	if res.Captures["research"] != "" || !strings.Contains(res.Outcome.Next, "budgets.research") {
		t.Errorf("result = %+v; want research empty, and raising the budget among the next actions", res)
	}
	// From a goal, the answers go in a new goal, as a rerun keeps the old
	// one; the files the run left are moved out of the worktree first.
	// TestFeatureIntakeResearchBudgetExhausted follows it through preflight.
	for _, want := range []string{"first move docs/plans/export-summary.brief.json, docs/plans/export-summary.brief.md, " + c["research_path"] + " out of the worktree",
		"`prodcaptain abandon run-1`, then start `prodcaptain run feature-intake goal=\"<the goal, with the answers>\"`",
		"or raise budgets.research in the profile (at most 5), then end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`"} {
		if !strings.Contains(res.Outcome.Next, want) {
			t.Errorf("next = %q; want %q", res.Outcome.Next, want)
		}
	}

	if s := f.state(t); len(s.Research) != 1 || s.Pending != "" {
		t.Errorf("record = %+v; want the one research document, none pending", s)
	}

	// From an issue, the answers go in the issue, which a rerun reads again.
	fromIssue := setup(t, "")
	fromIssue.budget(t, 0)
	fromIssue.gh.On(t, "issue view 7 --repo o/r --json number,title,body,url,state,comments", ghtest.Reply{Stdout: issue7})
	fromIssue.ok(t, RequestName, "issue", "7")
	res = fromIssue.fails(t, BriefName, []string{"answer", fromIssue.answer(t, "0", brief(PathResearchFirst, nil))}, ResearchBudgetExhausted)
	if want := "Then answer the open questions in issue o/r#7, then end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`"; !strings.Contains(res.Outcome.Next, want) ||
		strings.Contains(res.Outcome.Next, "goal=") {
		t.Errorf("next = %q; want %q, and no new goal", res.Outcome.Next, want)
	}

	// A budget of 0 runs no research.
	zero := setup(t, "")
	zero.budget(t, 0)
	zero.ok(t, RequestName, "goal", "Export it")
	zero.fails(t, BriefName, []string{"answer", zero.answer(t, "0", brief(PathResearchFirst, nil))}, "0 of 0 research passes")

	// A preset path doesn't lift the budget: the run still fails, and
	// raising the budget, the next action, clears it.
	for _, p := range []string{PathStandardDesign, PathDirect} {
		preset := setup(t, "")
		preset.budget(t, 0)
		preset.ok(t, RequestName, "goal", "Export it", "path", p)
		res := preset.fails(t, BriefName, []string{"answer", preset.answer(t, "0", brief(PathResearchFirst, nil))}, ResearchBudgetExhausted)
		if res.Captures["research"] != "" || strings.Contains(res.Outcome.Next, "preset") || !strings.Contains(res.Outcome.Next, "<the goal, with the answers>\" path="+p+"`") {
			t.Errorf("preset %s: result = %+v; want the failure, with no preset as a way out, and the path kept in the new run", p, res)
		}
		raised := setup(t, "")
		raised.budget(t, 1)
		raised.ok(t, RequestName, "goal", "Export it", "path", p)
		if c := raised.ok(t, BriefName, "answer", raised.answer(t, "0", brief(PathResearchFirst, nil))); c["research"] != "true" {
			t.Errorf("preset %s with budget 1: captures = %v; want a research pass", p, c)
		}
	}
}

// J2.3: the path is the brief's recommendation, unless the launch form
// preset one; the brief must be as the run wrote it.
func TestPathPresetOrRecommended(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ preset, recommended, want string }{
		{"", PathArchitecture, PathArchitecture},
		{PathAuto, PathStop, PathStop},
		{PathDirect, PathStandardDesign, PathDirect},
		{PathStop, PathDirect, PathStop},
	} {
		f := setup(t, "")
		f.draft(t, tc.preset, tc.recommended)
		if c := f.ok(t, PathName); c["path"] != tc.want {
			t.Errorf("preset %q, recommended %s: path %v; want %s", tc.preset, tc.recommended, c, tc.want)
		}
		if s := f.state(t); s.Path != tc.want {
			t.Errorf("record's path = %q; want %s", s.Path, tc.want)
		}
	}

	f := setup(t, "")
	f.draft(t, "", PathDirect)
	writeFile(t, filepath.Join(f.worktree, "docs/plans/export-summary.brief.json"), "{}\n")
	f.fails(t, PathName, nil, "changed after the run wrote it")
	f.fails(t, BriefToIssueName, nil, "changed after the run wrote it")
}

// intake.brief keeps the first draft's slug, never replaces a brief the
// run didn't write, and refuses a brief that cites a document the profile
// doesn't give it under that role.
func TestBriefKeepsItsOwnFile(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.draft(t, "", PathResearchFirst)
	writeFile(t, filepath.Join(f.worktree, f.state(t).Pending), "# Research\n")
	f.ok(t, ResearchDoneName)
	renamed := brief(PathDirect, func(b map[string]any) { b["slug"] = "another-name" })
	if c := f.ok(t, BriefName, "answer", f.answer(t, "1", renamed)); c["brief"] != "docs/plans/export-summary.brief.json" {
		t.Errorf("second draft's brief = %v; want the first slug's", c)
	}

	theirs := setup(t, "")
	const existing = "{\"slug\": \"export-summary\"}\n"
	writeFile(t, filepath.Join(theirs.worktree, "docs/plans/export-summary.brief.json"), existing)
	theirs.ok(t, RequestName, "goal", "Export it")
	theirs.fails(t, BriefName, []string{"answer", theirs.answer(t, "0", brief(PathDirect, nil))}, "this run did not write it")
	if data, _ := os.ReadFile(filepath.Join(theirs.worktree, "docs/plans/export-summary.brief.json")); string(data) != existing {
		t.Errorf("the existing brief was replaced:\n%s", data)
	}

	cites := setup(t, "")
	cites.ok(t, RequestName, "goal", "Export it")
	bad := brief(PathStandardDesign, func(b map[string]any) {
		b["journey_changes"] = []any{map[string]any{"role": "user_journey", "path": "docs/other.md", "section": nil, "step": "J3.2", "change": "changed", "description": "Export."}}
		b["architecture_areas"] = []any{map[string]any{"path": arch, "section": nil, "description": "The CLI.", "new_boundary": false}}
	})
	cites.fails(t, BriefName, []string{"answer", cites.answer(t, "0", bad)}, "journey_changes[0] cites docs/other.md as user_journey")
	invalid := brief(PathDirect, func(b map[string]any) { b["acceptance"] = []string{} })
	cites.fails(t, BriefName, []string{"answer", cites.answer(t, "1", invalid)}, "does not satisfy schemas/feature-brief.json")
}

// dbCheck is a check plan of a container-backed check (#329): a database
// suite with its local stack and test seed, run by the check db-test, which
// the profile doesn't have.
func dbCheck() map[string]any {
	return map[string]any{"id": "T1", "criterion": "The export holds every finding.", "check": "db-test",
		"test_plan": map[string]any{"runner": "scripts/dev.sh test, in the project VM", "setup": "the local database stack, reset before the check",
			"data": "the findings of the test seed", "data_source": "fixture", "access": nil, "technology": nil},
		"outstanding": []string{}}
}

// #329: the brief's check plan reaches the direct path's issue. A planned
// check the profile doesn't have, or marks not applicable, is an
// outstanding requirement in the brief, its rendering and the step's
// output before anything is published; a check it has adds none. The issue
// carries each line as an unticked criterion, shown as planned and never
// as passing, and requires the checks, so its delivery runs them.
func TestCheckPlanReachesTheDirectIssue(t *testing.T) {
	t.Parallel()
	f := setup(t, "")
	f.ok(t, RequestName, "goal", "Let operators export a run's summary")
	covered := map[string]any{"id": "T2", "criterion": "`prodcaptain summary <run> --export` writes the summary.", "check": "go-test",
		"test_plan": nil, "outstanding": []string{}}
	res := f.run(t, BriefName, "answer", f.answer(t, "0", brief(PathDirect, func(b map[string]any) { b["check_plan"] = []any{dbCheck(), covered} })))
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("intake.brief: %+v; want ok", res.Outcome)
	}
	need := CheckNeed("db-test", nil)
	if out, _ := res.Output.(map[string]any); !slices.Equal(out["outstanding"].([]string), []string{"T1: " + need}) {
		t.Errorf("the step's output = %v; want T1's outstanding requirement alone", res.Output)
	}
	b := f.recordedBrief(t)
	if len(b.CheckPlan) != 2 || !slices.Equal(b.CheckPlan[0].Outstanding, []string{need}) || len(b.CheckPlan[1].Outstanding) != 0 {
		t.Fatalf("the recorded check plan = %+v; want db-test's requirement, and none for go-test, which the profile has", b.CheckPlan)
	}
	md, _ := os.ReadFile(filepath.Join(f.worktree, "docs/plans/export-summary.brief.md"))
	for _, c := range b.CheckPlan {
		if !strings.Contains(string(md), "- "+c.Line()+"\n") {
			t.Errorf("the rendering lacks %q:\n%s", c.Line(), md)
		}
	}

	f.ok(t, PathName)
	f.stubPublication(t, `[]`)
	f.publishDirect(t)
	created := f.created(t)
	if len(created) != 1 {
		t.Fatalf("created %d issues; want one", len(created))
	}
	body := created[0]
	for _, want := range []string{"- [ ] " + strings.TrimSuffix(b.CheckPlan[0].Line(), "."), "- [ ] " + strings.TrimSuffix(b.CheckPlan[1].Line(), "."),
		"Required checks: `db-test`, `go-test`", "Runner: scripts/dev.sh test, in the project VM. Setup: the local database stack, reset before the check. Data, a seeded fixture: the findings of the test seed.",
		"Outstanding requirements: " + need + ".", "No new test: the check covers the criterion as it is."} {
		if !strings.Contains(body, want) {
			t.Errorf("the issue body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "- [x]") || strings.Count(body, publish.PlannedStatus[:len(publish.PlannedStatus)-1]) != 2 {
		t.Errorf("the issue body doesn't show both checks as planned, not run:\n%s", body)
	}

	// The profile marks it not applicable: the requirement says so.
	reason := "no database here"
	if got := CheckNeed("db-test", []profile.Check{{ID: "db-test", NotApplicableReason: &reason}}); !strings.Contains(got, "marks the check `db-test` not applicable (no database here)") {
		t.Errorf("CheckNeed of a check not applicable = %q", got)
	}
}

// #329: the direct path's drafts must carry the brief's check plan word for
// word: drafts that drop a line, or change it, are refused at
// publish.validate, before anything is published.
func TestDirectDraftsKeepTheCheckPlan(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func([]any) []any{
		"dropped": func(a []any) []any {
			return slices.DeleteFunc(a, func(s any) bool { return strings.HasPrefix(s.(string), "**T1 ") })
		},
		"changed": func(a []any) []any {
			for i, s := range a {
				a[i] = strings.Replace(s.(string), "the test seed", "production", 1)
			}
			return a
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, "")
			f.ok(t, RequestName, "goal", "Let operators export a run's summary")
			f.ok(t, BriefName, "answer", f.answer(t, "0", brief(PathDirect, func(b map[string]any) { b["check_plan"] = []any{dbCheck()} })))
			f.ok(t, PathName)
			f.stubPublication(t, `[]`)
			drafts := f.ok(t, BriefToIssueName)["drafts"]
			doc := f.drafted(t)
			item := doc["items"].([]any)[0].(map[string]any)
			item["acceptance"] = edit(item["acceptance"].([]any))
			data, _ := json.Marshal(doc)
			writeFile(t, filepath.Join(f.runDir, prompt.AnswersDir, drafts), string(data))
			f.ok(t, "publish.prefetch", "kind", publish.KindFeatureBrief)
			says := map[string]string{"dropped": "no item carries the feature brief's check plan T1", "changed": "its T1 check plan line differs from the feature brief's"}[name]
			f.fails(t, "publish.validate", []string{"kind", publish.KindFeatureBrief, "drafts", drafts}, says)
			if n := len(f.created(t)); n != 0 {
				t.Errorf("refused drafts created %d issues", n)
			}
		})
	}
}

// #329: a testing technology outside the technology set goes through the
// technology approval path: a brief that needs one and recommends the
// direct path is refused, and one whose architecture area names it as a new
// boundary takes the architecture path.
func TestTestToolchainOutsideTheSet(t *testing.T) {
	t.Parallel()
	outside := func(b map[string]any) {
		c := dbCheck()
		c["test_plan"].(map[string]any)["technology"] = "Playwright"
		b["check_plan"] = []any{c}
	}
	f := setup(t, "")
	f.ok(t, RequestName, "goal", "Let operators export a run's summary")
	f.fails(t, BriefName, []string{"answer", f.answer(t, "0", brief(PathDirect, outside))},
		"does not satisfy schemas/feature-brief.json", "$.check_plan[0].test_plan.technology")

	// As the technology set's rule says: a new boundary, on the architecture
	// path.
	approval := brief(PathArchitecture, func(b map[string]any) {
		outside(b)
		b["architecture_areas"] = []any{map[string]any{"path": arch, "section": nil, "description": "End-to-end tests with Playwright, outside the technology set.", "new_boundary": true}}
		b["recommendation"] = map[string]any{"path": PathArchitecture, "rationale": "Rule 3: a testing technology outside the technology set."}
	})
	f.ok(t, BriefName, "answer", f.answer(t, "1", approval))
	if c := f.ok(t, PathName); c["path"] != PathArchitecture {
		t.Errorf("path = %v; want architecture, the technology approval path", c)
	}
	if line := f.recordedBrief(t).CheckPlan[0].Line(); !strings.Contains(line, "Technology outside the technology set: Playwright.") {
		t.Errorf("the check plan line = %q; want the technology named", line)
	}
}

// recordedBrief is the brief as the run recorded it.
func (f fixture) recordedBrief(t *testing.T) Brief {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.worktree, "docs/plans/export-summary.brief.json"))
	if err != nil {
		t.Fatal(err)
	}
	var b Brief
	if err := json.Unmarshal(data, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// A failure whose next action starts the intake again names the files the
// run wrote and still holds, to move out of the worktree first; a direct
// path without acceptance criteria (a design path's brief, which may have
// none, with the direct path preset) goes on from the run's source, in a
// new run, as a rerun keeps the old goal and path.
func TestRestartNamesTheFilesLeft(t *testing.T) {
	t.Parallel()
	const moveBrief = "first move docs/plans/export-summary.brief.json, docs/plans/export-summary.brief.md out of the worktree"
	empty := func(b map[string]any) { b["acceptance"] = []string{} }

	f := setup(t, "")
	f.ok(t, RequestName, "goal", "Export it", "path", PathDirect)
	// The first draft wrote nothing yet: no files to move.
	res := f.fails(t, BriefName, []string{"answer", f.answer(t, "0", brief(PathDirect, func(b map[string]any) { delete(b, "goal") }))}, "does not satisfy")
	if strings.Contains(res.Outcome.Next, "first move") || !strings.HasPrefix(res.Outcome.Next, "end the run with `prodcaptain abandon run-1`") {
		t.Errorf("first draft: next = %q; want abandon and rerun alone", res.Outcome.Next)
	}
	f.ok(t, BriefName, "answer", f.answer(t, "1", brief(PathStandardDesign, empty)))
	f.ok(t, PathName)
	res = f.fails(t, BriefToIssueName, nil, "has no acceptance criteria")
	if want := moveBrief + ", keeping them elsewhere to read: a new run starts only from a clean worktree, and doesn't replace a brief it didn't write. " +
		"Then end the run with `prodcaptain abandon run-1`, then start `prodcaptain run feature-intake goal=\"<the goal, with what done means>\"`, " +
		"or the same goal with path=<architecture, standard_design or stop> to take another path"; res.Outcome.Next != want {
		t.Errorf("no acceptance from a goal: next =\n%q; want\n%q", res.Outcome.Next, want)
	}
	// A later draft that fails names the files the earlier one wrote.
	res = f.fails(t, BriefName, []string{"answer", f.answer(t, "2", brief(PathDirect, func(b map[string]any) { delete(b, "goal") }))}, "does not satisfy")
	if !strings.HasPrefix(res.Outcome.Next, moveBrief) {
		t.Errorf("later draft: next = %q; want it to start with %q", res.Outcome.Next, moveBrief)
	}
	// With the brief gone, the rendering it left is still named.
	if err := os.Remove(filepath.Join(f.worktree, "docs/plans/export-summary.brief.json")); err != nil {
		t.Fatal(err)
	}
	res = f.fails(t, PathName, nil, "is gone")
	if !strings.HasPrefix(res.Outcome.Next, "first move docs/plans/export-summary.brief.md out of the worktree") {
		t.Errorf("brief gone: next = %q; want the rendering named", res.Outcome.Next)
	}

	issue := setup(t, "")
	issue.gh.On(t, "issue view 7 --repo o/r --json number,title,body,url,state,comments", ghtest.Reply{Stdout: issue7})
	issue.ok(t, RequestName, "issue", "7", "path", PathDirect)
	issue.ok(t, BriefName, "answer", issue.answer(t, "0", brief(PathStandardDesign, empty)))
	issue.ok(t, PathName)
	res = issue.fails(t, BriefToIssueName, nil, "has no acceptance criteria")
	if want := "Then write the acceptance criteria in issue o/r#7, then end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`; " +
		"or end the run with `prodcaptain abandon run-1`, then start `prodcaptain run feature-intake issue=7 path=<architecture, standard_design or stop>` to take another path"; !strings.HasPrefix(res.Outcome.Next, moveBrief) ||
		!strings.HasSuffix(res.Outcome.Next, want) {
		t.Errorf("no acceptance from an issue: next =\n%q; want it to end with\n%q", res.Outcome.Next, want)
	}
}
