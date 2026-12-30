package contract

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

const (
	manifestPath = "docs/plans/f.contracts.json"
	briefPath    = "docs/plans/f.brief.md"
)

// design leaves what a design run leaves before its gate: the architecture
// edited, a brief, and the manifest contract.manifest wrote.
func (x fixture) design(t *testing.T) {
	t.Helper()
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, arch, "architecture v2\n")
	x.write(t, briefPath, "brief\n")
	if res := x.run(t, ManifestName, "base_git_sha", base, "brief", briefPath); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("contract.manifest: %+v", res)
	}
}

func (x fixture) head(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
}

// gate runs gate.contracts and, when it parks, records the park as the
// driver does, with its data as the run's state.json gives it back.
func (x fixture) gate(t *testing.T) (steps.Result, GatePark) {
	t.Helper()
	return x.gateAt(t, manifestPath)
}

// gateAt is gate on the manifest at manifest, a worktree path.
func (x fixture) gateAt(t *testing.T, manifest string) (steps.Result, GatePark) {
	t.Helper()
	res := x.run(t, GateName, "manifest", manifest)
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

// park records the park p as the driver does: the run is at its step.
func (x fixture) park(t *testing.T, p *model.Park) {
	t.Helper()
	if err := stateio.UpdateLifecycle(x.runDir, func(l *model.Lifecycle) { l.Status, l.Park = model.StatusParked, p }); err != nil {
		t.Fatal(err)
	}
	state, err := stateio.ReadState(filepath.Join(x.runDir, runs.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	state.CurrentStep = model.CurrentStep{StepID: p.Step}
	if err := stateio.WriteState(&state, x.runDir); err != nil {
		t.Fatal(err)
	}
}

func (x fixture) approve(t *testing.T, sum string) (ApproveResult, error) {
	t.Helper()
	return x.c.Approve(context.Background(), x.runDir, sum)
}

// gate.contracts parks the run as approval{manifest, manifest_sha256,
// git_sha}, with the diff of the changed documents, unless an approval of
// that manifest at its sha256 and HEAD exists: the run's own, or the
// project's record, which is then copied to the run (architecture, Human input).
func TestGateParksWithoutApproval(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.design(t)
	res, p := x.gate(t)
	says(t, "no approval", res, steps.StatusBlocked, manifestPath, "prodcaptain approve run-1 --sha256 "+p.ManifestSHA256)
	if res.Outcome.ParkKind != steps.ParkApproval {
		t.Errorf("the gate parks as %q, want %q", res.Outcome.ParkKind, steps.ParkApproval)
	}
	if p.Gate != Gate || p.Manifest != manifestPath || p.ManifestSHA256 != x.sha(t, manifestPath) || p.GitSHA != x.head(t) {
		t.Errorf("park %+v; want the manifest %s at its sha256 and HEAD %s", p, manifestPath, x.head(t))
	}
	if !strings.Contains(p.Diff, "+architecture v2") || !strings.Contains(p.Diff, "-"+arch+" v1") || strings.Contains(p.Diff, journeys) {
		t.Errorf("park diff:\n%s\nwant the architecture's change, and nothing of the unchanged journeys", p.Diff)
	}
	docs := map[string]bool{}
	for _, d := range p.Docs {
		docs[d.Path] = d.Changed
	}
	if len(docs) != 2 || !docs[arch] || docs[journeys] {
		t.Errorf("park docs %+v; want the architecture changed and the journeys not", p.Docs)
	}

	// The project's record of the same manifest, made at another HEAD,
	// matches nothing.
	sum := p.ManifestSHA256
	other := Approval{Gate: Gate, Artifact: manifestPath, SHA256: sum, GitBlob: strings.Repeat("0", 40), GitSHA: strings.Repeat("1", 40),
		Decision: "approve", DecidedAt: "2026-12-17T00:00:00Z", Global: true}
	record := filepath.Join(ApprovalsDir(x.home, "demo"), sum+"."+Gate+".json")
	if err := writeApproval(record, other); err != nil {
		t.Fatal(err)
	}
	if res, _ := x.gate(t); res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("an approval at another HEAD: %+v; want the gate to park", res.Outcome)
	}
	// At this HEAD it is reused, and the run gets its own copy.
	other.GitSHA = x.head(t)
	if err := writeApproval(record, other); err != nil {
		t.Fatal(err)
	}
	res, _ = x.gate(t)
	if res.Outcome.Status != steps.StatusOK || res.Captures["sha256"] != sum || res.Captures["git_sha"] != x.head(t) {
		t.Fatalf("the project's approval at this HEAD: %+v; want the gate passed", res)
	}
	if a, err := readApproval(x.schemas(t), filepath.Join(x.runDir, RunApproval)); err != nil || a.SHA256 != sum {
		t.Errorf("the run's approval: %+v, %v; want the project's record copied", a, err)
	}
}

// schemas are the run's schemas, as the built-ins read them.
func (x fixture) schemas(t *testing.T) fs.FS {
	t.Helper()
	schemas, err := handoff.Content(x.runDir)
	if err != nil {
		t.Fatal(err)
	}
	return schemas
}

// prodcaptain approve binds the approval to what the gate showed: the run must
// wait at the gate, the sha256 must be the manifest's as the gate showed it
// and as it is now, every document the manifest lists must still have its
// sha256, and HEAD must be the gate's. The approval then names each document
// through the manifest, and the gate passes on it.
func TestApproveChecksShaAndHead(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.design(t)
	if _, err := x.approve(t, x.sha(t, manifestPath)); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("approve before the gate opened: %v; want ErrNotWaiting", err)
	}
	_, p := x.gate(t)
	sum := p.ManifestSHA256
	if _, err := x.approve(t, "approve"); err == nil || errors.Is(err, ErrStale) {
		t.Errorf("approve with no sha256: %v; want it refused as invalid", err)
	}
	if _, err := x.approve(t, strings.Repeat("a", 64)); !errors.Is(err, ErrStale) {
		t.Errorf("approve of another sha256: %v; want ErrStale", err)
	}
	// A document edited since the gate opened.
	x.write(t, journeys, "journeys v2\n")
	if _, err := x.approve(t, sum); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), journeys) {
		t.Errorf("approve after %s changed: %v; want ErrStale naming it", journeys, err)
	}
	x.write(t, journeys, journeys+" v1\n")
	// HEAD moved since the gate opened.
	x.write(t, "other.txt", "x\n")
	gittest.Git(t, x.worktree, "add", "other.txt")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "moved")
	if _, err := x.approve(t, sum); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), "HEAD") {
		t.Errorf("approve after HEAD moved: %v; want ErrStale naming HEAD", err)
	}
	gittest.Git(t, x.worktree, "reset", "-q", "--soft", "HEAD~1")
	for _, path := range []string{filepath.Join(x.runDir, RunApproval), filepath.Join(ApprovalsDir(x.home, "demo"), sum+"."+Gate+".json")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused approve wrote %s (%v)", path, err)
		}
	}

	got, err := x.approve(t, sum)
	if err != nil {
		t.Fatalf("approve of what the gate shows: %v", err)
	}
	a := got.Approval
	if a.Gate != Gate || a.Artifact != manifestPath || a.SHA256 != sum || a.GitSHA != p.GitSHA || a.Decision != "approve" || a.RunID == nil || *a.RunID != "run-1" || got.Already {
		t.Errorf("approval %+v; want the contracts gate's of %s at %s and HEAD %s, by run-1", got, manifestPath, sum, p.GitSHA)
	}
	// The project's record approves each document at its sha256, for the
	// contract check of later runs.
	approved, err := ReadApproved(context.Background(), gitx.Repo{Dir: x.worktree, Env: x.c.Env}, x.schemas(t), ApprovalsDir(x.home, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{arch, journeys, briefPath} {
		if approved.Record(path, x.sha(t, path)) == "" {
			t.Errorf("the approval does not approve %s at its sha256", path)
		}
	}
	res, _ := x.gate(t)
	if res.Outcome.Status != steps.StatusOK || res.Captures["sha256"] != sum {
		t.Fatalf("the gate after approve: %+v; want it passed", res)
	}

	// A second approve, once the run moved on, changes nothing; another
	// sha256 is refused.
	x.park(t, &model.Park{Kind: model.ParkBlocked, Step: "later", Reason: "later"})
	if again, err := x.approve(t, sum); err != nil || !again.Already {
		t.Errorf("a second approve: %+v, %v; want a no-op", again, err)
	}
	if _, err := x.approve(t, strings.Repeat("a", 64)); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("approve of another sha256 past the gate: %v; want ErrNotWaiting", err)
	}
}

