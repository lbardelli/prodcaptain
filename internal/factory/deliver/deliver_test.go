package deliver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx"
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
		`{"status": "done", "reason": null, "summary": "Added a thing.", "addressed_ids": [], "db_changes": ["0001.sql"], "operator_actions": [],
  "assumptions": [{"text": "a thing has one\nowner", "source": "docs/journeys.md#j3"}, {"text": "no retry", "source": null}], "follow_ups": ["add a second thing"],
  "guide_disposition": {"status": "updated", "detail": "Runs: things"},
  "production_evidence": [{"requirement": "PR-1 one owner", "verification": "TestOwner", "result": "passed"}, {"requirement": "PR-2 no\nretry", "verification": "go vet", "result": "clean"}],
  "release_checks_due": []}`)

	// The remote stands for github.repo, so it is what GitHub gives as its URL.
	view, _ := json.Marshal(map[string]string{"url": remote, "sshUrl": "git@example.invalid:o/r.git"})
	f.gh.On(t, "repo view o/r --json url,sshUrl", ghtest.Reply{Stdout: string(view)})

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

// rerun is f as a new run of the same workflow, with nothing of f's that the
// new run has to make itself: no ledger and no check results.
func (f fixture) rerun(t *testing.T, id string) fixture {
	t.Helper()
	from := f.runDir
	f.runDir = filepath.Join(filepath.Dir(from), id)
	if err := os.CopyFS(f.runDir, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{LedgerFile, checks.CertDir} {
		if err := os.RemoveAll(filepath.Join(f.runDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// J9.5: the journey builder writes its documents before its docs branch.
// The branch takes the files with.carry names onto it, uncommitted, and a
// change to any other file still refuses it, naming the file.
func TestBranchCarriesNamedFiles(t *testing.T) {
	t.Parallel()
	f := setup(t)
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.md"), "# User journeys\n")
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.json"), "{}\n")
	writeFile(t, filepath.Join(f.worktree, "notes.txt"), "mine\n")
	carry := "docs/journeys.md, docs/journeys.json,docs/plans/journeys.contracts.json"
	f.refused(t, BranchName, f.input("branch", "branch", "docs/journeys-run-1", "carry", carry), "uncommitted changes: ?? notes.txt")
	if got := git(t, f.worktree, "branch", "--show-current"); got != "main" {
		t.Fatalf("the refused step moved the worktree to %s", got)
	}
	if err := os.Remove(filepath.Join(f.worktree, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	f.refused(t, BranchName, f.input("branch", "branch", "docs/journeys-run-1"), "uncommitted changes: ?? docs/journeys.json, ?? docs/journeys.md")
	f.ok(t, BranchName, f.input("branch", "branch", "docs/journeys-run-1", "carry", carry), "created")
	if got := git(t, f.worktree, "branch", "--show-current"); got != "docs/journeys-run-1" {
		t.Errorf("the worktree is on %s; want the docs branch", got)
	}
	if got := git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); got != "?? docs/journeys.json\n?? docs/journeys.md" {
		t.Errorf("status %q; want both documents carried, uncommitted", got)
	}
}

// The files a branch carries, when git would refuse the switch, the commit
// would refuse the index, or the pull request would hold more than them: the
// step refuses, SaveBlock says so beforehand, and following the steps both
// give, exactly as they are written, clears it. The file is on main in a
// version of its own, and so is a listed one with no change here, which stops
// nothing.
func TestBranchOverACarriedFile(t *testing.T) {
	t.Parallel()
	const branch = "docs/contracts-run-1"
	for name, tt := range map[string]struct {
		// before changes the repository, once main is a commit ahead of the
		// checkout; ahead tells that the checkout is brought up to it first.
		before func(t *testing.T, w string)
		ahead  bool
		// tracked puts the file, and docs/gone.md, which the run deleted, in
		// the checkout's commit too, in versions main changed since.
		tracked bool
		// folder carries docs/old/new.md, a new file in a folder whose one
		// tracked file main removed since.
		folder bool
		reason string
		result string // of the step at last; "" is created
	}{
		"main has another version, and a third is staged": {reason: "would overwrite uncommitted files that differ there: docs/brief.md",
			before: func(t *testing.T, w string) {
				writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Staged\n")
				git(t, w, "add", "docs/brief.md")
			}},
		"main has other versions of a tracked file and a deleted one, and pull rebases": {tracked: true,
			reason: "would overwrite uncommitted files that differ there: docs/brief.md, docs/gone.md",
			before: func(t *testing.T, w string) { git(t, w, "config", "pull.rebase", "true") }},
		"a tracked file, which main has another version of, is staged": {tracked: true,
			reason: "would overwrite uncommitted files that differ there: docs/brief.md, docs/gone.md",
			before: func(t *testing.T, w string) {
				writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Staged\n")
				git(t, w, "add", "docs/brief.md")
			}},
		"main removed the folder of a new file": {folder: true,
			reason: "would overwrite uncommitted files that differ there: docs/brief.md"},
		"a version is staged, and nothing stops the switch": {reason: "the index holds changes staged for docs/brief.md", ahead: true,
			before: func(t *testing.T, w string) {
				writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Staged\n")
				git(t, w, "add", "docs/brief.md")
			}},
		"a version is staged, and the branch can be reused": {reason: "the index holds changes staged for docs/brief.md", ahead: true, result: "reused",
			before: func(t *testing.T, w string) {
				git(t, w, "branch", branch)
				writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Staged\n")
				git(t, w, "add", "docs/brief.md")
			}},
		"main has another version, and another checkout is on it": {reason: "would overwrite uncommitted files that differ there: docs/brief.md",
			before: func(t *testing.T, w string) {
				git(t, w, "switch", "-q", "--detach")
				git(t, w, "worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), "main")
			}},
		"another checkout is on the branch": {reason: "is on the branch " + branch, ahead: true, result: "reused",
			before: func(t *testing.T, w string) {
				git(t, w, "worktree", "add", "-q", "-b", branch, filepath.Join(t.TempDir(), "an other"))
			}},
		"another checkout is on the branch, which holds another change": {reason: "holds other changes", ahead: true,
			before: func(t *testing.T, w string) {
				commitOn(t, w, branch, "notes.txt", "mine\n")
				git(t, w, "worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), branch)
			}},
		"a checkout that is gone was on the branch": {reason: "is on the branch " + branch, ahead: true, result: "reused",
			before: func(t *testing.T, w string) {
				other := filepath.Join(t.TempDir(), "other")
				git(t, w, "worktree", "add", "-q", "-b", branch, other)
				if err := os.RemoveAll(other); err != nil {
					t.Fatal(err)
				}
			}},
		"the branch holds another version of a file with no change here": {reason: "or other versions of the files, which the pull request would hold too: docs/clean.md", ahead: true,
			before: func(t *testing.T, w string) { commitOn(t, w, branch, "docs/clean.md", "unapproved\n") }},
		"the branch holds another change, the checkout is on it, and a version is staged": {reason: "holds other changes", ahead: true,
			before: func(t *testing.T, w string) {
				commitOn(t, w, branch, "notes.txt", "mine\n")
				git(t, w, "switch", "-q", branch)
				writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Staged\n")
				git(t, w, "add", "docs/brief.md")
			}},
		"main has another version": {reason: "off origin/main would overwrite uncommitted files that differ there: docs/brief.md"},
		"the branch is behind main": {reason: "doesn't descend from origin/main",
			before: func(t *testing.T, w string) { git(t, w, "branch", "--no-track", branch, "HEAD") }},
		"the branch is behind main, and the checkout on it": {reason: "doesn't descend from origin/main",
			before: func(t *testing.T, w string) { git(t, w, "switch", "-q", "-c", branch) }},
		"the branch is behind origin's": {reason: "has commits the local branch", ahead: true,
			before: func(t *testing.T, w string) {
				later := git(t, w, "commit-tree", "-p", "HEAD", "-m", "later", "HEAD^{tree}")
				git(t, w, "push", "-q", "origin", later+":refs/heads/"+branch)
				git(t, w, "fetch", "-q", "origin")
				git(t, w, "branch", "--no-track", branch, "HEAD")
			}},
		"the branch has the run's version, and the checkout doesn't": {reason: "the switch to the branch " + branch + " would overwrite uncommitted files that differ there: docs/brief.md", ahead: true,
			before: func(t *testing.T, w string) { commitOn(t, w, branch, "docs/brief.md", "# Ours\n") }},
		"the branch has another version": {reason: "which the pull request would hold too: docs/brief.md", ahead: true,
			before: func(t *testing.T, w string) { commitOn(t, w, branch, "docs/brief.md", "# Earlier\n") }},
		"the branch holds another change": {reason: "the branch " + branch + " holds other changes, or other versions of the files, which the pull request would hold too: notes.txt", ahead: true,
			before: func(t *testing.T, w string) { commitOn(t, w, branch, "notes.txt", "mine\n") }},
		"the branch holds another change, and the checkout is on it": {reason: "which the pull request would hold too: notes.txt", ahead: true,
			before: func(t *testing.T, w string) {
				commitOn(t, w, branch, "notes.txt", "mine\n")
				git(t, w, "switch", "-q", branch)
			}},
		"the branch holds another change, on origin only": {reason: "which the pull request would hold too: notes.txt", ahead: true,
			before: func(t *testing.T, w string) {
				commitOn(t, w, branch, "notes.txt", "mine\n")
				git(t, w, "push", "-q", "origin", branch)
				git(t, w, "branch", "-q", "-D", branch)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			w, file, gone := f.worktree, filepath.Join(f.worktree, "docs", "brief.md"), filepath.Join(f.worktree, "docs", "gone.md")
			if tt.tracked {
				writeFile(t, file, "# Base\n")
				writeFile(t, gone, "base\n")
			}
			if tt.folder {
				writeFile(t, filepath.Join(w, "docs", "old", "keep.md"), "keep\n")
			}
			writeFile(t, filepath.Join(w, "docs", "clean.md"), "old\n")
			git(t, w, "add", "docs")
			git(t, w, "commit", "-q", "-m", "clean")
			if tt.folder {
				git(t, w, "rm", "-q", "docs/old/keep.md")
			}
			writeFile(t, filepath.Join(w, "docs", "clean.md"), "new\n")
			writeFile(t, file, "# Theirs\n")
			if tt.tracked {
				writeFile(t, gone, "theirs\n")
			}
			git(t, w, "add", "docs")
			git(t, w, "commit", "-q", "-m", "theirs")
			git(t, w, "push", "-q", "origin", "main")
			git(t, w, "branch", "--unset-upstream", "main")
			if !tt.ahead {
				git(t, w, "reset", "-q", "--hard", "HEAD^")
			}
			if tt.before != nil {
				tt.before(t, w)
			}
			writeFile(t, file, "# Ours\n")
			carry, want := []string{"docs/brief.md", "docs/clean.md"}, "M docs/brief.md"
			// What the setup run recorded: one path holds a comma, and the part
			// after it names no file of the run.
			only := map[string]string{"docs/brief.md": git(t, w, "hash-object", "-w", "docs/brief.md"), "docs/spec,notes.txt": "",
				"docs/clean.md": git(t, w, "rev-parse", "refs/remotes/origin/main:docs/clean.md")}
			if tt.tracked {
				if err := os.Remove(gone); err != nil {
					t.Fatal(err)
				}
				carry, only["docs/gone.md"], want = append(carry, "docs/gone.md"), "", want+"\n D docs/gone.md"
			}
			if tt.folder {
				writeFile(t, filepath.Join(w, "docs", "old", "new.md"), "# New\n")
				carry, only["docs/old/new.md"], want = append(carry, "docs/old/new.md"), git(t, w, "hash-object", "-w", "docs/old/new.md"), want+"\n?? docs/old/"
			}
			recorded, err := json.Marshal(only)
			if err != nil {
				t.Fatal(err)
			}
			listed, err := json.Marshal(carry)
			if err != nil {
				t.Fatal(err)
			}
			block := func() *Block {
				t.Helper()
				b, err := SaveBlock(context.Background(), gitx.Repo{Dir: w, Env: gittest.Env(os.Environ())}, branch, "main", carry, nil, only)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			in := f.input("branch", "branch", branch, "carry", string(listed), "only", string(recorded))
			b := block()
			if b == nil || !strings.Contains(b.Reason, tt.reason) {
				t.Fatalf("SaveBlock: %+v; want %q", b, tt.reason)
			}
			f.refused(t, Branch2Name, in, tt.reason)

			// Each step's commands, exactly as they are written, with git's
			// gc removing every object no ref names after each one, as the
			// fetch of a pull can start it once they are old enough.
			for _, step := range b.Steps {
				for i, command := range strings.Split(step, "`") {
					if i%2 == 0 || strings.Contains(command, "<path>") {
						continue
					}
					cmd := exec.Command("/bin/sh", "-c", command)
					cmd.Dir, cmd.Env = w, gittest.Env(os.Environ())
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("%s, of the steps %q: %v\n%s", command, b.Steps, err, out)
					}
					git(t, w, "gc", "--quiet", "--prune=now")
				}
			}
			if b := block(); b != nil {
				t.Errorf("SaveBlock once its steps were followed: %+v; want none", b)
			}
			if kept := git(t, w, "for-each-ref", "refs/prodcaptain/"); kept != "" {
				t.Errorf("refs once the steps were followed: %q; want none left", kept)
			}
			f.ok(t, Branch2Name, in, cmp.Or(tt.result, "created"))
			if got := strings.TrimSpace(git(t, w, "status", "--porcelain")); got != want {
				t.Errorf("status %q; want %q, the run's files carried over main's", got, want)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != "# Ours\n" {
				t.Errorf("docs/brief.md: %q, %v; want the run's version", got, err)
			}
			// deliver.commit takes the worktree's files, and refuses an index
			// that holds neither them nor HEAD.
			if staged := git(t, w, "diff", "--cached", "--name-only"); staged != "" {
				t.Errorf("staged once the steps were followed: %q; want nothing", staged)
			}
		})
	}
}

// A carried file can't go under a file main now holds where its folder must
// be: the steps say so first, naming that file, whether or not another file
// makes the checkout come up to date, and deliver.branch@2 refuses too.
func TestBranchUnderAFileOfMain(t *testing.T) {
	t.Parallel()
	for name, carry := range map[string][]string{
		"the new file alone":       {"docs/old/new.md"},
		"with a file to set aside": {"docs/brief.md", "docs/old/new.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			w := f.worktree
			writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Base\n")
			writeFile(t, filepath.Join(w, "docs", "old", "keep.md"), "keep\n")
			git(t, w, "add", "docs")
			git(t, w, "commit", "-q", "-m", "base")
			git(t, w, "rm", "-q", "docs/old/keep.md")
			writeFile(t, filepath.Join(w, "docs", "old"), "now a file\n")
			writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Theirs\n")
			git(t, w, "add", "docs")
			git(t, w, "commit", "-q", "-m", "theirs")
			git(t, w, "push", "-q", "origin", "main")
			git(t, w, "reset", "-q", "--hard", "HEAD^")
			if len(carry) > 1 {
				writeFile(t, filepath.Join(w, "docs", "brief.md"), "# Ours\n")
			}
			writeFile(t, filepath.Join(w, "docs", "old", "new.md"), "# New\n")
			b, err := SaveBlock(context.Background(), gitx.Repo{Dir: w, Env: gittest.Env(os.Environ())}, "docs/contracts-run-1", "main", carry, nil, nil)
			if err != nil || b == nil || len(b.Steps) != len(carry) || !strings.HasPrefix(b.Steps[0], "move docs/old on main") {
				t.Fatalf("SaveBlock: %+v, %v; want the file main holds at docs/old moved first", b, err)
			}
			if len(carry) > 1 && !strings.HasPrefix(b.Steps[1], "set docs/brief.md, docs/old/new.md aside") {
				t.Errorf("SaveBlock: %+v; want the files set aside once docs/old is moved", b)
			}
			listed, _ := json.Marshal(carry)
			f.refused(t, Branch2Name, f.input("branch", "branch", "docs/contracts-run-1", "carry", string(listed)), map[int]string{1: "docs/old", 2: "docs/brief.md"}[len(carry)])
		})
	}
}

// deliver.commit@2 commits only the save's pending files of the setup run's
// record, each at its recorded version, and nothing else, whatever changed
// after the branch: not even a file of the record the save didn't list. Each
// refusal's next action, followed, and the checks run again, as a rerun does,
// lets the commit through. deliver.pr@2 then shows only that, as origin/main
// is when it runs.
func TestCommitHoldsTheRecord(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w := f.worktree
	// main moved on once: the branch is made from there.
	writeFile(t, filepath.Join(w, "theirs.md"), "theirs\n")
	git(t, w, "add", "theirs.md")
	git(t, w, "commit", "-q", "-m", "theirs")
	git(t, w, "push", "-q", "origin", "main")
	writeFile(t, filepath.Join(w, "docs", "a.md"), "# A\n")
	writeFile(t, filepath.Join(w, "docs", "b.md"), "# B\n")
	writeFile(t, filepath.Join(w, "docs", "c.md"), "# C\n")
	only := map[string]string{"docs/a.md": git(t, w, "hash-object", "-w", "docs/a.md"), "docs/b.md": git(t, w, "hash-object", "-w", "docs/b.md"),
		"docs/c.md": git(t, w, "hash-object", "-w", "docs/c.md")}
	if err := os.Remove(filepath.Join(w, "docs", "c.md")); err != nil { // saved before, or discarded
		t.Fatal(err)
	}
	recorded, _ := json.Marshal(only)
	carry := `["docs/a.md", "docs/b.md"]`
	f.ok(t, Branch2Name, f.input("branch", "branch", "docs/contracts-run-1", "carry", carry, "only", string(recorded)), "created")
	commit := f.input("commit", "subject", "docs: save", "carry", carry, "only", string(recorded))
	for name, tt := range map[string]struct {
		change func()
		says   string
		remove string // the file the operator takes out
	}{
		"a pending file is gone":                       {func() { _ = os.Remove(filepath.Join(w, "docs", "b.md")) }, "docs/b.md changed since", ""},
		"a file is edited":                             {func() { writeFile(t, filepath.Join(w, "docs", "a.md"), "edited\n") }, "docs/a.md changed since", ""},
		"another file is added":                        {func() { writeFile(t, filepath.Join(w, "docs", "x.md"), "mine\n") }, "would also hold docs/x.md", "x.md"},
		"a recorded file the save didn't list is back": {func() { writeFile(t, filepath.Join(w, "docs", "c.md"), "# C\n") }, "would also hold docs/c.md", "c.md"},
	} {
		tt.change()
		f.certify(t)
		res := f.run(t, Commit2Name, commit)
		if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, tt.says) || !strings.Contains(res.Outcome.Next, "prodcaptain rerun run-1") {
			t.Fatalf("%s: %+v; want it refused, saying %q, and the save run again", name, res.Outcome, tt.says)
		}
		if _, command, ok := strings.Cut(res.Outcome.Next, "put back the setup run's version of "); ok {
			_, command, _ = strings.Cut(command, " with `")
			command, _, _ = strings.Cut(command, "`")
			cmd := exec.Command("/bin/sh", "-c", command)
			cmd.Dir, cmd.Env = w, gittest.Env(os.Environ())
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %s: %v\n%s", name, command, err, out)
			}
		} else if err := os.Remove(filepath.Join(w, "docs", tt.remove)); err != nil {
			t.Fatal(err)
		}
	}
	f.certify(t)
	f.ok(t, Commit2Name, commit, "committed")
	if got := git(t, w, "show", "--name-only", "--format=", "HEAD"); got != "docs/a.md\ndocs/b.md" {
		t.Errorf("the commit holds %q; want the two recorded files", got)
	}

	// Origin's main moved back since the branch: the pull request would show
	// theirs.md too, and is neither looked for nor opened, until main is back.
	f.ok(t, PushName, f.input("push"), "pushed")
	pr := f.input("pr", "title", "docs: save", "carry", carry, "only", string(recorded))
	git(t, w, "push", "-q", "-f", "origin", "refs/remotes/origin/main^:refs/heads/main")
	f.refused(t, PR2Name, pr, "would also hold theirs.md")
	git(t, w, "push", "-q", "-f", "origin", "HEAD^:refs/heads/main")
	// Another checkout moved origin's branch since the push: GitHub would
	// show its commit, which nothing checked.
	head := git(t, w, "rev-parse", "HEAD")
	moved := git(t, w, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "theirs")
	git(t, w, "push", "-q", "origin", moved+":refs/heads/docs/contracts-run-1")
	f.refused(t, PR2Name, pr, "origin/docs/contracts-run-1 is at "+moved)
	if n := f.count(t, "pr "); n != 0 {
		t.Errorf("gh pr ran %d times; want never", n)
	}
	git(t, w, "push", "-q", "-f", "origin", "HEAD:refs/heads/docs/contracts-run-1")
	// A pull request that shows another head isn't reused.
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedAt(3, "main", moved)})
	f.refused(t, PR2Name, pr, "#3 shows")
	// GitHub shows one, once made, against another commit of main: it isn't
	// kept as the save's; nor is one reused that it shows from a fork.
	base := git(t, w, "rev-parse", "HEAD^")
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: "[]"})
	f.gh.Once(t, "pr create", ghtest.Reply{Stdout: "https://github.com/o/r/pull/12\n"})
	f.gh.Once(t, "pr view 12", viewed(head, moved, false))
	f.refused(t, PR2Name, pr, "#12 shows "+head+" against main at "+moved)
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedAt(12, "main", head)})
	f.gh.Once(t, "pr view 12", viewed(head, base, true))
	f.refused(t, PR2Name, pr, "#12 shows", "from another repository")
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedAt(12, "main", head)})
	f.gh.Once(t, "pr view 12", viewed(head, base, false))
	f.ok(t, PR2Name, pr, "reused")
	// Origin's main gets an unrelated commit after the check, before the
	// read-back: GitHub compares head with the same merge-base, so the pull
	// request is kept, made or reused, and git fetches the commit it shows.
	// gh, once it lists the pull requests, moves main as another merge would.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	move, wrapper := filepath.Join(t.TempDir(), "move"), filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
