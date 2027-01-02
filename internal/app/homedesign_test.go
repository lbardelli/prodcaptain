package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// homeJourneysDoc has two journeys, J1 with two steps and J1b with one.
const homeJourneysDoc = `# Demo — User journeys

## J1 — Configure a project

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J1.1 | Create the profile | It exists | — | must |
| J1.2 | Check the setup | It passes | — | must |

## J1b — Onboard

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J1b.1 | Assess | Done | — | should |
`

// homeWorld is a project demo whose user_journey document is
// docs/journeys.md, with a gh stub, and the home command run in it.
type homeWorld struct {
	repo string
	vars map[string]string
	gh   *ghtest.Stub
}

func newHomeWorld(t *testing.T) homeWorld {
	t.Helper()
	return newHomeWorldWith(t, homeJourneysDoc)
}

// newHomeWorldWith is newHomeWorld with doc as its journeys document.
func newHomeWorldWith(t *testing.T, doc string) homeWorld {
	t.Helper()
	return newHomeWorldOf(t, doc, "")
}

// newHomeWorldOf is newHomeWorldWith, with github, more fields of the
// profile's github object, each after a comma.
func newHomeWorldOf(t *testing.T, doc, github string) homeWorld {
	t.Helper()
	w := homeWorld{repo: gitRepo(t, map[string]string{"docs/journeys.md": doc}), gh: ghtest.New(t)}
	// The gh stub needs mkdir and cat from the PATH it is given: without
	// them, Home's tool.gh check waits out its 10 s --version timeout.
	w.vars = map[string]string{"HOME": t.TempDir(), "PATH": "/usr/bin:/bin"}
	w.vars["PRODCAPTAIN_GH"] = w.gh.Path
	doctortest.CurrentReleases(t, filepath.Join(w.vars["HOME"], ".prodcaptain"))
	writeFiles(t, w.vars["HOME"], map[string]string{"demo.json": `{"id": "demo", "worktree": "` + w.repo + `", "lifecycle": "active",
		"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "agent_runner_profile": "default",
		"github": {"repo": "o/r", "base_branch": "main"` + github + `}}`})
	if code, stdout, _ := invoke(t, "darwin", "arm64", w.vars, w.vars["HOME"], "profile", "import", filepath.Join(w.vars["HOME"], "demo.json"), "--json"); code != 0 {
		t.Fatalf("profile import: %s", stdout)
	}
	return w
}

func (w homeWorld) home(t *testing.T) homeView {
	t.Helper()
	code, stdout, _ := invoke(t, "darwin", "arm64", w.vars, w.repo, "home", "--json")
	d := decode(t, stdout)
	var v homeView
	if err := json.Unmarshal(d.Result, &v); code != 0 || err != nil {
		t.Fatalf("home: exit %d, %s (%v)", code, stdout, err)
	}
	return v
}

// issuesPage is what GitHub's issues API gives for o/r: an issue citing a
// step of J1, twice; a merged pull request citing J1 and J1b.1; a closed
// issue citing only a journey the document doesn't have; one citing only
// steps of J1 and J1b the document doesn't have; and one with no body.
const issuesPage = `[{"number": 12, "title": "Check the setup (J1.2)", "body": "Delivers J1.2; see J1.2 again.", "html_url": "https://github.com/o/r/issues/12", "state": "open"},
	{"number": 5, "title": "Configure", "body": "J1 and J1b.1", "html_url": "https://github.com/o/r/pull/5", "state": "closed", "pull_request": {"merged_at": "2026-12-01T00:00:00Z"}},
	{"number": 7, "title": "Other", "body": "J9.2", "html_url": "https://github.com/o/r/issues/7", "state": "closed"},
	{"number": 9, "title": "Unknown steps", "body": "J1.9 and J1b.2", "html_url": "https://github.com/o/r/issues/9", "state": "open"},
	{"number": 8, "title": "No body", "body": null, "html_url": "https://github.com/o/r/issues/8", "state": "open"}]`

