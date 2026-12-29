package milestone

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/steps"
)

// roundDocs maps the fixture project's contract documents.
const roundDocs = `"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}, {"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}]}`

// The approved ADR of the round, with a part to be filled in later, and the
// same ADR as the issue's pull request fills it in.
const (
	roundADR    = "docs/adr/ADR-023-cache.md"
	adrTemplate = "# ADR-023: Cache the reads\n\n## Decision\n\nCache them.\n\n## Results\n\n<!-- prodcaptain:later results -->\nTo be filled in by #3: the proof's results.\n<!-- prodcaptain:end results -->\n\n## Consequences\n\nFaster.\n"
	adrFilled   = "# ADR-023: Cache the reads\n\n## Decision\n\nCache them.\n\n## Results\n\n<!-- prodcaptain:later results -->\nReads took 3 ms, down from 40 ms.\n<!-- prodcaptain:end results -->\n\n## Consequences\n\nFaster.\n"
)

// TestFills: a document fills in the round's approved text when only the
// parts marked to be filled in later changed, and both markers of each stay
// (J3b.8). Anything else is not covered by the round's approval.
func TestFills(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		template, text, want string
	}{
		"only the marked part":        {adrTemplate, adrFilled, ""},
		"nothing filled in yet":       {adrTemplate, adrTemplate, ""},
		"a change outside it":         {adrTemplate, strings.Replace(adrFilled, "Faster.", "Slower.", 1), "outside the parts marked"},
		"a marker removed":            {adrTemplate, strings.Replace(adrFilled, "<!-- prodcaptain:end results -->\n", "", 1), "can't be read"},
		"both markers removed":        {adrTemplate, "# ADR-023: Cache the reads\n\nReads took 3 ms.\n", "adds or removes a marked part"},
		"a marked part added":         {adrTemplate, adrFilled + "<!-- prodcaptain:later more -->\nx\n<!-- prodcaptain:end more -->\n", "adds or removes a marked part"},
		"a marked part renamed":       {adrTemplate, strings.ReplaceAll(adrFilled, "results -->", "proof -->"), "not the approved ones"},
		"no marked part to fill":      {"# ADR\n\nText.\n", "# ADR\n\nOther text.\n", "approved no part"},
		"an approved text unreadable": {"<!-- prodcaptain:later a -->\nx\n", "y\n", "approved text's marked parts can't be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := Fills(tt.template, tt.text)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Fills = %v, want nil: it only fills in the marked part", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("Fills = %v, want an error saying %q", err, tt.want)
			}
		})
	}
	if ids, err := LaterIDs(adrTemplate); err != nil || !slices.Equal(ids, []string{"results"}) {
		t.Errorf("LaterIDs = %v, %v; want [results]", ids, err)
	}
}

// schemas copies the named schemas of this checkout into the run's snapshot.
func (f *fixture) schemas(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		text, err := os.ReadFile(filepath.Join("..", "..", "..", "schemas", n+".json"))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(f.dir, stateio.SnapshotDir, "schemas", n+".json"), string(text))
	}
}