if [ "$1 $2" = "pr list" ] && [ -f `+shellQuote(move)+` ]; then
  `+shellQuote(realGit)+` --git-dir=`+shellQuote(f.remote)+` update-ref refs/heads/main "$(cat `+shellQuote(move)+`)" && rm -f `+shellQuote(move)+` || exit 1
fi
exec `+shellQuote(f.gh.Path)+` "$@"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	moving := f
	moving.d.Env = append(slices.Clone(f.d.Env), "PRODCAPTAIN_GH="+wrapper)
	for _, path := range []struct{ list, result string }{{"[]", "created"}, {listedAt(12, "main", head), "reused"}} {
		tip := git(t, f.remote, "rev-parse", "refs/heads/main")
		unrelated := git(t, f.remote, "commit-tree", tip+"^{tree}", "-p", tip, "-m", "unrelated")
		writeFile(t, move, unrelated)
		f.gh.Once(t, "pr list", ghtest.Reply{Stdout: path.list})
		if path.result == "created" {
			f.gh.Once(t, "pr create", ghtest.Reply{Stdout: "https://github.com/o/r/pull/12\n"})
		}
		f.gh.Once(t, "pr view 12", viewed(head, unrelated, false))
		moving.ok(t, PR2Name, pr, path.result)
		if _, err := os.Stat(move); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: main not moved: %v", path.result, err)
		}
	}
	// GitHub hasn't seen main move since: the merge-base is still the same.
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedAt(12, "main", head)})
	f.gh.Once(t, "pr view 12", viewed(head, base, false))
	f.ok(t, PR2Name, pr, "reused")
	// A commit origin doesn't have, even fetched again, isn't trusted.
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedAt(12, "main", head)})
	f.gh.Once(t, "pr view 12", viewed(head, strings.Repeat("e", 40), false))
	f.refused(t, PR2Name, pr, "#12 shows "+head+" against main at "+strings.Repeat("e", 40))
}

