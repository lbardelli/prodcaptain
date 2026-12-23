package contract

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/steps"
)

// onlyManifest is where contract.manifest with.only writes run-1's manifest.
var onlyManifest = ".prodcaptain/runs/run-1/" + OnlyFile

// approveJourneys runs approve-journeys' two steps, as its workflow gives
// them: the manifest of the journeys document alone, then the gate since its
// last approved revision. When the gate parks, the park is recorded as the
// driver does.
func (x fixture) approveJourneys(t *testing.T) (steps.Result, GatePark) {
	t.Helper()
	if res := x.run(t, ManifestName, "only", "user_journey"); res.Outcome.Status != steps.StatusOK || res.Captures["manifest"] != onlyManifest {
		t.Fatalf("contract.manifest only=user_journey: %+v; want the manifest at %s", res, onlyManifest)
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
