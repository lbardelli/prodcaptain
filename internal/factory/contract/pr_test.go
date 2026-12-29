package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// prFixture is a project whose pull request #7, on origin, changes the files
// its commit wrote, with a recording gh that shows it open at its head.
type prFixture struct {
	fixture
	gh         *ghtest.Stub
	head       string
	manifestAt string
}

func setupPR(t *testing.T, files map[string]string, deleted ...string) *prFixture {
	t.Helper()
	x := &prFixture{fixture: setup(t, false), gh: ghtest.New(t)}
	x.c.Env = append(x.c.Env, x.gh.Env())
	x.head = x.pushPR(t, files, deleted...)
	x.view(t, "OPEN", x.head)
	return x
}

// pushPR commits files and deletes deleted on a branch of main, pushes the
// commit as refs/pull/7/head, and returns it; the worktree stays at main.
func (x *prFixture) pushPR(t *testing.T, files map[string]string, deleted ...string) string {
	t.Helper()
	parent := "main"
	if x.head != "" {
		parent = x.head
	}
	gittest.Git(t, x.worktree, "switch", "-q", "--detach", parent)
	for path, text := range files {
		x.write(t, path, text)
		gittest.Git(t, x.worktree, "add", "--", path)
	}
	for _, path := range deleted {
		gittest.Git(t, x.worktree, "rm", "-q", "--", path)
	}
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "pr")
	at := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, x.worktree, "push", "-q", "-f", "origin", "HEAD:refs/pull/7/head")
	gittest.Git(t, x.worktree, "switch", "-q", "main")
	return at
}

// view makes gh show pull request #7 in state at head, before any earlier
// reply.
func (x *prFixture) view(t *testing.T, state, head string) {
	t.Helper()
	merge := "null"
	if state == "MERGED" {
		merge = `{"oid": "cccccccccccccccccccccccccccccccccccccccc"}`
	}
	x.gh.Once(t, "pr view 7 --repo o/r", ghtest.Reply{Stdout: fmt.Sprintf(`{"number": 7, "url": "https://github.com/o/r/pull/7", "state": %q, "headRefOid": %q, "baseRefName": "main", "isCrossRepository": false, "mergeCommit": %s}`, state, head, merge)})
}

// views makes gh show pull request #7 in state at head for the next n
// reads, after the replies added before.
func (x *prFixture) views(t *testing.T, n int, state, head string) {
	t.Helper()
	for range n {
		x.view(t, state, head)
	}
}

func (x *prFixture) manifest(t *testing.T) steps.Result {
	t.Helper()
	res := x.run(t, ManifestName, "chosen", "true", "pr", "7", "ready_head", x.head)
	if m := res.Captures["manifest"]; m != "" {
		x.manifestAt = m
	}
	return res
}

// gate is gate.contracts on the manifest contract.manifest wrote for #7.
func (x *prFixture) gate(t *testing.T) (steps.Result, GatePark) {
	t.Helper()
	return x.gateAt(t, x.manifestAt)
}