// viewed is gh pr view's answer for deliver.pr@2's read-back.
func viewed(head, base string, fork bool) ghtest.Reply {
	return ghtest.Reply{Stdout: fmt.Sprintf(`{"headRefOid": %q, "baseRefName": "main", "baseRefOid": %q, "isCrossRepository": %t}`, head, base, fork)}
}

// deliver.pr@2 refuses after the save's commit: its next action, followed,
// leaves the files for the save, run again, which opens the pull request.
func TestPRRefusalRedoesTheSave(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w := f.worktree
	writeFile(t, filepath.Join(w, "docs", "a.md"), "# A\n")
	recorded, _ := json.Marshal(map[string]string{"docs/a.md": git(t, w, "hash-object", "-w", "docs/a.md")})
	save := func(f fixture) map[string]string {
		t.Helper()
		with := []string{"carry", `["docs/a.md"]`, "only", string(recorded)}
		if res := f.run(t, Branch2Name, f.input("branch", append([]string{"branch", "docs/contracts-run-1"}, with...)...)); res.Outcome.Status != steps.StatusOK {
			t.Fatalf("branch: %+v", res.Outcome)
		}
		f.certify(t)
		f.ok(t, Commit2Name, f.input("commit", append([]string{"subject", "docs: save"}, with...)...), "committed")
		f.ok(t, PushName, f.input("push"), "pushed")
		return map[string]string{"head": git(t, w, "rev-parse", "HEAD"), "base": git(t, w, "rev-parse", "refs/remotes/origin/main")}
	}
	save(f)
	moved := git(t, w, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "theirs")
	git(t, w, "push", "-q", "origin", moved+":refs/heads/docs/contracts-run-1")
	res := f.run(t, PR2Name, f.input("pr", "title", "docs: save", "carry", `["docs/a.md"]`, "only", string(recorded)))
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "prodcaptain rerun run-1") {
		t.Fatalf("origin's branch moved: %+v; want it refused, and the save run again", res.Outcome)
	}
	for i, command := range strings.Split(res.Outcome.Next, "`") {
		if i%2 == 0 || strings.HasPrefix(command, "prodcaptain ") {
			continue
		}
		cmd := exec.Command("/bin/sh", "-c", command)
		cmd.Dir, cmd.Env = w, gittest.Env(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s, of %q: %v\n%s", command, res.Outcome.Next, err, out)
		}
	}
	if got := git(t, w, "status", "--porcelain", "--untracked-files=all"); got != "?? docs/a.md" {
		t.Fatalf("status once the next action was followed: %q; want docs/a.md uncommitted, as the save takes it", got)
	}
	again := f.rerun(t, "run-2")
	at := save(again)
	again.gh.Once(t, "pr list", ghtest.Reply{Stdout: "[]"})
	again.gh.Once(t, "pr create", ghtest.Reply{Stdout: "https://github.com/o/r/pull/12\n"})
	again.gh.Once(t, "pr view 12", viewed(at["head"], at["base"], false))
	again.ok(t, PR2Name, again.input("pr", "title", "docs: save", "carry", `["docs/a.md"]`, "only", string(recorded)), "created")
}

// Origin's main moved back to a commit that holds a pending file as the setup
// run wrote it: the pull request wouldn't show that file, and isn't opened.
func TestPRShowsEveryPendingFile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w := f.worktree
	writeFile(t, filepath.Join(w, "docs", "a.md"), "# A\n")
	git(t, w, "add", "docs")
	git(t, w, "commit", "-q", "-m", "a")
	blob := git(t, w, "rev-parse", "HEAD:docs/a.md")
	writeFile(t, filepath.Join(w, "docs", "a.md"), "# Theirs\n")
	git(t, w, "commit", "-q", "-am", "theirs")
	git(t, w, "push", "-q", "origin", "main")
	writeFile(t, filepath.Join(w, "docs", "a.md"), "# A\n")
	writeFile(t, filepath.Join(w, "docs", "b.md"), "# B\n")
	recorded, _ := json.Marshal(map[string]string{"docs/a.md": blob, "docs/b.md": git(t, w, "hash-object", "-w", "docs/b.md")})
	carry := `["docs/a.md", "docs/b.md"]`
	f.ok(t, Branch2Name, f.input("branch", "branch", "docs/contracts-run-1", "carry", carry, "only", string(recorded)), "created")
	f.certify(t)
	f.ok(t, Commit2Name, f.input("commit", "subject", "docs: save", "carry", carry, "only", string(recorded)), "committed")
	f.ok(t, PushName, f.input("push"), "pushed")
	git(t, w, "push", "-q", "-f", "origin", "HEAD~2:refs/heads/main")
	f.refused(t, PR2Name, f.input("pr", "title", "docs: save", "carry", carry, "only", string(recorded)), "wouldn't show docs/a.md")
	if n := f.count(t, "pr "); n != 0 {
		t.Errorf("gh pr ran %d times; want never", n)
	}
}

// A recorded file that is missing here, and is to be put back, has its folder
// checked too: a file main now holds there comes first in the steps.
func TestBranchUnderAFileOfMainForAMissingFile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w := f.worktree
	writeFile(t, filepath.Join(w, "docs", "api", "intro.md"), "base\n")
	git(t, w, "add", "docs")
	git(t, w, "commit", "-q", "-m", "base")
	git(t, w, "rm", "-q", "-r", "docs/api")
	writeFile(t, filepath.Join(w, "docs", "api"), "a file\n")
	git(t, w, "add", "docs")
	git(t, w, "commit", "-q", "-m", "theirs")
	git(t, w, "push", "-q", "origin", "main")
	git(t, w, "reset", "-q", "--hard", "HEAD^")
	file := filepath.Join(w, "docs", "api", "intro.md")
	writeFile(t, file, "setup\n")
	only := map[string]string{"docs/api/intro.md": git(t, w, "hash-object", "-w", "docs/api/intro.md")}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	carry := []string{"docs/api/intro.md"}
	b, err := SaveBlock(context.Background(), gitx.Repo{Dir: w, Env: gittest.Env(os.Environ())}, "docs/contracts-run-1", "main", carry, carry, only)
	if err != nil || b == nil || !strings.HasPrefix(b.Steps[0], "move docs/api on main") {
		t.Fatalf("SaveBlock: %+v, %v; want the file main holds at docs/api moved first", b, err)
	}
	recorded, _ := json.Marshal(only)
	f.refused(t, Branch2Name, f.input("branch", "branch", "docs/contracts-run-1", "carry", `["docs/api/intro.md"]`, "only", string(recorded)), "docs/api")
}