// An edit made after approval gives the manifest a new sha256, so the gate
// opens again on resume, for the edited revision.
func TestEditReopensGate(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.design(t)
	_, p := x.gate(t)
	if _, err := x.approve(t, p.ManifestSHA256); err != nil {
		t.Fatal(err)
	}
	if res, _ := x.gate(t); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("the gate after approve: %+v", res.Outcome)
	}
	for _, path := range []string{journeys, briefPath} {
		x.write(t, path, path+" edited after approval\n")
		res, again := x.gate(t)
		if res.Outcome.Status != steps.StatusBlocked || again.ManifestSHA256 == p.ManifestSHA256 || again.ManifestSHA256 != x.sha(t, manifestPath) {
			t.Fatalf("after %s was edited: %+v, park %+v; want the gate open again on a new manifest sha256", path, res.Outcome, again)
		}
		var m Manifest
		data, _ := os.ReadFile(filepath.Join(x.worktree, manifestPath))
		copied, _ := os.ReadFile(filepath.Join(x.runDir, ManifestFile))
		if err := json.Unmarshal(data, &m); err != nil || string(copied) != string(data) {
			t.Fatalf("the manifest %s, %v; want it rewritten, with the run's copy", data, err)
		}
		listed := m.Brief.SHA256
		if i := slices.IndexFunc(m.Docs, func(d ManifestDoc) bool { return d.Path == path }); i >= 0 {
			listed = m.Docs[i].SHA256
			if !m.Docs[i].Changed {
				t.Errorf("%s is listed unchanged, but it differs from the base", path)
			}
		}
		if listed != x.sha(t, path) {
			t.Errorf("the manifest lists %s at %s, want its edited sha256", path, listed)
		}
		// The new revision is approved in its turn.
		if _, err := x.approve(t, again.ManifestSHA256); err != nil {
			t.Fatalf("approve of the edited revision: %v", err)
		}
		p = again
	}
	// A listed document that is gone can't be approved.
	if err := os.Remove(filepath.Join(x.worktree, journeys)); err != nil {
		t.Fatal(err)
	}
	says(t, "a listed document gone", x.run(t, GateName, "manifest", manifestPath), steps.StatusFailed, journeys, "restore")
}