// J3b.7: Approve and merge's manifest lists each contract document the pull
// request adds or changes, as the merge would leave it on the base branch,
// computed in git without touching the worktree; a deleted one is recorded
// as deleted; its other files are not listed.
func TestManifestOfPR(t *testing.T) {
	t.Parallel()
	x := setupPR(t, map[string]string{arch: "architecture by #7\n", "docs/adr/ADR-009.md": "new ADR\n", "src.go": "code\n"}, journeys)
	before := gittest.Git(t, x.worktree, "status", "--porcelain")
	res := x.manifest(t)
	if res.Outcome.Status != steps.StatusOK || res.Captures["head"] != x.head {
		t.Fatalf("manifest: %+v; want ok at the pull request's head", res)
	}
	data, err := os.ReadFile(filepath.Join(x.runDir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range m.Docs {
		got[d.Path] = d.SHA256
	}
	want := map[string]string{arch: SHA256([]byte("architecture by #7\n")), "docs/adr/ADR-009.md": SHA256([]byte("new ADR\n"))}
	if len(got) != len(want) || got[arch] != want[arch] || got["docs/adr/ADR-009.md"] != want["docs/adr/ADR-009.md"] {
		t.Errorf("manifest docs = %v, want %v", got, want)
	}
	rev, ok, err := ReadPRReview(x.runDir)
	if err != nil || !ok || rev.PR != 7 || rev.Head != x.head || rev.ReadyHead != x.head || !slices.Equal(rev.Deleted, []string{journeys}) {
		t.Errorf("review = %+v, %v; want #7 at its head, deleting %s", rev, err, journeys)
	}
	if after := gittest.Git(t, x.worktree, "status", "--porcelain"); after != before || x.sha(t, arch) != SHA256([]byte(arch+" v1\n")) {
		t.Errorf("the worktree changed: status %q, %s at %s", after, arch, x.sha(t, arch))
	}
}

// J3b.7 end to end in the package: the gate opens with the pull request's
// contract changes and its head; Approve records each document's sha256 as
// the merge leaves it, bound to that head; contract.merge merges at that
// head, once. A later run's check finds the documents approved on the base
// branch. A head that moved, or a merge result that changed, before the
// approval is refused, and the gate shows the new changes.
func TestApproveAndMerge(t *testing.T) {
	t.Parallel()
	x := setupPR(t, map[string]string{arch: "architecture by #7\n"})
	if res := x.manifest(t); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("manifest: %+v", res)
	}
	x.view(t, "OPEN", x.head)
	res, p := x.gate(t)
	if res.Outcome.Status != steps.StatusBlocked || p.GitSHA != x.head || p.PR == nil || p.PR.Head != x.head || !strings.Contains(p.Diff, "+architecture by #7") {
		t.Fatalf("gate: %+v %+v; want it parked at #7's head, with its diff", res.Outcome, p)
	}

	// The head moved before the approval: refused, and nothing recorded.
	moved := x.pushPR(t, map[string]string{arch: "architecture by #7, again\n"})
	x.view(t, "OPEN", moved)
	if _, err := x.approve(t, p.ManifestSHA256); !errors.Is(err, ErrStale) {
		t.Fatalf("approve after the head moved: %v; want ErrStale", err)
	}
	if _, err := os.Stat(filepath.Join(x.runDir, RunApproval)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused approve wrote the run's approval (%v)", err)
	}
	// The gate again shows the new changes, at the new head: one read for
	// it, one for the approval, one for the gate after it.
	x.head = moved
	x.views(t, 3, "OPEN", moved)
	_, p = x.gate(t)
	if p.GitSHA != moved || !strings.Contains(p.Diff, "+architecture by #7, again") || p.PR == nil || len(p.PR.Since) != 1 {
		t.Fatalf("gate again: %+v; want the new head, its diff, and the commit added since readiness", p)
	}

	got, err := x.approve(t, p.ManifestSHA256)
	if err != nil || got.Approval.GitSHA != moved {
		t.Fatalf("approve: %+v, %v; want it bound to the head %s", got.Approval, err, moved)
	}
	if res, _ := x.gate(t); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("the gate after approve: %+v; want it passed", res.Outcome)
	}

	x.gh.On(t, "api --include -X PUT", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"merged": true}`})
	x.views(t, 2, "OPEN", moved) // contract.merge's read, and the merge result's
	x.views(t, 2, "MERGED", moved)
	for range 2 { // the second is a resume: it merges nothing again
		if res := x.run(t, MergeName); res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
			t.Fatalf("contract.merge: %+v; want merged", res)
		}
	}
	var merges []string
	for _, c := range x.gh.Calls(t) {
		if call := strings.Join(c.Args, " "); strings.Contains(call, "/merge") {
			merges = append(merges, call)
		}
	}
	if want := []string{"api --include -X PUT repos/o/r/pulls/7/merge -f sha=" + moved + " -f merge_method=merge"}; !slices.Equal(merges, want) {
		t.Errorf("merges = %q, want %q", merges, want)
	}
	// The record the app reads to know Approve and merge merged it.
	if m, ok, err := ReadMerged(x.runDir); err != nil || !ok || m.PR != 7 || m.Head != moved {
		t.Errorf("merged record = %+v, %v, %v; want #7 at %s", m, ok, err, moved)
	}

	// Once merged, the base branch's architecture is approved at its sha256.
	approved, err := ReadApproved(context.Background(), gitx.Repo{Dir: x.worktree, Env: x.c.Env}, x.schemas(t), ApprovalsDir(x.home, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	if approved.Record(arch, SHA256([]byte("architecture by #7, again\n"))) == "" {
		t.Errorf("the approval does not approve %s as the merge leaves it", arch)
	}
}

// J3b.7: a head that moved after the approval is not merged; a merge GitHub
// refuses keeps the approval, for a resume to try again.
func TestContractMergeRefusals(t *testing.T) {
	t.Parallel()
	x := setupPR(t, map[string]string{arch: "architecture by #7\n"})
	if res := x.manifest(t); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("manifest: %+v", res)
	}
	x.views(t, 2, "OPEN", x.head) // the gate, the approval
	_, p := x.gate(t)
	if _, err := x.approve(t, p.ManifestSHA256); err != nil {
		t.Fatal(err)
	}

	x.view(t, "OPEN", strings.Repeat("e", 40))
	says(t, "a head that moved after the approval", x.run(t, MergeName), steps.StatusFailed, "after its contract changes were approved", "pr=7")

	x.gh.Once(t, "api --include -X PUT", ghtest.Reply{Header: ghtest.Head("405 Method Not Allowed"), Code: 1, Stderr: "gh: Pull Request is not mergeable (HTTP 405)"})
	x.views(t, 3, "OPEN", x.head)
	says(t, "GitHub refuses", x.run(t, MergeName), steps.StatusFailed, "was not merged", "stay approved", "prodcaptain resume run-1")
	if _, err := os.Stat(filepath.Join(x.runDir, RunApproval)); err != nil {
		t.Errorf("the approval is gone after GitHub refused the merge: %v", err)
	}

	// The base branch moved after the approval, and the merge would now
	// leave the documents otherwise: nothing is merged.
	x.write(t, arch, "architecture on main\n")
	gittest.Git(t, x.worktree, "commit", "-q", "-am", "main moved")
	gittest.Git(t, x.worktree, "push", "-q", "origin", "main")
	x.views(t, 2, "OPEN", x.head)
	says(t, "the base moved after the approval", x.run(t, MergeName), steps.StatusFailed, "the base branch moved after", "pr=7")
	for _, c := range x.gh.Calls(t) {
		if call := strings.Join(c.Args, " "); strings.Contains(call, "/merge") && !strings.Contains(strings.Join(c.Args, " "), "sha="+x.head) {
			t.Errorf("a merge at another head: %s", call)
		}
	}
	if n := strings.Count(fmt.Sprint(x.gh.Calls(t)), "/merge"); n != 1 {
		t.Errorf("%d merges requested, want only the one GitHub refused", n)
	}
}

// R4-1 (ADR-020, J3b.4): an issue waits for approval when the milestone run
// couldn't list its pull request's files. When the merge turns out to change
// no contract document, Approve and merge has nothing to approve: it writes
// no manifest, so the workflow skips the gate, and contract.merge merges the
// pull request at the head its readiness approved, once, and records it. A
// head that moved since is not merged.
func TestMergeWithNothingToApprove(t *testing.T) {
	t.Parallel()
	x := setupPR(t, map[string]string{"src.go": "code\n"})
	res := x.manifest(t)
	if res.Outcome.Status != steps.StatusOK || res.Captures["manifest"] != "" || res.Captures["head"] != x.head {
		t.Fatalf("manifest = %+v; want ok, with no manifest to approve", res)
	}
	if rev, ok, err := ReadPRReview(x.runDir); err != nil || !ok || rev.ReadyHead != x.head || !rev.changesNone() {
		t.Fatalf("review = %+v, %v, %v; want #7 at its ready head, changing no contract document", rev, ok, err)
	}
	if _, err := os.Stat(filepath.Join(x.runDir, ManifestFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a manifest was written (%v); want none", err)
	}

	// A head that moved since readiness: nothing is merged.
	x.view(t, "OPEN", strings.Repeat("e", 40))
	says(t, "a head that moved", x.run(t, MergeName), steps.StatusFailed, "not at "+x.head[:12]+", the head its readiness approved", "merge it on GitHub")

	x.gh.On(t, "api --include -X PUT", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"merged": true}`})
	x.views(t, 2, "OPEN", x.head) // contract.merge's read, and the merge's check
	x.views(t, 2, "MERGED", x.head)
	for range 2 { // the second is a resume: it merges nothing again
		if res := x.run(t, MergeName); res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
			t.Fatalf("contract.merge: %+v; want merged", res)
		}
	}
	var merges []string
	for _, c := range x.gh.Calls(t) {
		if call := strings.Join(c.Args, " "); strings.Contains(call, "/merge") {
			merges = append(merges, call)
		}
	}
	if want := []string{"api --include -X PUT repos/o/r/pulls/7/merge -f sha=" + x.head + " -f merge_method=merge"}; !slices.Equal(merges, want) {
		t.Errorf("merges = %q, want %q", merges, want)
	}
	if m, ok, err := ReadMerged(x.runDir); err != nil || !ok || m.PR != 7 || m.Head != x.head {
		t.Errorf("merged record = %+v, %v, %v; want #7 at %s", m, ok, err, x.head)
	}
}