// A folder or a link origin's main now holds where a carried file must be,
// deleted or written, comes first in the steps, which say to move it there,
// and deliver.branch@2 refuses it too.
func TestBranchOverAFolderOfMain(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ keep, link bool }{
		"a deleted file": {}, "a file of the run": {keep: true}, "a file of the run, a link on main": {keep: true, link: true},
	} {
		keep := tt.keep
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			w := f.worktree
			writeFile(t, filepath.Join(w, "notes.md"), "notes\n")
			writeFile(t, filepath.Join(w, "other.md"), "other\n")
			git(t, w, "add", "notes.md", "other.md")
			git(t, w, "commit", "-q", "-m", "base")
			git(t, w, "rm", "-q", "notes.md")
			if tt.link {
				if err := os.Symlink("other.md", filepath.Join(w, "notes.md")); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, filepath.Join(w, "notes.md", "a.md"), "a folder now\n")
			}
			git(t, w, "add", "notes.md")
			git(t, w, "commit", "-q", "-m", "theirs")
			git(t, w, "push", "-q", "origin", "main")
			git(t, w, "reset", "-q", "--hard", "HEAD^")
			only := map[string]string{"notes.md": ""}
			if keep {
				writeFile(t, filepath.Join(w, "notes.md"), "ours\n")
				only["notes.md"] = git(t, w, "hash-object", "-w", "notes.md")
			} else if err := os.Remove(filepath.Join(w, "notes.md")); err != nil {
				t.Fatal(err)
			}
			b, err := SaveBlock(context.Background(), gitx.Repo{Dir: w, Env: gittest.Env(os.Environ())}, "docs/contracts-run-1", "main", []string{"notes.md"}, nil, only)
			if err != nil || b == nil || !strings.HasPrefix(b.Steps[0], "move notes.md on main") {
				t.Fatalf("SaveBlock: %+v, %v; want what main holds at notes.md moved first", b, err)
			}
			recorded, _ := json.Marshal(only)
			f.refused(t, Branch2Name, f.input("branch", "branch", "docs/contracts-run-1", "carry", `["notes.md"]`, "only", string(recorded)), "notes.md")
		})
	}
}

// Git's gc removed the recorded version of a file to set aside after the
// steps were given: the first command stops before it discards anything, so
// the file stays as it is.
func TestSetAsideWithItsVersionGone(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w, file := f.worktree, filepath.Join(f.worktree, "docs", "brief.md")
	writeFile(t, file, "# Base\n")
	git(t, w, "add", "docs")
	git(t, w, "commit", "-q", "-m", "base")
	writeFile(t, file, "# Theirs\n")
	git(t, w, "commit", "-q", "-am", "theirs")
	git(t, w, "push", "-q", "origin", "main")
	git(t, w, "reset", "-q", "--hard", "HEAD^")
	writeFile(t, file, "# Ours\n")
	only := map[string]string{"docs/brief.md": git(t, w, "hash-object", "-w", "docs/brief.md")}
	b, err := SaveBlock(context.Background(), gitx.Repo{Dir: w, Env: gittest.Env(os.Environ())}, "docs/contracts-run-1", "main", []string{"docs/brief.md"}, nil, only)
	if err != nil || b == nil || !strings.HasPrefix(b.Steps[0], "set docs/brief.md aside") {
		t.Fatalf("SaveBlock: %+v, %v; want docs/brief.md set aside", b, err)
	}
	git(t, w, "gc", "--quiet", "--prune=now")
	_, command, _ := strings.Cut(b.Steps[0], "`")
	command, _, _ = strings.Cut(command, "`")
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir, cmd.Env = w, gittest.Env(os.Environ())
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Errorf("%s, with the version gone: succeeded\n%s; want it to fail", command, out)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "# Ours\n" {
		t.Errorf("docs/brief.md: %q, %v; want it left as it was", got, err)
	}
}

// The command that puts files back as recorded leaves nothing of them staged,
// makes their folder again, and names a file that stands where it must be.
func TestPutBack(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w := f.worktree
	repo := gitx.Repo{Dir: w, Env: gittest.Env(os.Environ())}
	file := filepath.Join(w, "docs", "x", "one.md")
	writeFile(t, file, "setup\n")
	blob := git(t, w, "hash-object", "-w", "docs/x/one.md")
	git(t, w, "add", "docs")
	git(t, w, "commit", "-q", "-m", "setup")
	writeFile(t, file, "edited\n")
	git(t, w, "add", "docs")
	if err := os.RemoveAll(filepath.Join(w, "docs", "x")); err != nil {
		t.Fatal(err)
	}
	command, lost, blocking := PutBack(context.Background(), repo, []string{"docs/x/one.md"}, map[string]string{"docs/x/one.md": blob})
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir, cmd.Env = w, gittest.Env(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil || len(lost)+len(blocking) > 0 {
		t.Fatalf("%s: %v, lost %q, blocking %q\n%s", command, err, lost, blocking, out)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "setup\n" {
		t.Errorf("docs/x/one.md: %q, %v; want the recorded version", got, err)
	}
	if staged := git(t, w, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged: %q; want nothing", staged)
	}
	// Git's gc removed the recorded version since the command was given:
	// the command changes nothing, rather than empty the file.
	writeFile(t, file, "edited\n")
	recorded := filepath.Join(t.TempDir(), "one.md")
	writeFile(t, recorded, "recorded, never committed\n")
	command, _, _ = PutBack(context.Background(), repo, []string{"docs/x/one.md"}, map[string]string{"docs/x/one.md": git(t, w, "hash-object", "-w", "--no-filters", recorded)})
	git(t, w, "gc", "--quiet", "--prune=now")
	cmd = exec.Command("/bin/sh", "-c", command)
	cmd.Dir, cmd.Env = w, gittest.Env(os.Environ())
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Errorf("%s, with the version gone: succeeded\n%s; want it to fail", command, out)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "edited\n" {
		t.Errorf("docs/x/one.md once the version is gone: %q, %v; want it left as it was", got, err)
	}
	writeFile(t, filepath.Join(w, "docs", "y"), "a file\n")
	if _, _, blocking := PutBack(context.Background(), repo, []string{"docs/y/two.md"}, map[string]string{"docs/y/two.md": blob}); !slices.Equal(blocking, []string{"docs/y"}) {
		t.Errorf("blocking: %q; want docs/y", blocking)
	}
	writeFile(t, filepath.Join(w, "docs", "z.md", "mine.md"), "a folder\n")
	for name, blobs := range map[string]map[string]string{"written": {"docs/z.md": blob}, "deleted": {"docs/z.md": ""}} {
		if _, _, blocking := PutBack(context.Background(), repo, []string{"docs/z.md"}, blobs); !slices.Equal(blocking, []string{"docs/z.md"}) {
			t.Errorf("a folder at a file %s: blocking %q; want docs/z.md", name, blocking)
		}
	}
	// A link, which the redirection would write through, into its target.
	if err := os.Symlink("../a.txt", filepath.Join(w, "docs", "l.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, blocking := PutBack(context.Background(), repo, []string{"docs/l.md"}, map[string]string{"docs/l.md": blob}); !slices.Equal(blocking, []string{"docs/l.md"}) {
		t.Errorf("a link at a file: blocking %q; want docs/l.md", blocking)
	}
}

// A listed file with no change here, which main changed since, stops nothing:
// git updates it.
func TestBranchCarriesACleanFile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	clean := filepath.Join(f.worktree, "docs", "clean.md")
	for _, text := range []string{"old\n", "new\n"} {
		writeFile(t, clean, text)
		git(t, f.worktree, "add", "docs")
		git(t, f.worktree, "commit", "-q", "-m", text)
	}
	git(t, f.worktree, "push", "-q", "origin", "main")
	git(t, f.worktree, "reset", "-q", "--hard", "HEAD^")
	writeFile(t, filepath.Join(f.worktree, "docs", "a, b.md"), "# User journeys\n")
	f.ok(t, Branch2Name, f.input("branch", "branch", "docs/journeys-run-1", "carry", `["docs/a, b.md", "docs/clean.md"]`), "created")
	if got, err := os.ReadFile(clean); err != nil || string(got) != "new\n" {
		t.Errorf("docs/clean.md: %q, %v; want main's version", got, err)
	}
}

// deliver.branch keeps its input of v1.0.0: with.carry separated by commas,
// never read as JSON, so the journey builder may carry a path that starts
// with "[", and no with.only, which is deliver.branch@2's.
func TestBranchKeepsItsCommaList(t *testing.T) {
	t.Parallel()
	f := setup(t)
	writeFile(t, filepath.Join(f.worktree, "[draft]", "journeys.md"), "# User journeys\n")
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.json"), "{}\n")
	carry := "[draft]/journeys.md,docs/journeys.json"
	if _, err := f.d.builtins()[BranchName](context.Background(), f.input("branch", "branch", "docs/journeys-run-1", "carry", carry, "only", "{}")); err == nil || !strings.Contains(err.Error(), Branch2Name) {
		t.Errorf("deliver.branch given with.only: %v; want it refused, naming %s", err, Branch2Name)
	}
	f.ok(t, BranchName, f.input("branch", "branch", "docs/journeys-run-1", "carry", carry), "created")
	if got := git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); got != "?? [draft]/journeys.md\n?? docs/journeys.json" {
		t.Errorf("status %q; want both files carried, uncommitted", got)
	}
}

// commitOn makes branch off HEAD in worktree with one commit, which writes
// text to path, and goes back.
func commitOn(t *testing.T, worktree, branch, path, text string) {
	t.Helper()
	git(t, worktree, "switch", "-q", "-c", branch)
	writeFile(t, filepath.Join(worktree, path), text)
	git(t, worktree, "add", path)
	git(t, worktree, "commit", "-q", "-m", path)
	git(t, worktree, "switch", "-q", "main")
}

// A commit for neither an issue nor a pull request, such as the docs pull
// request's, takes its subject and carries no target trailer; one with
// neither and no subject is refused.
func TestCommitOfNeitherIssueNorPR(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.input("branch", "branch", "docs/journeys-run-1"), "created")
	writeFile(t, filepath.Join(f.worktree, "journeys.md"), "# User journeys\n")
	f.certify(t)
	if _, err := f.d.builtins()[CommitName](context.Background(), f.input("commit")); err == nil || !strings.Contains(err.Error(), "with.subject") {
		t.Errorf("a commit of neither with no subject: %v; want it refused, naming with.subject", err)
	}
	f.ok(t, CommitName, f.input("commit", "subject", "docs: write the user journeys"), "committed")
	want := "docs: write the user journeys\n\nFactory-Run: run-1\nFactory-Step: run-1/commit/1"
	if msg := git(t, f.worktree, "log", "-1", "--format=%B"); msg != want {
		t.Errorf("message %q; want %q", msg, want)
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

// #290: a run that stopped before its first commit leaves the issue's branch
// at the base as it was. Once origin's base has moved, the next delivery
// moves that branch to origin's base head, here or only on origin, and says
// so. A branch with a commit of its own, here or on origin, is refused as
// before and left where it is; so is one another checkout is on, naming the
// checkout, until that checkout frees it.
func TestBranchMovesAnEmptyBranch(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before func(t *testing.T, f fixture)
		reason string // "" is moved
	}{
		"here only": {before: func(t *testing.T, f fixture) {
			git(t, f.worktree, "branch", "--no-track", issueBranch, "HEAD")
		}},
		"here, with the checkout on it": {before: func(t *testing.T, f fixture) {
			git(t, f.worktree, "switch", "-q", "--no-track", "-c", issueBranch)
		}},
		"here and on origin": {before: func(t *testing.T, f fixture) {
			git(t, f.worktree, "branch", "--no-track", issueBranch, "HEAD")
			git(t, f.worktree, "push", "-q", "origin", issueBranch)
		}},
		"on origin only": {before: func(t *testing.T, f fixture) {
			git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+issueBranch)
		}},
		"a commit of its own, here only": {reason: "doesn't descend from origin/main", before: func(t *testing.T, f fixture) {
			commitOn(t, f.worktree, issueBranch, "notes.txt", "mine\n")
		}},
		"a commit of its own on origin, the branch here empty": {reason: "origin/" + issueBranch + " has commits the local branch", before: func(t *testing.T, f fixture) {
			git(t, f.worktree, "branch", "--no-track", issueBranch, "HEAD")
			theirs := git(t, f.worktree, "commit-tree", "-p", "HEAD", "-m", "theirs", "HEAD^{tree}")
			git(t, f.worktree, "push", "-q", "origin", theirs+":refs/heads/"+issueBranch)
		}},
		"a commit of its own on origin only": {reason: "doesn't descend from origin/main", before: func(t *testing.T, f fixture) {
			theirs := git(t, f.worktree, "commit-tree", "-p", "HEAD", "-m", "theirs", "HEAD^{tree}")
			git(t, f.worktree, "push", "-q", "origin", theirs+":refs/heads/"+issueBranch)
		}},
		"another checkout is on it": {reason: "is on the branch " + issueBranch, before: func(t *testing.T, f fixture) {
			git(t, f.worktree, "worktree", "add", "-q", "-b", issueBranch, filepath.Join(t.TempDir(), "an other"), "HEAD")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			old := git(t, f.worktree, "rev-parse", "HEAD")
			tt.before(t, f)
			// main moves on origin, which this checkout hasn't fetched.
			base := git(t, f.remote, "commit-tree", "-p", "main", "-m", "later", "main^{tree}")
			git(t, f.remote, "update-ref", "refs/heads/main", base)
			at := func(dir string) string {
				t.Helper()
				return strings.TrimSpace(gittest.Git(t, dir, "for-each-ref", "--format=%(objectname)", "refs/heads/"+issueBranch))
			}
			here, there := at(f.worktree), at(f.remote)

			if tt.reason != "" {
				res := f.run(t, BranchName, f.branchInput())
				// A checkout on the branch parks the run, with Recover the
				// worktree (J3.3, J5.10); the others fail it.
				status := steps.StatusFailed
				if strings.Contains(name, "checkout") {
					status = steps.StatusBlocked
					if b, ok := res.Output.(runs.Blocker); !ok || !b.Recover || b.Branch != issueBranch || !strings.HasSuffix(b.Checkout, "an other") || b.Stale {
						t.Errorf("the park's data %#v; want the live checkout on %s, recoverable", res.Output, issueBranch)
					}
					if !strings.Contains(res.Outcome.Next, "`prodcaptain recover ") {
						t.Errorf("next %q; want Recover the worktree", res.Outcome.Next)
					}
				}
				if res.Outcome.Status != status || !strings.Contains(res.Outcome.Reason, tt.reason) || res.Outcome.Next == "" {
					t.Fatalf("%+v; want refused with %q and a next action", res.Outcome, tt.reason)
				}
				if got, gotThere := at(f.worktree), at(f.remote); got != here || gotThere != there {
					t.Fatalf("the refused branch is at %q here and %q on origin; want it left at %q and %q", got, gotThere, here, there)
				}
				if !strings.Contains(name, "checkout") {
					return
				}
				// The refusal names the checkout; its step, as written, frees
				// the branch, and the delivery then moves it.
				_, command, _ := strings.Cut(res.Outcome.Next, "`")
				command, _, _ = strings.Cut(command, "`")
				if !strings.Contains(res.Outcome.Reason, "an other") || !strings.Contains(command, "switch --detach") {
					t.Fatalf("refusal %+v; want the checkout named, and how to free the branch", res.Outcome)
				}
				cmd := exec.Command("/bin/sh", "-c", command)
				cmd.Dir, cmd.Env = f.worktree, gittest.Env(os.Environ())
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", command, err, out)
				}
			}
			res := f.run(t, BranchName, f.branchInput())
			got := res.Captures
			if res.Outcome.Status != steps.StatusOK || got["result"] != "moved" || got["head"] != base || got["moved_from"] != old {
				t.Fatalf("%+v; want moved from %s to origin's main %s", res, old, base)
			}
			if !strings.Contains(res.Outcome.Reason, "moved the branch "+issueBranch+" from "+old+" to origin/main's head "+base) {
				t.Errorf("the outcome says %q; want the move told", res.Outcome.Reason)
			}
			if branch, head := git(t, f.worktree, "branch", "--show-current"), git(t, f.worktree, "rev-parse", "HEAD"); branch != issueBranch || head != base {
				t.Errorf("the worktree is on %s at %s; want %s at %s", branch, head, issueBranch, base)
			}
			// The delivery goes on from there: the commit, then a push that
			// needs no force.
			writeFile(t, filepath.Join(f.worktree, "thing.txt"), "thing\n")
			f.certify(t)
			f.ok(t, CommitName, f.commitInput(), "committed")
			f.ok(t, PushName, f.input("push"), "pushed")
			if parent := git(t, f.remote, "rev-parse", "refs/heads/"+issueBranch+"^"); parent != base {
				t.Errorf("origin's branch is on %s; want the delivery on origin's main %s", parent, base)
			}
		})
	}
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
	// A fix round's commit reads the description after it, for the verifier
	// (#326).
	f.gh.On(t, "pr view 9 --repo o/r --json body,state", ghtest.Reply{Stdout: `{"body": "Their change.", "state": "OPEN"}`})
	f.ok(t, CommitName, second, "committed")
	want = "fix: address Factory-Run: forged\n\nFactory-Run: run-1\nFactory-Step: run-1/commit/2\nFactory-PR: #9"
	if msg := git(t, f.worktree, "log", "-1", "--format=%B"); msg != want {
		t.Errorf("second message %q; want %q", msg, want)
	}
	f.refused(t, CommitName, f.input("other", "issue", "7", "title", "t"), "nothing to commit")
}

