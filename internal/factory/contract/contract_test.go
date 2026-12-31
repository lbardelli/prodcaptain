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

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/gitx/gittest"
	journeydraft "prodcaptain/internal/journeys"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// fixture is a run of the project demo, whose worktree has its contract
// documents committed on main and pushed to a bare remote.
type fixture struct {
	worktree, remote, home, runDir string
	c                              Checker
}

const (
	arch     = "docs/architecture.md"
	journeys = "docs/journeys.md"
	adr      = "docs/adr/ADR-001.md"
)

func setup(t *testing.T, strict bool) fixture {
	t.Helper()
	worktree, remote := gittest.Clone(t)
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	x := fixture{worktree: worktree, remote: remote, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1")}
	for _, p := range []string{arch, journeys, adr} {
		x.write(t, p, p+" v1\n")
	}
	gittest.Git(t, worktree, "add", "docs")
	gittest.Git(t, worktree, "commit", "-q", "-m", "contracts")
	gittest.Git(t, worktree, "push", "-q", "origin", "main")

	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`,
  "require_contract_approval": `+map[bool]string{true: "true", false: "false"}[strict]+`,
  "context": {"docs": [{"role": "architecture", "path": "`+arch+`"}, {"role": "user_journey", "path": "`+journeys+`"}, {"role": "adr_dir", "path": "docs/adr/"}]},
  "github": {"repo": "o/r", "base_branch": "main"}}`)
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "develop-issue", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(x.runDir, runs.RunFile), string(run))
	for _, name := range []string{"approval", "contract-manifest"} {
		data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name+".json")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(x.runDir, stateio.SnapshotDir, "schemas", name+".json"), string(data))
	}
	x.c = Checker{Env: append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home)}
	return x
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

func (x fixture) write(t *testing.T, path, text string) {
	t.Helper()
	writeFile(t, filepath.Join(x.worktree, filepath.FromSlash(path)), text)
}