// reported makes milestone 6 hold issues, has milestone.issues read them for
// the report, and records the report's results.
func (f *fixture) reported(t *testing.T, issues string, results ...ReportIssue) {
	t.Helper()
	// milestone.round decides the round from the report, and stages the
	// release-candidate branch.
	for _, name := range []string{RoundFile, LedgerFile} {
		if err := os.Remove(filepath.Join(f.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.milestone(t, issues)
	if res, err := f.call(t, context.Background(), IssuesName, map[string]string{"milestone": "6"}); err != nil || res.Captures["ok"] != "true" {
		t.Fatalf("issues = %+v %v, %v; want ok", res.Outcome, res.Captures, err)
	}
	if err := stateio.WriteJSONDurable(filepath.Join(f.dir, ReportFile), Report{V: 1, Milestone: Milestone{Number: 6, Title: "Stage 6"}, Issues: results}); err != nil {
		t.Fatal(err)
	}
}

// roundStep runs milestone.round, which must succeed.
func (f *fixture) roundStep(t *testing.T) steps.Result {
	t.Helper()
	res, err := f.call(t, context.Background(), RoundName, nil)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("round = %+v, %v; want ok", res.Outcome, err)
	}
	return res
}

// readRound is the run's round as recorded.
func (f *fixture) readRound(t *testing.T) Round {
	t.Helper()
	r, ok, err := ReadRound(f.dir)
	if err != nil || !ok {
		t.Fatalf("read the round: %v, %v", ok, err)
	}
	return r
}

// TestRoundDecides: the round holds every issue the run may deliver,
// whatever the report says of it, an issue reported ready included, and
// never a release issue (J3b.8, #288). It drafts at origin/<base>, where
// each issue starts, and its designer reads each issue with what the report
// said, and where to write its lists. With none, the run has no round, and
// says why. With no valid report, the step fails, and its next action runs
// the report again: no issue starts. A resume reads the decision it
// recorded, and asks GitHub nothing again.
func TestRoundDecides(t *testing.T) {
	t.Run("every issue the run may deliver", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		f.reported(t, page(openIssue(3, "Cache the reads: see ADR-023."), openIssue(4, "Use the cache."), openIssue(5, "Fix a typo."), openIssue(6, "Release", "release")),
			ReportIssue{Issue: 3, Title: "Issue 3", Result: "contract_approval", Why: "it needs ADR-023"},
			ReportIssue{Issue: 4, Title: "Issue 4", Result: "unclear", Why: "no acceptance criteria"},
			ReportIssue{Issue: 5, Title: "Issue 5", Result: "ready", Why: "clear"},
			ReportIssue{Issue: 6, Title: "Issue 6", Result: "contract_approval", Why: "the release"})
		calls := len(f.ghCalls(t))
		res := f.roundStep(t)
		base := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "refs/remotes/origin/main"))
		want := map[string]string{"needed": "true", "ask": "true", "issues": "#3, #4, #5", "branch": "docs/milestone-m-1", "slug": "milestone-6-m-1", "base_git_sha": base,
			"lists": ".prodcaptain/runs/m-1/" + RoundLists}
		for k, v := range want {
			if res.Captures[k] != v {
				t.Errorf("capture %s = %q, want %q", k, res.Captures[k], v)
			}
		}
		var in roundInput
		data, err := os.ReadFile(filepath.Join(f.worktree, filepath.FromSlash(res.Captures["input"])))
		if err != nil || json.Unmarshal(data, &in) != nil {
			t.Fatalf("the designer's input %s = %s, %v", res.Captures["input"], data, err)
		}
		if len(in.Issues) != 3 || in.Issues[0].Number != 3 || in.Issues[0].Body != "Cache the reads: see ADR-023." || in.Issues[0].Result != "contract_approval" ||
			in.Issues[1].Number != 4 || in.Issues[1].Result != "unclear" || in.Issues[1].Why != "no acceptance criteria" ||
			in.Issues[2].Number != 5 || in.Issues[2].Result != "ready" ||
			!slices.Equal(in.LaterMarkers, []string{LaterOpen, LaterEnd}) || in.Lists != res.Captures["lists"] {
			t.Errorf("the designer's input = %+v, want #3, #4 and #5, each with its body and the report's result, the markers and where the lists go", in)
		}
		if head := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD")); head != base {
			t.Errorf("the worktree is at %s, want origin/main %s, where each issue starts", head, base)
		}
		if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
			t.Errorf("worktree status = %q, want clean: the input is in the agents' folder git ignores", status)
		}
		if len(f.ghCalls(t)) == calls {
			t.Errorf("the decision read nothing of GitHub, want the open pull requests of earlier runs")
		}
		calls = len(f.ghCalls(t))
		again := f.roundStep(t)
		if again.Captures["issues"] != "#3, #4, #5" || again.Captures["ask"] != "true" {
			t.Errorf("a resume's captures = %v, want the round it recorded", again.Captures)
		}
		if n := len(f.ghCalls(t)); n != calls {
			t.Errorf("a resume called GitHub %d times, want none: it reads the round it recorded", n-calls)
		}
	})

	t.Run("none the run may deliver", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		f.reported(t, page(openIssue(6, "Release", "release")),
			ReportIssue{Issue: 6, Title: "Issue 6", Result: "contract_approval", Why: "the release"})
		res := f.roundStep(t)
		if res.Captures["needed"] != "false" || res.Captures["ask"] != "false" {
			t.Errorf("captures = %v, want no round", res.Captures)
		}
		if r := f.readRound(t); r.Needed || !strings.Contains(r.Why, "no open issue of the milestone is one the run may deliver") {
			t.Errorf("round = %+v, want none, as the only one is a release issue", r)
		}
		if branch := strings.TrimSpace(gittest.Git(t, f.worktree, "branch", "--show-current")); branch != "main" {
			t.Errorf("the worktree is on %q, want it left as it was, on main", branch)
		}
	})

	// ADR-027: with no valid report, no issue starts. The step fails before
	// deciding anything, and its next action runs the report again; once the
	// report is valid, the same step decides the round.
	for name, report := range map[string]string{
		"a report with a warning": `{"v": 1, "at": "2026-12-28T00:00:00Z", "milestone": {"number": 6, "title": "", "url": ""}, "issues": [], "warning": "the report step gave no answer"}`,
		"an unreadable report":    "{not json",
		"no report":               "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, roundDocs, nil)
			f.reported(t, page(openIssue(3, "x")))
			if err := os.Remove(filepath.Join(f.dir, ReportFile)); err != nil {
				t.Fatal(err)
			}
			if report != "" {
				write(t, filepath.Join(f.dir, ReportFile), report)
			}
			res, err := f.call(t, context.Background(), RoundName, map[string]string{"report": "report"})
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "so no issue starts") ||
				res.Outcome.Next != "`prodcaptain resume m-1 --from report` runs the report again; no issue starts before it is valid" {
				t.Fatalf("round = %+v, %v; want refused, with a resume from the report as the next action", res.Outcome, err)
			}
			if _, ok, _ := ReadRound(f.dir); ok {
				t.Errorf("the round was recorded, want nothing decided without a valid report")
			}
			if res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"}); err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "no issue starts before its round") {
				t.Errorf("next = %+v, %v; want refused, as the run has no round", res.Outcome, err)
			}
			// The next action: the report runs again, and is valid this time.
			if err := stateio.WriteJSONDurable(filepath.Join(f.dir, ReportFile), Report{V: 1, Milestone: Milestone{Number: 6}, Issues: []ReportIssue{{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"}}}); err != nil {
				t.Fatal(err)
			}
			if res := f.roundStep(t); res.Captures["needed"] != "true" || res.Captures["issues"] != "#3" {
				t.Errorf("round after the report ran again = %v, want #3's", res.Captures)
			}
		})
	}
}