// A rerun with nothing to add takes the commit the earlier run left on the
// branch, whichever of its steps made it, once this run's checks passed on it,
// and goes on to push it. It takes it once, and takes none that is merged: a
// step with no change then still has nothing to commit.
func TestRerunTakesTheEarlierCommit(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	first := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]

	second := f.rerun(t, "run-2") // stopped before the push
	second.ok(t, BranchName, second.branchInput(), "current")
	second.refused(t, CommitName, second.commitInput(), "go-test missing", "secret-scan missing")
	second.certify(t)
	got := second.ok(t, CommitName, second.commitInput(), "skipped")
	if want := (Commit{Step: "run-2/commit/1", SHA: first, Tree: got["tree_sha"]}); got["sha"] != first || len(second.ledger(t).Commits) != 1 || second.ledger(t).Commits[0] != want {
		t.Errorf("took %v, ledger %+v; want %+v", got, second.ledger(t), want)
	}
	second.ok(t, CommitName, second.commitInput(), "skipped")
	fix := second.input("fix", "issue", "7", "subject", "fix: the thing")
	second.refused(t, CommitName, fix, "nothing to commit")
	if got := second.ok(t, PushName, second.input("push"), "pushed"); got["head"] != first {
		t.Errorf("pushed %s; want the earlier run's commit %s", got["head"], first)
	}
	writeFile(t, filepath.Join(f.worktree, "thing.txt"), "fixed\n")
	second.certify(t)
	fixed := second.ok(t, CommitName, fix, "committed")["sha"]
	second.ok(t, PushName, second.input("push"), "pushed")

	// The checkout's branch is lost too, and HEAD is another step's commit.
	git(t, f.worktree, "switch", "-q", "main")
	git(t, f.worktree, "branch", "-q", "-D", issueBranch)
	third := f.rerun(t, "run-3")
	third.ok(t, BranchName, third.branchInput(), "reused")
	third.certify(t)
	if got := third.ok(t, CommitName, third.commitInput(), "skipped"); got["sha"] != fixed {
		t.Errorf("took %s; want %s", got["sha"], fixed)
	}
	third.ok(t, PushName, third.input("push"), "skipped")
	if n := git(t, f.worktree, "rev-list", "--count", "origin/main..HEAD"); n != "2" {
		t.Errorf("%s commits; want the earlier runs' two", n)
	}

	git(t, f.remote, "update-ref", "refs/heads/main", fixed)
	next := f.rerun(t, "run-4")
	next.ok(t, BranchName, next.input("branch", "issue", "8", "title", "Next"), "created")
	next.certify(t)
	commit := next.input("commit", "issue", "8", "title", "Next")
	next.refused(t, CommitName, commit, "nothing to commit")
	writeFile(t, filepath.Join(f.worktree, "next.txt"), "next\n")
	next.certify(t)
	next.ok(t, CommitName, commit, "committed")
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

