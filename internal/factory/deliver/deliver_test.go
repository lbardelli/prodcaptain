package deliver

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
	"strings"
	"syscall"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// crashEnv makes the test binary a driver that runs the built-in it names, on
// the input on stdin, and is killed right after the built-in's external write.
const crashEnv = "PRODCAPTAIN_TEST_CRASH"

func TestMain(m *testing.M) {
	if name := os.Getenv(crashEnv); name != "" {
		var in steps.Input
		if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
			panic(err)
		}
		d := Deliverer{wrote: func() {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}}
		res, err := d.builtins()[name](context.Background(), in)
		fmt.Printf("%s was not killed: %+v, %v\n", name, res, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

const issueBranch = "feat/issue-7-add-a-thing"

// fixture is a run of the project demo, whose worktree has one commit on main,
// pushed to a bare remote, and whose gh is the recording stub.
type fixture struct {
	worktree, remote, runDir string
	gh                       *ghtest.Stub
	d                        Deliverer
}

func setup(t *testing.T) fixture {
	t.Helper()
	worktree, remote := gittest.Clone(t)
	// The remote logs each change of a branch, so a test can count pushes.
	gittest.Git(t, remote, "config", "core.logAllRefUpdates", "always")
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	f := fixture{worktree: worktree, remote: remote, runDir: filepath.Join(home, "runs", "demo", "run-1"), gh: ghtest.New(t)}

	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60, "not_applicable_reason": "nothing to test yet"}]}`)
	schema, err := fs.ReadFile(prodcaptain.Content, "schemas/check-result.json")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.runDir, stateio.SnapshotDir, "schemas", "check-result.json"), string(schema))
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "develop-issue", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	writeFile(t, filepath.Join(f.runDir, handoff.File),
		`{"status": "done", "reason": null, "summary": "Added a thing.", "addressed_ids": [], "db_changes": ["0001.sql"], "operator_actions": []}`)

	f.d = Deliverer{
		Env:   append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home, f.gh.Env()),
		Pacer: &ghx.Pacer{Clock: ghtest.NewClock()},
	}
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

// input is the input of a step with the given ID and with: keys and values.
func (f fixture) input(step string, with ...string) steps.Input {
	in := steps.Input{StepID: step, RunDir: f.runDir, ProjectRoot: f.worktree, WorkingDir: f.worktree, With: map[string]string{}}
	for i := 0; i < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	return in
}

// run runs a built-in to an outcome.
func (f fixture) run(t *testing.T, name string, in steps.Input) steps.Result {
	t.Helper()
	res, err := f.d.builtins()[name](context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// ok runs a built-in that must succeed with the given result.
func (f fixture) ok(t *testing.T, name string, in steps.Input, result string) map[string]string {
	t.Helper()
	res := f.run(t, name, in)
	if res.Outcome.Status != steps.StatusOK || res.Captures["result"] != result {
		t.Fatalf("%s: %+v; want ok, %s", name, res, result)
	}
	return res.Captures
}

// refused runs a built-in that must fail with a reason that holds each of
// says, and a next action.
func (f fixture) refused(t *testing.T, name string, in steps.Input, says ...string) {
	t.Helper()
	res := f.run(t, name, in)
	if res.Outcome.Status != steps.StatusFailed || res.Outcome.Next == "" {
		t.Fatalf("%s: %+v; want failed, with a next action", name, res)
	}
	for _, s := range says {
		if !strings.Contains(res.Outcome.Reason, s) {
			t.Errorf("%s failed with %q; want it to say %q", name, res.Outcome.Reason, s)
		}
	}
}

// crash runs a built-in in a driver that is killed right after its write.
func (f fixture) crash(t *testing.T, name string, in steps.Input) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env, cmd.Stdin = append(f.d.Env, crashEnv+"="+name), bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("the driver ended with %v, %s; want it killed after the write", err, out)
	}
}

func (f fixture) ledger(t *testing.T) Ledger {
	t.Helper()
	l, err := ReadLedger(f.runDir)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// git runs git in dir and returns its output, trimmed.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, dir, args...))
}

// count is the number of the stub's calls that begin with prefix.
func (f fixture) count(t *testing.T, prefix string) int {
	t.Helper()
	n := 0
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), prefix) {
			n++
		}
	}
	return n
}

func (f fixture) branchInput() steps.Input {
	return f.input("branch", "issue", "7", "title", "Add a thing!")
}

func (f fixture) commitInput() steps.Input {
	return f.input("commit", "issue", "7", "title", "Add a thing!")
}

// changed puts the worktree on the issue's branch, with a change every check
// passed on.
func (f fixture) changed(t *testing.T) {
	t.Helper()
	f.ok(t, BranchName, f.branchInput(), "created")
	writeFile(t, filepath.Join(f.worktree, "thing.txt"), "thing\n")
	f.certify(t)
}

func (f fixture) certify(t *testing.T) {
	t.Helper()
	if _, err := (checks.Runner{Getenv: f.d.getenv}).Run(context.Background(), f.input("checks")); err != nil {
		t.Fatal(err)
	}
}

// The branch has Old Factory's name for the issue, so its branches are
// found again.
func TestIssueBranch(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]string{
		"Add a thing!": issueBranch,
		"  É: «ß» ":    "feat/issue-7",
		"Port delivery with reconciliation: deliver.* and comment.post": "feat/issue-7-port-delivery-with-reconciliation-deliver-and-comm",
		strings.Repeat("a", 49) + " b":                                  "feat/issue-7-" + strings.Repeat("a", 49),
	} {
		if got := IssueBranch(7, title); got != want {
			t.Errorf("IssueBranch(7, %q) = %s; want %s", title, got, want)
		}
	}
}

// A new branch starts at origin's base as it is now. An existing one, here or
// only on origin, is reused with its commits, unless it doesn't descend from
// the base or origin's has commits the local one lacks. Uncommitted changes
// and the base branch itself are refused.
func TestBranchReuse(t *testing.T) {
	t.Parallel()
	f := setup(t)
	writeFile(t, filepath.Join(f.worktree, "dirty"), "x\n")
	f.refused(t, BranchName, f.branchInput(), "uncommitted changes")
	if err := os.Remove(filepath.Join(f.worktree, "dirty")); err != nil {
		t.Fatal(err)
	}
	f.refused(t, BranchName, f.input("branch", "branch", "main"), "base branch main")

	// Someone else's commit, which this checkout hasn't fetched.
	base := git(t, f.remote, "commit-tree", "-p", "main", "-m", "theirs", "main^{tree}")
	git(t, f.remote, "update-ref", "refs/heads/main", base)
	if got := f.ok(t, BranchName, f.branchInput(), "created"); got["branch"] != issueBranch || got["head"] != base {
		t.Fatalf("created %v; want %s at origin's new main %s", got, issueBranch, base)
	}
	f.ok(t, BranchName, f.branchInput(), "current")

	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "work")
	work := git(t, f.worktree, "rev-parse", "HEAD")
	git(t, f.worktree, "switch", "-q", "main")
	if got := f.ok(t, BranchName, f.branchInput(), "reused"); got["head"] != work {
		t.Errorf("local branch: at %s; want its own commit %s", got["head"], work)
	}

	git(t, f.worktree, "push", "-q", "origin", issueBranch)
	git(t, f.worktree, "switch", "-q", "main")
	git(t, f.worktree, "branch", "-q", "-D", issueBranch)
	git(t, f.worktree, "update-ref", "-d", "refs/remotes/origin/"+issueBranch)
	if got := f.ok(t, BranchName, f.branchInput(), "reused"); got["head"] != work {
		t.Errorf("origin's branch: at %s; want its commit %s", got["head"], work)
	}

	far := git(t, f.remote, "commit-tree", "-p", work, "-m", "far", work+"^{tree}")
	git(t, f.remote, "update-ref", "refs/heads/"+issueBranch, far)
	f.refused(t, BranchName, f.branchInput(), "has commits the local branch")

	git(t, f.worktree, "switch", "-q", "--orphan", "other")
	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "unrelated")
	git(t, f.worktree, "switch", "-q", "main")
	f.refused(t, BranchName, f.input("branch", "branch", "other"), "doesn't descend from origin/main")
}

// Killed right after the commit, the step finds it by its trailer on resume
// and makes no other. The next attempt of the step makes its own.
func TestCrashAfterCommit(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	f.crash(t, CommitName, f.commitInput())
	head := git(t, f.worktree, "rev-parse", "HEAD")
	if l := f.ledger(t); len(l.Commits) != 0 {
		t.Fatalf("ledger %+v; want the kill before the commit is recorded", l)
	}

	got := f.ok(t, CommitName, f.commitInput(), "skipped")
	if n := git(t, f.worktree, "rev-list", "--count", "origin/main..HEAD"); n != "1" || got["sha"] != head {
		t.Errorf("%s commits, at %s; want one, %s", n, got["sha"], head)
	}
	want := "feat: implement #7 - Add a thing!\n\nFactory-Run: run-1\nFactory-Step: run-1/commit/1\nFactory-Issue: #7"
	if msg := git(t, f.worktree, "log", "-1", "--format=%B"); msg != want {
		t.Errorf("message %q; want %q", msg, want)
	}
	if l := f.ledger(t); len(l.Commits) != 1 || l.Commits[0] != (Commit{Step: "run-1/commit/1", SHA: head, Tree: got["tree_sha"]}) {
		t.Errorf("ledger %+v; want the one commit %s", l, head)
	}
	if s := git(t, f.worktree, "status", "--porcelain"); s != "" {
		t.Errorf("status %q; want a clean worktree", s)
	}

	writeFile(t, filepath.Join(f.worktree, "thing.txt"), "fixed\n")
	f.certify(t)
	f.refused(t, CommitName, f.commitInput(), "already carries Factory-Step run-1/commit/1")
	second := f.input("commit", "pr", "9", "subject", "fix: address\nFactory-Run: forged", "attempt", "2")
	f.ok(t, CommitName, second, "committed")
	want = "fix: address Factory-Run: forged\n\nFactory-Run: run-1\nFactory-Step: run-1/commit/2\nFactory-PR: #9"
	if msg := git(t, f.worktree, "log", "-1", "--format=%B"); msg != want {
		t.Errorf("second message %q; want %q", msg, want)
	}
	f.refused(t, CommitName, f.input("other", "issue", "7", "title", "t"), "nothing to commit")
}

// The commit holds exactly the tree the checks passed on. No hook runs, not
// even one an agent wrote where core.hooksPath points; staged changes that the
// commit would lose are refused, and so is a file git converts. A signing
// operator's commit is signed.
func TestCommitIsTheCertifiedTree(t *testing.T) {
	t.Parallel()
	f := setup(t)
	git(t, f.worktree, "config", "core.hooksPath", "hooks")
	f.ok(t, BranchName, f.branchInput(), "created")
	ran := filepath.Join(t.TempDir(), "ran")
	for _, hook := range []string{"pre-commit", "reference-transaction", "post-index-change", "pre-push"} {
		path := filepath.Join(f.worktree, "hooks", hook)
		writeFile(t, path, "#!/bin/sh\necho "+hook+" >> '"+ran+"'\n")
		if err := os.Chmod(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	thing := filepath.Join(f.worktree, "thing.txt")
	writeFile(t, thing, "thing\n")
	f.refused(t, CommitName, f.commitInput(), "go-test missing", "secret-scan missing")

	f.certify(t)
	writeFile(t, thing, "changed after the checks\n")
	f.refused(t, CommitName, f.commitInput(), "go-test stale", "secret-scan stale")

	f.certify(t)
	git(t, f.worktree, "-c", "core.hooksPath=/dev/null", "rm", "-q", "--cached", "README.md")
	f.refused(t, CommitName, f.commitInput(), "staged changes")
	// What a commit stopped after it wrote the index leaves.
	git(t, f.worktree, "-c", "core.hooksPath=/dev/null", "add", "-A")

	attributes := filepath.Join(f.worktree, ".git", "info", "attributes")
	writeFile(t, attributes, "*.txt filter=lfs\n")
	f.refused(t, CommitName, f.commitInput(), "thing.txt (its filter attribute is lfs)")
	writeFile(t, attributes, "*.txt text eol=lf\n")

	key := filepath.Join(t.TempDir(), "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	for _, kv := range [][2]string{{"commit.gpgSign", "true"}, {"gpg.format", "ssh"}, {"user.signingKey", key}} {
		git(t, f.worktree, "config", kv[0], kv[1])
	}
	got := f.ok(t, CommitName, f.commitInput(), "committed")
	if tree := git(t, f.worktree, "rev-parse", "HEAD^{tree}"); tree != got["tree_sha"] {
		t.Errorf("HEAD's tree is %s; want the certified %s", tree, got["tree_sha"])
	}
	if _, err := os.Stat(filepath.Join(f.runDir, checks.CertDir, got["tree_sha"], "secret-scan.json")); err != nil {
		t.Errorf("the checks of the commit's tree: %v", err)
	}
	if c := git(t, f.worktree, "cat-file", "commit", "HEAD"); !strings.Contains(c, "BEGIN SSH SIGNATURE") {
		t.Errorf("commit %s; want it signed", c)
	}
	f.ok(t, PushName, f.input("push"), "pushed")
	if data, err := os.ReadFile(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("hooks ran: %s (%v); want none", data, err)
	}
}

// A planted secret refuses the commit (P10), both before the checks ran and
// after the scan found it, and names it only by its check.
func TestPlantedSecretRefusesCommit(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	before := git(t, f.worktree, "rev-parse", "HEAD")
	planted := "hunter2" + "hunter2" // put together so that this file is no hit
	text := "password: " + planted + "\n"
	conf := filepath.Join(f.worktree, "conf.yaml")
	writeFile(t, conf, text)

	f.refused(t, CommitName, f.commitInput(), "secret-scan missing")
	f.certify(t)
	f.refused(t, CommitName, f.commitInput(), "secret-scan failed")
	if res := f.run(t, CommitName, f.commitInput()); strings.Contains(fmt.Sprintf("%+v", res), planted) {
		t.Errorf("%+v holds the planted value", res)
	}
	if head := git(t, f.worktree, "rev-parse", "HEAD"); head != before || len(f.ledger(t).Commits) != 0 {
		t.Fatalf("HEAD went from %s to %s; want no commit", before, head)
	}

	writeFile(t, conf, "password: ${PASSWORD}\n")
	f.certify(t)
	f.ok(t, CommitName, f.commitInput(), "committed")
}

// Killed right after the push, the step finds its commit on origin on resume
// and pushes nothing.
func TestCrashAfterPush(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	head := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]
	f.crash(t, PushName, f.input("push"))
	if l := f.ledger(t); l.Pushed != "" {
		t.Fatalf("ledger %+v; want the kill before the push is recorded", l)
	}

	f.ok(t, PushName, f.input("push"), "skipped")
	pushes := strings.Split(git(t, f.remote, "reflog", "show", "--format=%H", "refs/heads/"+issueBranch), "\n")
	if len(pushes) != 1 || pushes[0] != head {
		t.Errorf("origin's branch was pushed %v; want once, %s", pushes, head)
	}
	if l := f.ledger(t); l.Pushed != head {
		t.Errorf("ledger %+v; want %s pushed", l, head)
	}
}

// A push that would lose commits on origin is refused and changes nothing
// there. The base branch, origin's default branch and tags are never pushed,
// nor is anything to another repository than the one origin fetches from.
func TestPushNeverForces(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	f.ok(t, CommitName, f.commitInput(), "committed")
	git(t, f.worktree, "tag", "-a", "-m", "v1", "v1")
	git(t, f.worktree, "config", "push.followTags", "true")
	f.ok(t, PushName, f.input("push"), "pushed")
	if tags := git(t, f.remote, "tag"); tags != "" {
		t.Errorf("origin has the tags %s; want none", tags)
	}

	theirs := git(t, f.remote, "commit-tree", "-p", "main", "-m", "theirs", "main^{tree}")
	git(t, f.remote, "update-ref", "refs/heads/"+issueBranch, theirs)
	f.refused(t, PushName, f.input("push"), "never forces")
	if at := git(t, f.remote, "rev-parse", "refs/heads/"+issueBranch); at != theirs {
		t.Errorf("origin's branch is at %s; want it left at %s", at, theirs)
	}

	f.refused(t, PushName, f.input("push", "branch", "main"), "base branch main")
	git(t, f.remote, "update-ref", "refs/heads/trunk", "main")
	git(t, f.remote, "symbolic-ref", "HEAD", "refs/heads/trunk")
	git(t, f.worktree, "switch", "-q", "-c", "trunk")
	f.refused(t, PushName, f.input("push", "branch", "trunk"), "default branch trunk")
	f.refused(t, PushName, f.input("push"), "not on the branch "+issueBranch)

	git(t, f.worktree, "switch", "-q", issueBranch)
	git(t, f.worktree, "config", "--add", "remote.origin.pushurl", "https://user:token@example.invalid/o/other.git")
	res := f.run(t, PushName, f.input("push"))
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "pushes to example.invalid/o/other") || strings.Contains(res.Outcome.Reason, "token") {
		t.Errorf("another push URL: %+v; want it refused, without its credential", res)
	}
}

// Every form of a repository's URL gives one identity.
func TestRemoteID(t *testing.T) {
	t.Parallel()
	d := &delivery{in: steps.Input{ProjectRoot: t.TempDir()}}
	for _, u := range []string{"https://github.com/o/r.git", "https://user:pw@GitHub.com:443/o/r/", "git@github.com:o/r.git", "ssh://git@github.com:22/o/r"} {
		if id, err := d.remoteID(u); err != nil || id != "github.com/o/r" {
			t.Errorf("remoteID(%q) = %q, %v; want github.com/o/r", u, id, err)
		}
	}
	if _, err := d.remoteID("https://user:pw@[bad"); err == nil || strings.Contains(err.Error(), "pw") {
		t.Errorf("a malformed URL: %v; want an error without the URL", err)
	}
}

// listed is gh pr list's answer with one pull request.
func listed(number int, state, base string, fork bool) string {
	return fmt.Sprintf(`[{"number": %d, "url": "https://github.com/o/r/pull/%d", "state": %q, "baseRefName": %q, "isCrossRepository": %t}]`, number, number, state, base, fork)
}

const created = "https://github.com/o/r/pull/12\n"

// Killed right after the pull request is created, the step finds it on resume
// and creates no other.
func TestCrashAfterPR(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: "[]"})
	f.gh.On(t, "pr list", ghtest.Reply{Stdout: listed(12, "OPEN", "main", false)})
	f.gh.On(t, "pr create", ghtest.Reply{Stdout: created})
	in := f.input("pr", "issue", "7", "title", "Add a thing!")
	f.crash(t, PRName, in)
	if l := f.ledger(t); l.PR != nil {
		t.Fatalf("ledger %+v; want the kill before the pull request is recorded", l)
	}

	if got := f.ok(t, PRName, in, "reused"); got["number"] != "12" || got["url"] != strings.TrimSpace(created) {
		t.Errorf("reused %v; want #12", got)
	}
	if n := f.count(t, "pr create"); n != 1 {
		t.Errorf("gh pr create ran %d times; want once", n)
	}
	if l := f.ledger(t); l.PR == nil || l.PR.Number != 12 {
		t.Errorf("ledger %+v; want #12", l)
	}
}

// An open pull request on the base is reused. One on another base, or a closed
// or merged one, is refused, as is a list that can't be read. A fork's counts
// for nothing. A new one names its base and head, and its body is the handoff.
func TestPRReuse(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	in := f.input("pr", "issue", "7", "title", "Add a thing!")
	once := func(stdout string) { f.gh.Once(t, "pr list", ghtest.Reply{Stdout: stdout}) }

	once(listed(3, "OPEN", "main", false))
	if got := f.ok(t, PRName, in, "reused"); got["number"] != "3" {
		t.Errorf("reused %v; want #3", got)
	}
	once(listed(4, "OPEN", "dev", false))
	f.refused(t, PRName, in, "#4", "targets dev, not main")
	once(listed(5, "CLOSED", "main", false))
	f.refused(t, PRName, in, "#5", "closed")
	once(listed(6, "MERGED", "main", false))
	f.refused(t, PRName, in, "#6", "merged")
	once("")
	f.refused(t, PRName, in, "no list of pull requests")
	f.gh.Once(t, "pr list", ghtest.Reply{Stderr: "HTTP 403: Forbidden (https://api.github.com/graphql)\n", Code: 1})
	f.refused(t, PRName, in, "permission denied")
	if n := f.count(t, "pr create"); n != 0 {
		t.Fatalf("gh pr create ran %d times; want never", n)
	}

	once(listed(8, "OPEN", "main", true))
	f.gh.On(t, "pr create", ghtest.Reply{Stdout: created})
	f.ok(t, PRName, in, "created")
	calls := f.gh.Calls(t)
	last := calls[len(calls)-1]
	if args := strings.Join(last.Args, " "); args != "pr create --repo o/r --base main --head "+issueBranch+" --title Add a thing! --body-file -" {
		t.Errorf("gh %s", args)
	}
	want := "Closes #7\n\n## Summary\nAdded a thing.\n\n## DB changes\n- 0001.sql\n\n## Operator actions\nNone.\n"
	if last.Stdin != want {
		t.Errorf("body %q; want %q", last.Stdin, want)
	}
}

const (
	marker     = "<!-- factory:run-1:readiness:1 -->"
	listPrefix = "api --include --paginate repos/o/r/issues/12/comments"
	postPrefix = "api --include --method POST repos/o/r/issues/12/comments"
)

func answer(body string) ghtest.Reply {
	return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body}
}

// Killed right after the comment is posted, the step finds it by its marker on
// resume and posts no other. Once its ID is in the ledger, the step doesn't
// even ask.
func TestCommentCrashAfterPost(t *testing.T) {
	t.Parallel()
	f := setup(t)
	// Someone who quotes the marker has not posted the comment.
	quote := `{"id": 1, "html_url": "u1", "body": "see ` + marker + `"}`
	f.gh.Once(t, listPrefix, answer("["+quote+"]"))
	f.gh.On(t, listPrefix, answer("["+quote+`, {"id": 99, "html_url": "u99", "body": "`+marker+`\r\nReady."}]`))
	f.gh.On(t, postPrefix, answer(`{"id": 99, "html_url": "u99"}`))
	in := f.input("readiness", "pr", "12", "body", "Ready.")
	f.crash(t, CommentName, in)
	if l := f.ledger(t); len(l.Comments) != 0 {
		t.Fatalf("ledger %+v; want the kill before the comment is recorded", l)
	}
	calls := f.gh.Calls(t)
	var sent map[string]string
	if err := json.Unmarshal([]byte(calls[len(calls)-1].Stdin), &sent); err != nil || sent["body"] != marker+"\nReady." {
		t.Errorf("posted %v (%v); want the marker, then the body", sent, err)
	}

	if got := f.ok(t, CommentName, in, "found"); got["id"] != "99" {
		t.Errorf("found %v; want 99", got)
	}
	if l := f.ledger(t); len(l.Comments) != 1 || l.Comments[0] != (Comment{Marker: marker, ID: 99, URL: "u99"}) {
		t.Errorf("ledger %+v; want the comment 99", l)
	}
	before := len(f.gh.Calls(t))
	f.ok(t, CommentName, in, "found")
	if after := len(f.gh.Calls(t)); after != before {
		t.Errorf("gh ran %d more times for a recorded comment; want none", after-before)
	}
	if n := f.count(t, postPrefix); n != 1 {
		t.Errorf("the comment was posted %d times; want once", n)
	}
}

// Without a list of the comments it can read, the step posts nothing.
func TestCommentListFailsClosed(t *testing.T) {
	t.Parallel()
	f := setup(t)
	in := f.input("readiness", "pr", "12", "body", "Ready.")
	for name, reply := range map[string]ghtest.Reply{
		"gh fails":       {Stderr: "error connecting to api.github.com\n", Code: 1},
		"a failed page":  {Header: ghtest.Head("502 Bad Gateway"), Stdout: "[]", Stderr: "gh: HTTP 502\n", Code: 1},
		"nothing":        {},
		"an empty page":  answer(""),
		"null":           answer("null"),
		"not a list":     answer(`{"message": "ok"}`),
		"not JSON":       answer("<html>"),
		"not a comment":  answer(`[{}]`),
		"no headers, []": {Stdout: "[]"},
	} {
		f.gh.Once(t, listPrefix, reply)
		res := f.run(t, CommentName, in)
		if res.Outcome.Status != steps.StatusFailed || res.Outcome.Next == "" {
			t.Errorf("%s: %+v; want failed, with a next action", name, res)
		}
	}
	if n := f.count(t, postPrefix); n != 0 {
		t.Fatalf("the comment was posted %d times; want never", n)
	}

	f.gh.On(t, listPrefix, answer("[]"))
	f.gh.On(t, postPrefix, answer(`{"id": 5, "html_url": "u5"}`))
	f.ok(t, CommentName, in, "posted")
}
