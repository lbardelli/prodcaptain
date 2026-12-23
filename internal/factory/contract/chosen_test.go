package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// onlyManifest is where contract.manifest with.chosen writes run-1's manifest.
var onlyManifest = ".prodcaptain/runs/run-1/" + ChosenFile

// approveJourneys runs approve-contracts' first two steps for the journeys
// document, as the Journeys screen starts it (documents=<journeys>): the
// manifest of that document alone, then the gate since its last approved
// revision. When the gate parks, the park is recorded as the driver does.
func (x fixture) approveJourneys(t *testing.T) (steps.Result, GatePark) {
	t.Helper()
	return x.approveChosen(t, "documents", journeys)
}

// approveChosen is approve-contracts' manifest, with its with values, then
// its gate.
func (x fixture) approveChosen(t *testing.T, with ...string) (steps.Result, GatePark) {
	t.Helper()
	if res := x.run(t, ManifestName, append([]string{"chosen", "true"}, with...)...); res.Outcome.Status != steps.StatusOK || res.Captures["manifest"] != onlyManifest {
		t.Fatalf("contract.manifest chosen %v: %+v; want the manifest at %s", with, res, onlyManifest)
	}
	return x.gateOnly(t)
}

func (x fixture) gateOnly(t *testing.T) (steps.Result, GatePark) {
	t.Helper()
	res := x.run(t, GateName, "manifest", onlyManifest, "since", SinceApproved)
	if res.Outcome.Status != steps.StatusBlocked {
		return res, GatePark{}
	}
	p, ok := res.Output.(GatePark)
	if !ok {
		t.Fatalf("gate.contracts parked with %T, want a GatePark", res.Output)
	}
	var data any
	text, _ := json.Marshal(p)
	if err := json.Unmarshal(text, &data); err != nil {
		t.Fatal(err)
	}
	x.park(t, &model.Park{Kind: model.ParkApproval, Step: "gate", Reason: res.Outcome.Reason, Next: res.Outcome.Next, Data: data})
	return res, p
}

// status is git's view of the worktree: its HEAD and its changes.
func (x fixture) status(t *testing.T) string {
	t.Helper()
	return x.head(t) + "\n" + gittest.Git(t, x.worktree, "status", "--porcelain", "--untracked-files=all")
}