// A changed file that git itself would store with other line endings is
// refused, whichever setting says so, and committed once it has LF ones or the
// conversion is off. One that git leaves as it is, is no reason to refuse:
// text=auto converts no file that HEAD already holds with CRLF.
func TestLineEndingsGitConverts(t *testing.T) {
	t.Parallel()
	f := setup(t)
	old, thing := filepath.Join(f.worktree, "old.txt"), filepath.Join(f.worktree, "thing.txt")
	writeFile(t, old, "a\r\n")
	git(t, f.worktree, "add", "old.txt")
	git(t, f.worktree, "commit", "-q", "-m", "old")
	git(t, f.worktree, "push", "-q", "origin", "main")
	f.ok(t, BranchName, f.branchInput(), "created")
	// The operator's setting, with which git add fails on such a file.
	git(t, f.worktree, "config", "core.safecrlf", "true")

	attributes := filepath.Join(f.worktree, ".git", "info", "attributes")
	writeFile(t, old, "a\r\nb\r\n")
	writeFile(t, thing, "thing\r\n")
	f.certify(t)
	for _, attrs := range []string{"text eol=lf", "eol=lf", "text", "text=auto"} {
		writeFile(t, attributes, "thing.txt "+attrs+"\n")
		f.refused(t, CommitName, f.commitInput(), "git converts thing.txt (from CRLF to LF")
	}
	writeFile(t, attributes, "old.txt -text\n")
	git(t, f.worktree, "config", "core.autocrlf", "input")
	f.refused(t, CommitName, f.commitInput(), "git converts thing.txt (from CRLF to LF")

	writeFile(t, attributes, "* text=auto\n")
	git(t, f.worktree, "config", "core.autocrlf", "false")
	f.refused(t, CommitName, f.commitInput(), "git converts thing.txt (from CRLF to LF")
	writeFile(t, thing, "thing\n")
	f.certify(t)
	f.ok(t, CommitName, f.commitInput(), "committed")
	if s := git(t, f.worktree, "status", "--porcelain"); s != "" {
		t.Errorf("status %q; want a clean worktree", s)
	}

	writeFile(t, thing, "thing\r\n")
	f.certify(t)
	second := f.input("commit", "issue", "7", "title", "t", "attempt", "2")
	f.refused(t, CommitName, second, "git converts thing.txt")
	writeFile(t, attributes, "* -text\n")
	// Replaced by a folder, and a file deleted: neither is converted.
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.worktree, "README.md")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(old, "new.txt"), "new\n")
	f.certify(t)
	f.ok(t, CommitName, second, "committed")
}

// The attributes that count are the candidate's: not those of a .gitattributes
// file it deleted, whether the deletion is staged or not, nor the text of one
// that is a link, which git doesn't follow. Whatever they say, no filter runs.
func TestAttributesAreTheCandidates(t *testing.T) {
	t.Parallel()
	f := setup(t)
	file := func(name string) string { return filepath.Join(f.worktree, name) }
	remove := func(name string) {
		t.Helper()
		if err := os.Remove(file(name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, file("text/.gitattributes"), "* text\n")
	writeFile(t, file("binary/.gitattributes"), "* -text\n")
	writeFile(t, file("filter/.gitattributes"), "* filter=evil\n")
	git(t, f.worktree, "add", "-A")
	git(t, f.worktree, "commit", "-q", "-m", "attributes")
	git(t, f.worktree, "push", "-q", "origin", "main")
	f.ok(t, BranchName, f.branchInput(), "created")
	ran := filepath.Join(t.TempDir(), "ran")
	for _, name := range []string{"evil", "unset", "unspecified"} {
		git(t, f.worktree, "config", "filter."+name+".clean", "echo "+name+" >> '"+ran+"'; cat")
	}
	noFilter := func() {
		t.Helper()
		if data, err := os.ReadFile(ran); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("filters ran: %s (%v); want none", data, err)
		}
	}

	remove("text/.gitattributes")
	writeFile(t, file("text/thing.txt"), "thing\r\n")
	remove("filter/.gitattributes")
	writeFile(t, file("filter/thing.txt"), "thing\n")
	for _, name := range []string{"unset", "unspecified"} {
		writeFile(t, file(name+"/.gitattributes"), "* filter="+name+"\n")
		writeFile(t, file(name+"/thing.txt"), "thing\n")
	}
	writeFile(t, file("link/thing.txt"), "thing\n")
	if err := os.Symlink("* filter=evil", file("link/.gitattributes")); err != nil {
		t.Fatal(err)
	}
	f.certify(t)
	git(t, f.worktree, "rm", "-q", "--cached", "filter/.gitattributes", "text/.gitattributes")
	f.refused(t, CommitName, f.commitInput(), "staged changes")
	noFilter()
	git(t, f.worktree, "restore", "--staged", ".")
	f.ok(t, CommitName, f.commitInput(), "committed")
	noFilter()

	// Without its file, core.autocrlf decides.
	git(t, f.worktree, "config", "core.autocrlf", "input")
	remove("binary/.gitattributes")
	writeFile(t, file("binary/thing.txt"), "thing\r\n")
	f.certify(t)
	second := f.input("commit", "issue", "7", "title", "t", "attempt", "2")
	f.refused(t, CommitName, second, "git converts binary/thing.txt (from CRLF to LF")
	writeFile(t, file("binary/thing.txt"), "thing\n")
	f.certify(t)
	f.ok(t, CommitName, second, "committed")
	noFilter()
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

// Only the commit the checks certified is pushed: not a later one, not one
// already on origin, and not that commit amended, which keeps its trailers.
// Each refusal clears once its next action is followed.
func TestPushOnlyTheCertifiedCommit(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	if res, err := f.d.builtins()[PushName](context.Background(), f.input("push")); err == nil || !strings.Contains(err.Error(), "run deliver.commit first") {
		t.Errorf("push before any commit: %+v, %v; want an error that says to commit", res, err)
	}
	certified := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]

	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "later")
	later := git(t, f.worktree, "rev-parse", "HEAD")
	f.refused(t, PushName, f.input("push"), "HEAD is at "+later, "not at "+certified)
	if refs := git(t, f.remote, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Errorf("origin has %s; want only main", refs)
	}
	git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+issueBranch)
	f.refused(t, PushName, f.input("push"), "HEAD is at "+later)
	git(t, f.remote, "update-ref", "-d", "refs/heads/"+issueBranch)
	git(t, f.worktree, "reset", "-q", "--keep", certified)

	// The run was stopped before it recorded the commit, which was then amended.
	if err := os.Remove(filepath.Join(f.runDir, LedgerFile)); err != nil {
		t.Fatal(err)
	}
	f.ok(t, BranchName, f.branchInput(), "current")
	writeFile(t, filepath.Join(f.worktree, "thing.txt"), "amended\n")
	git(t, f.worktree, "commit", "-q", "-a", "--amend", "--no-edit")
	f.refused(t, CommitName, f.commitInput(), "go-test stale", "secret-scan stale")
	f.certify(t)
	amended := f.ok(t, CommitName, f.commitInput(), "skipped")["sha"]
	if got := f.ok(t, PushName, f.input("push"), "pushed"); got["head"] != amended || amended == certified {
		t.Errorf("pushed %s; want the amended commit %s, now certified", got["head"], amended)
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
	// To drop origin's commits, its branch is deleted; to keep them, a new run
	// delivers on top of them.
	kept := f.rerun(t, "run-2")
	git(t, f.remote, "update-ref", "-d", "refs/heads/"+issueBranch)
	f.ok(t, PushName, f.input("push"), "pushed")
	git(t, f.remote, "update-ref", "refs/heads/"+issueBranch, theirs)
	git(t, f.worktree, "fetch", "-q", "origin", issueBranch)
	git(t, f.worktree, "merge", "-q", "-m", "merge", "FETCH_HEAD")
	kept.ok(t, BranchName, kept.branchInput(), "current")
	writeFile(t, filepath.Join(f.worktree, "thing.txt"), "more\n")
	kept.certify(t)
	ours := git(t, f.worktree, "rev-parse", "HEAD^1")
	kept.ok(t, CommitName, kept.commitInput(), "committed")
	kept.ok(t, PushName, kept.input("push"), "pushed")
	git(t, f.worktree, "status") // refreshes the index, which the commit wrote without the files' times
	git(t, f.worktree, "reset", "-q", "--keep", ours)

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

// Nothing is pushed to, and no pull request is looked for or opened from, an
// origin that isn't github.repo, as when it fetches from and pushes to a fork.
// Pointing origin back at github.repo clears the refusal.
func TestOriginMustBeTheProfilesRepository(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	f.ok(t, CommitName, f.commitInput(), "committed")
	fork := gittest.Bare(t)
	git(t, f.worktree, "push", "-q", fork, "main")
	git(t, f.worktree, "remote", "set-url", "origin", fork)
	// The pull request of a branch of the same name in github.repo.
	f.gh.On(t, "pr list", ghtest.Reply{Stdout: listed(3, "OPEN", "main", false)})
	pr := f.input("pr", "issue", "7", "title", "Add a thing!")

	f.refused(t, PushName, f.input("push"), "not the profile's repository o/r")
	f.refused(t, PRName, pr, "not the profile's repository o/r")
	if refs := git(t, fork, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Errorf("the fork has %s; want only main", refs)
	}
	if n := f.count(t, "pr "); n != 0 {
		t.Errorf("gh pr ran %d times; want never", n)
	}

	git(t, f.worktree, "remote", "set-url", "origin", f.remote)
	f.ok(t, PushName, f.input("push"), "pushed")
	f.ok(t, PRName, pr, "reused")
}

// Origin is github.repo by either of its URLs, whatever the case of its name,
// for a fetch and for a push; without an answer from gh, it is refused.
func TestOriginIdentity(t *testing.T) {
	t.Parallel()
	f := setup(t)
	d, err := f.d.open(f.input("push"))
	if err != nil {
		t.Fatal(err)
	}
	const view = "repo view o/r"
	f.gh = ghtest.New(t)
	d.gh.Env = append(d.gh.Env, f.gh.Env())
	f.gh.Once(t, view, ghtest.Reply{Stdout: "{}"})
	if err := d.isRepo(context.Background(), "github.com/o/r"); err == nil || !strings.Contains(err.Error(), "no URL") {
		t.Errorf("no URL: %v; want a refusal", err)
	}
	f.gh.On(t, view, ghtest.Reply{Stdout: `{"url": "https://github.com/o/r", "sshUrl": "git@ssh.example.invalid:o/r.git"}`})
	for id, want := range map[string]bool{
		"github.com/o/r": true, "github.com/O/R": true, "ssh.example.invalid/o/r": true,
		"github.com/o/r2": false, "gitlab.example.invalid/o/r": false,
	} {
		if err := d.isRepo(context.Background(), id); (err == nil) != want {
			t.Errorf("isRepo(%s) = %v; want it accepted: %t", id, err, want)
		}
	}
	git(t, f.worktree, "remote", "set-url", "origin", "https://github.com/O/r.git")
	for push, want := range map[string]bool{"git@github.com:o/R.git": true, "git@github.com:o/r2.git": false} {
		git(t, f.worktree, "remote", "set-url", "--push", "origin", push)
		if err := d.originIsRepo(context.Background()); (err == nil) != want {
			t.Errorf("origin that pushes to %s: %v; want it accepted: %t", push, err, want)
		}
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
	return listedWith(number, state, base, fork, "")
}

// listedWith is listed, with the pull request's body.
// listedAt is gh pr list's answer of one open pull request on base, whose head
// is at head.
func listedAt(number int, base, head string) string {
	return fmt.Sprintf(`[{"number": %d, "url": "https://github.com/o/r/pull/%d", "state": "OPEN", "baseRefName": %q, "isCrossRepository": false, "headRefOid": %q, "body": ""}]`, number, number, base, head)
}

func listedWith(number int, state, base string, fork bool, body string) string {
	b, _ := json.Marshal(body)
	return fmt.Sprintf(`[{"number": %d, "url": "https://github.com/o/r/pull/%d", "state": %q, "baseRefName": %q, "isCrossRepository": %t, "body": %s}]`, number, number, state, base, fork, b)
}

// handoffBody is the pull request body of setup's handoff, for issue #7. The
// handoff's assumptions and every production evidence entry reach it, each on
// one line, and so does what happened to the user guide (OldFactory #126): the
// reviewer reads the evidence there.
const handoffBody = "<!-- prodcaptain:handoff -->\nCloses #7\n\n## Summary\nAdded a thing.\n\n## User guide\nupdated: Runs: things\n\n" +
	"## Production evidence\n- PR-1 one owner: TestOwner: passed\n- PR-2 no retry: go vet: clean\n\n" +
	"## DB changes\n- 0001.sql\n\n## Operator actions\nNone.\n" +
	"\n## Assumptions\n- a thing has one owner (source: docs/journeys.md#j3)\n- no retry (the documents are silent)\n" +
	"<!-- /prodcaptain:handoff -->\n"

const created = "https://github.com/o/r/pull/12\n"

// Killed right after the pull request is created, the step finds it on resume
// and creates no other.
func TestCrashAfterPR(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: "[]"})
	// GitHub gives the body back with CRLF line ends.
	f.gh.On(t, "pr list", ghtest.Reply{Stdout: listedWith(12, "OPEN", "main", false, strings.ReplaceAll(handoffBody, "\n", "\r\n"))})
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
	if n := f.count(t, "pr edit"); n != 0 {
		t.Errorf("gh pr edit ran %d times; want never, as the body is the handoff's", n)
	}
	if l := f.ledger(t); l.PR == nil || l.PR.Number != 12 {
		t.Errorf("ledger %+v; want #12", l)
	}
}