func (x fixture) sha(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(x.worktree, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return SHA256(data)
}

// issue writes the run's issue, as fetch.issue does, citing each path at
// the sha256 the planner saw: its current one.
func (x fixture) issue(t *testing.T, cite ...string) {
	t.Helper()
	body := "Context.\n\n## Contract refs\n"
	for _, p := range cite {
		body += "- architecture `" + p + "#Security` sha256:" + x.sha(t, p) + "\n"
	}
	body += "\n## Scope\n- `- architecture` lines here are not refs.\n"
	data, _ := json.Marshal(fetch.Issue{Number: 7, Title: "t", Body: body, URL: "u", Labels: []fetch.Label{}})
	writeFile(t, filepath.Join(x.runDir, fetch.IssueFile), string(data))
}

// closing writes the issues the run's pull request closes, as fetch.pr does:
// each cites the paths it is given, at their current sha256.
func (x fixture) closing(t *testing.T, cites ...[]string) {
	t.Helper()
	issues := []fetch.Issue{}
	for i, cite := range cites {
		body := "## Contract refs\n"
		for _, p := range cite {
			body += "- architecture `" + p + "` sha256:" + x.sha(t, p) + "\n"
		}
		issues = append(issues, fetch.Issue{Number: 8 + i, Title: "t", Body: body, URL: "u", Labels: []fetch.Label{}})
	}
	data, _ := json.Marshal(issues)
	writeFile(t, filepath.Join(x.runDir, fetch.ClosingIssuesFile), string(data))
}

// approval writes a record of the contracts gate for a manifest listing each
// path at its current sha256. byBlob stores the manifest's text in git (the
// record's git blob), else in the copy beside the record. edit changes the
// record before it is written.
func (x fixture) approval(t *testing.T, byBlob bool, edit func(*Approval, *string), paths ...string) string {
	t.Helper()
	m := Manifest{FeatureSlug: "f", Brief: ManifestBrief{Path: "docs/plans/f.brief.md", SHA256: strings.Repeat("b", 64)},
		BaseGitSHA: strings.Repeat("0", 40), CreatedAt: "2026-12-17T00:00:00Z", Docs: []ManifestDoc{}}
	for _, p := range paths {
		m.Docs = append(m.Docs, ManifestDoc{Role: "architecture", Path: p, SHA256: x.sha(t, p), GitSHA: strings.Repeat("0", 40), Changed: true})
	}
	text, _ := json.Marshal(m)
	sum := SHA256(text)
	blob := strings.Repeat("0", 40)
	tmp := filepath.Join(t.TempDir(), "manifest.json")
	writeFile(t, tmp, string(text))
	if byBlob {
		blob = strings.TrimSpace(gittest.Git(t, x.worktree, "hash-object", "-w", tmp))
	}
	a := Approval{Gate: Gate, Artifact: "docs/plans/f.contracts.json", SHA256: sum, GitBlob: blob, GitSHA: strings.Repeat("0", 40),
		Decision: "approve", DecidedAt: "2026-12-17T00:00:00Z", Choice: json.RawMessage("null"), Global: true}
	name := sum
	if edit != nil {
		edit(&a, &name)
	}
	dir := ApprovalsDir(x.home, "demo")
	rec, _ := json.Marshal(a)
	writeFile(t, filepath.Join(dir, name+".contracts.json"), string(rec))
	if !byBlob {
		writeFile(t, filepath.Join(dir, name+".contracts.artifact"), string(text))
	}
	return filepath.Join(dir, name+".contracts.json")
}

func (x fixture) run(t *testing.T, name string, with ...string) steps.Result {
	t.Helper()
	in := steps.Input{StepID: "contract", Path: "contract", RunDir: x.runDir, ProjectRoot: x.worktree, WorkingDir: x.worktree, With: map[string]string{}}
	for i := 0; i < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	res, err := x.c.builtins()[name](context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// says checks the outcome's status, and that its reason and next action
// name each of says.
func says(t *testing.T, what string, res steps.Result, status steps.Status, says ...string) {
	t.Helper()
	if res.Outcome.Status != status {
		t.Fatalf("%s: %+v; want %s", what, res.Outcome, status)
	}
	for _, s := range says {
		if !strings.Contains(res.Outcome.Reason+" | "+res.Outcome.Next, s) {
			t.Errorf("%s: %+v does not say %q", what, res.Outcome, s)
		}
	}
}

func (x fixture) checkFile(t *testing.T) CheckOutput {
	t.Helper()
	var out CheckOutput
	data, err := os.ReadFile(filepath.Join(x.runDir, CheckFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// An issue's Contract refs: cited documents approved at their current
// revision pass; a changed one, or one that is gone, parks the run as blocked
// with one action each, until the change is approved at the contracts gate
// and the file restored. An unchanged ref needs its approval too, without require_contract_approval
// (J3.1): the issue may cite a new one since preflight read it.
func TestCheckRefs(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.issue(t, arch, journeys, adr)
	says(t, "unchanged, unapproved refs", x.run(t, CheckName), steps.StatusBlocked,
		"the cited contract "+arch+" is not approved at its current revision", "the cited contract "+adr+" is not approved", "`prodcaptain run approve-contracts for=run-1`")
	first := x.approval(t, false, nil, arch, journeys, adr)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK || res.Captures["refs"] != "3" {
		t.Fatalf("approved, unchanged refs: %+v; want ok, 3 refs", res)
	}

	x.write(t, journeys, "v2\n")
	if err := os.Remove(filepath.Join(x.worktree, adr)); err != nil {
		t.Fatal(err)
	}
	res := x.run(t, CheckName)
	says(t, "changed and missing refs", res, steps.StatusBlocked,
		"contract changed since planning: "+journeys, "`prodcaptain run approve-contracts for=run-1`",
		"the cited contract "+adr+" no longer exists", "restore "+adr, "then `prodcaptain resume run-1`")
	if out := res.Output.(*CheckOutput); !slices.Equal(out.Approve, []string{journeys}) {
		t.Errorf("approve %v; want the changed journeys alone: an approval can't restore a gone file", out.Approve)
	}
	if out := x.checkFile(t); out.Blocked == nil || out.Blocked.Reason != res.Outcome.Reason || out.Refs[2].Current != nil {
		t.Errorf("contract.json %+v; want the blocker, and no current sha256 for the missing file", out)
	}

	// The changed revision approved at the gate, the file restored: it passes,
	// naming the approval.
	rec := x.approval(t, false, nil, journeys)
	gittest.Git(t, x.worktree, "checkout", "--", adr)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("approved and restored: %+v; want ok", res)
	}
	if out := x.checkFile(t); out.Blocked != nil || out.Refs[1].Approval != rec || out.Refs[0].Approval != first {
		t.Errorf("contract.json %+v; want the journeys approval %s, and the first one %s for the unchanged ref", out, rec, first)
	}
}

// With require_contract_approval, a cited contract counts only when an
// approved manifest lists its current revision, and an issue must cite one.
// A record that is not a valid approval of the
// contracts gate, at the sha256 its name gives, with its manifest's text
// found, approves nothing.
func TestCheckRequiresApproval(t *testing.T) {
	t.Parallel()
	x := setup(t, true)
	x.issue(t)
	says(t, "no contract", x.run(t, CheckName), steps.StatusBlocked, "missing contract", "cite them in its Contract refs")
	// with.contract, even approved, is checked besides the issue's refs and
	// never stands in for them, as preflight's contracts.approved has it.
	x.approval(t, true, nil, journeys)
	says(t, "only with.contract", x.run(t, CheckName, "contract", journeys), steps.StatusBlocked, "missing contract", "cite them in its Contract refs")

	x.issue(t, arch)
	says(t, "unapproved", x.run(t, CheckName), steps.StatusBlocked, "the cited contract "+arch+" is not approved at its current revision")

	for name, edit := range map[string]func(*Approval, *string){
		"rejected":       func(a *Approval, _ *string) { a.Decision = "reject" },
		"another gate":   func(a *Approval, _ *string) { a.Gate = "plan" },
		"misnamed":       func(_ *Approval, n *string) { *n = strings.Repeat("c", 64) },
		"text not found": func(a *Approval, _ *string) { a.GitBlob = strings.Repeat("1", 40) },
		"invalid":        func(a *Approval, _ *string) { a.DecidedAt = "" },
	} {
		rec := x.approval(t, name == "text not found", edit, arch)
		says(t, name, x.run(t, CheckName), steps.StatusBlocked, "not approved at its current revision")
		// Gone with its copy, so the next record finds no text of this one.
		for _, f := range []string{rec, strings.TrimSuffix(rec, ".json") + ".artifact"} {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}

	x.approval(t, true, nil, arch)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("approved through its git blob: %+v; want ok", res)
	}
	if res := x.run(t, CheckName, "contract", journeys); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a cited contract and an approved with.contract: %+v; want ok", res)
	}
}

// J4.1 (as J3.1 and J3.2): a review run, which has no issue of its own,
// checks the contracts of every issue its pull request closes, and holds a
// remediation to the revisions it staged.
func TestCheckClosingIssues(t *testing.T) {
	t.Parallel()
	x := setup(t, true)
	says(t, "no issue", x.run(t, CheckName), steps.StatusFailed, "run fetch.issue or fetch.pr first")

	// A pull request that closes no issue cites no contract to check.
	x.closing(t)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK || res.Captures["refs"] != "0" {
		t.Fatalf("no closing issue: %+v; want ok, 0 refs", res)
	}

	x.closing(t, []string{arch}, []string{arch, journeys}, nil)
	says(t, "unapproved and uncited", x.run(t, CheckName), steps.StatusBlocked,
		"the cited contract "+arch+" is not approved", "the cited contract "+journeys+" is not approved",
		"missing contract: issue #10, which the pull request closes, cites none")

	x.approval(t, false, nil, arch, journeys)
	x.closing(t, []string{arch}, []string{arch, journeys})
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK || res.Captures["refs"] != "2" {
		t.Fatalf("approved: %+v; want ok, each contract once", res)
	}
	if res := x.run(t, CheckName, "implemented", "true"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("unchanged before a remediation's commit: %+v", res)
	}
	was := x.sha(t, journeys)
	// The pull request's own edit is part of the change (ADR-020).
	x.write(t, journeys, "v2\n")
	if res := x.run(t, CheckName, "implemented", "true"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("the pull request's own edit: %+v; want ok", res)
	}
	// A contract changed on the base branch, where the branch leaves it.
	x.onBase(t)
	x.approval(t, false, nil, journeys)
	says(t, "changed on the base branch", x.run(t, CheckName, "implemented", "true"), steps.StatusBlocked,
		"the contract "+journeys+" changed while the implementer worked (it worked from sha256 "+was[:7]+")")
}

// onBase commits the worktree's changes to main, and pushes them to origin:
// the base branch moved, and the worktree's branch leaves it there.
func (x fixture) onBase(t *testing.T) {
	t.Helper()
	gittest.Git(t, x.worktree, "add", "docs")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "base moved")
	gittest.Git(t, x.worktree, "push", "-q", "origin", "main")
	gittest.Git(t, x.worktree, "fetch", "-q", "origin")
}

// J3.6, ADR-020: the check before the commit reads the cited contracts where
// the branch leaves origin/<base>: the branch's own edit of one, committed
// on its branch or not, passes, even unapproved; the branch point's own
// revision is the one held to the implementer's.
func TestCheckOwnEdit(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.issue(t, arch)
	x.approval(t, false, nil, arch)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("first check: %+v", res)
	}
	gittest.Git(t, x.worktree, "switch", "-q", "-c", "feat/issue-1")
	x.write(t, arch, "edited by the issue\n")
	if res := x.run(t, CheckName, "implemented", "true"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("an uncommitted edit of a cited contract: %+v; want ok", res)
	}
	gittest.Git(t, x.worktree, "commit", "-q", "-am", "edit")
	if res := x.run(t, CheckName, "implemented", "true"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a committed edit on the branch: %+v; want ok", res)
	}
	if out := x.checkFile(t); len(out.Refs) != 1 || out.Refs[0].Current == nil || *out.Refs[0].Current == x.sha(t, arch) {
		t.Errorf("refs %+v; want the revision where the branch leaves main, not the edit", out.Refs)
	}
}

// J4.1 with ADR-020: a review run's first check is at the pull request's
// head, which already edited a cited contract, approved at that revision;
// the check before a remediation's commit holds the contracts to that
// revision, so the remediation's own edit passes, and the pull request's
// edit doesn't count as a change.
func TestCheckOwnEditInReview(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	gittest.Git(t, x.worktree, "switch", "-q", "-c", "feat/issue-1")
	x.write(t, arch, "edited by the pull request\n")
	gittest.Git(t, x.worktree, "commit", "-q", "-am", "the pull request")
	x.issue(t, arch)
	x.approval(t, false, nil, arch)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("first check at the pull request's head: %+v", res)
	}
	x.write(t, arch, "edited again by the remediation\n")
	if res := x.run(t, CheckName, "implemented", "true"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a remediation's edit of a contract the pull request edited: %+v; want ok", res)
	}
}

// The check before the commit: every contract must still be at the revision
// the implementer was given, even when a later one is approved; and it needs
// the first check's record.
func TestCheckImplementedDrift(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	x.issue(t, arch)
	x.approval(t, false, nil, arch)
	says(t, "no staged check", x.run(t, CheckName, "implemented", "true"), steps.StatusFailed, "no contract check ran before the implementer")

	if res := x.run(t, CheckName, "contract", "./docs//journeys.md"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("first check: %+v", res)
	}
	if out := x.checkFile(t); out.Contract == nil || out.Contract.Path != journeys || out.Contract.SHA256 != x.sha(t, journeys) {
		t.Errorf("contract.json %+v; want the given contract at its revision", out.Contract)
	}
	// The check before the commit has the contracts the implementer was given,
	// or it parks: with.contract left out or changed, a ref cited or dropped.
	says(t, "with.contract left out", x.run(t, CheckName, "implemented", "true"), steps.StatusBlocked,
		"the contract "+journeys+" the implementer was given is not checked before the commit", "check the same contracts", "prodcaptain abandon run-1")
	says(t, "with.contract changed", x.run(t, CheckName, "contract", adr, "implemented", "true"), steps.StatusBlocked,
		"the contract "+journeys+" the implementer was given is not checked", "the contract "+adr+" was not given to the implementer")
	x.issue(t, arch, adr)
	says(t, "a ref cited later", x.run(t, CheckName, "contract", journeys, "implemented", "true"), steps.StatusBlocked,
		"the cited contract "+adr+" was not given to the implementer")
	x.issue(t)
	says(t, "a ref dropped", x.run(t, CheckName, "contract", journeys, "implemented", "true"), steps.StatusBlocked,
		"the cited contract "+arch+" the implementer was given is not checked before the commit")
	// Back to the contracts the implementer was given, it passes.
	x.issue(t, arch)
	if res := x.run(t, CheckName, "contract", journeys, "implemented", "true"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("unchanged before the commit: %+v", res)
	}
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a first check without with.contract: %+v", res)
	}
	says(t, "with.contract added", x.run(t, CheckName, "contract", journeys, "implemented", "true"), steps.StatusBlocked,
		"the contract "+journeys+" was not given to the implementer")
	if res := x.run(t, CheckName, "contract", journeys); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("the first check again, with with.contract: %+v", res)
	}

	was := x.sha(t, arch)
	x.write(t, arch, "v2\n")
	x.write(t, journeys, "v2\n")
	x.onBase(t)
	x.approval(t, false, nil, arch)
	says(t, "changed while implementing", x.run(t, CheckName, "contract", journeys, "implemented", "true"), steps.StatusBlocked,
		"the contract "+arch+" changed while the implementer worked (it worked from sha256 "+was[:7]+")",
		"the contract "+journeys+" changed", "restore "+arch+" to that revision", "prodcaptain abandon run-1")
	// Changed and not approved: its approval would not let the commit
	// through, so the check offers none, only the restore (J11.3).
	x.write(t, arch, "v3\n")
	x.onBase(t)
	res := x.run(t, CheckName, "contract", journeys, "implemented", "true")
	says(t, "changed and unapproved while implementing", res, steps.StatusBlocked, "restore "+arch+" to that revision")
	if out := res.Output.(*CheckOutput); len(out.Approve) != 0 || strings.Contains(res.Outcome.Next, ApproveWorkflow) {
		t.Errorf("approve %v, next %q; want no approval offered for a contract that changed while the implementer worked", out.Approve, res.Outcome.Next)
	}

	if _, err := x.c.builtins()[CheckName](context.Background(), steps.Input{RunDir: x.runDir, ProjectRoot: x.worktree,
		With: map[string]string{"contract": "../outside.md"}}); err == nil {
		t.Error("a contract outside the worktree: want an error")
	}
}