// R5-1 (J3b.4, J3b.7): contract.merge never merges, without approval, a
// pull request whose merge, read again at merge time, changes a contract
// document: here main is rewritten to before the commit the pull request
// was branched from, so its changes now include that commit's edit of the
// architecture.
func TestMergeWithNothingToApproveNowChanges(t *testing.T) {
	t.Parallel()
	x := &prFixture{fixture: setup(t, false), gh: ghtest.New(t)}
	x.c.Env = append(x.c.Env, x.gh.Env())
	x.write(t, arch, "architecture on main\n")
	gittest.Git(t, x.worktree, "commit", "-q", "-am", "main edits the architecture")
	gittest.Git(t, x.worktree, "push", "-q", "origin", "main")
	x.head = x.pushPR(t, map[string]string{"src.go": "code\n"})
	x.view(t, "OPEN", x.head)
	if res := x.manifest(t); res.Outcome.Status != steps.StatusOK || res.Captures["manifest"] != "" {
		t.Fatalf("manifest = %+v; want ok, with nothing to approve", res)
	}

	gittest.Git(t, x.worktree, "push", "-q", "-f", "origin", "main^:main")
	x.views(t, 2, "OPEN", x.head) // contract.merge's read, and the merge's check
	says(t, "a merge that now changes a contract document", x.run(t, MergeName), steps.StatusFailed, "now changes the contract documents "+arch, "pr=7")
	if n := strings.Count(fmt.Sprint(x.gh.Calls(t)), "/merge"); n != 0 {
		t.Errorf("%d merges requested, want none", n)
	}
	if _, ok, err := ReadMerged(x.runDir); err != nil || ok {
		t.Errorf("a merge record was written (%v, %v); want none", ok, err)
	}
}