// Killed right after it rewrote a reused pull request's body, as on a rerun
// with a new handoff, the step finds the body is the handoff's on resume and
// writes it no more.
func TestCrashAfterPREdit(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedWith(3, "OPEN", "main", false, "<!-- prodcaptain:handoff -->\nAn earlier run's.\n<!-- /prodcaptain:handoff -->\n")})
	f.gh.On(t, "pr list", ghtest.Reply{Stdout: listedWith(3, "OPEN", "main", false, handoffBody)})
	in := f.input("pr", "issue", "7", "title", "Add a thing!")
	f.crash(t, PRName, in)
	if l := f.ledger(t); l.PR != nil {
		t.Fatalf("ledger %+v; want the kill before the pull request is recorded", l)
	}

	if got := f.ok(t, PRName, in, "reused"); got["number"] != "3" {
		t.Errorf("reused %v; want #3", got)
	}
	if edits, creates := f.count(t, "pr edit"), f.count(t, "pr create"); edits != 1 || creates != 0 {
		t.Errorf("gh pr edit ran %d times and pr create %d; want one edit and no pull request created", edits, creates)
	}
	if l := f.ledger(t); l.PR == nil || l.PR.Number != 3 {
		t.Errorf("ledger %+v; want #3", l)
	}
}

// An open pull request on the base is reused, and the block of its body that
// deliver.pr writes becomes the run's handoff when it differs, as after a
// rerun, keeping everything outside it: once, and not again when it is the
// handoff's. One on another base is refused, as is a list that can't be read.
// A fork's counts for nothing, and so does a closed or merged one: the issue's
// branch name is every delivery's, and a new delivery after an earlier pull
// request was closed opens a new one (#217). A new one names its base and
// head, and its body is the handoff.
func TestPRReuse(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	in := f.input("pr", "issue", "7", "title", "Add a thing!")
	once := func(stdout string) { f.gh.Once(t, "pr list", ghtest.Reply{Stdout: stdout}) }
	// The body the pull request has now is recorded for the review cycle's
	// roles, whether deliver.pr created it, rewrote it or left it.
	recorded := func(t *testing.T, want string) {
		t.Helper()
		if got, err := os.ReadFile(filepath.Join(f.runDir, fetch.PRBodyFile)); err != nil || string(got) != want {
			t.Errorf("%s = %q (%v); want %q", fetch.PRBodyFile, got, err, want)
		}
	}

	// The block an earlier run wrote is replaced; the operator's notes around
	// it stay.
	edited := func(t *testing.T, want string) {
		t.Helper()
		calls := f.gh.Calls(t)
		if last := calls[len(calls)-1]; strings.Join(last.Args, " ") != "pr edit 3 --repo o/r --body-file -" || last.Stdin != want {
			t.Errorf("gh %s with body %q; want pr edit 3 --repo o/r --body-file - with %q", strings.Join(last.Args, " "), last.Stdin, want)
		}
		recorded(t, want)
	}
	once(listedWith(3, "OPEN", "main", false, "Operator: check the flag.\r\n\r\n<!-- prodcaptain:handoff -->\r\nCloses #7\r\n\r\n## Summary\r\nAn earlier run's handoff.\r\n<!-- /prodcaptain:handoff -->\r\n\r\nMore notes."))
	if got := f.ok(t, PRName, in, "reused"); got["number"] != "3" {
		t.Errorf("reused %v; want #3", got)
	}
	edited(t, "Operator: check the flag.\r\n\r\n"+strings.TrimSpace(handoffBody)+"\r\n\r\nMore notes.")
	// A body with no block, as a pull request a person opened, keeps its text
	// and gets the block appended.
	once(listedWith(3, "OPEN", "main", false, "A person's description.\n"))
	f.ok(t, PRName, in, "reused")
	edited(t, "A person's description.\n\n"+handoffBody)
	// A body whose block is the handoff's is not written to, whatever is
	// around it, and whatever its line ends.
	kept := "Notes.\r\n\r\n" + strings.ReplaceAll(strings.TrimSpace(handoffBody), "\n", "\r\n") + "\r\n\r\nMore."
	once(listedWith(3, "OPEN", "main", false, kept))
	f.ok(t, PRName, in, "reused")
	recorded(t, kept)
	if n := f.count(t, "pr edit"); n != 2 {
		t.Errorf("gh pr edit ran %d times; want twice, not again for a block that is the handoff's", n)
	}
	once(listed(4, "OPEN", "dev", false))
	f.refused(t, PRName, in, "#4", "targets dev, not main")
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
	recorded(t, handoffBody)
	if last.Stdin != handoffBody {
		t.Errorf("body %q; want %q", last.Stdin, handoffBody)
	}
	// Only open pull requests are asked for: GitHub keeps a closed one's head
	// branch name after the branch is deleted.
	for _, c := range calls {
		if args := strings.Join(c.Args, " "); strings.HasPrefix(args, "pr list") && !strings.Contains(args, " --state open ") {
			t.Errorf("gh %s; want only the open pull requests listed", args)
		}
	}
	for i, state := range []string{"CLOSED", "MERGED"} {
		once(listed(5+i, state, "main", false))
		f.ok(t, PRName, in, "created")
	}
	if n := f.count(t, "pr create"); n != 3 {
		t.Errorf("gh pr create ran %d times; want a new pull request beside the fork's, the closed and the merged one", n)
	}
}

// A milestone's child delivers to the milestone's release-candidate branch,
// its run's target (J3b.9): its branch starts at that branch's head on
// origin, with what is merged there and not on main, and its pull request
// targets it, never main.
func TestPRTargetsTheRunsTarget(t *testing.T) {
	t.Parallel()
	f := setup(t)
	const rc = "RC/stage-6"
	gittest.Git(t, f.worktree, "switch", "-q", "-c", "rc")
	writeFile(t, filepath.Join(f.worktree, "merged.txt"), "an issue merged into the release-candidate branch\n")
	gittest.Git(t, f.worktree, "add", "merged.txt")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "merged before")
	onRC := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rc)
	// The worktree is back on main, which lacks it.
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	gittest.Git(t, f.worktree, "branch", "-q", "-D", "rc")
	if err := runs.WriteTarget(f.runDir, rc, "m-1"); err != nil {
		t.Fatal(err)
	}
	f.ok(t, BranchName, f.branchInput(), "created")
	repo := gitx.Repo{Dir: f.worktree}
	if _, err := repo.Run(context.Background(), "merge-base", "--is-ancestor", onRC, "HEAD"); err != nil {
		t.Errorf("the issue's branch doesn't hold %s, the head of %s it should start from: %v", onRC, rc, err)
	}
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: "[]"})
	f.gh.On(t, "pr create", ghtest.Reply{Stdout: created})
	f.ok(t, PRName, f.input("pr", "issue", "7", "title", "Add a thing!"), "created")
	calls := f.gh.Calls(t)
	if args := strings.Join(calls[len(calls)-1].Args, " "); args != "pr create --repo o/r --base "+rc+" --head "+issueBranch+" --title Add a thing! --body-file -" {
		t.Errorf("gh %s; want the pull request into %s", args, rc)
	}
}

// A handoff that quotes the markers, as one describing deliver.pr would, still
// gives a block that is found whole: the body it wrote is not edited again, and
// nothing of it is left outside the block.
func TestPRBodyQuotesMarkers(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	writeFile(t, filepath.Join(f.runDir, handoff.File),
		`{"status": "done", "reason": null, "summary": "It writes <!-- prodcaptain:handoff -->, then <!-- /prodcaptain:handoff --> last.", "addressed_ids": [], "db_changes": [], "operator_actions": [],
  "assumptions": [{"text": "the end is <!-- /prodcaptain:handoff -->", "source": null}], "follow_ups": [],
  "guide_disposition": {"status": "not_needed", "detail": "none"}, "production_evidence": [], "release_checks_due": []}`)
	in := f.input("pr", "issue", "7", "title", "Add a thing!")

	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedWith(3, "OPEN", "main", false, "Notes.")})
	f.ok(t, PRName, in, "reused")
	calls := f.gh.Calls(t)
	written := calls[len(calls)-1].Stdin
	if n, m := strings.Count(written, "<!-- prodcaptain:handoff -->"), strings.Count(written, "<!-- /prodcaptain:handoff -->"); n != 1 || m != 1 || !strings.HasSuffix(written, "<!-- /prodcaptain:handoff -->\n") {
		t.Fatalf("body %q has %d start and %d end markers; want one each, the end last", written, n, m)
	}
	if !strings.Contains(written, "It writes <!-\\- prodcaptain:handoff -->, then <!-\\- /prodcaptain:handoff --> last.") {
		t.Errorf("body %q; want the quoted markers escaped", written)
	}
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedWith(3, "OPEN", "main", false, written)})
	f.ok(t, PRName, in, "reused")
	if n := f.count(t, "pr edit"); n != 1 {
		t.Errorf("gh pr edit ran %d times; want once, not again for the body it wrote", n)
	}
}