// Home's User journeys part gives each journey the issues and pull requests,
// open or closed, whose title or body cites it or one of its steps, read
// from GitHub in one paginated read of every state; a failed read leaves the
// journeys without them and says why.
func TestHomeJourneysCitations(t *testing.T) {
	t.Parallel()
	w := newHomeWorld(t)
	w.gh.On(t, "api --include --paginate repos/o/r/issues?state=all&per_page=100", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: issuesPage})
	v := w.home(t)
	if v.Journeys.CitationsProblem != "" {
		t.Fatalf("citations_problem = %q; want none", v.Journeys.CitationsProblem)
	}
	// Open ones first, which the Journeys screen shows, then the closed and
	// merged ones it collapses.
	open12 := citation{Kind: "issue", Number: 12, Title: "Check the setup (J1.2)", URL: "https://github.com/o/r/issues/12", State: "open", IDs: []string{"J1.2"}}
	want := map[string][]citation{
		"J1":  {open12, {Kind: "pr", Number: 5, Title: "Configure", URL: "https://github.com/o/r/pull/5", State: "merged", IDs: []string{"J1"}}},
		"J1b": {{Kind: "pr", Number: 5, Title: "Configure", URL: "https://github.com/o/r/pull/5", State: "merged", IDs: []string{"J1b.1"}}},
		// Each step, only what cites that step: #5 cites J1, not J1.1.
		"J1.1":  {},
		"J1.2":  {open12},
		"J1b.1": {{Kind: "pr", Number: 5, Title: "Configure", URL: "https://github.com/o/r/pull/5", State: "merged", IDs: []string{"J1b.1"}}},
	}
	if len(v.Journeys.List) != 2 {
		t.Fatalf("journeys = %+v; want J1 and J1b", v.Journeys.List)
	}
	for _, j := range v.Journeys.List {
		got, _ := json.Marshal(j.CitedBy)
		exp, _ := json.Marshal(want[j.ID])
		if string(got) != string(exp) {
			t.Errorf("%s cited by %s; want %s", j.ID, got, exp)
		}
		for _, s := range j.Steps {
			got, _ := json.Marshal(s.CitedBy)
			exp, _ := json.Marshal(want[s.ID])
			if string(got) != string(exp) {
				t.Errorf("step %s cited by %s; want %s", s.ID, got, exp)
			}
		}
	}
	// Home's other gh run is the tool.gh check's --version.
	var calls []ghtest.Call
	for _, c := range w.gh.Calls(t) {
		if len(c.Args) > 0 && c.Args[0] == "api" {
			calls = append(calls, c)
		}
	}
	if len(calls) != 1 || !slices.Equal(calls[0].Args, []string{"api", "--include", "--paginate", "repos/o/r/issues?state=all&per_page=100"}) {
		t.Errorf("gh calls = %+v; want the one paginated read of every issue and pull request", calls)
	}

	failing := newHomeWorld(t)
	failing.gh.On(t, "api", ghtest.Reply{Header: ghtest.Head("404 Not Found"), Stdout: `{"message": "Not Found"}`, Code: 1})
	v = failing.home(t)
	if !strings.Contains(v.Journeys.CitationsProblem, "gh could not read repos/o/r/issues") || len(v.Journeys.List) != 2 {
		t.Errorf("journeys = %+v; want both journeys, and the problem of the failed read", v.Journeys)
	}
	for _, j := range v.Journeys.List {
		if j.CitedBy == nil || len(j.CitedBy) != 0 {
			t.Errorf("%s cited by %+v after a failed read; want an empty list", j.ID, j.CitedBy)
		}
	}

	// A document read only in part, here up to a line longer than the
	// reader takes, lists the journeys before it. Their citations are not
	// read, and Home says why, so none is shown as uncited.
	partly := newHomeWorldWith(t, homeJourneysDoc+strings.Repeat("x", 2<<20)+"\n")
	v = partly.home(t)
	if v.Journeys.Problem == "" || len(v.Journeys.List) != 2 {
		t.Fatalf("journeys = %+v; want both journeys, and the document's problem", v.Journeys.List)
	}
	if !strings.Contains(v.Journeys.CitationsProblem, "read only in part: "+v.Journeys.Problem) {
		t.Errorf("citations_problem = %q; want why the citations were not read (%s)", v.Journeys.CitationsProblem, v.Journeys.Problem)
	}
	for _, c := range partly.gh.Calls(t) {
		if len(c.Args) > 0 && c.Args[0] == "api" {
			t.Errorf("gh %v ran; want no citation read of a document read in part", c.Args)
		}
	}
}