// There is no Reject (architecture, Human input): a run at the contracts gate
// allows approve, resume, stop and abandon, and Stop leaves the gate open;
// the gate names only approve, and an approval is only ever an approve.
func TestNoRejectAction(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.design(t)
	res, p := x.gate(t)
	info, err := runs.Status(x.runDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{runs.ActionApprove, runs.ActionResume, runs.ActionStop, runs.ActionAbandon}
	if info.Status != string(model.ParkApproval) || !slices.Equal(info.Actions, want) {
		t.Errorf("a run at the gate is %s and allows %v; want approval, allowing %v", info.Status, info.Actions, want)
	}
	for _, s := range append(slices.Clone(info.Actions), res.Outcome.Reason, res.Outcome.Next) {
		if strings.Contains(strings.ToLower(s), "reject") {
			t.Errorf("the gate offers a rejection: %q", s)
		}
	}
	// Stop leaves the gate open: a stopped run resumes onto the same gate.
	stopped, err := runs.Stop(x.runDir)
	if err != nil || stopped.Park == nil || stopped.Park.Kind != model.ParkApproval || slices.Contains(stopped.Actions, "reject") {
		t.Fatalf("stop at the gate: %+v, %v; want the run stopped with the gate's park kept", stopped, err)
	}
	if res, _ := x.gate(t); res.Outcome.Status != steps.StatusBlocked {
		t.Errorf("the gate after a stop: %+v; want it open still", res.Outcome)
	}
	got, err := x.approve(t, p.ManifestSHA256)
	if err != nil || got.Approval.Decision != "approve" {
		t.Errorf("approve: %+v, %v; want an approve decision", got, err)
	}
}