// approvedRound stands for the round's designer and gate: it writes files in
// the worktree, as the gate approved them, and the contract manifest that
// lists each as changed, in the worktree and the run's copy, with the run's
// approval of that manifest. It returns the manifest's worktree path.
func (f *fixture) approvedRound(t *testing.T, files map[string]string) string {
	t.Helper()
	const path = "docs/plans/milestone-6-m-1.contracts.json"
	m := contract.Manifest{FeatureSlug: "milestone-6-m-1", Brief: contract.ManifestBrief{Path: ".prodcaptain/runs/m-1/milestone-round.json", SHA256: strings.Repeat("a", 64)},
		Docs: []contract.ManifestDoc{}, BaseGitSHA: strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD")), CreatedAt: "2026-12-28T00:00:00Z"}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		write(t, filepath.Join(f.worktree, filepath.FromSlash(p)), files[p])
		role := "user_journey"
		if strings.HasPrefix(p, "docs/adr/") {
			role = "adr_dir"
		}
		m.Docs = append(m.Docs, contract.ManifestDoc{Role: role, Path: p, SHA256: contract.SHA256([]byte(files[p])), GitSHA: "x", Changed: true})
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.worktree, path), string(data))
	write(t, filepath.Join(f.dir, contract.ManifestFile), string(data))
	runID := "m-1"
	a := contract.Approval{Gate: contract.Gate, Artifact: path, SHA256: contract.SHA256(data), GitBlob: "x", GitSHA: m.BaseGitSHA,
		Decision: "approve", DecidedAt: "2026-12-28T00:00:00Z", RunID: &runID, Choice: json.RawMessage("null"), Global: true}
	approval, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.dir, contract.RunApproval), string(approval))
	return path
}

// delivered stands for the round's deliver steps: the worktree's changes
// committed on the round's branch and pushed, as pull request #9, which the
// delivery ledger records. It returns the head.
func (f *fixture) delivered(t *testing.T) string {
	t.Helper()
	gittest.Git(t, f.worktree, "switch", "-q", "-c", "docs/milestone-m-1")
	gittest.Git(t, f.worktree, "add", "-A", "--", "docs")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "docs: contract changes for milestone Stage 6")
	at := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/docs/milestone-m-1", "HEAD:refs/pull/9/head")
	led := deliver.Ledger{Branch: "docs/milestone-m-1", Base: "main", Commits: []deliver.Commit{}, Pushed: at, PR: &deliver.PR{Number: 9, URL: "https://github.com/o/r/pull/9"}, Comments: []deliver.Comment{}}
	if err := stateio.WriteJSONDurable(filepath.Join(f.dir, deliver.LedgerFile), led); err != nil {
		t.Fatal(err)
	}
	return at
}

// rcStage6 is the release-candidate branch of milestone 6, "Stage 6", which
// the round creates from main (J3b.9).
const rcStage6 = "RC/stage-6"