// contract.manifest lists every contract document and each changed ADR,
// marks what changed since the base, and refuses a change outside the
// contract documents.
func TestManifest(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, arch, "v2\n")
	x.write(t, "docs/adr/ADR-002.md", "new\n")
	x.write(t, "docs/plans/f.brief.md", "brief\n")
	x.write(t, ".prodcaptain/runs/run-1/scratch", "ignored by the check\n")

	res := x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md")
	if res.Outcome.Status != steps.StatusOK || res.Captures["manifest"] != "docs/plans/f.contracts.json" || res.Captures["changed"] != "2" || res.Captures["unchanged"] != "1" {
		t.Fatalf("contract.manifest: %+v; want ok, 2 changed and 1 unchanged", res)
	}
	data, err := os.ReadFile(filepath.Join(x.worktree, "docs/plans/f.contracts.json"))
	if err != nil {
		t.Fatal(err)
	}
	copied, _ := os.ReadFile(filepath.Join(x.runDir, ManifestFile))
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil || string(copied) != string(data) || SHA256(data) != res.Captures["sha256"] {
		t.Fatalf("manifest %s, %v; want it copied to the run, at the captured sha256", data, err)
	}
	got := map[string]bool{}
	for _, d := range m.Docs {
		got[d.Role+" "+d.Path] = d.Changed
	}
	want := map[string]bool{"architecture " + arch: true, "user_journey " + journeys: false, "adr_dir docs/adr/ADR-002.md": true}
	if len(got) != len(want) || m.Brief.SHA256 != x.sha(t, "docs/plans/f.brief.md") || m.BaseGitSHA != base {
		t.Errorf("manifest docs %v, brief %+v; want %v", got, m.Brief, want)
	}
	for k, v := range want {
		if c, ok := got[k]; !ok || c != v {
			t.Errorf("manifest %s: changed %v (listed %v); want %v", k, c, ok, v)
		}
	}
	// Run again, its own manifest is no outside change.
	if res := x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("again: %+v", res)
	}

	x.write(t, "README.md", "edited\n")
	says(t, "outside change", x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md"), steps.StatusFailed,
		"contract-doc-update edited README.md outside context.docs", "revert README.md")
	if res := x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md", "prior_outputs", "docs/x.md, README.md"); res.Outcome.Status != steps.StatusOK {
		t.Errorf("a prior output: %+v; want ok", res)
	}
}

