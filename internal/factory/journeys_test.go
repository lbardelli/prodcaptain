package factory_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/runs"
)

// The journey builder (J9) end to end: the stub designer answers each turn
// with $stub/drafter.json, the test answers each question with `prodcaptain
// answer` and approves the gate with `prodcaptain approve`, and the docs pull
// request goes to the bare origin through the recorded git and gh.

// newJourneys is a delivery project whose profile has a user_journey
// document and a required check that passes, with the budgets given.
func newJourneys(t *testing.T, budgets string) delivery {
	t.Helper()
	d := newDelivery(t)
	w, _ := json.Marshal(d.worktree)
	if budgets != "" {
		budgets = `"budgets": ` + budgets + `, `
	}
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active", `+budgets+`
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}], "plans_dir": "docs/plans"}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`, 0o600)
	d.designer(t, `{"question": "Who uses the product?", "suggestions": ["Operator: runs the factory"], "draft": null, "uncovered": []}`)
	return d
}

// envValue is the value the project's environment gives name.
func (d delivery) envValue(name string) string {
	value := ""
	for _, kv := range d.env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value = v
		}
	}
	return value
}

// designer sets the designer's answer to every later turn: one line, as the
// stub puts it in a JSON stream.
func (d delivery) designer(t *testing.T, answer string) {
	t.Helper()
	write(t, filepath.Join(d.stub, "drafter.json"), answer, 0o600)
}

// answer replies to the question run r waits at, and waits for the run to
// stop again.
func (d delivery) answer(t *testing.T, r result, action, text string) result {
	t.Helper()
	reply, _ := json.Marshal(map[string]string{"action": action, "text": text})
	if text == "" {
		reply, _ = json.Marshal(map[string]string{"action": action})
	}
	d.prodcaptain(t, "answer", r.ID, "--wait", "--json", "--", string(reply))
	return d.result(t, "status", r.ID)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// finish answers Done, then Done again at the review it asks first
// (#192): the questions end.
func (d delivery) finish(t *testing.T, r result) result {
	t.Helper()
	r = d.answer(t, r, "answer", journeys.OptionDone)
	if q := question(t, r); !strings.Contains(q["question"].(string), "Personas and their journeys:") {
		t.Fatalf("after Done, question %v; want the review", q["question"])
	}
	return d.answer(t, r, "answer", journeys.OptionDone)
}

// question is the question a run parked at a form waits on.
func question(t *testing.T, r result) map[string]any {
	t.Helper()
	want(t, r, string(model.ParkForm), "", "", "prodcaptain answer")
	data, _ := json.Marshal(r.Park.Data)
	var q map[string]any
	if err := json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

// approve approves the contracts gate run r waits at, and waits for it.
func (d delivery) approve(t *testing.T, r result) result {
	t.Helper()
	want(t, r, string(model.ParkApproval), "", "", "prodcaptain approve")
	data, _ := json.Marshal(r.Park.Data)
	var park struct {
		ManifestSHA256 string `json:"manifest_sha256"`
		Docs           []struct {
			Path    string `json:"path"`
			Changed bool   `json:"changed"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(data, &park); err != nil || len(park.Docs) != 1 || park.Docs[0].Path != "docs/journeys.md" || !park.Docs[0].Changed {
		t.Fatalf("the gate waits on %s (%v); want the journeys document, changed", data, err)
	}
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	return d.result(t, "status", r.ID)
}