// view9 is pull request #9 as GitHub shows it: into the milestone's
// release-candidate branch.
func view9(state, at string) string {
	merge := "null"
	if state == "MERGED" {
		merge = `{"oid": "cccccccccccccccccccccccccccccccccccccccc"}`
	}
	return `{"number": 9, "url": "https://github.com/o/r/pull/9", "state": "` + state + `", "headRefOid": "` + at + `", "baseRefName": "` + rcStage6 + `", "isCrossRepository": false, "mergeCommit": ` + merge + `}`
}

// newRound is a fixture whose run decided a round of #3 and #4.
func newRound(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, roundDocs, nil)
	write(t, filepath.Join(f.worktree, "docs", "journeys.md"), journeysBase)
	gittest.Git(t, f.worktree, "add", "docs")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "journeys")
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main")
	f.reported(t, page(openIssue(3, "Cache the reads."), openIssue(4, "Use the cache.")),
		ReportIssue{Issue: 3, Title: "Issue 3", Result: "contract_approval", Why: "it needs ADR-023"},
		ReportIssue{Issue: 4, Title: "Issue 4", Result: "contract_approval", Why: "it needs J3"})
	f.roundStep(t)
	return f
}

// journeysBase is the journeys document on main before the round, and
// roundJourneys as the round approved it. J1 and J3 are far enough apart
// that git merges a change to each cleanly.
const (
	journeysBase  = "# Journeys\n\nJ1\n\nA\n\nB\n\nC\n\nD\n\nJ2\n\nJ3\n"
	roundJourneys = "# Journeys\n\nJ1\n\nA\n\nB\n\nC\n\nD\n\nJ2\n\nJ3, with the cache\n"
)

// TestRoundSaveAndMerge: once the gate approved the round, the run keeps
// its approval, with each document's text and its parts to be filled in
// later, in the run folder; no issue starts before its pull request is
// merged; the run then merges it at the head it pushed, once, whatever
// auto_merge says, and puts the worktree back at origin/<base> (J3b.8). The
// approved documents are then settled: later changes never take the run back
// to its gate.
func TestRoundSaveAndMerge(t *testing.T) {
	f := newRound(t)
	manifest := f.approvedRound(t, map[string]string{"docs/journeys.md": roundJourneys, roundADR: adrTemplate})
	res, err := f.call(t, context.Background(), RoundSaveName, nil)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("round_save = %+v, %v; want ok", res.Outcome, err)
	}
	if want := map[string]string{"pr": "true", "changed": "2", "carry": roundADR + ",docs/journeys.md," + manifest, "title": "Contract changes for milestone Stage 6"}; !mapHas(res.Captures, want) {
		t.Errorf("round_save captures = %v, want %v", res.Captures, want)
	}
	r := f.readRound(t)
	if !r.Approved || r.Manifest != manifest || len(r.Docs) != 2 || r.Docs[0].Path != roundADR || !slices.Equal(r.Docs[0].Later, []string{"results"}) || len(r.Docs[1].Later) != 0 {
		t.Fatalf("round = %+v, want approved, with the ADR's part to be filled in later", r)
	}
	if text, err := os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(r.Docs[0].Template))); err != nil || string(text) != adrTemplate {
		t.Errorf("the ADR's approved text in the run folder = %q, %v; want it as approved", text, err)
	}
	if res, err := f.call(t, context.Background(), RoundSaveName, nil); err != nil || res.Captures["pr"] != "true" {
		t.Errorf("a resumed round_save = %+v %v, %v; want the same, from the run folder", res.Outcome, res.Captures, err)
	}

	// No issue starts before the round is merged.
	if res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"}); err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "no issue starts before") {
		t.Fatalf("next = %+v, %v; want refused before the round is merged", res.Outcome, err)
	}
	if items := f.ledger(t).Items; len(items) != 0 {
		t.Fatalf("ledger items = %+v, want none picked", items)
	}

	at := f.delivered(t)
	// GitHub merges it: the release-candidate branch then has the head, and
	// main doesn't (J3b.9).
	f.gh.Once(t, "pr view 9 --repo o/r", ghtest.Reply{Stdout: view9("OPEN", at)})
	f.gh.On(t, "pr view 9 --repo o/r", ghtest.Reply{Stdout: view9("MERGED", at)})
	f.gh.On(t, "api --include -X PUT", ok(`{"merged": true}`))
	mainWas := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "refs/remotes/origin/main"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rcStage6)
	for range 2 { // the second is a resume: it merges nothing again
		res, err := f.call(t, context.Background(), RoundMergeName, nil)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" || res.Captures["pr"] != "9" {
			t.Fatalf("round_merge = %+v %v, %v; want merged", res.Outcome, res.Captures, err)
		}
	}
	if got, want := f.merges(t), []string{"api --include -X PUT repos/o/r/pulls/9/merge -f sha=" + at + " -f merge_method=merge"}; !slices.Equal(got, want) {
		t.Errorf("merges = %q, want %q: one, at the head the run pushed, with auto-merge off", got, want)
	}
	if r := f.readRound(t); !r.Merged() || r.Merge.By != "runner" || !r.Left || !r.Done() {
		t.Errorf("round = %+v, want merged by the runner, and the worktree left", r)
	}
	if _, err := os.Stat(filepath.Join(f.dir, contract.SettledFile)); err != nil {
		t.Errorf("the approved documents are not settled: %v", err)
	}
	if head := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD")); head != at || strings.TrimSpace(gittest.Git(t, f.worktree, "branch", "--show-current")) != "" {
		t.Errorf("the worktree is at %s on a branch, want origin/%s %s, detached", head, rcStage6, at)
	}
	if now := strings.TrimSpace(gittest.Git(t, f.worktree, "ls-remote", "origin", "refs/heads/main")); !strings.HasPrefix(now, mainWas) {
		t.Errorf("origin's main is %q, want it at %s: nothing of the run lands there before promotion", now, mainWas)
	}
	// The base branch changes the journeys later: the gate is behind the run.
	write(t, filepath.Join(f.dir, contract.GateStep), "draft/gate\n")
	write(t, filepath.Join(f.worktree, "docs", "journeys.md"), "changed by #4\n")
	if step, err := contract.Reopen(f.dir); err != nil || step != "" {
		t.Errorf("Reopen = %q, %v; want none once the round is merged", step, err)
	}
	gittest.Git(t, f.worktree, "checkout", "-q", "--", "docs/journeys.md")

	// Then the first issue starts.
	res, err = f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "3" {
		t.Fatalf("next = %+v %v, %v; want #3 picked once the round is merged", res.Outcome, res.Captures, err)
	}
}