// #321: contract.manifest keeps the explanation an earlier step wrote with the
// manifest, bound to its sha256: after a redraft, the new manifest has the
// new explanation, and the earlier revision none. A run that wrote none
// keeps none, and its gate shows its documents as before.
func TestManifestKeepsExplanation(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, arch, "v2\n")
	x.write(t, "docs/plans/f.brief.md", "brief\n")
	manifest := func() string {
		t.Helper()
		res := x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md")
		if res.Outcome.Status != steps.StatusOK {
			t.Fatalf("contract.manifest: %+v", res)
		}
		return res.Captures["sha256"]
	}
	first := manifest()
	if got := ReadExplanation(x.runDir, first); got != nil {
		t.Fatalf("a run that wrote no explanation: %+v; want none", got)
	}
	entry := Explained{Issue: 7, Title: "Add a thing", URL: "https://github.com/o/r/issues/7", Journey: "J1", Step: "J1.1 - a.txt says it", Change: ChangeChanged,
		Today: "a.txt says broken.", TodaySource: SourceVerified, After: "a.txt says fixed.", Why: "#7 asks for it."}
	explain := func(e Explained) {
		t.Helper()
		data, err := json.Marshal([]Explained{e})
		if err != nil {
			t.Fatal(err)
		}
		x.write(t, ExplanationRel("run-1"), string(data))
	}
	explain(entry)
	first = manifest()
	if got := ReadExplanation(x.runDir, first); len(got) != 1 || got[0] != entry {
		t.Fatalf("explanation of the manifest = %+v; want %+v", got, entry)
	}

	// A redraft: another text, and the explanation written again.
	x.write(t, arch, "v3\n")
	redrafted := entry
	redrafted.After = "a.txt says fixed, twice."
	explain(redrafted)
	second := manifest()
	if second == first {
		t.Fatal("the redraft's manifest has the first one's sha256")
	}
	if got := ReadExplanation(x.runDir, second); len(got) != 1 || got[0] != redrafted {
		t.Errorf("explanation of the redraft = %+v; want %+v", got, redrafted)
	}
	if got := ReadExplanation(x.runDir, first); got != nil {
		t.Errorf("explanation of the first revision after the redraft = %+v; want none", got)
	}
}