// The journeys document is approved alone (J9.7): in a dirty worktree, the
// manifest lists only that document, with no brief of its own, in the run
// folder git ignores; the gate shows the whole document while no revision of
// it was approved; approving records its sha256 and HEAD and leaves git
// status and HEAD as they were; and the approval satisfies contract.check
// for the journeys document and for no other.
func TestApproveJourneysAlone(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.write(t, arch, "architecture v2, not committed\n")
	x.write(t, "notes.txt", "an untracked file\n")
	before := x.status(t)

	res, p := x.approveJourneys(t)
	says(t, "the journeys alone", res, steps.StatusBlocked, onlyManifest, "prodcaptain approve run-1 --sha256 "+p.ManifestSHA256)
	if len(p.Docs) != 1 || p.Docs[0].Path != journeys || p.Docs[0].Role != "user_journey" || !p.Docs[0].Changed || p.Since != SinceApproved {
		t.Fatalf("park %+v; want the journeys document alone, changed, since its approval", p)
	}
	if p.Docs[0].BaseBlob != "" || !strings.Contains(p.Diff, "--- /dev/null\n+++ b/"+journeys+"\n+"+journeys+" v1\n") || strings.Contains(p.Diff, "architecture") {
		t.Errorf("diff with no approved revision:\n%s\nwant the whole journeys document, and nothing else", p.Diff)
	}
	var m Manifest
	data, err := os.ReadFile(filepath.Join(x.worktree, onlyManifest))
	if err != nil || json.Unmarshal(data, &m) != nil {
		t.Fatalf("the manifest: %v", err)
	}
	if m.Brief.Path != journeys || m.BaseGitSHA != x.head(t) {
		t.Errorf("manifest %+v; want the journeys document as its own brief, based on HEAD", m)
	}

	a, err := x.approve(t, p.ManifestSHA256)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if a.Approval.GitSHA != x.head(t) || a.Approval.Artifact != onlyManifest {
		t.Errorf("approval %+v; want the manifest at HEAD %s", a.Approval, x.head(t))
	}
	if after := x.status(t); after != before {
		t.Errorf("git status and HEAD after approving:\n%s\nwant them as before:\n%s", after, before)
	}
	if res, _ := x.gateOnly(t); res.Outcome.Status != steps.StatusOK {
		t.Errorf("the gate after approving: %+v; want it passed", res.Outcome)
	}

	// contract.check accepts the approval for the journeys document, and not
	// for the architecture the worktree changed.
	approved, err := ReadApproved(t.Context(), gitx.Repo{Dir: x.worktree, Env: x.c.Env}, x.schemas(t), ApprovalsDir(x.home, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	if approved.Record(journeys, x.sha(t, journeys)) == "" {
		t.Errorf("approved %v; want the journeys document at its current sha256", approved)
	}
	for path := range approved {
		if path != journeys {
			t.Errorf("the approval approves %s too; want the journeys document alone", path)
		}
	}
	x.issue(t, journeys)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Errorf("contract.check citing the journeys: %+v; want it passed", res.Outcome)
	}
	x.issue(t, arch)
	says(t, "contract.check citing the architecture", x.run(t, CheckName), steps.StatusBlocked, arch)
}

// Once a revision is approved, the next review shows the diff since it, from
// its blob in git; an approval is refused as stale, and nothing recorded,
// when the document or HEAD changed after the review.
func TestApproveJourneysSinceApproved(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	_, p := x.approveJourneys(t)
	if _, err := x.approve(t, p.ManifestSHA256); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// The journeys change, are committed, and are reviewed again.
	x.write(t, journeys, journeys+" v1\nJ1.2 a new step\n")
	gittest.Git(t, x.worktree, "commit", "-q", "-am", "a new step")
	_, p = x.approveJourneys(t)
	approved := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD~1:"+journeys))
	if len(p.Docs) != 1 || p.Docs[0].BaseBlob != approved {
		t.Fatalf("park docs %+v; want the diff from the approved blob %s", p.Docs, approved)
	}
	for _, s := range []string{"--- a/" + journeys + "\n+++ b/" + journeys + "\n", " " + journeys + " v1\n+J1.2 a new step\n"} {
		if !strings.Contains(p.Diff, s) {
			t.Errorf("diff:\n%s\nwant %q", p.Diff, s)
		}
	}
	records := func() int {
		entries, _ := os.ReadDir(ApprovalsDir(x.home, "demo"))
		return len(entries)
	}
	n := records()

	// The document changed after the review.
	x.write(t, journeys, journeys+" v1\nJ1.2 a new step, edited\n")
	if _, err := x.approve(t, p.ManifestSHA256); !errors.Is(err, ErrStale) {
		t.Errorf("approve after an edit: %v; want ErrStale", err)
	}
	// The gate, run again, opens on the edited revision, still diffed from
	// the approved one.
	_, edited := x.gateOnly(t)
	if len(edited.Docs) != 1 {
		t.Fatalf("park docs after the edit %+v; want the journeys document", edited.Docs)
	}
	if d := edited.Docs[0]; d.SHA256 != x.sha(t, journeys) || !d.Changed || d.BaseBlob != approved {
		t.Errorf("park doc after the edit: sha256 %s, changed %t, base %s; want %s, true, the approved blob %s", d.SHA256, d.Changed, d.BaseBlob, x.sha(t, journeys), approved)
	}
	if !strings.Contains(edited.Diff, " "+journeys+" v1\n+J1.2 a new step, edited\n") || edited.ManifestSHA256 == p.ManifestSHA256 {
		t.Errorf("gate after the edit: manifest %s, diff:\n%s\nwant a new manifest sha256, and the edit diffed from the approved revision", edited.ManifestSHA256, edited.Diff)
	}
	gittest.Git(t, x.worktree, "checkout", "-q", "--", journeys)
	// HEAD moved after the review.
	x.write(t, "other.txt", "other\n")
	gittest.Git(t, x.worktree, "add", "other.txt")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "other")
	if _, err := x.approve(t, p.ManifestSHA256); !errors.Is(err, ErrStale) {
		t.Errorf("approve after HEAD moved: %v; want ErrStale", err)
	}
	if got := records(); got != n {
		t.Errorf("%d approval files after the refusals; want %d: nothing recorded", got, n)
	}
}