// #248: the round's branch takes the journeys.json that contract.manifest
// wrote beside the changed journeys document, so the two stay in step on the
// base branch, and so does it a journeys.json removed, as the manifest's
// second way back in step leaves it: deliver.branch takes the deletion
// onto the branch, and the tree deliver.commit commits holds it.
func TestRoundSaveCarriesJourneysJSON(t *testing.T) {
	// deliver.branch runs as the workflow runs it, from the registry, on the
	// process's environment.
	deliver.Register()
	branch, ok := steps.Lookup(deliver.BranchName)
	if !ok {
		t.Fatalf("%s is not registered", deliver.BranchName)
	}
	for _, removed := range []bool{false, true} {
		t.Run(map[bool]string{false: "written", true: "removed"}[removed], func(t *testing.T) {
			f := newRound(t)
			t.Setenv("PRODCAPTAIN_HOME", f.home)
			jsonPath := filepath.Join(f.worktree, "docs", "journeys.json")
			write(t, jsonPath, "{}\n")
			if removed {
				gittest.Git(t, f.worktree, "add", "docs/journeys.json")
				gittest.Git(t, f.worktree, "commit", "-q", "-m", "journeys.json")
				gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rcStage6)
				if err := os.Remove(jsonPath); err != nil {
					t.Fatal(err)
				}
			}
			manifest := f.approvedRound(t, map[string]string{"docs/journeys.md": roundJourneys, roundADR: adrTemplate})
			res, err := f.call(t, context.Background(), RoundSaveName, nil)
			if want := roundADR + ",docs/journeys.md,docs/journeys.json," + manifest; err != nil || res.Captures["carry"] != want {
				t.Fatalf("round_save carry = %q, %v; want %q", res.Captures["carry"], err, want)
			}
			in := steps.Input{StepID: "branch", RunDir: f.dir, ProjectRoot: f.worktree, WorkingDir: f.worktree,
				With: map[string]string{"branch": "docs/milestone-m-1", "carry": res.Captures["carry"]}}
			if res, err := branch(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["result"] != "created" {
				t.Fatalf("deliver.branch = %+v, %v; want the branch created with the round's files", res.Outcome, err)
			}
			tree, err := gitx.Repo{Dir: f.worktree}.WorktreeTree(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			want := "A\tdocs/journeys.json"
			if removed {
				want = "D\tdocs/journeys.json"
			}
			if got := strings.TrimSpace(gittest.Git(t, f.worktree, "diff", "--name-status", "--no-renames", "HEAD", tree, "--", "docs/journeys.json")); got != want {
				t.Errorf("the tree deliver.commit commits changes journeys.json as %q; want %q", got, want)
			}
		})
	}
}

// TestRoundMergeRefused: the round's pull request is not merged when the
// merge would leave a document other than approved, as when the base branch
// changed it since, or when GitHub refuses: the step fails with its next
// action, and no issue starts (J3b.8).
func TestRoundMergeRefused(t *testing.T) {
	t.Run("the base branch changed a document", func(t *testing.T) {
		f := newRound(t)
		f.approvedRound(t, map[string]string{"docs/journeys.md": roundJourneys})
		if _, err := f.call(t, context.Background(), RoundSaveName, nil); err != nil {
			t.Fatal(err)
		}
		at := f.delivered(t)
		// Someone changes J1 on the release-candidate branch meanwhile: the
		// merge is clean, but its text is not the approved one.
		gittest.Git(t, f.worktree, "switch", "-q", "--detach", "origin/"+rcStage6)
		write(t, filepath.Join(f.worktree, "docs", "journeys.md"), strings.Replace(journeysBase, "J1\n", "J1, changed\n", 1))
		gittest.Git(t, f.worktree, "commit", "-q", "-am", "J1")
		gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rcStage6)
		gittest.Git(t, f.worktree, "switch", "-q", "docs/milestone-m-1")
		f.gh.On(t, "pr view 9 --repo o/r", ghtest.Reply{Stdout: view9("OPEN", at)})
		res, err := f.call(t, context.Background(), RoundMergeName, nil)
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "docs/journeys.md changed on "+rcStage6+" since the round's approval") || !strings.Contains(res.Outcome.Next, "abandon") {
			t.Errorf("round_merge = %+v, %v; want refused, as the merge would leave other text than approved", res.Outcome, err)
		}
		if got := f.merges(t); len(got) > 0 {
			t.Errorf("merges = %q, want none", got)
		}
	})

	t.Run("GitHub refuses", func(t *testing.T) {
		f := newRound(t)
		f.approvedRound(t, map[string]string{"docs/journeys.md": roundJourneys})
		if _, err := f.call(t, context.Background(), RoundSaveName, nil); err != nil {
			t.Fatal(err)
		}
		at := f.delivered(t)
		f.gh.On(t, "pr view 9 --repo o/r", ghtest.Reply{Stdout: view9("OPEN", at)})
		f.gh.On(t, "api --include -X PUT", ghtest.Reply{Header: ghtest.Head("405 Method Not Allowed"), Stdout: `{"message": "Required status check is expected."}`,
			Stderr: "gh: Required status check is expected. (HTTP 405)", Code: 1})
		res, err := f.call(t, context.Background(), RoundMergeName, nil)
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "no issue starts before it is merged") || !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") {
			t.Errorf("round_merge = %+v, %v; want refused, with resume as the next action", res.Outcome, err)
		}
		if r := f.readRound(t); r.Merged() || r.Done() {
			t.Errorf("round = %+v, want not merged", r)
		}
	})
}