// J3b.7: a pull request that doesn't merge cleanly blocks the run, with
// resolving its conflicts as the next action; one that changes no contract
// document has nothing to approve, and without the head its readiness
// approved, which a milestone run's waiting issue gives, it is refused.
func TestManifestOfPRRefusals(t *testing.T) {
	t.Parallel()
	t.Run("conflicts", func(t *testing.T) {
		x := setupPR(t, map[string]string{arch: "architecture by #7\n"})
		x.write(t, arch, "architecture on main\n")
		gittest.Git(t, x.worktree, "commit", "-q", "-am", "main moved")
		gittest.Git(t, x.worktree, "push", "-q", "origin", "main")
		says(t, "conflicts", x.manifest(t), steps.StatusBlocked, "doesn't merge cleanly", "resolve the conflicts on pull request #7's branch")
	})
	t.Run("no contract document", func(t *testing.T) {
		x := setupPR(t, map[string]string{"src.go": "code\n"})
		says(t, "no contract document", x.run(t, ManifestName, "chosen", "true", "pr", "7"), steps.StatusFailed, "changes no contract document")
	})
	t.Run("the agents' folder", func(t *testing.T) {
		x := setupPR(t, map[string]string{arch: "architecture by #7\n"})
		if res := x.manifest(t); res.Outcome.Status != steps.StatusOK {
			t.Fatalf("manifest: %+v", res)
		}
		if _, err := os.Stat(filepath.Join(x.worktree, filepath.Dir(handoff.Rel("run-1")), ChosenFile)); err != nil {
			t.Errorf("no manifest in the agents' folder: %v", err)
		}
	})
}