// J3.7 and J3.10 (#289): a handoff with criteria not confirmed names the
// issue as Part of, and deliver.pr records them in the issue's record under
// the ProdCaptain home, with the run and the pull request; the same pull
// request delivered again with none removes it, as its body closes the issue.
func TestPRRecordsCriteriaNotConfirmed(t *testing.T) {
	t.Parallel()
	f := setup(t)
	home := filepath.Dir(filepath.Dir(filepath.Dir(f.runDir)))
	f.ok(t, BranchName, f.branchInput(), "created")
	handoffWith := func(list string) string {
		return `{"status": "done", "reason": null, "summary": "Added a thing.", "addressed_ids": [], "db_changes": [], "operator_actions": [],
  "assumptions": [], "follow_ups": [], "guide_disposition": {"status": "not_needed", "detail": "none"}, "production_evidence": [], "release_checks_due": [],
  "unfixed_problems": [], "criteria_not_confirmed": ` + list + `}`
	}
	writeFile(t, filepath.Join(f.runDir, handoff.File), handoffWith(`["The app launches on a real Mac"]`))
	in := f.input("pr", "issue", "7", "title", "Add a thing!")
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedWith(3, "OPEN", "main", false, "Notes.")})
	f.ok(t, PRName, in, "reused")
	calls := f.gh.Calls(t)
	if body := calls[len(calls)-1].Stdin; !strings.Contains(body, "Part of #7\n") || strings.Contains(body, "Closes #7") {
		t.Errorf("body %q; want Part of #7 and no closing keyword", body)
	}
	r, ok, err := criteria.Read(home, "demo", 7)
	if err != nil || !ok || r.PR != 3 || r.Run != "run-1" || r.Repo != "o/r" || len(r.Open()) != 1 || r.Open()[0].Criterion != "The app launches on a real Mac" {
		t.Fatalf("the record = %+v (%v, %v); want criterion 1 open, of pull request #3 and run-1 in o/r", r, ok, err)
	}

	writeFile(t, filepath.Join(f.runDir, handoff.File), handoffWith(`[]`))
	f.gh.Once(t, "pr list", ghtest.Reply{Stdout: listedWith(3, "OPEN", "main", false, "Notes.")})
	f.ok(t, PRName, in, "reused")
	if _, ok, err := criteria.Read(home, "demo", 7); err != nil || ok {
		t.Errorf("the record after a delivery with none: %v, %v; want it removed", ok, err)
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

// A rerun has another run ID, and nothing of the lost run's folder. It edits
// the comment the first run posted for the same step and attempt, so the pull
// request has one, with the new run's content; killed right after, it finds it
// on resume. Another step's comment, or another attempt's, is left alone.
func TestRerunKeepsOneComment(t *testing.T) {
	t.Parallel()
	f := setup(t)
	const others = `{"id": 1, "html_url": "u1", "body": "<!-- factory:run-0:readiness:2 -->\nx"},
  {"id": 2, "html_url": "u2", "body": "<!-- factory:run-0:not-readiness:1 -->\nx"},
  {"id": 3, "html_url": "u3", "body": "see <!-- factory:run-0:readiness:1 -->"}`
	const patchPrefix = "api --include --method PATCH repos/o/r/issues/comments/99"
	f.gh.Once(t, listPrefix, answer("["+others+`, {"id": 99, "html_url": "u99", "body": "<!-- factory:run-0:readiness:1 -->\nOld."}]`))
	f.gh.On(t, listPrefix, answer("["+others+`, {"id": 99, "html_url": "u99", "body": "`+marker+`\nReady."}]`))
	f.gh.On(t, patchPrefix, answer(`{"id": 99, "html_url": "u99"}`))
	in := f.input("readiness", "pr", "12", "body", "Ready.")
	f.crash(t, CommentName, in)
	calls := f.gh.Calls(t)
	var sent map[string]string
	if err := json.Unmarshal([]byte(calls[len(calls)-1].Stdin), &sent); err != nil || sent["body"] != marker+"\nReady." {
		t.Errorf("edited to %v (%v); want this run's marker, then the body", sent, err)
	}
	if got := f.ok(t, CommentName, in, "found"); got["id"] != "99" {
		t.Errorf("found %v; want 99", got)
	}
	if posts, edits := f.count(t, postPrefix), f.count(t, patchPrefix); posts != 0 || edits != 1 {
		t.Errorf("%d comments posted and %d edits; want none and one", posts, edits)
	}

	f.gh.Once(t, "api --include --paginate repos/o/r/issues/13/comments", answer("["+others+"]"))
	f.gh.On(t, "api --include --method POST repos/o/r/issues/13/comments", answer(`{"id": 5, "html_url": "u5"}`))
	if err := os.Remove(filepath.Join(f.runDir, LedgerFile)); err != nil {
		t.Fatal(err)
	}
	f.ok(t, CommentName, f.input("readiness", "pr", "13", "body", "Ready."), "posted")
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

// A review of a pull request goes on its head branch, at the head fetch.pr
// found on origin, and records the pull request and that head as pushed.
func TestBranchOfAPullRequest(t *testing.T) {
	t.Parallel()
	f := setup(t)
	git(t, f.worktree, "switch", "-q", "-c", "feature")
	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "work")
	head := git(t, f.worktree, "rev-parse", "HEAD")
	git(t, f.worktree, "push", "-q", "origin", "feature")
	git(t, f.worktree, "switch", "-q", "main")
	git(t, f.worktree, "branch", "-q", "-D", "feature")

	in := f.input("branch", "pr", "12")
	if _, err := f.d.builtins()[BranchName](context.Background(), in); err == nil || !strings.Contains(err.Error(), "run fetch.pr first") {
		t.Fatalf("with no pr.json: %v; want an error that names fetch.pr", err)
	}
	record := func(sha string) {
		pr, _ := json.Marshal(fetch.PR{V: 1, Number: 12, URL: "https://github.com/o/r/pull/12", State: "OPEN", Base: "main", HeadBranch: "feature", HeadSHA: sha})
		writeFile(t, filepath.Join(f.runDir, fetch.PRFile), string(pr))
	}
	record(head)
	if got := f.ok(t, BranchName, in, "reused"); got["branch"] != "feature" || got["head"] != head {
		t.Errorf("captures %v; want feature at %s", got, head)
	}
	l := f.ledger(t)
	if l.PR == nil || l.PR.Number != 12 || l.Pushed != head || l.Branch != "feature" || l.Base != "main" {
		t.Errorf("ledger %+v; want PR #12 with %s pushed on feature", l, head)
	}

	// The base moved on since the branch was made: the pull request is still
	// taken at its head.
	git(t, f.worktree, "switch", "-q", "main")
	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "base moved")
	git(t, f.worktree, "push", "-q", "origin", "main")
	git(t, f.worktree, "switch", "-q", "feature")
	if got := f.ok(t, BranchName, in, "current"); got["head"] != head {
		t.Errorf("with the base moved on: captures %v; want feature at %s", got, head)
	}

	// origin's branch rewound since fetch.pr read it, with the local branch
	// still at the head read: that head is no longer the pull request's.
	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "later")
	later := git(t, f.worktree, "rev-parse", "HEAD")
	git(t, f.worktree, "push", "-q", "origin", "feature")
	record(later)
	git(t, f.worktree, "push", "-q", "--force", "origin", head+":refs/heads/feature")
	f.refused(t, BranchName, in, "origin/feature is at "+head+", not at pull request #12's head "+later)
	if l := f.ledger(t); l.Pushed != head {
		t.Errorf("ledger pushed %s; want %s still, the refused head never recorded", l.Pushed, head)
	}
	// The next action: a new run reads the pull request again, and the local
	// branch is brought back to its head.
	record(head)
	f.refused(t, BranchName, in, "is not pull request #12's head "+head)
	git(t, f.worktree, "reset", "-q", "--hard", head)
	if got := f.ok(t, BranchName, in, "current"); got["head"] != head {
		t.Errorf("after reading the pull request again: captures %v; want feature at %s", got, head)
	}

	// origin's branch rewound after ls-remote read the pull request's head and
	// before the fetch: what the fetch brought is what is checked. origin's
	// upload-pack serves the first read as it is, and rewinds the branch
	// before each later one.
	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "raced")
	raced := git(t, f.worktree, "rev-parse", "HEAD")
	git(t, f.worktree, "push", "-q", "origin", "feature")
	record(raced)
	wrapper := filepath.Join(t.TempDir(), "upload-pack")
	writeFile(t, wrapper, fmt.Sprintf("#!/bin/sh\nif [ -e \"$0.seen\" ]; then git --git-dir=%q update-ref refs/heads/feature %s; fi\n: > \"$0.seen\"\nexec git upload-pack \"$@\"\n", f.remote, head))
	if err := os.Chmod(wrapper, 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, f.worktree, "config", "remote.origin.uploadpack", wrapper)
	f.refused(t, BranchName, in, "origin/feature is at "+head+", not at pull request #12's head "+raced)
	if l := f.ledger(t); l.Pushed != head {
		t.Errorf("ledger pushed %s; want %s still, the rewound head never recorded", l.Pushed, head)
	}
	git(t, f.worktree, "config", "--unset", "remote.origin.uploadpack")
	record(head)
	git(t, f.worktree, "reset", "-q", "--hard", head)
	if got := f.ok(t, BranchName, in, "current"); got["head"] != head {
		t.Errorf("after the race, reading the pull request again: captures %v; want feature at %s", got, head)
	}

	// A local branch ahead of the pull request isn't what is reviewed.
	git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "local")
	f.refused(t, BranchName, in, "is not pull request #12's head "+head)
	record("0000000000000000000000000000000000000000")
	if _, err := f.d.builtins()[BranchName](context.Background(), f.input("branch", "pr", "12", "branch", "other")); err == nil || !strings.Contains(err.Error(), "head branch feature") {
		t.Errorf("another branch than the PR's: %v; want an error", err)
	}
}