// TestRoundNoChange: a round whose approval changed no document opens no
// pull request; its manifest leaves the worktree, so the first issue starts
// in a clean one, and the round is done (J3b.8). A round whose designer
// changed nothing has no gate at all: the lists the operator accepted approve
// it.
func TestRoundNoChange(t *testing.T) {
	f := newRound(t)
	manifest := f.approvedRound(t, map[string]string{})
	res, err := f.call(t, context.Background(), RoundSaveName, nil)
	if err != nil || res.Captures["pr"] != "false" || res.Captures["changed"] != "0" {
		t.Fatalf("round_save = %+v %v, %v; want no pull request", res.Outcome, res.Captures, err)
	}
	if _, err := os.Stat(filepath.Join(f.worktree, filepath.FromSlash(manifest))); err == nil {
		t.Errorf("the manifest %s is still in the worktree", manifest)
	}
	if res, err := f.call(t, context.Background(), RoundMergeName, nil); err != nil || res.Captures["merged"] != "false" {
		t.Errorf("round_merge = %+v %v, %v; want nothing to merge", res.Outcome, res.Captures, err)
	}
	if r := f.readRound(t); !r.Done() {
		t.Errorf("round = %+v, want done", r)
	}

	// A designer that changed nothing has no gate (J3b.8): the operator
	// accepted its lists, which approve the round, with no manifest and no
	// pull request, also on a resume.
	f = newRound(t)
	f.schemas(t, "round-lists")
	write(t, filepath.Join(f.worktree, filepath.FromSlash(f.readRound(t).lists())), `{"no_change": [3, 4], "by_hand": [], "explanation": []}`)
	if res := f.lists(t); res.Captures["changed"] != "false" {
		t.Fatalf("round_lists = %+v %v, want no file changed", res.Outcome, res.Captures)
	}
	for range 2 {
		res, err := f.call(t, context.Background(), RoundSaveName, nil)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["pr"] != "false" || res.Captures["changed"] != "0" || res.Captures["carry"] != "" {
			t.Fatalf("round_save with no gate = %+v %v, %v; want the round approved, with no pull request", res.Outcome, res.Captures, err)
		}
	}
	if res, err := f.call(t, context.Background(), RoundMergeName, nil); err != nil || res.Captures["merged"] != "false" {
		t.Errorf("round_merge = %+v %v, %v; want nothing to merge", res.Outcome, res.Captures, err)
	}
	if r := f.readRound(t); !r.Approved || !r.Done() || r.Manifest != "" || len(r.Docs) != 0 {
		t.Errorf("round = %+v, want approved on its lists and done, with no manifest", r)
	}
	if res, err := f.call(t, context.Background(), RoundName, nil); err != nil || res.Captures["ask"] != "false" {
		t.Errorf("a resumed round = %+v %v, %v; want it not to ask again", res.Outcome, res.Captures, err)
	}
	res, err = f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "3" {
		t.Errorf("next = %+v %v, %v; want #3 picked after the round", res.Outcome, res.Captures, err)
	}
}