// #248: a journeys document the journey builder wrote, changed by the
// contract-doc update in the builder's layout, gets journeys.json written
// from it, and its flowcharts drawn again, before the manifest lists it: the
// document is then exactly what journeys.json renders to, and a resume does
// the same again. A change outside the layout is refused with the two ways
// back in step, and each clears the refusal. An edit to journeys.json alone
// is still refused, and a hand-written document, with no journeys.json, is
// left as it is.
func TestManifestKeepsJourneysJSONInStep(t *testing.T) {
	t.Parallel()
	const companion = "docs/journeys.json"
	x := setup(t, false)
	d := journeydraft.New()
	for _, f := range []struct {
		slot journeydraft.Slot
		text string
	}{{journeydraft.Slot{Kind: journeydraft.KindPersonas}, "Operator: runs it"}, {journeydraft.Slot{Kind: journeydraft.KindGoals, Persona: "P1"}, "Ship"},
		{journeydraft.Slot{Kind: journeydraft.KindSteps, Journey: "J1"}, "Build\nTag"}} {
		if err := d.Fill(f.slot, f.text); err != nil {
			t.Fatal(err)
		}
	}
	x.write(t, journeys, d.Markdown())
	x.write(t, companion, string(d.JSON()))
	gittest.Git(t, x.worktree, "add", "docs")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "journeys")
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, "docs/plans/f.brief.md", "brief\n")
	manifest := func() steps.Result {
		t.Helper()
		return x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md")
	}
	read := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(x.worktree, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	inStep := func(what, step string) {
		t.Helper()
		draft, err := journeydraft.Read([]byte(read(companion)))
		if err != nil {
			t.Fatalf("%s: journeys.json doesn't read: %v", what, err)
		}
		if doc := read(journeys); doc != draft.Markdown() || !strings.Contains(doc, step) {
			t.Errorf("%s: the document is not journeys.json's rendering with %q:\n%s", what, step, doc)
		}
	}

	x.write(t, journeys, strings.Replace(d.Markdown(), "| J1.2 | Tag |", "| J1.2 | Tag the release |", 1))
	if res := manifest(); res.Outcome.Status != steps.StatusOK || res.Captures["changed"] != "1" {
		t.Fatalf("contract.manifest after a change in the layout: %+v; want ok, the journeys changed", res)
	}
	inStep("a change in the layout", `J1_2["J1.2 Tag the release"]`)
	var m Manifest
	if err := json.Unmarshal([]byte(read("docs/plans/f.contracts.json")), &m); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(m.Docs, func(e ManifestDoc) bool { return e.Path == journeys && e.Changed && e.SHA256 == x.sha(t, journeys) }) {
		t.Errorf("the manifest %+v doesn't list the journeys at the sha256 drawn again", m.Docs)
	}
	before := read(companion)
	if res := manifest(); res.Outcome.Status != steps.StatusOK || read(companion) != before {
		t.Errorf("again: %+v; want ok, with journeys.json the same", res)
	}

	// Outside the layout: refused, saying how to get back in step.
	x.write(t, journeys, strings.Replace(read(journeys), "**Decisions:**", "Tagging needs CI.\n\n**Decisions:**", 1))
	says(t, "outside the layout", manifest(), steps.StatusFailed, "docs/journeys.md changed outside the layout the journey builder writes", `"Tagging needs CI."`,
		"keep the change to docs/journeys.md in that layout", "remove docs/journeys.json", "prodcaptain resume run-1")
	// Back in the layout, it goes on.
	x.write(t, journeys, strings.Replace(read(journeys), "Tagging needs CI.\n\n", "", 1))
	if res := manifest(); res.Outcome.Status != steps.StatusOK {
		t.Errorf("back in the layout: %+v; want ok", res)
	}
	// Or journeys.json removed: the document stays as written, for the next
	// journey builder to convert.
	outside := strings.Replace(read(journeys), "**Decisions:**", "Tagging needs CI.\n\n**Decisions:**", 1)
	x.write(t, journeys, outside)
	if err := os.Remove(filepath.Join(x.worktree, "docs", "journeys.json")); err != nil {
		t.Fatal(err)
	}
	if res := manifest(); res.Outcome.Status != steps.StatusOK || read(journeys) != outside {
		t.Errorf("journeys.json removed: %+v; want ok, with the document as written", res)
	}

	// journeys.json edited, with the document as it was: refused.
	gittest.Git(t, x.worktree, "checkout", "-q", "--", "docs")
	x.write(t, companion, strings.Replace(read(companion), `"Tag"`, `"Tag it"`, 1))
	says(t, "journeys.json edited", manifest(), steps.StatusFailed, "contract-doc-update edited docs/journeys.json", "revert docs/journeys.json")

	// A hand-written document, with no journeys.json: left as it is.
	y := setup(t, false)
	yBase := strings.TrimSpace(gittest.Git(t, y.worktree, "rev-parse", "HEAD"))
	y.write(t, journeys, "# Journeys\n\nOperators export the summary.\n")
	y.write(t, "docs/plans/f.brief.md", "brief\n")
	if res := y.run(t, ManifestName, "base_git_sha", yBase, "brief", "docs/plans/f.brief.md"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a hand-written document: %+v; want ok", res)
	}
	if _, err := os.Stat(filepath.Join(y.worktree, "docs", "journeys.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a hand-written document got a journeys.json (%v); want none", err)
	}
}