// Each journey of a hand-written document comes with every step's text,
// success condition, edge states and priority, and its graph: its steps in
// order, with nothing invented (J9.6).
func TestHomeJourneysSteps(t *testing.T) {
	t.Parallel()
	w := newHomeWorld(t)
	w.gh.On(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "[]"})
	v := w.home(t)
	if v.Journeys.Structured || len(v.Journeys.List) != 2 {
		t.Fatalf("journeys %+v; want J1 and J1b, hand-written", v.Journeys)
	}
	j := v.Journeys.List[0]
	if len(j.Steps) != 2 || j.Steps[0].Step != "Create the profile" || j.Steps[0].Success != "It exists" || j.Steps[0].EdgeStates != "" || j.Steps[0].Priority != "must" {
		t.Errorf("J1 steps %+v; want each step's text, success condition and priority, and no edge states for a dash", j.Steps)
	}
	if len(j.Graph.Nodes) != 2 || len(j.Graph.Edges) != 1 || j.Graph.Edges[0].From != "J1_1" || j.Graph.Edges[0].To != "J1_2" {
		t.Errorf("J1 graph %+v; want its two steps, in order", j.Graph)
	}
	for _, n := range j.Graph.Nodes {
		if n.Kind != "step" {
			t.Errorf("node %+v; want steps only", n)
		}
	}
}

// The journeys document is approved while a contracts approval of the
// project lists it at its current sha256; an edit after the approval makes it
// changed; with no approval listing it, it is not approved.
func TestHomeJourneysApproval(t *testing.T) {
	t.Parallel()
	w := newHomeWorld(t)
	w.gh.On(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "[]"})
	sum := contract.SHA256([]byte(homeJourneysDoc))
	if a := w.home(t).Journeys.Approval; a == nil || a.State != approvalNotApproved || a.SHA256 != sum {
		t.Errorf("approval with no record = %+v; want not_approved at %s", a, sum)
	}
	approveDocs(t, filepath.Join(w.vars["HOME"], ".prodcaptain"), w.repo, "docs/journeys.md")
	if a := w.home(t).Journeys.Approval; a == nil || a.State != approvalApproved || a.SHA256 != sum || a.Record == "" {
		t.Errorf("approval after the gate's = %+v; want approved at %s, with its record", a, sum)
	}
	writeFiles(t, w.repo, map[string]string{"docs/journeys.md": homeJourneysDoc + "\n## J2 — New\n"})
	if a := w.home(t).Journeys.Approval; a == nil || a.State != approvalChanged || a.SHA256 == sum || a.Record != "" {
		t.Errorf("approval after an edit = %+v; want changed, at the new sha256", a)
	}
}