// mergedRound is a fixture whose round approved roundADR, with its part to
// be filled in later, and merged it to main.
func mergedRound(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, roundDocs, nil)
	f.schemas(t, "approval", "contract-manifest")
	write(t, filepath.Join(f.worktree, filepath.FromSlash(roundADR)), adrTemplate)
	gittest.Git(t, f.worktree, "add", "docs")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "the round")
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main")
	sum := contract.SHA256([]byte(adrTemplate))
	write(t, filepath.Join(f.dir, RoundTemplates, sum), adrTemplate)
	r := Round{V: 1, Needed: true, Issues: []RoundIssue{{Issue: 12, Title: "Issue 12", Result: "contract_approval"}}, Approved: true,
		Manifest: "docs/plans/milestone-6-m-1.contracts.json", ManifestSHA256: strings.Repeat("b", 64),
		Docs: []RoundDoc{{Path: roundADR, Role: "adr_dir", SHA256: sum, Template: RoundTemplates + "/" + sum, Later: []string{"results"}}},
		PR:   &PR{Number: 9}, Merge: &Merge{By: "runner"}, Left: true}
	if err := stateio.WriteJSONDurable(filepath.Join(f.dir, RoundFile), r); err != nil {
		t.Fatal(err)
	}
	return f
}

// prWith is the head of pull request #5 on origin: a commit on main that
// writes files, pushed as refs/pull/5/head; the worktree stays at main.
// The ledger then holds issue 12, ready with it.
func (f *fixture) prWith(t *testing.T, files map[string]string) string {
	t.Helper()
	gittest.Git(t, f.worktree, "switch", "-q", "-c", "pr-5")
	for p, text := range files {
		write(t, filepath.Join(f.worktree, filepath.FromSlash(p)), text)
		gittest.Git(t, f.worktree, "add", "--", p)
	}
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "#12")
	at := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/pull/5/head")
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	gittest.Git(t, f.worktree, "branch", "-q", "-D", "pr-5")
	f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6},
		Items: []Item{{Issue: 12, Title: "Issue 12", State: StateReady, Child: "child-12", PR: &PR{Number: 5, URL: "https://github.com/o/r/pull/5"}, Head: at}}})
	return at
}