// J1b.6: a setup's one gate approves the project's earlier ADRs too, so in
// inception the manifest lists every file under adr_dir, the unchanged ones
// as unchanged.
func TestManifestInceptionListsEveryADR(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	file := filepath.Join(x.home, "projects", "demo.json")
	data, _ := os.ReadFile(file)
	text := strings.Replace(string(data), `"version": 1,`, `"version": 1, "lifecycle": "inception",`, 1)
	text = strings.Replace(text, `"docs": [`, `"docs": [{"role": "brief", "path": "docs/brief.md"}, `, 1)
	writeFile(t, file, text)
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, "docs/brief.md", "brief\n")
	x.write(t, "docs/adr/ADR-002.md", "new\n")
	res := x.run(t, ManifestName, "base_git_sha", base)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("contract.manifest in inception: %+v", res)
	}
	var m Manifest
	data, _ = os.ReadFile(filepath.Join(x.worktree, res.Captures["manifest"]))
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range m.Docs {
		if d.Role == "adr_dir" {
			got[d.Path] = d.Changed
		}
	}
	if want := map[string]bool{adr: false, "docs/adr/ADR-002.md": true}; len(got) != 2 || got[adr] || !got["docs/adr/ADR-002.md"] {
		t.Errorf("the ADRs the manifest lists, changed or not: %v; want %v", got, want)
	}
}

// #191: in inception, an ADR folder that doesn't exist is no ADR yet, not a
// missing document: the manifest lists none. The first ADR written there
// creates it, and the manifest lists it. A file in its place is refused.
func TestManifestInceptionWithNoADRYet(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	file := filepath.Join(x.home, "projects", "demo.json")
	data, _ := os.ReadFile(file)
	text := strings.Replace(string(data), `"version": 1,`, `"version": 1, "lifecycle": "inception",`, 1)
	text = strings.Replace(text, `"docs": [`, `"docs": [{"role": "brief", "path": "docs/brief.md"}, `, 1)
	writeFile(t, file, text)
	gittest.Git(t, x.worktree, "rm", "-q", "-r", "docs/adr")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "no ADR yet")
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, "docs/brief.md", "brief\n")
	adrs := func() []string {
		t.Helper()
		res := x.run(t, ManifestName, "base_git_sha", base)
		if res.Outcome.Status != steps.StatusOK {
			t.Fatalf("contract.manifest in inception: %+v", res)
		}
		var m Manifest
		data, _ := os.ReadFile(filepath.Join(x.worktree, res.Captures["manifest"]))
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range m.Docs {
			if d.Role == "adr_dir" {
				out = append(out, d.Path)
			}
		}
		return out
	}
	if got := adrs(); len(got) != 0 {
		t.Errorf("with no ADR folder, the manifest lists the ADRs %v; want none", got)
	}
	x.write(t, "docs/adr/ADR-001-first.md", "first\n")
	if got := adrs(); !slices.Equal(got, []string{"docs/adr/ADR-001-first.md"}) {
		t.Errorf("after the first ADR, the manifest lists %v; want it", got)
	}
	if err := os.RemoveAll(filepath.Join(x.worktree, "docs", "adr")); err != nil {
		t.Fatal(err)
	}
	x.write(t, "docs/adr", "not a folder\n")
	says(t, "adr_dir a file", x.run(t, ManifestName, "base_git_sha", base), steps.StatusFailed, "the adr_dir docs/adr/ is not a folder", "make it the folder of the ADRs")
}

// CitedPaths reads the paths a Contract refs section cites as people and
// planners write them, with or without a role, a section or a sha256.
func TestCitedPaths(t *testing.T) {
	t.Parallel()
	body := "Intro `docs/x.md`\n\n## Contract refs\n- `docs/journeys.md` (J11.1, J11.2)\n- `docs/architecture.md#human-input`\n" +
		"- architecture `docs/architecture.md#security` sha256:" + strings.Repeat("a", 64) + "\n* `docs/adr/ADR-017-x.md`\n- `../outside.md`\n- no path\n\n## Scope\n- `docs/scope.md`\n"
	if got, want := CitedPaths(body), []string{"docs/journeys.md", "docs/architecture.md", "docs/adr/ADR-017-x.md"}; !slices.Equal(got, want) {
		t.Errorf("CitedPaths = %v; want %v", got, want)
	}
}