// Home's Design and Backlog part counts the design and backlog runs and the
// backlog runs' plan items by publication status, each item once, as its
// newest run records it, and shows the Feature intake and Plan to issues
// cards: Feature intake's is the shipped workflow's.
func TestHomeDesignBacklog(t *testing.T) {
	t.Parallel()
	w := newHomeWorld(t)
	w.gh.On(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "[]"})
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	for _, flow := range []struct{ workflow, ledger string }{
		{"plan-to-issues", `{"items": [{"item_id": "a", "marker": "m-a", "status": "failed", "url": null, "missing": []}]}`},
		{"plan-to-issues", `{"items": [{"item_id": "a", "marker": "m-a", "status": "created", "url": "u", "missing": []}, {"item_id": "b", "marker": "m-b", "status": "reused", "url": "u", "missing": []}]}`},
		{"journey-builder", ""},
	} {
		params := map[string]string{}
		if flow.workflow == "plan-to-issues" {
			params = map[string]string{"plan": "docs/plans/p.md", "review": "docs/plans/p.review.md"}
		}
		dir := createRun(t, a, bfHome, flow.workflow, params)
		if flow.ledger != "" {
			writeFiles(t, dir, map[string]string{"publish/ledger.json": flow.ledger})
		}
	}
	v := w.home(t)
	d := v.DesignBacklog
	if d.Design.Runs != 1 || d.Backlog.Runs != 2 || !slices.Equal(d.Cards, []string{"feature-intake", "plan-to-issues"}) {
		t.Errorf("design_backlog = %+v; want 1 design run, 2 backlog runs and the two cards", d)
	}
	// The newest run's ledger counts item a as created, not the older failure.
	if d.Issues["created"] != 1 || d.Issues["reused"] != 1 || d.Issues["failed"] != 0 {
		t.Errorf("issues = %v; want a created and b reused, each once", d.Issues)
	}
	if v.Journeys.Builder == nil || v.Journeys.Builder.Status == "" {
		t.Errorf("builder = %+v; want the open journey-builder run", v.Journeys.Builder)
	}
	i := slices.IndexFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == "feature-intake" })
	if i < 0 {
		t.Fatalf("workflows = %+v; want a feature-intake card", v.Workflows)
	}
	if fi := v.Workflows[i]; fi.File != "workflows/feature-intake-v1.0.yaml" || len(fi.Checks) != len(fi.Prerequisites)+1 || fi.Checks[len(fi.Checks)-1].ID != doctor.ModelsCheck {
		t.Errorf("feature-intake card = %+v; want the shipped workflow, with its prerequisites checked, and the roles' models (#93)", fi)
	}
}

// createRun creates a run of the shipped workflow for the project demo, and
// returns its folder.
func createRun(t *testing.T, a *app, bfHome, workflow string, params map[string]string) string {
	t.Helper()
	spec, err := a.runSpec(bfHome, "demo")
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Workflow, spec.Params = nil, workflow, params
	dir, _, err := runs.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// approveDocs records the contracts gate's approval, for the project demo,
// of a manifest listing each path of worktree at its current sha256, with
// the manifest's text in the copy beside the record.
func approveDocs(t *testing.T, bfHome, worktree string, paths ...string) {
	t.Helper()
	m := contract.Manifest{FeatureSlug: "journeys", Brief: contract.ManifestBrief{Path: "docs/plans/journeys.brief.md", SHA256: strings.Repeat("b", 64)},
		BaseGitSHA: strings.Repeat("0", 40), CreatedAt: "2026-12-17T00:00:00Z", Docs: []contract.ManifestDoc{}}
	for _, p := range paths {
		data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		m.Docs = append(m.Docs, contract.ManifestDoc{Role: "user_journey", Path: p, SHA256: contract.SHA256(data), GitSHA: strings.Repeat("0", 40), Changed: true})
	}
	text, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sum := contract.SHA256(text)
	rec, err := json.Marshal(contract.Approval{Gate: contract.Gate, Artifact: "docs/plans/journeys.contracts.json", SHA256: sum, GitBlob: strings.Repeat("0", 40),
		GitSHA: strings.Repeat("0", 40), Decision: "approve", DecidedAt: "2026-12-17T00:00:00Z", Choice: json.RawMessage("null"), Global: true})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, contract.ApprovalsDir(bfHome, "demo"), map[string]string{sum + "." + contract.Gate + ".json": string(rec), sum + "." + contract.Gate + ".artifact": string(text)})
}