// J9.1–J9.5: the first question shows; each answer is recorded and the next
// question follows in Go's order; a picked suggestion and the operator's own
// words enter the document, and Don't know and the slots still empty at Done
// become open questions. Done writes the document and journeys.json, the
// contracts gate opens on them, and its approval opens the docs pull request
// at a commit the secret scan passed on. Every designer turn was a fresh
// read-only session, and only deliver.* wrote to git and GitHub (P6).
func TestJourneyBuilder(t *testing.T) {
	t.Parallel()
	d := newJourneys(t, "")
	r := d.result(t, "run", "journey-builder", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	q := question(t, r)
	if q["n"] != 1.0 || q["question"] != "Who uses the product?" ||
		!slices.Equal(anyStrings(q["options"]), []string{"Operator: runs the factory", journeys.OptionDontKnow, journeys.OptionDone}) {
		t.Fatalf("the first question is %v; want the designer's, with its suggestion, Don't know and Done", q)
	}
	if owner := d.claimedBy(t); owner != r.ID {
		t.Errorf("the worktree is claimed by %q, want the run", owner)
	}

	r = d.answer(t, r, "answer", "Operator: runs the factory")
	if q := question(t, r); q["n"] != 2.0 {
		t.Fatalf("after the first answer, question %v; want question 2", q["n"])
	}
	r = d.answer(t, r, "answer", "Ship a release")
	r = d.answer(t, r, "answer", "A tag is due")
	r = d.answer(t, r, "answer", "Build\nTag")
	r = d.answer(t, r, "answer", journeys.OptionDontKnow)
	if q := question(t, r); !slices.Contains(anyStrings(q["open_questions"]), "J1 (Ship a release): what decisions are made along the way? One per line.") {
		t.Errorf("open questions = %v; want the decision Don't know left", q["open_questions"])
	}
	state, _, err := journeys.ReadState(r.Dir)
	if err != nil || len(state.History) != 5 || state.Slot.Key() != "failures:J1" {
		t.Fatalf("state = %+v (%v); want five answers recorded and J1's failures asked next", state, err)
	}
	// #192: the question lists what can be removed; the CLI takes a step
	// out by its ID, and Back brings it back.
	if q := question(t, r); q["multiple"] != true || !strings.Contains(string(mustJSON(t, q["removable"])), `"id":"J1.2"`) {
		t.Errorf("question %v; want a list, with J1.2 removable", q)
	}
	r = d.answer(t, r, "remove", "J1.2")
	if s, _, err := journeys.ReadState(r.Dir); err != nil || len(s.Draft.Journeys[0].Steps) != 1 || !slices.Contains(s.Draft.Retired, "J1.2") {
		t.Fatalf("after remove J1.2: %+v (%v); want one step left and J1.2 retired", s.Draft, err)
	}
	r = d.answer(t, r, "back", "")
	if s, _, err := journeys.ReadState(r.Dir); err != nil || len(s.Draft.Journeys[0].Steps) != 2 {
		t.Fatalf("after Back: %+v (%v); want J1.2 back", s.Draft, err)
	}
	r = d.finish(t, r)

	r = d.approve(t, r)
	want(t, r, runs.Completed, "", "", "")

	doc, err := os.ReadFile(filepath.Join(d.worktree, "docs", "journeys.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"- **P1 Operator** — runs the factory", "## J1 — Ship a release", "| J1.1 | Build |", "| J1.2 | Tag |",
		"```mermaid\nflowchart TD\n", "- J1 (Ship a release): what decisions", "- J1 (Ship a release): what can go wrong?", "- J1 (Ship a release): what does success look like?"} {
		if !strings.Contains(string(doc), part) {
			t.Errorf("the document lacks %q:\n%s", part, doc)
		}
	}
	draft, err := os.ReadFile(filepath.Join(d.worktree, "docs", "journeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journeys.Read(draft); err != nil {
		t.Errorf("journeys.json does not read back: %v", err)
	}

	// The docs pull request: one commit of the documents and the manifest, on
	// the run's docs branch, pushed, at a tree the secret scan passed on.
	branch := "docs/journeys-" + r.ID
	l := readLedger(t, r)
	head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	if len(l.Commits) != 1 || l.Pushed != head || l.PR == nil || l.PR.Number != 12 || l.Branch != branch {
		t.Fatalf("ledger = %+v; want one commit, %s, pushed to PR #12 on %s", l, head, branch)
	}
	if got := strings.TrimSpace(gittest.Git(t, d.remote, "rev-parse", "refs/heads/"+branch)); got != head {
		t.Errorf("origin's %s is at %s, want %s", branch, got, head)
	}
	if files := d.git(t, "diff", "--name-only", "origin/main", head); files != "docs/journeys.json\ndocs/journeys.md\ndocs/plans/journeys.contracts.json\n" {
		t.Errorf("the commit changes %q; want the document, journeys.json and the manifest", files)
	}
	if subject := d.git(t, "log", "-1", "--format=%s", head); subject != "docs: write the user journeys\n" {
		t.Errorf("commit subject %q", subject)
	}
	scanned(t, r, strings.TrimSpace(d.git(t, "rev-parse", head+"^{tree}")))
	var body string
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "pr create") {
			body = c.Stdin
		}
	}
	if !strings.Contains(body, "The journey builder wrote docs/journeys.md and docs/journeys.json: 1 personas, 1 journeys, 2 steps") {
		t.Errorf("the pull request's body is %q; want the journey builder's summary", body)
	}
	// The run's status shows the pull request and what is left to do: read
	// the document in it, then merge it (J9.5).
	s := d.result(t, "status", r.ID).Summary
	if s == nil || s.PR == nil || s.PR.Number != 12 || s.Handoff == nil ||
		!slices.Equal(s.Handoff.OperatorActions, []string{"read the journeys document in the pull request, then merge it"}) {
		t.Errorf("status's summary = %+v; want PR #12 and the action to merge it", s)
	}
	if text := d.prodcaptain(t, "status", r.ID); !strings.Contains(text, "  pull request: #12 ") ||
		!strings.Contains(text, "  for you to do: read the journeys document in the pull request, then merge it") {
		t.Errorf("status prints:\n%s\nwant the pull request and what is left to do", text)
	}
	if owner := d.claimedBy(t); owner != "" {
		t.Errorf("the completed run left the worktree claimed by %s", owner)
	}

	// P6: each designer turn ran read-only, in its own session.
	launches := d.recorded(t, "launches")
	// Nine questions: five answers, a remove, Back, Done and the review.
	if n := strings.Count(launches, "--json-schema\n"); n != 9 {
		t.Errorf("%d read-only launches; want one per question, 9", n)
	}
	if strings.Contains(launches, "--resume\n") || strings.Contains(launches, "acceptEdits") {
		t.Errorf("a designer turn resumed a session or could edit:\n%s", launches)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside deliver.*:\n%s", strings.Join(outside, "\n"))
	}
	for _, w := range []string{"deliver.branch: git switch", "deliver.commit: git update-ref", "deliver.push: git push", "deliver.pr: gh pr create"} {
		if !slices.ContainsFunc(writes, func(s string) bool { return strings.HasPrefix(s, w) }) {
			t.Errorf("no write %q was recorded; writes:\n%s", w, strings.Join(writes, "\n"))
		}
	}
}

// scanned checks that the run's secret scan passed on tree.
func scanned(t *testing.T, r result, tree string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.Dir, checks.CertDir, tree, "secret-scan.json"))
	var res checks.Result
	if err == nil {
		err = json.Unmarshal(data, &res)
	}
	if err != nil || res.Status != checks.StatusPass {
		t.Errorf("the secret scan on %s: %s (%v); want PASS", tree, data, err)
	}
}