// contract.require_manifest needs the run's approval of the manifest at its
// current sha256, its documents unchanged, and a plan that cites it; then
// contract.require_on_base needs them all merged to the base.
func TestRequireManifestAndOnBase(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	base := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	x.write(t, arch, "v2\n")
	x.write(t, "docs/plans/f.brief.md", "brief\n")
	res := x.run(t, ManifestName, "base_git_sha", base, "brief", "docs/plans/f.brief.md")
	manifest, sum := res.Captures["manifest"], res.Captures["sha256"]

	says(t, "no approval", x.run(t, RequireManifestName, "manifest", manifest), steps.StatusBlocked, "no approval of "+manifest, "contracts gate")
	approve := func(sha string) {
		rec, _ := json.Marshal(Approval{Gate: Gate, Artifact: manifest, SHA256: sha, GitBlob: strings.Repeat("0", 40), GitSHA: strings.Repeat("0", 40),
			Decision: "approve", DecidedAt: "2026-12-17T00:00:00Z", RunID: new("run-1"), Choice: json.RawMessage("null")})
		writeFile(t, filepath.Join(x.runDir, RunApproval), string(rec))
	}
	approve(strings.Repeat("d", 64))
	says(t, "stale approval", x.run(t, RequireManifestName, "manifest", manifest), steps.StatusBlocked, "approval stale")
	approve(sum)
	if res := x.run(t, RequireManifestName, "manifest", manifest); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("approved: %+v", res)
	}

	plan := "docs/plans/f.md"
	x.write(t, plan, "---\ncontract_manifest: "+manifest+"@"+strings.Repeat("e", 64)+"\n---\n# Plan\n")
	says(t, "plan cites another", x.run(t, RequireManifestName, "manifest", manifest, "plan", plan), steps.StatusFailed,
		"cites a different manifest revision", "contract_manifest: "+manifest+"@"+sum)
	x.write(t, plan, "---\ncontract_manifest: "+manifest+"@"+sum+"\ncontract_manifest: none\n---\n# Plan\n")
	says(t, "plan cites twice", x.run(t, RequireManifestName, "manifest", manifest, "plan", plan), steps.StatusFailed,
		"names contract_manifest more than once", "contract_manifest: "+manifest+"@"+sum)
	x.write(t, plan, "---\ncontract_manifest: "+manifest+"@"+sum+"\ncontract_manifest : none\n---\n# Plan\n")
	says(t, "plan cites twice, spaced", x.run(t, RequireManifestName, "manifest", manifest, "plan", plan), steps.StatusFailed,
		"names contract_manifest more than once")
	x.write(t, plan, "---\n? &m contract_manifest\n: "+manifest+"@"+sum+"\n? *m\n: none\n---\n# Plan\n")
	says(t, "plan cites twice, by alias", x.run(t, RequireManifestName, "manifest", manifest, "plan", plan), steps.StatusFailed,
		"is not a plain name")
	x.write(t, plan, "---\ncontract_manifest: "+manifest+"@"+sum+"\n...\ncontract_manifest: none\n---\n# Plan\n")
	says(t, "plan cites again after its end", x.run(t, RequireManifestName, "manifest", manifest, "plan", plan), steps.StatusFailed,
		"more than one YAML document")
	x.write(t, plan, "---\ncontract_manifest: "+manifest+"@"+sum+"\n# Plan\n")
	says(t, "plan frontmatter unclosed", x.run(t, RequireManifestName, "manifest", manifest, "plan", plan), steps.StatusFailed,
		"no --- closes it")
	x.write(t, plan, "---\ntitle: f\ncontract_manifest: "+manifest+"@"+sum+"\n---\n# Plan\n")
	if res := x.run(t, RequireManifestName, "manifest", manifest, "plan", plan); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("plan cites it: %+v", res)
	}

	says(t, "not merged", x.run(t, RequireOnBaseName, "manifest", manifest, "plan", plan), steps.StatusBlocked,
		"not merged to main: "+plan, "merge the contract-doc pull request to main")
	// Committed here only, under a tag named origin/main, which git would
	// take for origin's branch: still not merged.
	gittest.Git(t, x.worktree, "add", "docs")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "design")
	gittest.Git(t, x.worktree, "tag", "origin/main")
	says(t, "a tag named origin/main", x.run(t, RequireOnBaseName, "manifest", manifest, "plan", plan), steps.StatusBlocked,
		"not merged to main: "+plan)
	gittest.Git(t, x.worktree, "push", "-q", "origin", "main")
	if res := x.run(t, RequireOnBaseName, "manifest", manifest, "plan", plan); res.Outcome.Status != steps.StatusOK || res.Captures["docs"] != "2" {
		t.Fatalf("merged: %+v; want ok, the 2 docs the manifest lists", res)
	}
	says(t, "another reviewed plan", x.run(t, RequireOnBaseName, "manifest", manifest, "plan", plan, "plan_sha256", strings.Repeat("f", 64)),
		steps.StatusBlocked, "not merged to main: "+plan)

	x.write(t, arch, "v3\n")
	says(t, "changed after approval", x.run(t, RequireManifestName, "manifest", manifest), steps.StatusBlocked,
		"contract doc changed after approval: "+arch, "restore the approved "+arch)
}