// paths are the paths of a gate's documents, in order.
func paths(p GatePark) []string {
	var out []string
	for _, d := range p.Docs {
		out = append(out, d.Path)
	}
	return out
}

// approvedPaths are the documents the project's approvals approve at their
// current revision.
func (x fixture) approvedPaths(t *testing.T) []string {
	t.Helper()
	approved, err := ReadApproved(t.Context(), gitx.Repo{Dir: x.worktree, Env: x.c.Env}, x.schemas(t), ApprovalsDir(x.home, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range []string{arch, journeys, adr} {
		if approved.Record(p, x.sha(t, p)) != "" {
			out = append(out, p)
		}
	}
	return out
}

// J11.2: an existing ADR that never changed since the base branch, and was
// never approved, can be approved on its own, and so can several documents;
// with no documents named, every document that needs approval is listed.
// Each approval records the documents' sha256 and HEAD, and contract.check
// then accepts exactly those.
func TestApproveChosenDocuments(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	if out := gittest.Git(t, x.worktree, "diff", "--name-only", "origin/main", "--", adr); out != "" {
		t.Fatalf("the fixture's ADR differs from the base branch: %s", out)
	}
	res, p := x.approveChosen(t, "documents", adr)
	says(t, "an unchanged ADR", res, steps.StatusBlocked, "prodcaptain approve run-1 --sha256 "+p.ManifestSHA256)
	if len(p.Docs) != 1 || p.Docs[0].Path != adr || p.Docs[0].Role != "adr_dir" || !p.Docs[0].Changed {
		t.Fatalf("park docs %+v; want the ADR alone, as adr_dir, never approved", p.Docs)
	}
	if !strings.Contains(p.Diff, "+++ b/"+adr+"\n+"+adr+" v1\n") {
		t.Errorf("diff:\n%s\nwant the whole ADR", p.Diff)
	}
	if _, err := x.approve(t, p.ManifestSHA256); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if got := x.approvedPaths(t); !slices.Equal(got, []string{adr}) {
		t.Errorf("approved %v; want the ADR alone", got)
	}
	x.issue(t, adr)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Errorf("contract.check citing the ADR: %+v; want it passed", res.Outcome)
	}
	x.issue(t, adr, arch)
	says(t, "contract.check citing the architecture too", x.run(t, CheckName), steps.StatusBlocked, arch)

	// With no documents named: every one that needs approval, the ADR,
	// approved now, aside.
	y := setup(t, false)
	_, p = y.approveChosen(t)
	if got := paths(p); !slices.Equal(got, []string{arch, journeys, adr}) {
		t.Errorf("with no documents named, the gate lists %v; want every one that needs approval", got)
	}
	// Several documents, named.
	z := setup(t, false)
	_, p = z.approveChosen(t, "documents", arch+", "+journeys+","+arch)
	if got := paths(p); !slices.Equal(got, []string{arch, journeys}) {
		t.Errorf("documents=%s,%s lists %v; want each once, in order", arch, journeys, got)
	}
	if _, err := z.approve(t, p.ManifestSHA256); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if got := z.approvedPaths(t); !slices.Equal(got, []string{arch, journeys}) {
		t.Errorf("approved %v; want the two documents", got)
	}
	// Now only the ADR needs approval.
	if res := z.run(t, ManifestName, "chosen", "true"); res.Captures["documents"] != adr {
		t.Errorf("with no documents named after approving two: %+v; want the ADR alone", res)
	}
}

// approve-contracts approves only the project's contract documents, and
// only for an active project; it refuses to list nothing.
func TestApproveChosenRefusals(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.write(t, "README.md", "readme\n")
	for _, c := range []struct {
		with []string
		says string
	}{
		{[]string{"documents", "README.md"}, "README.md is not one of the project's contract documents"},
		{[]string{"documents", "../outside.md"}, "is not one of the project's contract documents"},
		{[]string{"documents", "docs/adr/ADR-009-missing.md"}, "there is no docs/adr/ADR-009-missing.md"},
		{[]string{"for", "run-9"}, "name a run of this project"},
	} {
		says(t, strings.Join(c.with, "="), x.run(t, ManifestName, append([]string{"chosen", "true"}, c.with...)...), steps.StatusFailed, c.says)
	}
	// run-1 itself is not blocked on approvals.
	says(t, "for a run not blocked", x.run(t, ManifestName, "chosen", "true", "for", "run-1"), steps.StatusFailed, "not blocked on contract approvals")

	_, p := x.approveChosen(t)
	if _, err := x.approve(t, p.ManifestSHA256); err != nil {
		t.Fatal(err)
	}
	says(t, "nothing to approve", x.run(t, ManifestName, "chosen", "true"), steps.StatusFailed, "every contract document is approved at its current revision")

	y := setup(t, false)
	file := filepath.Join(y.home, "projects", "demo.json")
	data, _ := os.ReadFile(file)
	writeFile(t, file, strings.Replace(string(data), `"version": 1,`, `"version": 1, "lifecycle": "inception",`, 1))
	says(t, "during setup", y.run(t, ManifestName, "chosen", "true", "documents", journeys), steps.StatusFailed, "the setup's contracts gate approves")
}

// other is a second run of the project, id, of workflow, in the same home.
func (x fixture) other(t *testing.T, id, workflow string) fixture {
	t.Helper()
	y := x
	y.runDir = filepath.Join(x.home, "runs", "demo", id)
	run, _ := json.Marshal(runs.Run{ID: id, Workflow: workflow, Project: "demo", Worktree: x.worktree})
	writeFile(t, filepath.Join(y.runDir, runs.RunFile), string(run))
	for _, name := range []string{"approval", "contract-manifest"} {
		data, err := os.ReadFile(filepath.Join(x.runDir, stateio.SnapshotDir, "schemas", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(y.runDir, stateio.SnapshotDir, "schemas", name+".json"), string(data))
	}
	return y
}

// J11.3: contract.check records the documents an approval would resolve as
// data in the park, apart from the other blockers, and its next action is
// the command that approves them and continues the run. approve-contracts
// for=<run> lists exactly those documents, and contract.continue says when
// the run no longer needs it.
func TestApproveForBlockedRun(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.write(t, "docs/plans/f.brief.md", "a design run's brief\n")
	x.issue(t, adr, "docs/plans/f.brief.md")
	res := x.run(t, CheckName)
	says(t, "an unapproved ADR and plan", res, steps.StatusBlocked, "`prodcaptain run approve-contracts for=run-1`", "which then continues this run",
		"approve the current revision of docs/plans/f.brief.md at the contracts gate of a design run", "then `prodcaptain resume run-1`")
	out := res.Output.(*CheckOutput)
	if !slices.Equal(out.Approve, []string{adr}) {
		t.Fatalf("approve %v; want the ADR alone: the plan is not a contract document", out.Approve)
	}
	if got := x.checkFile(t).Approve; !slices.Equal(got, []string{adr}) {
		t.Errorf("contract.json approve %v; want the ADR", got)
	}
	// Only approvable blockers: the next action is the command alone, with
	// no resume, as the run continues on its own.
	x.issue(t, adr, arch)
	res = x.run(t, CheckName)
	if res.Outcome.Next != ApproveNext("run-1") || strings.Count(res.Outcome.Next, "approve-contracts") != 1 {
		t.Errorf("next %q; want %q once", res.Outcome.Next, ApproveNext("run-1"))
	}
	var data any
	text, _ := json.Marshal(res.Output)
	_ = json.Unmarshal(text, &data)
	park := &model.Park{Kind: model.ParkBlocked, Step: "contract", Reason: res.Outcome.Reason, Next: res.Outcome.Next, Data: data}
	if got := Approvable(park); !slices.Equal(got, []string{adr, arch}) {
		t.Fatalf("Approvable(park) = %v; want the ADR and the architecture", got)
	}
	x.park(t, park)

	y := x.other(t, "run-2", ApproveWorkflow)
	m := y.run(t, ManifestName, "chosen", "true", "for", "run-1")
	if m.Outcome.Status != steps.StatusOK || m.Captures["documents"] != adr+","+arch {
		t.Fatalf("manifest for=run-1: %+v; want the ADR and the architecture", m)
	}
	says(t, "documents and for", y.run(t, ManifestName, "chosen", "true", "for", "run-1", "documents", adr), steps.StatusFailed)

	// Approved since at another gate, a document leaves the manifest for
	// run-1; with none left, for=run-1 is refused, with Resume next (J11.3).
	for i, doc := range []string{adr, arch} {
		z := x.other(t, fmt.Sprintf("run-%d", 3+i), ApproveWorkflow)
		m := z.run(t, ManifestName, "chosen", "true", "documents", doc)
		g := z.run(t, GateName, "manifest", m.Captures["manifest"], "since", SinceApproved)
		p, ok := g.Output.(GatePark)
		if !ok {
			t.Fatalf("the gate for %s alone: %+v", doc, g)
		}
		z.park(t, &model.Park{Kind: model.ParkApproval, Step: "gate", Data: p})
		if _, err := z.approve(t, p.ManifestSHA256); err != nil {
			t.Fatalf("approve %s alone: %v", doc, err)
		}
		if m := y.run(t, ManifestName, "chosen", "true", "for", "run-1"); i == 0 && (m.Outcome.Status != steps.StatusOK || m.Captures["documents"] != arch) {
			t.Errorf("manifest for=run-1 with the ADR approved: %+v; want the architecture alone", m)
		}
	}
	says(t, "for=run-1 once its documents are approved", y.run(t, ManifestName, "chosen", "true", "for", "run-1"), steps.StatusFailed,
		"approved at their current revision", "`prodcaptain resume run-1`")

	// contract.continue with no run, and for a run no longer blocked on
	// approvals, does nothing and says so.
	c := y.run(t, ContinueName)
	if c.Outcome.Status != steps.StatusOK || c.Captures["continued"] != "false" {
		t.Errorf("continue with no run: %+v", c)
	}
	x.park(t, &model.Park{Kind: model.ParkApproval, Step: "gate"})
	c = y.run(t, ContinueName, "for", "run-1")
	got, ok, err := ReadContinued(y.runDir)
	if c.Outcome.Status != steps.StatusOK || err != nil || !ok || got.Continued || !strings.Contains(got.Line, "no longer blocked on contract approvals") {
		t.Errorf("continue for a run not blocked: %+v, %+v %v %v", c.Outcome, got, ok, err)
	}
}

// An approval from approve-contracts is bound to what its gate showed, as
// at every contracts gate (P24): the ADR edited since, or HEAD moved, it is
// refused and nothing is recorded.
func TestApproveChosenStale(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	_, p := x.approveChosen(t, "documents", adr)
	x.write(t, adr, "edited\n")
	if _, err := x.approve(t, p.ManifestSHA256); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), adr) {
		t.Errorf("approve after %s changed: %v; want ErrStale naming it", adr, err)
	}
	x.write(t, adr, adr+" v1\n")
	x.write(t, "other.txt", "x\n")
	gittest.Git(t, x.worktree, "add", "other.txt")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "moved")
	if _, err := x.approve(t, p.ManifestSHA256); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), "HEAD") {
		t.Errorf("approve after HEAD moved: %v; want ErrStale naming HEAD", err)
	}
	if records, _ := filepath.Glob(filepath.Join(ApprovalsDir(x.home, "demo"), "*")); len(records) != 0 {
		t.Errorf("refused approvals recorded %v; want nothing", records)
	}
}