// TestMergeFillsRound: with auto-merge on, a pull request that only fills in
// the part of a document the round marked to be filled in later is merged on
// the round's approval, kept in the run folder, with no other approval; the
// filled-in document is then approved at its new revision, so the issues
// that cite it start (J3b.8). The approval is read from the run folder by a
// new runner, as after the run was stopped and resumed. A pull request that
// changes anything else in a contract document waits for Approve and merge.
func TestMergeFillsRound(t *testing.T) {
	const view = "pr view 5 --repo o/r"
	t.Run("only the marked part", func(t *testing.T) {
		f := mergedRound(t)
		at := f.prWith(t, map[string]string{"src.go": "package src\n", roundADR: adrFilled})
		f.gh.Once(t, view, prView("OPEN", at))
		f.gh.On(t, view, prView("MERGED", at))
		f.gh.On(t, "api --include -X PUT", ok(`{"merged": true}`))
		// A runner of its own, as a resumed run's driver has.
		f.runner = Runner{Env: f.runner.Env, Clock: f.clock, Children: f.children, Power: f.power}
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
			t.Fatalf("merge = %+v %v, %v; want merged on the round's approval", res.Outcome, res.Captures, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateMerged || !slices.Equal(it.Filled, []string{roundADR}) {
			t.Errorf("ledger item = %+v, want merged, having filled in %s", it, roundADR)
		}
		schemas, err := handoff.Content(f.dir)
		if err != nil {
			t.Fatal(err)
		}
		approved, err := contract.ReadApproved(context.Background(), gitx.Repo{Dir: f.worktree}, schemas, contract.ApprovalsDir(f.home, "demo"))
		if err != nil || approved.Record(roundADR, contract.SHA256([]byte(adrFilled))) == "" {
			t.Errorf("approvals = %v, %v; want %s approved at its filled-in revision", approved, err, roundADR)
		}
	})

	for name, tt := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a change outside the marked part":   {map[string]string{roundADR: strings.Replace(adrFilled, "Faster.", "Slower.", 1)}, "outside the parts marked"},
		"a document the round didn't change": {map[string]string{roundADR: adrFilled, "docs/architecture.md": "# Architecture\n"}, "the round did not approve docs/architecture.md"},
	} {
		t.Run(name, func(t *testing.T) {
			f := mergedRound(t)
			at := f.prWith(t, tt.files)
			f.gh.On(t, view, prView("OPEN", at))
			res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "false" {
				t.Fatalf("merge = %+v %v, %v; want ok, not merged", res.Outcome, res.Captures, err)
			}
			it := f.ledger(t).Items[0]
			if it.State != StateWaitingApproval || !strings.Contains(it.Reason, tt.want) || it.Next != "Approve and merge: `prodcaptain run approve-contracts pr=5`" {
				t.Errorf("ledger item = %+v, want waiting for Approve and merge, saying %q", it, tt.want)
			}
			if got := f.merges(t); len(got) > 0 {
				t.Errorf("merges = %q, want none", got)
			}
			if entries, _ := os.ReadDir(contract.ApprovalsDir(f.home, "demo")); len(entries) > 0 {
				t.Errorf("approvals recorded: %d files, want none", len(entries))
			}
		})
	}

	// A check that fails, here the approval's record, can't tell whether the
	// round covers the pull request: it waits for Approve and merge, and the
	// run goes on (J3b.4).
	t.Run("the approval can't be recorded", func(t *testing.T) {
		f := mergedRound(t)
		at := f.prWith(t, map[string]string{roundADR: adrFilled})
		f.gh.On(t, view, prView("OPEN", at))
		// A file where the approvals folder goes.
		write(t, contract.ApprovalsDir(f.home, "demo"), "not a folder\n")
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "false" {
			t.Fatalf("merge = %+v %v, %v; want ok, not merged", res.Outcome, res.Captures, err)
		}
		it := f.ledger(t).Items[0]
		if it.State != StateWaitingApproval || !strings.Contains(it.Reason, "can't be told") || it.Next != "Approve and merge: `prodcaptain run approve-contracts pr=5`" {
			t.Errorf("ledger item = %+v, want waiting for Approve and merge, saying why the round's approval can't be told to cover it", it)
		}
		if got := f.merges(t); len(got) > 0 {
			t.Errorf("merges = %q, want none", got)
		}
	})
}

// TestUndelivered: the issues of a merged round that the run set aside or
// skipped, and, once it ended, those it never picked, are named (J3b.8).
func TestUndelivered(t *testing.T) {
	t.Parallel()
	r := Round{Needed: true, Approved: true, Merge: &Merge{By: "runner"}, Issues: []RoundIssue{{Issue: 1}, {Issue: 2}, {Issue: 3}, {Issue: 4}}}
	led := Ledger{Items: []Item{{Issue: 1, State: StateMerged}, {Issue: 2, State: StateSetAside}, {Issue: 3, State: StateReady}}}
	issues := func(got []RoundIssue) []int {
		var out []int
		for _, i := range got {
			out = append(out, i.Issue)
		}
		return out
	}
	if got := issues(Undelivered(led, r, false)); !slices.Equal(got, []int{2}) {
		t.Errorf("while the run works = %v, want [2]", got)
	}
	if got := issues(Undelivered(led, r, true)); !slices.Equal(got, []int{2, 4}) {
		t.Errorf("once it ended = %v, want [2 4]", got)
	}
	r.Merge = nil
	if got := Undelivered(led, r, true); len(got) != 0 {
		t.Errorf("with the round not merged = %v, want none", got)
	}
}

// mapHas tells whether got holds each key of want with its value.
func mapHas(got, want map[string]string) bool {
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}