// J3b.7, ADR-028: a milestone's pull request merges only into the
// release-candidate branch of the run that opened it: one retargeted to main,
// or to the branch another milestone run recorded, is refused, before the
// review and at the merge, and one merged elsewhere is not recorded.
func TestApproveAndMergeKeepsTheRunsTarget(t *testing.T) {
	t.Parallel()
	const rc, other = "RC/stage-6", "RC/stage-7"
	x := setupPR(t, map[string]string{arch: "architecture by #7\n"})
	gittest.Git(t, x.worktree, "push", "-q", "origin", "main:refs/heads/"+rc, "main:refs/heads/"+other)
	record := func(id, branch, file, text string) {
		dir := filepath.Join(runs.RunsDir(x.home), "demo", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		run, err := json.Marshal(runs.Run{ID: id, Project: "demo", Workflow: "develop-issue"})
		if err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{runs.RunFile: string(run), file: text} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := runs.WriteTarget(dir, branch, "m"); err != nil {
			t.Fatal(err)
		}
	}
	// restub starts from a gh with no reply left over.
	restub := func() {
		x.gh = ghtest.New(t)
		x.c.Env = append(x.c.Env, x.gh.Env())
	}
	targeting := func(state, base string) {
		x.gh.Once(t, "pr view 7 --repo o/r", ghtest.Reply{Stdout: fmt.Sprintf(`{"number": 7, "url": "https://github.com/o/r/pull/7", "state": %q, "headRefOid": %q, "baseRefName": %q, "isCrossRepository": false, "mergeCommit": null}`, state, x.head, base)})
	}
	record("child-7", rc, "delivery.json", `{"pr": {"number": 7}}`)
	record("m-other", other, "milestone.json", `{"items": [{"issue": 1, "pr": {"number": 8}}]}`)

	for _, base := range []string{"main", other} {
		restub()
		targeting("OPEN", base)
		says(t, "retargeted to "+base, x.run(t, ManifestName, "chosen", "true", "pr", "7", "ready_head", x.head), steps.StatusFailed, "targets "+base+", not "+rc, "set its base branch to "+rc)
	}

	restub()
	for range 3 { // the manifest, the gate, the approval
		targeting("OPEN", rc)
	}
	if res := x.manifest(t); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("manifest at %s: %+v", rc, res)
	}
	_, p := x.gate(t)
	if _, err := x.approve(t, p.ManifestSHA256); err != nil {
		t.Fatal(err)
	}
	targeting("OPEN", "main") // contract.merge's read, and the merge result's
	targeting("OPEN", "main")
	says(t, "retargeted after the approval", x.run(t, MergeName), steps.StatusFailed, "targets main, not "+rc)
	targeting("MERGED", "main")
	says(t, "merged into main", x.run(t, MergeName), steps.StatusFailed, "was merged into main, not "+rc)
	if _, ok, _ := ReadMerged(x.runDir); ok {
		t.Error("a merge into main was recorded")
	}
	for _, c := range x.gh.Calls(t) {
		if strings.Contains(strings.Join(c.Args, " "), "/merge") {
			t.Errorf("a merge was requested: %v", c.Args)
		}
	}
}