// Refs reads only well-formed lines of the Contract refs section.
func TestRefs(t *testing.T) {
	t.Parallel()
	sum := strings.Repeat("a", 64)
	body := "- architecture `x.md` sha256:" + sum + "\r\n## Contract refs \r\n" +
		"- user_journey `docs/j.md#J3` sha256:" + sum + "\r\n" +
		"- architecture `docs/a.md` sha256:" + sum + "  \n" +
		"- architecture `docs/b.md` sha256:" + sum[:63] + "\n" +
		"## Next\n- architecture `y.md` sha256:" + sum + "\n"
	refs := Refs(body)
	if len(refs) != 2 || refs[0].Role != "user_journey" || refs[0].Path != "docs/j.md" || refs[0].Section == nil || *refs[0].Section != "J3" ||
		refs[1].Path != "docs/a.md" || refs[1].Section != nil || refs[1].Cited != sum {
		t.Errorf("Refs: %+v; want docs/j.md#J3 and docs/a.md", refs)
	}
}

// Frontmatter reads a key as YAML does: a key named twice under any
// spelling, a frontmatter never closed or not a mapping, and a value that
// is not a scalar are malformed; a value keeps its text.
func TestFrontmatter(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ text, want, err string }{
		"value":            {"---\nverdict: pass\n---\n# R\n", "pass", ""},
		"quoted, comment":  {"---\nverdict: \"pass\" # ok\n---\n", "pass", ""},
		"digits stay text": {"---\nverdict: 0012e3\n---\n", "0012e3", ""},
		"missing":          {"---\ntitle: r\n---\n", "", ""},
		"no frontmatter":   {"verdict: pass\n", "", ""},
		"empty":            {"---\n---\n", "", ""},
		"nested is no key": {"---\nmeta:\n  verdict: blocker\nverdict: pass\n---\n", "pass", ""},
		"twice":            {"---\nverdict: pass\nverdict: blocker\n---\n", "", "it names verdict more than once"},
		"twice, spaced":    {"---\nverdict: pass\nverdict  : blocker\n---\n", "", "it names verdict more than once"},
		"twice, quoted":    {"---\nverdict: pass\n'verdict': blocker\n---\n", "", "it names verdict more than once"},
		"alias key":        {"---\n? &v verdict\n: pass\n? *v\n: blocker\n---\n", "", `its key "v" is not a plain name`},
		"merge key":        {"---\nverdict: pass\n<<: {verdict: blocker}\n---\n", "", `its key "<<" is not a plain name`},
		"number key":       {"---\nverdict: pass\n1: x\n---\n", "", `its key "1" is not a plain name`},
		"after its end":    {"---\nverdict: pass\n...\nverdict: blocker\n---\n", "", "more than one YAML document"},
		"end, then empty":  {"---\nverdict: pass\n...\n---\n", "pass", ""},
		"another twice":    {"---\nverdict: pass\ntitle: a\ntitle: b\n---\n", "", "it names title more than once"},
		"unclosed":         {"---\nverdict: pass\n", "", "no --- closes it"},
		"not a mapping":    {"---\n- verdict\n---\n", "", "not a YAML mapping"},
		"not a scalar":     {"---\nverdict: [pass]\n---\n", "", "verdict is not a single value"},
		"not YAML":         {"---\nverdict: [pass\n---\n", "", "malformed frontmatter"},
	} {
		got, err := Frontmatter(tc.text, "verdict")
		if tc.err == "" && (err != nil || got != tc.want) {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err) || got != "") {
			t.Errorf("%s: %q, %v; want an error saying %q", name, got, err, tc.err)
		}
	}
}

// #65: FrontmatterEntry says whether the key is written plainly, judged at the
// key's own place, never from another value's text.
func TestFrontmatterEntryPlain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, text, value string
		present, plain    bool
	}{
		{"plain", "---\nk: v\n---\n", "v", true, true},
		{"absent", "---\nz: v\n---\n", "", false, false},
		{"blank value", "---\nk:\n---\n", "", true, true},
		{"space before the colon", "---\nk : v\n---\n", "v", true, false},
		{"single quoted", "---\n'k': v\n---\n", "v", true, false},
		{"double quoted", "---\n\"k\": v\n---\n", "v", true, false},
		{"only inside a block scalar", "---\nnote: |\n  k: other/7\n---\n", "", false, false},
		// A bare CR is a line break to YAML, not to the LF split.
		{"bare CR before the key", "---\na: 1\rb: 2\rk: v\n---\n", "v", true, true},
		{"bare CR in a short text", "---\n\r\rk: v\n---", "v", true, true},
		{"CRLF fences", "---\r\nk: v\r\n---\r\n", "v", true, true},
		{"after another key", "---\na: 1\nk: v\n---\n", "v", true, true},
		{"a plain line inside another value", "---\nnote: \"a\n  k: unused\"\n'k': none\n---\n", "none", true, false},
		{"a plain-looking line in a block scalar", "---\nnote: |\n  k: unused\n'k': none\n---\n", "none", true, false},
	} {
		e, err := FrontmatterEntry(c.text, "k")
		if err != nil || e.Value != c.value || e.Present != c.present || e.Plain != c.plain {
			t.Errorf("%s: got %q present %v plain %v (%v); want %q present %v plain %v", c.name, e.Value, e.Present, e.Plain, err, c.value, c.present, c.plain)
		}
	}
}

// #65: a quoted value is told from a plain one.
func TestFrontmatterEntryQuoted(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{"---\nk: none\n---\n": false, "---\nk: 'none'\n---\n": true, "---\nk: \"none\"\n---\n": true, "---\nk: |\n  none\n---\n": true} {
		if e, err := FrontmatterEntry(text, "k"); err != nil || e.Quoted != want {
			t.Errorf("%q: quoted %v (%v); want %v", text, e.Quoted, err, want)
		}
	}
}