func anyStrings(v any) []string {
	list, _ := v.([]any)
	out := []string{}
	for _, item := range list {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

// P10: the secret scan runs on the docs before their commit, and a finding
// stops it. An answer that puts a key in the journeys document passes the
// gate, which only shows it, but no commit, push or pull request follows:
// the run parks at the review of the scan's findings (J3.11, #322), which
// the operator decides by place, and nothing it prints holds the key.
func TestJourneyDocsPRRunsSecretScan(t *testing.T) {
	t.Parallel()
	d := newJourneys(t, "")
	r := d.result(t, "run", "journey-builder", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	question(t, r)
	key := "AKIA" + strings.Repeat("Q", 16)
	r = d.answer(t, r, "answer", "Operator: key "+key)
	r = d.finish(t, r)
	r = d.approve(t, r)
	want(t, r, string(model.ParkBlocked), "docs/checks", secretscan.Findings, "prodcaptain secret-scan review "+r.ID)
	park, ok := secretscan.ParkOf(r.Park.Data)
	if !ok || len(park.Findings) == 0 {
		t.Fatalf("park data %v; want the scan's findings", r.Park.Data)
	}
	first := park.Findings[0].Place()
	out := d.prodcaptain(t, "secret-scan", "review", r.ID, first, "threat")
	status := d.prodcaptain(t, "status", r.ID)
	if strings.Contains(out+status, key) || !strings.Contains(status, first+": Positive threat") {
		t.Errorf("review %s, then status:\n%s\n%s\nwant it a positive threat, and no key", first, out, status)
	}

	tree := strings.TrimSpace(d.git(t, "write-tree")) // the index is HEAD: nothing was committed
	if head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD")); head != strings.TrimSpace(d.git(t, "rev-parse", "origin/main")) {
		t.Errorf("HEAD %s moved off origin/main; want nothing committed (index tree %s)", head, tree)
	}
	if l := readLedger(t, r); len(l.Commits) != 0 || l.Pushed != "" || l.PR != nil {
		t.Errorf("ledger = %+v; want nothing committed, pushed or opened", l)
	}
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "pr create") {
			t.Errorf("a pull request was opened: %v", c.Args)
		}
	}
	var found bool
	entries, _ := os.ReadDir(filepath.Join(r.Dir, checks.CertDir))
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(r.Dir, checks.CertDir, e.Name(), "secret-scan.json"))
		var res checks.Result
		if err == nil && json.Unmarshal(data, &res) == nil && res.Status == checks.StatusFail {
			found = true
		}
	}
	if !found {
		t.Error("no failed secret scan was recorded")
	}
	if !strings.Contains(string(mustRead(t, filepath.Join(d.worktree, "docs", "journeys.md"))), "AKIA") {
		t.Error("the planted key is not in the document, so the scan had nothing to find")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// P17: the turns stop at the pinned budgets.journey_turns. With a budget of
// 2, the third turn finds it spent: the run fails with the slots still empty
// and a next action, writes nothing, and the run's graph shows the turns
// against the budget, not the loop's max.
func TestJourneyTurnBudget(t *testing.T) {
	t.Parallel()
	d := newJourneys(t, `{"journey_turns": 2}`)
	r := d.result(t, "run", "journey-builder", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	question(t, r)
	r = d.answer(t, r, "answer", "Operator")
	r = d.answer(t, r, "answer", "Ship a release")
	want(t, r, runs.Failed, "turns/input", journeys.TurnBudgetExhausted, "budgets.journey_turns")
	if !strings.Contains(r.Reason, "2 of 2 journey turns") || !strings.Contains(r.Reason, "unresolved: trigger:J1, steps:J1") {
		t.Errorf("reason %q; want the turns spent and the empty slots", r.Reason)
	}
	if _, err := os.Stat(filepath.Join(d.worktree, "docs", "journeys.md")); err == nil {
		t.Error("the failed run wrote the journeys document")
	}
	if n := strings.Count(d.recorded(t, "launches"), "--json-schema\n"); n != 2 {
		t.Errorf("%d designer turns; want 2, the budget", n)
	}

	out := d.prodcaptain(t, "status", r.ID, "--json", "--graph")
	var doc struct {
		Result struct {
			Graph struct {
				Nodes []struct {
					ID     string `json:"id"`
					Budget *int   `json:"budget"`
				} `json:"nodes"`
			} `json:"graph"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("status --graph: %v\n%s", err, out)
	}
	i := slices.IndexFunc(doc.Result.Graph.Nodes, func(n struct {
		ID     string `json:"id"`
		Budget *int   `json:"budget"`
	}) bool {
		return n.ID == "turns"
	})
	if i < 0 || doc.Result.Graph.Nodes[i].Budget == nil || *doc.Result.Graph.Nodes[i].Budget != 2 {
		t.Errorf("the turns node = %+v; want the budget 2", doc.Result.Graph.Nodes)
	}
}

// Setup mode (J8.7, J1b.5): Done only writes the document and journeys.json.
// No gate opens, no branch, commit or pull request is made, and the run
// takes no claim: the setup run that runs it holds it, under the same run
// ID, as the test does here, and releases it.
func TestJourneyBuilderSetupMode(t *testing.T) {
	t.Parallel()
	d := newJourneys(t, "")
	r := d.result(t, "run", "journey-builder", "setup=true", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	if owner := d.claimedBy(t); owner != "" {
		t.Errorf("setup mode claimed the worktree for %s", owner)
	}
	question(t, r)
	if err := claim.Take(filepath.Join(d.worktree, ".git"), r.ID); err != nil {
		t.Fatal(err)
	}
	r = d.answer(t, r, "answer", "Operator")
	r = d.finish(t, r)
	want(t, r, runs.Completed, "", "", "")
	if _, err := os.Stat(filepath.Join(d.worktree, "docs", "journeys.json")); err != nil {
		t.Errorf("journeys.json: %v", err)
	}
	if status := d.git(t, "status", "--porcelain", "--untracked-files=all"); status != "?? docs/journeys.json\n?? docs/journeys.md\n" {
		t.Errorf("status %q; want only the two documents, uncommitted", status)
	}
	if branch := strings.TrimSpace(d.git(t, "branch", "--show-current")); branch != "main" {
		t.Errorf("the worktree moved to %s", branch)
	}
	if l, err := deliver.ReadLedger(r.Dir); err == nil && (len(l.Commits) > 0 || l.PR != nil) {
		t.Errorf("ledger = %+v; want nothing delivered", l)
	}
	if writes, _ := d.writes(t, r); len(writes) > 0 {
		t.Errorf("setup mode wrote to git or GitHub:\n%s", strings.Join(writes, "\n"))
	}
	if owner := d.claimedBy(t); owner != r.ID {
		t.Errorf("the claim is %q's; want it left to the setup run, %s", owner, r.ID)
	}
}

// R1-2: a run started with setup=true on its own, which no setup run holds
// the claim for, writes nothing: it parks at Done, and its next action, a
// run without setup=true, writes the journeys under that run's own claim.
func TestJourneyBuilderSetupModeNeedsTheClaim(t *testing.T) {
	t.Parallel()
	d := newJourneys(t, "")
	r := d.result(t, "run", "journey-builder", "setup=true", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	question(t, r)
	r = d.finish(t, r)
	want(t, r, blocked, "write", "no run holds the worktree's claim", "without setup=true")
	if _, err := os.Stat(filepath.Join(d.worktree, "docs", "journeys.md")); err == nil {
		t.Error("the document was written without the claim")
	}

	d.result(t, "abandon", r.ID)
	again := d.result(t, "run", "journey-builder", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	question(t, again)
	if owner := d.claimedBy(t); owner != again.ID {
		t.Errorf("the run without setup=true has no claim: %q", owner)
	}
	again = d.finish(t, again)
	if _, err := os.Stat(filepath.Join(d.worktree, "docs", "journeys.md")); err != nil {
		t.Errorf("the run without setup=true wrote no document: %v (status %s at %s)", err, again.Status, again.Step)
	}
}

// #248, J2.5, J9.1, J9.6: the journey builder writes the journeys, a
// standard design's contract-doc update changes a step of J1 in the
// document, and the builder runs again. journeys.json follows the change
// before the contracts gate, so the gate shows the document as journeys.json
// renders it, the Journeys screen draws J1 with its trigger, and the second
// builder run starts from the change, with no block.
func TestJourneysStayInStepThroughADesign(t *testing.T) {
	t.Parallel()
	d := newIntake(t, "", "")
	builder := `{"question": "Who uses the product?", "suggestions": ["Operator: runs the factory"], "draft": null, "uncovered": []}`
	d.designer(t, builder)
	r := d.result(t, "run", "journey-builder", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	for _, a := range []string{"Operator: runs the factory", "Ship a release", "A tag is due", "Build\nTag"} {
		r = d.answer(t, r, "answer", a)
	}
	r = d.approve(t, d.finish(t, r))
	want(t, r, runs.Completed, "", "", "")
	// The operator merges the docs pull request.
	d.git(t, "switch", "-q", "main")
	d.git(t, "merge", "-q", "--ff-only", "docs/journeys-"+r.ID)

	// The design: the update changes J1.2 in the document only.
	d.designer(t, intakeBrief("standard_design"))
	d.phase(t, "contract-doc-update", `out=$(printf '%s\n' "$args" | sed -n 's/.*write the summary of what changed and why to \([^ ]*\)\.$/\1/p' | head -1)
sed 's/^| J1.2 | Tag |$/| J1.2 | Tag the release |/' docs/journeys.md > docs/journeys.md.new && mv docs/journeys.md.new docs/journeys.md
echo '# Contract changes: J1.2 tags the release' > "$out"
`+handoffDone("Updated the journeys.", "[]"))
	design := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "path=standard_design", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", design.ID) })
	want(t, design, string(model.ParkTerminal), "standard/contracts", "is interactive", "--attach")
	design = d.attach(t, design)
	want(t, design, string(model.ParkApproval), "standard/gate", "", "prodcaptain approve")
	doc := string(mustRead(t, filepath.Join(d.worktree, "docs", "journeys.md")))
	draft, err := journeys.Read(mustRead(t, filepath.Join(d.worktree, "docs", "journeys.json")))
	if err != nil || doc != draft.Markdown() || !strings.Contains(doc, `J1_2["J1.2 Tag the release"]`) {
		t.Fatalf("at the gate, journeys.json (%v) doesn't render to the changed document:\n%s", err, doc)
	}
	if read := journeys.ReadDocument([]byte(doc), &draft); !read.Structured || read.Journeys[0].Graph.Nodes[0].Kind != journeys.NodeTrigger {
		t.Errorf("the Journeys screen reads the document as structured %v; want J1 drawn from its trigger", read.Structured)
	}
	data, _ := json.Marshal(design.Park.Data)
	var park struct {
		ManifestSHA256 string `json:"manifest_sha256"`
	}
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	d.result(t, "approve", design.ID, "--sha256", park.ManifestSHA256, "--wait")
	d.result(t, "abandon", design.ID)
	// The operator commits what the design left in the worktree.
	d.git(t, "add", "docs")
	d.git(t, "commit", "-q", "-m", "design")

	d.designer(t, builder)
	again := d.result(t, "run", "journey-builder", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	question(t, again)
	state, _, err := journeys.ReadState(again.Dir)
	if err != nil || len(state.Draft.Journeys) != 1 || len(state.Draft.Journeys[0].Steps) != 2 || state.Draft.Journeys[0].Steps[1].Text != "Tag the release" {
		t.Errorf("the second builder run's draft is %+v (%v); want J1 with the design's change", state.Draft, err)
	}
}
