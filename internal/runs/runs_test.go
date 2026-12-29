package runs

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// test_runs.gate is blocked until the file at with.path exists: a person
// fixes the cause by creating it, then resumes.
func init() {
	steps.Register("test_runs.gate", func(_ context.Context, in steps.Input) (steps.Result, error) {
		if _, err := os.Stat(in.With["path"]); err != nil {
			return steps.Result{Outcome: steps.Blocked("the gate file is missing", "create "+in.With["path"])}, nil
		}
		return steps.Result{Outcome: steps.OK()}, nil
	})
}

// gateFlow parks at its gate until the gate file exists, then appends the
// word to the out file.
func gateFlow(word string) string {
	return `name: flow
params:
  - name: gate
  - name: out
steps:
  - id: gate
    builtin: test_runs.gate
    with:
      path: "{{gate}}"
  - id: write
    command: "echo ` + word + ` >> {{out}}"
`
}

// content is shipped content holding the one workflow given.
func content(workflow string) fstest.MapFS {
	return fstest.MapFS{
		"workflows/README.md":      {Data: []byte("# Workflows\n")},
		"workflows/flow-v1.0.yaml": {Data: []byte(workflow)},
		"skills/sample/SKILL.md":   {Data: []byte("a skill\n")},
		"schemas/sample.json":      {Data: []byte("{}\n")},
	}
}

// fixture is a run's home and worktree, and the files its steps use.
type fixture struct {
	home, worktree, gate, out string
}

// The home's name has pattern characters, which every use of it takes as they
// are.
func newFixture(t *testing.T) fixture {
	t.Helper()
	files := t.TempDir()
	return fixture{
		home: filepath.Join(t.TempDir(), `h[o]m*e?\`), worktree: t.TempDir(),
		gate: filepath.Join(files, "gate"), out: filepath.Join(files, "out"),
	}
}

func (f fixture) spec(workflow string, params map[string]string) Spec {
	if params == nil {
		params = map[string]string{"gate": f.gate, "out": f.out}
	}
	return Spec{
		Home: f.home, Content: content(workflow), Workflow: "flow", Params: params,
		Project: "sample", Worktree: f.worktree, Version: "test",
		Pins: profile.NewPins(profile.Defaults(), []byte(`{"id": "sample"}`)),
	}
}

// create makes a run of the workflow and returns its folder.
func (f fixture) create(t *testing.T, workflow string, params map[string]string) string {
	t.Helper()
	dir, _, err := Create(f.spec(workflow, params))
	if err != nil {
		t.Fatal(err)
	}
	stopOnCleanup(t, dir)
	return dir
}

// stopOnCleanup stops the run's driver if a failed test leaves it running.
func stopOnCleanup(t *testing.T, dir string) {
	t.Cleanup(func() {
		if info, err := Status(dir); err == nil && info.Status == Running {
			_, _ = Stop(dir)
		}
	})
}

func wantStatus(t *testing.T, info Info, err error, status string) {
	t.Helper()
	if err != nil || info.Status != status {
		log, _ := os.ReadFile(filepath.Join(info.Dir, DriverLog))
		t.Fatalf("status = %q, %v; want %q\ndriver.log:\n%s", info.Status, err, status, log)
	}
}

func wantOut(t *testing.T, f fixture, want string) {
	t.Helper()
	if got, _ := os.ReadFile(f.out); string(got) != want {
		t.Fatalf("the steps wrote %q, want %q", got, want)
	}
}

func lifecycle(t *testing.T, dir string) model.Lifecycle {
	t.Helper()
	state, err := readState(dir)
	if err != nil {
		t.Fatal(err)
	}
	return state.Lifecycle
}

// stampOf is the stamp of the run's state, as a command reads it before it
// launches a driver.
func stampOf(t *testing.T, dir string) string {
	t.Helper()
	info, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	return info.stamp
}

// startGroup starts a shell script in its own group, as a step's process is,
// and reaps its leader when it ends, so an ended group is gone at once.
func startGroup(t *testing.T, script string) (model.ProcessGroup, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-ended })
	started, err := interactive.ReadProcessIdentity(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return model.ProcessGroup{ProcessIdentity: model.ProcessIdentity{PID: cmd.Process.Pid, StartTime: started}, PGID: cmd.Process.Pid}, ended
}

// startLeaderlessGroup returns a group whose leader has ended while a member
// still runs. The leader waits for a file, made only once startGroup has read
// its identity.
func startLeaderlessGroup(t *testing.T) model.ProcessGroup {
	t.Helper()
	captured := filepath.Join(t.TempDir(), "captured")
	group, leaderEnded := startGroup(t, "sleep 60 & while [ ! -e '"+captured+"' ]; do sleep 0.02; done")
	if err := os.WriteFile(captured, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-leaderEnded
	if groupGone(group.PGID) {
		t.Fatal("the group has no member left, so the test proves nothing")
	}
	return group
}

func groupGone(pgid int) bool { return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) }

// P13: the driver is detached. Killing the process group of the command that
// started it, as closing its terminal does, leaves the run going to the end.
// The run waits for its gate file, created only once the parent is dead.
func TestDriverSurvivesParentDeath(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, `name: flow
params:
  - name: gate
  - name: out
steps:
  - id: first
    command: "echo first >> {{out}}"
  - id: wait
    command: "while [ ! -f {{gate}} ]; do sleep 0.05; done"
  - id: last
    command: "echo last >> {{out}}"
`, nil)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parent := exec.Command(self)
	parent.Env = append(os.Environ(), parentEnv+"="+dir)
	parent.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-parent.Process.Pid, syscall.SIGKILL); _ = parent.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "launched "+Running+" <nil>") {
		t.Fatalf("the parent said %q, %v; want the run launched and running", line, err)
	}
	info, err := Status(dir)
	wantStatus(t, info, err, Running)
	if info.PID == parent.Process.Pid {
		t.Fatalf("the driver is the parent itself (PID %d)", info.PID)
	}

	if err := syscall.Kill(-parent.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	info, err = Status(dir)
	wantStatus(t, info, err, Running)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the run to end", func() bool { info, err = Status(dir); return err != nil || info.Status != Running })
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "first\nlast\n")
	if l := lifecycle(t, dir); l.Driver != nil || len(l.Groups) != 0 {
		t.Errorf("the ended run still records a driver or groups: %+v", l)
	}
}

// P14: a run executes from its own snapshot. After the shipped content
// changes, as an upgrade changes it, resuming a run still runs the workflow
// it started with, and its manifest lists each snapshot file's sha256.
func TestResumeUsesSnapshot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("v1"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))

	// The upgrade: new runs get the new workflow.
	upgraded, _, err := Create(f.spec(gateFlow("v2"), nil))
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(upgraded, "snapshot", "workflows", "flow-v1.0.yaml")); !strings.Contains(string(data), "echo v2") {
		t.Fatalf("the new run's snapshot = %q, want the upgraded workflow", data)
	}

	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "v1\n")

	state, err := readState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(filepath.Join(dir, "snapshot"), state.WorkflowFile); err != nil || !filepath.IsLocal(rel) {
		t.Errorf("the engine ran %s, outside the run's snapshot", state.WorkflowFile)
	}
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name, sum := range manifest.Files {
		names = append(names, name)
		data, err := os.ReadFile(filepath.Join(dir, "snapshot", filepath.FromSlash(name)))
		if got := sha256.Sum256(data); err != nil || hex.EncodeToString(got[:]) != sum {
			t.Errorf("manifest %s = %s, but the file's sha256 is %x (%v)", name, sum, got, err)
		}
	}
	slices.Sort(names)
	if want := []string{"schemas/sample.json", "skills/sample/SKILL.md", "workflows/README.md", "workflows/flow-v1.0.yaml"}; !slices.Equal(names, want) {
		t.Errorf("manifest files = %v, want %v", names, want)
	}
}

// P20: a parked run shows its park and what it allows; stop keeps it open;
// resume re-runs the parked step, which parks again until its cause is fixed,
// and then the run completes. A completed run can't be resumed or abandoned.
func TestParkAndResume(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("after"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	if p := info.Park; p == nil || p.Step != "gate" || p.Reason != "the gate file is missing" || p.Next != "create "+f.gate {
		t.Fatalf("park = %+v, want the gate's reason and next action", p)
	}
	if want := []string{ActionResume, ActionStop, ActionAbandon}; !slices.Equal(info.Actions, want) || info.Step != "gate" {
		t.Errorf("parked run: actions %v at %q, want %v at gate", info.Actions, info.Step, want)
	}
	if _, err := Rerun(dir, f.spec(gateFlow("after"), nil), LaunchOptions{Wait: true}); !errors.Is(err, ErrActive) {
		t.Errorf("rerun of a parked run = %v, want ErrActive", err)
	}

	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	if info.Park == nil || !slices.Equal(info.Actions, []string{ActionResume, ActionRerun, ActionAbandon}) {
		t.Errorf("stopped parked run: park %+v, actions %v; want the park kept and resume allowed", info.Park, info.Actions)
	}
	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped) // stopping a stopped run changes nothing

	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	wantOut(t, f, "")

	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "after\n")
	if info.Park != nil || !slices.Equal(info.Actions, []string{ActionRerun, ActionDelete}) {
		t.Errorf("completed run: park %+v, actions %v", info.Park, info.Actions)
	}
	if closed, err := runlock.IsClosed(dir); !closed || err != nil {
		t.Errorf("the completed run has no closed marker (%v, %v)", closed, err)
	}
	if _, err := Resume(dir, LaunchOptions{Wait: true}); !errors.Is(err, ErrCompleted) {
		t.Errorf("resume of a completed run = %v, want ErrCompleted", err)
	}
	if _, err := Abandon(dir); !errors.Is(err, ErrCompleted) {
		t.Errorf("abandon of a completed run = %v, want ErrCompleted", err)
	}
	info, err = Status(dir)
	wantStatus(t, info, err, Completed)
}

// A run whose engine completed it, but whose driver died before it recorded
// that, is recorded completed and closed by the next driver, which runs
// nothing.
func TestCompletedRunIsClosedByTheNextDriver(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	state, err := readState(dir)
	if err != nil {
		t.Fatal(err)
	}
	state.Completed = true
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	if err := Drive(context.Background(), dir, stampOf(t, dir), io.Discard); err != nil {
		t.Fatalf("a driver on a completed run = %v, want it to record the run completed", err)
	}
	info, err := Status(dir)
	wantStatus(t, info, err, Completed)
	if closed, err := runlock.IsClosed(dir); !closed || err != nil {
		t.Errorf("the completed run has no closed marker (%v, %v)", closed, err)
	}
	if l := lifecycle(t, dir); l.Status != model.StatusCompleted {
		t.Errorf("lifecycle status = %q, want completed", l.Status)
	}
}

// J5.2: stop sends the driver SIGTERM. The running step's process group gets
// SIGTERM, then SIGKILL 3 s later: this one traps SIGTERM, marks that it got
// it, and keeps running. The run shows stopped, at the step it was stopped in.
func TestStopKillsAgentGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	files := t.TempDir()
	pidFile, termFile := filepath.Join(files, "pid"), filepath.Join(files, "term")
	dir := f.create(t, `name: flow
params:
  - name: pidfile
  - name: termfile
steps:
  - id: long
    command: "on_term() { touch {{termfile}}; }; trap on_term TERM; echo $$ > {{pidfile}}; while :; do sleep 0.05; done"
`, map[string]string{"pidfile": pidFile, "termfile": termFile})
	info, err := Launch(dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	var pgid int
	waitFor(t, "the step's group to be recorded", func() bool {
		text, _ := os.ReadFile(pidFile)
		pgid, _ = strconv.Atoi(strings.TrimSpace(string(text)))
		groups := lifecycle(t, dir).Groups
		return pgid > 0 && len(groups) == 1 && groups[0].PGID == pgid
	})

	start := time.Now()
	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	if _, err := os.Stat(termFile); err != nil {
		t.Errorf("the step's group did not get SIGTERM first: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 3*time.Second {
		t.Errorf("stop took %s; a group that survives SIGTERM gets SIGKILL only after 3 s", elapsed)
	}
	if !groupGone(pgid) {
		t.Fatalf("the step's process group %d outlived the stop", pgid)
	}
	if info.Step != "long" || !slices.Contains(info.Actions, ActionResume) {
		t.Errorf("stopped run at %q with actions %v, want at long with resume", info.Step, info.Actions)
	}
	if l := lifecycle(t, dir); len(l.Groups) != 0 || l.Driver != nil {
		t.Errorf("the stopped run still records %+v", l)
	}
}

// J5.1, J5.3: a run whose driver died shows interrupted, with resume allowed.
// Resume ends the step's orphaned group, whose start time matches, and re-runs
// the step. A run whose driver never started is interrupted too.
func TestInterruptedStatus(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, `name: flow
params:
  - name: gate
  - name: out
steps:
  - id: long
    command: "[ -f {{gate}} ] || sleep 60"
  - id: done
    command: "echo done >> {{out}}"
`, nil)
	info, err := Status(dir)
	wantStatus(t, info, err, Interrupted) // created; no driver has started it
	if _, err := Rerun(dir, f.spec("", nil), LaunchOptions{Wait: true}); !errors.Is(err, ErrActive) {
		t.Errorf("rerun of an interrupted run = %v, want ErrActive", err)
	}

	info, err = Launch(dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	var group model.ProcessGroup
	waitFor(t, "the step's group to be recorded", func() bool {
		groups := lifecycle(t, dir).Groups
		if len(groups) == 1 {
			group = groups[0]
		}
		return len(groups) == 1
	})
	if err := syscall.Kill(info.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the run to show the driver's death", func() bool { info, err = Status(dir); return err != nil || info.Status != Running })
	wantStatus(t, info, err, Interrupted)
	if want := []string{ActionResume, ActionStop, ActionAbandon}; !slices.Equal(info.Actions, want) || info.Step != "long" {
		t.Errorf("interrupted run: actions %v at %q, want %v at long", info.Actions, info.Step, want)
	}
	if groupGone(group.PGID) {
		t.Fatal("the step's group ended with its driver; the test needs an orphan")
	}

	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "done\n")
	waitFor(t, "the orphaned group to end", func() bool { return groupGone(group.PGID) })
}

// J5.3: a driver that crashed after resume checked the run, as a parked run
// with no groups, leaves its group recorded. The resumed driver ends it under
// the run lock before it runs a step.
func TestResumeEndsGroupsLeftMeanwhile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("after"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	orphan, orphanEnded := startGroup(t, "exec sleep 60")
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = []model.ProcessGroup{orphan} }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "after\n")
	select {
	case <-orphanEnded:
	case <-time.After(10 * time.Second):
		t.Fatal("the resumed driver left the earlier driver's group running")
	}
	if l := lifecycle(t, dir); len(l.Groups) != 0 {
		t.Errorf("the completed run still records groups %+v", l.Groups)
	}
}

// A run's event log that can't be read fails only what needs it, the run's
// graph: the run is still listed, stopped and resumed (J5.1-J5.3).
func TestUnreadableEventLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, `name: flow
params:
  - name: gate
  - name: out
steps:
  - id: long
    command: "[ -e {{gate}} ] || sleep 60"
  - id: write
    command: "echo resumed >> {{out}}"
`, nil)
	info, err := Launch(dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	waitFor(t, "the step's group to be recorded", func() bool { return len(lifecycle(t, dir).Groups) == 1 })
	if err := os.Chmod(filepath.Join(dir, audit.EventsFile), 0); err != nil {
		t.Fatal(err)
	}

	info, _, err = Observe(dir)
	wantStatus(t, info, err, Running)
	if _, err := info.EventLog(); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("EventLog = %v; want the read's own error", err)
	}
	if infos, err := List(f.home); err != nil || len(infos) != 1 || infos[0].Status != Running {
		t.Errorf("List = %+v, %v; want the running run", infos, err)
	}
	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)

	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "resumed\n")
}

// Record writes human input only while the run still has the state the
// command read and no process holds it: a second reply from the same
// observation, as two answers at once, is refused and writes nothing, and the
// run resumes from the state the first one left.
func TestRecordInputOnceOnTheStateRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("after"), nil)
	read, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, read, err, string(model.ParkBlocked))
	var wrote []string
	write := func(what string) func() error {
		return func() error { wrote = append(wrote, what); return nil }
	}
	if _, err := runlock.Acquire(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Record(read, write("held")); !errors.Is(err, ErrRunning) {
		t.Errorf("input to a run another process holds: %v, want ErrRunning", err)
	}
	runlock.Delete(dir)
	first, err := Record(read, write("first"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Record(read, write("second")); !errors.Is(err, ErrNotRecorded) {
		t.Errorf("a second input from the same observation: %v, want it refused", err)
	}
	if !slices.Equal(wrote, []string{"first"}) {
		t.Fatalf("wrote %v, want only the first input", wrote)
	}
	// A resume from the observation before the input is refused too.
	if _, err := ResumeAt(read, Changes{}, LaunchOptions{Wait: true}); err == nil {
		t.Error("a resume from the state before the input ran")
	}
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := ResumeAt(first, Changes{}, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "after\n")
}

// Input to a run with a resume that stopped half-way (its ResumeFile written,
// its state not yet) finishes that resume first. One that moved the run
// leaves it in another state than the one the input was checked against: the
// input is refused and writes nothing, and the park it answered is gone, so a
// retry is refused too. One that leaves the run where it was lets the input
// through.
func TestRecordAfterAnUnfinishedResume(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	parked := func() (string, Info) {
		t.Helper()
		dir := f.create(t, gateFlow("after"), nil)
		info, err := Launch(dir, LaunchOptions{Wait: true})
		wantStatus(t, info, err, string(model.ParkBlocked))
		return dir, info
	}
	pending := func(dir string, p pendingResume) {
		t.Helper()
		if err := stateio.WriteJSONDurable(filepath.Join(dir, ResumeFile), p); err != nil {
			t.Fatal(err)
		}
	}
	record := func(info Info) (bool, error) {
		wrote := false
		_, err := Record(info, func() error { wrote = true; return nil })
		return wrote, err
	}

	dir, read := parked()
	pending(dir, pendingResume{Position: &model.CurrentStep{StepID: "write"}})
	if wrote, err := record(read); wrote || !errors.Is(err, ErrNotRecorded) {
		t.Errorf("input after a resume that moved the run: recorded %v (%v); want it refused", wrote, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ResumeFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the unfinished resume is left (%v); want it finished", err)
	}
	now, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	if now.Status != Stopped || now.Park != nil || now.Step != "write" {
		t.Errorf("the moved run is %s at %q with the park %+v; want it stopped at write, with no park", now.Status, now.Step, now.Park)
	}
	if wrote, err := record(now); wrote || !errors.Is(err, ErrNotRecorded) {
		t.Errorf("input retried on the moved run: recorded %v (%v); want it refused", wrote, err)
	}

	dir, read = parked()
	pending(dir, pendingResume{})
	if wrote, err := record(read); !wrote || err != nil {
		t.Errorf("input after a resume that left the run where it was: recorded %v (%v); want it recorded", wrote, err)
	}
}

// R2-1 (ADR-019): a resume that moves the run back leaves no interactive
// step's question, reply or session from before the move: each record not
// done is closed, so the step starts over in a new session when the run
// reaches it. A resume that leaves the run where it was keeps them. A step
// whose ID is activity is closed like any other (R5-1).
func TestResumeThatMovesClosesQuestions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	records := func(dir string) {
		t.Helper()
		if err := ask.SetActivity(dir, "activity", "Thinking"); err != nil {
			t.Fatal(err)
		}
		waiting := ask.Record{Step: "activity", Session: "s-1", CLI: "claude", Answered: []ask.Answered{}}
		if err := waiting.Ask([]ask.Question{{Question: "Who?", Options: []ask.Option{{Label: "A"}}}}, "t-1"); err != nil {
			t.Fatal(err)
		}
		replied := ask.Record{Step: "box/plan", Session: "s-2", CLI: "claude", Answered: []ask.Answered{}}
		if err := replied.Ask([]ask.Question{{Question: "Which?", Options: []ask.Option{{Label: "B"}}}}, "t-2"); err != nil {
			t.Fatal(err)
		}
		replied.Pause.Reply = &ask.Reply{Action: ask.ActionAnswer, Answers: map[string]string{"Which?": "B"}}
		for _, r := range []*ask.Record{&waiting, &replied} {
			if err := ask.Save(dir, r); err != nil {
				t.Fatal(err)
			}
		}
	}
	done := func(dir string) []bool {
		t.Helper()
		var out []bool
		for _, step := range []string{"activity", "box/plan"} {
			r, err := ask.Load(dir, step)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, r.Done)
		}
		return out
	}
	for _, c := range []struct {
		name string
		p    pendingResume
		want []bool
	}{
		{"a resume that moves the run", pendingResume{Position: &model.CurrentStep{StepID: "write"}}, []bool{true, true}},
		{"a resume that leaves the run where it was", pendingResume{}, []bool{false, false}},
	} {
		dir := f.create(t, gateFlow("after"), nil)
		info, err := Launch(dir, LaunchOptions{Wait: true})
		wantStatus(t, info, err, string(model.ParkBlocked))
		records(dir)
		if err := stateio.WriteJSONDurable(filepath.Join(dir, ResumeFile), c.p); err != nil {
			t.Fatal(err)
		}
		if err := finishResume(dir); err != nil {
			t.Fatal(err)
		}
		if got := done(dir); !slices.Equal(got, c.want) {
			t.Errorf("%s: the steps' records are done %v; want %v", c.name, got, c.want)
		}
	}
}

// An observation's state and event log are of one moment, even when a driver
// writes both during it: here, while the state is being read. The state file
// is a pipe, so the read waits until the driver's writes are done.
func TestObserveWhileTheDriverWrites(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("unused"), nil)
	if _, err := runlock.Acquire(dir); err != nil {
		t.Fatal(err)
	}
	defer runlock.Delete(dir)
	at := func(step string) *model.RunState {
		return &model.RunState{CurrentStep: model.CurrentStep{StepID: step}}
	}
	old, err := json.Marshal(at("gate"))
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, StateFile)
	if err := os.Remove(state); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(state, 0o600); err != nil {
		t.Fatal(err)
	}
	wrote := make(chan error, 1)
	go func() {
		wrote <- func() error {
			pipe, err := os.OpenFile(state, os.O_WRONLY, 0) // once the observation reads it
			if err != nil {
				return err
			}
			defer func() { _ = pipe.Close() }()
			log, err := audit.NewLogger(filepath.Join(dir, audit.EventsFile))
			if err != nil {
				return err
			}
			log.Emit(audit.Event{Type: audit.EventStepEnd, Prefix: "[gate]"})
			log.Close()
			// Not WriteState, which first reads the file: here, the pipe.
			if err := stateio.WriteJSONAtomic(state, at("write")); err != nil {
				return err
			}
			_, err = pipe.Write(old)
			return err
		}()
	}()

	info, got, err := Observe(dir)
	wantStatus(t, info, err, Running)
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	log, err := info.EventLog()
	if err != nil {
		t.Fatal(err)
	}
	if ended := strings.Contains(string(log), `"step_end"`); info.Step != "write" || got.CurrentStep.StepID != "write" || !ended {
		t.Errorf("observed step %q (state %q) with the gate's end logged: %t; want the write step, with it", info.Step, got.CurrentStep.StepID, ended)
	}
}

// J5.2: a stop whose driver could not confirm that the step's group ended
// fails and keeps the group recorded; stopping again ends it and succeeds.
// Not parallel: its drivers inherit the environment that makes them report
// the group's end unconfirmed.
func TestStopUnconfirmedGroupEnd(t *testing.T) {
	t.Setenv(groupSurvivesEnv, "1")
	f := newFixture(t)
	dir := f.create(t, `name: flow
steps:
  - id: long
    command: "sleep 60"
`, map[string]string{})
	info, err := Launch(dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	waitFor(t, "the step's group to be recorded", func() bool { return len(lifecycle(t, dir).Groups) == 1 })
	group := lifecycle(t, dir).Groups[0]

	info, err = Stop(dir)
	if err == nil || !strings.Contains(err.Error(), "prodcaptain stop "+info.ID) || info.Status != Stopped {
		t.Fatalf("stop with an unconfirmed group end = %q, %v; want stopped and an error that says to stop again", info.Status, err)
	}
	if l := lifecycle(t, dir); len(l.Groups) != 1 || l.Groups[0] != group {
		t.Fatalf("after the unconfirmed end the run records groups %+v, want %+v", l.Groups, group)
	}

	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	if l := lifecycle(t, dir); len(l.Groups) != 0 {
		t.Errorf("the second stop left groups %+v recorded", l.Groups)
	}
	if !groupGone(group.PGID) {
		t.Errorf("the step's group %d still runs", group.PGID)
	}
}

// J5.2: a driver that dies on SIGTERM before it records the stop leaves the
// run interrupted with its step's group running. Stop ends that group and
// records the run stopped before it reports success.
// Not parallel: its driver inherits the environment that makes it die.
func TestStopAfterDriverDies(t *testing.T) {
	t.Setenv(driverDiesEnv, "1")
	f := newFixture(t)
	dir := f.create(t, `name: flow
steps:
  - id: long
    command: "sleep 60"
`, map[string]string{})
	info, err := Launch(dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	waitFor(t, "the step's group to be recorded", func() bool { return len(lifecycle(t, dir).Groups) == 1 })
	group := lifecycle(t, dir).Groups[0]

	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	if !groupGone(group.PGID) {
		t.Errorf("stop reported success while the step's group %d still runs", group.PGID)
	}
	if l := lifecycle(t, dir); len(l.Groups) != 0 || l.Driver != nil {
		t.Errorf("the stopped run still records %+v", l)
	}
}

// A for-each loop's relative pattern matches files in the run's worktree, and
// gives their paths relative to it, whatever folder the driver runs in: a
// detached driver runs in the run folder, a foreground one in the command's
// folder.
func TestForEachMatchesInWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(f.worktree, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	workflow := `name: flow
params:
  - name: out
steps:
  - id: each
    loop:
      max: 5
      over: "*.txt"
      as: file
    steps:
      - id: write
        command: "echo {{file}} >> {{out}}"
`
	for _, o := range []LaunchOptions{{Wait: true}, {Foreground: true, Out: io.Discard}} {
		if err := os.Remove(f.out); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		dir := f.create(t, workflow, map[string]string{"out": f.out})
		info, err := Launch(dir, o)
		wantStatus(t, info, err, Completed)
		wantOut(t, f, "a.txt\nb.txt\n")
	}
}

// A run folder is found, and listed, only once it is whole: one being built,
// or whose creation failed, is not.
func TestCreatePublishesWholeRuns(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	broken := f.spec(gateFlow("x"), nil)
	files := content(gateFlow("x"))
	files["skills/link"] = &fstest.MapFile{Data: []byte("x"), Mode: fs.ModeSymlink}
	broken.Content = files
	if _, _, err := Create(broken); err == nil {
		t.Fatal("Create with a content it can't snapshot succeeded")
	}
	if list, err := List(f.home); err != nil || len(list) != 0 {
		t.Fatalf("after a failed create, runs = %v, %v; want none", list, err)
	}
	staging := filepath.Join(RunsDir(f.home), "sample", stagingDir)
	if left, err := os.ReadDir(staging); err != nil || len(left) != 0 {
		t.Errorf("the failed create left %v in %s (%v)", left, staging, err)
	}

	// One that a crash left half built, with its run.json, stays unseen.
	building := filepath.Join(staging, "20261215-000000-abcdef")
	if err := os.MkdirAll(building, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(building, RunFile), []byte(`{"run_id": "20261215-`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("x"), nil)
	list, err := List(f.home)
	if err != nil || len(list) != 1 || list[0].Dir != dir {
		t.Fatalf("runs = %+v, %v; want only the run created whole", list, err)
	}
	if _, err := Find(f.home, filepath.Base(building)); !errors.Is(err, ErrNotFound) {
		t.Errorf("Find of a run being built = %v, want ErrNotFound", err)
	}
	for _, file := range []string{RunFile, StateFile, profile.PinsFile, filepath.Join("snapshot", ManifestFile)} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Errorf("the created run has no %s: %v", file, err)
		}
	}
}

// A run's inputs are checked before anything is written: a missing required
// parameter, or a pin its driver would refuse, is refused, and no run folder
// is left.
func TestCreateChecksInputs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, _, err := Create(f.spec(gateFlow("x"), map[string]string{"gate": f.gate})); err == nil || !strings.Contains(err.Error(), "missing required parameter: out") {
		t.Fatalf("Create without a required parameter = %v, want it refused", err)
	}
	for want, pin := range map[string]config.RolePin{
		"invalid effort":   {Provider: "codex", Effort: "extreme"},
		"invalid provider": {Provider: "no-such-cli"},
	} {
		spec := f.spec(gateFlow("x"), nil)
		spec.Pins.Roles["reviewer"] = pin
		if _, run, err := Create(spec); err == nil || !strings.Contains(err.Error(), want) || run.ID != "" {
			t.Errorf("Create with the pin %+v = run %q, %v; want it refused with %q", pin, run.ID, err, want)
		}
	}
	if _, err := os.Stat(RunsDir(f.home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused run wrote %s (%v)", RunsDir(f.home), err)
	}
}

// J5.3: stop and resume end an orphaned group only while its leader's start
// time is the recorded one, so a PID that now names another process is left
// alone.
func TestOrphanGroupStartTimeMatch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	orphan, orphanEnded := startGroup(t, "exec sleep 60")
	reused, _ := startGroup(t, "exec sleep 60")
	reused.StartTime = "1.000000" // the PID was recorded for an older process
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = []model.ProcessGroup{orphan, reused} }); err != nil {
		t.Fatal(err)
	}
	info, err := Status(dir)
	wantStatus(t, info, err, Interrupted)

	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	select {
	case <-orphanEnded:
	case <-time.After(10 * time.Second):
		t.Fatal("the orphaned group whose start time matches is still running")
	}
	if groupGone(reused.PGID) {
		t.Fatal("stop ended a group whose start time does not match")
	}
	if l := lifecycle(t, dir); len(l.Groups) != 0 {
		t.Errorf("the stopped run still records groups %+v", l.Groups)
	}
}

// J5.3: an orphaned group whose leader exits on SIGTERM while a member
// ignores it is ended whole, with SIGKILL, before stop reports the run
// stopped.
func TestOrphanGroupMemberOutlivesLeader(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	ready := filepath.Join(t.TempDir(), "ready")
	group, leaderEnded := startGroup(t, "trap 'exit 0' TERM; (trap '' TERM; touch '"+ready+"'; exec sleep 60) & wait")
	waitFor(t, "the member that ignores SIGTERM", func() bool { _, err := os.Stat(ready); return err == nil })
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = []model.ProcessGroup{group} }); err != nil {
		t.Fatal(err)
	}

	info, err := Stop(dir)
	wantStatus(t, info, err, Stopped)
	select {
	case <-leaderEnded:
	default:
		t.Fatal("the group's leader is still running")
	}
	if !groupGone(group.PGID) {
		t.Fatalf("stop reported the run stopped while a member of the orphaned group %d still runs", group.PGID)
	}
}

// J5.2, J5.3: a group whose leader is gone while a member still runs can't be
// identified by its start time. Stop and the driver leave it alone, report an
// error that names it and keep it recorded; once it has ended, stop succeeds.
func TestOrphanGroupWithoutLeader(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	group := startLeaderlessGroup(t)
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = []model.ProcessGroup{group} }); err != nil {
		t.Fatal(err)
	}

	if _, err := Stop(dir); !errors.Is(err, interactive.ErrLeaderGone) || !strings.Contains(err.Error(), strconv.Itoa(group.PGID)) {
		t.Fatalf("stop with a leaderless group = %v, want ErrLeaderGone naming group %d", err, group.PGID)
	}
	if err := Drive(context.Background(), dir, stampOf(t, dir), io.Discard); !errors.Is(err, interactive.ErrLeaderGone) {
		t.Fatalf("a driver with a leaderless group = %v, want ErrLeaderGone", err)
	}
	wantOut(t, f, "")
	if groupGone(group.PGID) {
		t.Error("a group that could not be identified was ended")
	}
	info, err := Status(dir)
	wantStatus(t, info, err, Interrupted)
	if l := lifecycle(t, dir); len(l.Groups) != 1 {
		t.Errorf("the run records groups %+v, want the group kept", l.Groups)
	}

	if err := syscall.Kill(-group.PGID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	if l := lifecycle(t, dir); len(l.Groups) != 0 {
		t.Errorf("the stopped run still records groups %+v", l.Groups)
	}
}

// A completed run whose closed marker could not be written reports it, and
// stop writes the marker.
// Not parallel: it replaces writeClosedMarker.
func TestStopWritesAMissingClosedMarker(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("ran"), nil)
	actual := writeClosedMarker
	t.Cleanup(func() { writeClosedMarker = actual })
	failure := errors.New("injected marker failure")
	writeClosedMarker = func(string) error { return failure }
	if err := Drive(context.Background(), dir, stampOf(t, dir), io.Discard); !errors.Is(err, failure) || !strings.Contains(err.Error(), "prodcaptain stop") {
		t.Fatalf("a driver that can't write the marker = %v, want the failure and the command that repairs it", err)
	}
	wantOut(t, f, "ran\n")
	info, err := Status(dir)
	wantStatus(t, info, err, Completed)
	if closed, err := runlock.IsClosed(dir); closed || err != nil {
		t.Fatalf("the run is closed (%v, %v), so the test proves nothing", closed, err)
	}

	info, err = Stop(dir)
	wantStatus(t, info, err, Completed)
	if closed, err := runlock.IsClosed(dir); !closed || err != nil {
		t.Errorf("stop left the completed run without its marker (%v, %v)", closed, err)
	}
}

// A rerun whose folder exists but could not be made durable names the new run,
// which can be resumed.
// Not parallel: it replaces syncRunsDir.
func TestRerunNamesARunItCouldNotSync(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("ran"), nil)
	first, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, first, err, Completed)

	actual := syncRunsDir
	t.Cleanup(func() { syncRunsDir = actual })
	failure := errors.New("injected sync failure")
	syncRunsDir = func(string) error { return failure }
	again, err := Rerun(dir, f.spec(gateFlow("ran"), nil), LaunchOptions{Wait: true})
	if !errors.Is(err, failure) || again.ID == "" || again.ID == first.ID || again.Parent != first.ID {
		t.Fatalf("rerun with a failed sync = %s (parent %q), %v; want the failure naming a new run", again.ID, again.Parent, err)
	}
	if found, err := Find(f.home, again.ID); err != nil || found != again.Dir {
		t.Errorf("the new run %s is at %q, %v; want %s", again.ID, found, err, again.Dir)
	}
	info, err := Resume(again.Dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)

	// So does one whose driver fails: the worktree goes once the run exists.
	syncRunsDir = func(string) error { return os.RemoveAll(f.worktree) }
	failed, err := Rerun(dir, f.spec(gateFlow("ran"), nil), LaunchOptions{Foreground: true, Out: io.Discard})
	if err == nil || failed.ID == "" || failed.ID == first.ID || failed.Parent != first.ID {
		t.Fatalf("rerun with a failing driver = %s (parent %q), %v; want an error naming a new run whose parent is %s", failed.ID, failed.Parent, err, first.ID)
	}
	if found, err := Find(f.home, failed.ID); err != nil || found != failed.Dir {
		t.Errorf("the failed rerun's run %s is at %q, %v; want %s", failed.ID, found, err, failed.Dir)
	}
}

// ADR-003: every file and folder of a run's snapshot is synced before the run
// is published, so a published run can always be resumed. A run whose snapshot
// can't be synced is not published.
// Not parallel: it replaces syncSnapshotPath.
func TestCreateSyncsTheSnapshot(t *testing.T) {
	f := newFixture(t)
	actual := syncSnapshotPath
	t.Cleanup(func() { syncSnapshotPath = actual })
	staging := filepath.Join(RunsDir(f.home), "sample", stagingDir)
	var synced []string
	syncSnapshotPath = func(path string) error {
		rel, err := filepath.Rel(staging, path)
		if err != nil || !filepath.IsLocal(rel) {
			t.Errorf("%s was synced outside the staging folder, so after the run was published", path)
		}
		_, inRun, _ := strings.Cut(rel, "/")
		synced = append(synced, inRun)
		return actual(path)
	}
	dir := f.create(t, gateFlow("x"), nil)
	err := filepath.WalkDir(filepath.Join(dir, stateio.SnapshotDir), func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(dir, path); !slices.Contains(synced, rel) {
			t.Errorf("%s was published without being synced", rel)
		}
		return nil
	})
	if err != nil || !slices.Contains(synced, "snapshot/skills/sample/SKILL.md") {
		t.Fatalf("synced %v, %v; want the whole snapshot", synced, err)
	}

	failure := errors.New("injected sync failure")
	syncSnapshotPath = func(string) error { return failure }
	if _, run, err := Create(f.spec(gateFlow("x"), nil)); !errors.Is(err, failure) || run.ID != "" {
		t.Errorf("Create with a failed sync = run %q, %v; want the failure and no run", run.ID, err)
	}
	if list, err := List(f.home); err != nil || len(list) != 1 {
		t.Errorf("after the failed create, runs = %+v, %v; want only the first", list, err)
	}
}

// ADR-003: a published run is found again after a reboot, so every folder that
// holds it is synced: up to home always, as an earlier Create may have left
// them unsynced, and above home up to the first folder that existed.
// Not parallel: it replaces syncRunsDir.
func TestCreateSyncsTheFoldersAboveTheRun(t *testing.T) {
	f := newFixture(t)
	existing := filepath.Dir(f.home)
	f.home = filepath.Join(existing, "new", "home")
	actual := syncRunsDir
	t.Cleanup(func() { syncRunsDir = actual })
	var synced []string
	syncRunsDir = func(path string) error {
		if list, err := List(f.home); err != nil || len(list) == 0 {
			t.Errorf("%s was synced before the run was published (%v)", path, err)
		}
		synced = append(synced, path)
		return actual(path)
	}
	toHome := []string{filepath.Join(f.home, "runs", "sample"), filepath.Join(f.home, "runs"), f.home}
	for _, want := range [][]string{append(slices.Clone(toHome), filepath.Dir(f.home), existing), toHome} {
		synced = nil
		f.create(t, gateFlow("x"), nil)
		if !slices.Equal(synced, want) {
			t.Errorf("Create synced %q, want %q", synced, want)
		}
	}
}

// J5.3: when an orphaned group can't be ended, abandon records nothing: the
// run stays open with its groups recorded, and the retry ends them. A driver
// runs nothing and records nothing either.
// Not parallel: it replaces endOrphan.
func TestOrphanCleanupFailureKeepsGroups(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("x"), nil)
	group, ended := startGroup(t, "exec sleep 60")
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = []model.ProcessGroup{group} }); err != nil {
		t.Fatal(err)
	}
	actual := endOrphan
	t.Cleanup(func() { endOrphan = actual })
	failure := errors.New("injected cleanup failure")
	endOrphan = func(model.ProcessGroup) error { return failure }

	if _, err := Abandon(dir); !errors.Is(err, failure) {
		t.Fatalf("abandon with a failed cleanup = %v, want the failure", err)
	}
	if err := Drive(context.Background(), dir, stampOf(t, dir), io.Discard); !errors.Is(err, failure) {
		t.Fatalf("a driver with a failed cleanup = %v, want the failure", err)
	}
	wantOut(t, f, "")
	info, err := Status(dir)
	wantStatus(t, info, err, Interrupted)
	if closed, err := runlock.IsClosed(dir); closed || err != nil {
		t.Errorf("the failed abandon closed the run (%v, %v)", closed, err)
	}
	if l := lifecycle(t, dir); len(l.Groups) != 1 || l.Groups[0] != group || l.Driver != nil {
		t.Fatalf("after the failed cleanup the run records groups %+v and driver %+v, want %+v and none", l.Groups, l.Driver, group)
	}

	endOrphan = actual
	result, err := Abandon(dir)
	wantStatus(t, result.Info, err, Abandoned)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the retry did not end the surviving group")
	}
	if l := lifecycle(t, dir); len(l.Groups) != 0 {
		t.Errorf("the abandoned run still records groups %+v", l.Groups)
	}
}

// A control command that read the run before its driver ended re-checks the
// status under the run lock, and changes nothing once the run has completed.
func TestSettleRechecksUnderLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("x"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	for _, action := range []string{ActionStop, ActionResume, ActionAbandon} {
		err := settle(dir, action, func(l *model.Lifecycle) { l.Status = model.StatusStopped })
		if !errors.Is(err, ErrCompleted) {
			t.Errorf("%s settled on a completed run: %v, want ErrCompleted", action, err)
		}
	}
	info, err = Status(dir)
	wantStatus(t, info, err, Completed)
}

// F1: a driver that paused between reading a run and taking its lock re-checks
// the run under the lock. It runs nothing once another command has abandoned
// or stopped the run, or another driver has completed it.
func TestDelayedDriver(t *testing.T) {
	t.Parallel()
	race := func(t *testing.T, dir string, meanwhile func()) error {
		t.Helper()
		seen := stampOf(t, dir)
		paused, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		go func() {
			done <- driveRun(context.Background(), dir, seen, io.Discard, func() { close(paused); <-resume })
		}()
		<-paused
		meanwhile()
		close(resume)
		return <-done
	}
	gated := func(t *testing.T) (fixture, string) {
		f := newFixture(t)
		if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return f, f.create(t, gateFlow("ran"), nil)
	}

	t.Run("abandoned meanwhile", func(t *testing.T) {
		t.Parallel()
		f, dir := gated(t)
		err := race(t, dir, func() {
			result, err := Abandon(dir)
			wantStatus(t, result.Info, err, Abandoned)
		})
		if !errors.Is(err, ErrClosed) {
			t.Errorf("the delayed driver = %v, want ErrClosed", err)
		}
		wantOut(t, f, "")
		info, err := Status(dir)
		wantStatus(t, info, err, Abandoned)
	})
	t.Run("stopped meanwhile", func(t *testing.T) {
		t.Parallel()
		f, dir := gated(t)
		err := race(t, dir, func() {
			info, err := Stop(dir)
			wantStatus(t, info, err, Stopped)
		})
		if !errors.Is(err, errChanged) {
			t.Errorf("the delayed driver = %v, want errChanged", err)
		}
		wantOut(t, f, "")
		info, err := Status(dir)
		wantStatus(t, info, err, Stopped)
	})
	t.Run("completed meanwhile", func(t *testing.T) {
		t.Parallel()
		f, dir := gated(t)
		err := race(t, dir, func() {
			info, err := Launch(dir, LaunchOptions{Wait: true})
			wantStatus(t, info, err, Completed)
		})
		if err != nil {
			t.Errorf("the delayed driver = %v, want it to find the run completed", err)
		}
		wantOut(t, f, "ran\n")
		info, err := Status(dir)
		wantStatus(t, info, err, Completed)
	})
	// J5.3: a resume that stopped half-way, its pins changed and the state
	// not yet, leaves the stamp the driver saw; the driver runs nothing, and
	// the next launch finishes the resume, then runs the run.
	t.Run("resume left half-way meanwhile", func(t *testing.T) {
		t.Parallel()
		f, dir := gated(t)
		err := race(t, dir, func() {
			if err := os.WriteFile(filepath.Join(dir, ResumeFile), []byte(`{"changes":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		if !errors.Is(err, errChanged) || !strings.Contains(err.Error(), "prodcaptain resume") {
			t.Errorf("the delayed driver = %v, want errChanged naming prodcaptain resume", err)
		}
		wantOut(t, f, "")
		info, err := Launch(dir, LaunchOptions{Wait: true})
		wantStatus(t, info, err, Completed)
		wantOut(t, f, "ran\n")
		if _, err := os.Stat(filepath.Join(dir, ResumeFile)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s after the launch: %v; want it finished and removed", ResumeFile, err)
		}
	})

	stop := func(t *testing.T, dir string) {
		t.Helper()
		info, err := Stop(dir)
		wantStatus(t, info, err, Stopped)
	}
	// parkAndStop leaves the run stopped at its gate, whose file is gone.
	parkAndStop := func(t *testing.T, f fixture, dir string) {
		t.Helper()
		if err := os.Remove(f.gate); err != nil {
			t.Fatal(err)
		}
		info, err := Launch(dir, LaunchOptions{Wait: true})
		wantStatus(t, info, err, string(model.ParkBlocked))
		stop(t, dir)
	}
	resumeAndStop := func(t *testing.T, dir string) {
		t.Helper()
		info, err := Resume(dir, LaunchOptions{Wait: true})
		wantStatus(t, info, err, string(model.ParkBlocked))
		stop(t, dir)
	}

	// J5.2: a newer stop stands, though the run shows stopped as it did to the
	// command that launched the driver. The run could go on: its gate is open.
	newerStop := func(t *testing.T, drive func(t *testing.T, dir string, meanwhile func()) error) {
		t.Parallel()
		f, dir := gated(t)
		parkAndStop(t, f, dir)
		var left model.Lifecycle
		err := drive(t, dir, func() {
			resumeAndStop(t, dir)
			left = lifecycle(t, dir)
			if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		})
		if !errors.Is(err, errChanged) {
			t.Errorf("the delayed driver = %v, want errChanged", err)
		}
		wantOut(t, f, "")
		if now := lifecycle(t, dir); !reflect.DeepEqual(now, left) {
			t.Errorf("the delayed driver changed the run's record from %+v to %+v", left, now)
		}
		info, err := Resume(dir, LaunchOptions{Wait: true}) // a new resume continues it
		wantStatus(t, info, err, Completed)
		wantOut(t, f, "ran\n")
	}
	t.Run("resumed and stopped again before the lock", func(t *testing.T) { newerStop(t, race) })
	t.Run("resumed and stopped again before the driver's first look", func(t *testing.T) {
		newerStop(t, func(t *testing.T, dir string, meanwhile func()) error {
			seen := stampOf(t, dir)
			meanwhile()
			return Drive(context.Background(), dir, seen, io.Discard)
		})
	})

	// J5.2: a driver whose setup fails, here because the worktree is gone,
	// records that only on a run that is still as its command saw it.
	for _, c := range []struct {
		name      string
		before    func(t *testing.T, f fixture, dir string)
		meanwhile func(t *testing.T, f fixture, dir string)
		want      string
		refusal   error // nil when the run is as its command saw it
	}{
		{name: "nothing meanwhile", want: Failed},
		{name: "stopped meanwhile", want: Stopped, refusal: errChanged,
			meanwhile: func(t *testing.T, _ fixture, dir string) { stop(t, dir) }},
		{name: "abandoned meanwhile", want: Abandoned, refusal: ErrClosed,
			meanwhile: func(t *testing.T, _ fixture, dir string) {
				result, err := Abandon(dir)
				wantStatus(t, result.Info, err, Abandoned)
			}},
		{name: "completed meanwhile", want: Completed, refusal: runner.ErrAlreadyCompleted,
			meanwhile: func(t *testing.T, _ fixture, dir string) {
				info, err := Launch(dir, LaunchOptions{Wait: true})
				wantStatus(t, info, err, Completed)
			}},
		{name: "resumed and stopped again meanwhile", want: Stopped, refusal: errChanged,
			before:    parkAndStop,
			meanwhile: func(t *testing.T, _ fixture, dir string) { resumeAndStop(t, dir) }},
	} {
		t.Run("setup fails, "+c.name, func(t *testing.T) {
			t.Parallel()
			f, dir := gated(t)
			if c.before != nil {
				c.before(t, f, dir)
			}
			var left model.Lifecycle
			err := race(t, dir, func() {
				if c.meanwhile != nil {
					c.meanwhile(t, f, dir)
				}
				left = lifecycle(t, dir)
				if err := os.Remove(f.worktree); err != nil {
					t.Fatal(err)
				}
			})
			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the driver with no worktree = %v, want the setup failure", err)
			}
			if c.refusal != nil && !errors.Is(err, c.refusal) {
				t.Errorf("the driver of a run changed meanwhile = %v, want %v", err, c.refusal)
			}
			info, err := Status(dir)
			wantStatus(t, info, err, c.want)
			if now := lifecycle(t, dir); c.refusal != nil && !reflect.DeepEqual(now, left) {
				t.Errorf("the failed driver changed the run's record from %+v to %+v", left, now)
			}
		})
	}
}

// F5, F6: the detached driver opens the run folder the launch named, even by
// a relative path, as a relative PRODCAPTAIN_HOME names it; and a driver that
// fails before it takes the run makes the launch fail, pointing to its log.
func TestLaunchDriver(t *testing.T) {
	t.Parallel()
	t.Run("relative run folder", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		dir := f.create(t, gateFlow("ran"), nil)
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(cwd, dir)
		if err != nil {
			t.Fatal(err)
		}
		info, err := Launch(rel, LaunchOptions{Wait: true})
		wantStatus(t, info, err, Completed)
		wantOut(t, f, "ran\n")
	})
	t.Run("driver fails", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		dir := f.create(t, gateFlow("x"), nil)
		if err := os.Remove(filepath.Join(dir, profile.PinsFile)); err != nil {
			t.Fatal(err)
		}
		for _, o := range []LaunchOptions{{}, {Wait: true}} {
			if _, err := Launch(dir, o); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, DriverLog)) {
				t.Errorf("launch (wait %v) of a run its driver can't start = %v, want an error naming driver.log", o.Wait, err)
			}
		}
	})
}

// The detached driver runs in the run folder, so the home the launching
// command resolved (PRODCAPTAIN_HOME, else $HOME/.prodcaptain) reaches it as an
// absolute PRODCAPTAIN_HOME, made absolute against the launching command's
// folder, even when HOME is relative. With neither set, none is passed.
// (Sequential: it sets the process's environment.)
func TestDriverEnvironAbsoluteHome(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ set, home, want string }{
		{filepath.Join("rel", "home"), "/u", filepath.Join(cwd, "rel", "home")},
		{filepath.Join(cwd, "abs"), "/u", filepath.Join(cwd, "abs")},
		{"", filepath.Join("rel", "u"), filepath.Join(cwd, "rel", "u", ".prodcaptain")},
		{"", filepath.Join(cwd, "u"), filepath.Join(cwd, "u", ".prodcaptain")},
		{"", "", ""},
	} {
		t.Setenv("PRODCAPTAIN_HOME", c.set)
		t.Setenv("HOME", c.home)
		env, err := driverEnviron()
		if err != nil {
			t.Fatal(err)
		}
		// exec takes the last value of a repeated variable.
		got := ""
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "PRODCAPTAIN_HOME="); ok {
				got = v
			}
		}
		if got != c.want {
			t.Errorf("PRODCAPTAIN_HOME %q, HOME %q reach the driver as PRODCAPTAIN_HOME %q, want %q", c.set, c.home, got, c.want)
		}
	}
}

// F10, ADR-009: a run at an interactive step resumes in a terminal, through
// resume --attach, whether it is parked there or was stopped there. A plain
// resume refuses it and names attach, a driver started on it anyway runs
// nothing and records nothing, and an attach without a terminal is refused.
func TestTerminalParkActions(t *testing.T) {
	// Not parallel: it stands in for the terminal check, which only Attach
	// reads, so a test run from a terminal still sees none.
	terminal := stdinIsTerminal
	stdinIsTerminal = func() bool { return false }
	t.Cleanup(func() { stdinIsTerminal = terminal })
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	park := &model.Park{Kind: model.ParkTerminal, Step: "gate"}
	for _, c := range []struct {
		status  model.RunStatus
		want    string
		actions []string
	}{
		{model.StatusParked, string(model.ParkTerminal), []string{ActionResume, ActionStop, ActionAbandon}},
		{model.StatusStopped, Stopped, []string{ActionResume, ActionRerun, ActionAbandon}},
	} {
		if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status, l.Park = c.status, park }); err != nil {
			t.Fatal(err)
		}
		info, err := Status(dir)
		wantStatus(t, info, err, c.want)
		if !slices.Equal(info.Actions, c.actions) {
			t.Errorf("%s run at a terminal park allows %v, want %v", c.want, info.Actions, c.actions)
		}
		if _, err := Resume(dir, LaunchOptions{Wait: true}); !errors.Is(err, ErrAttach) {
			t.Errorf("resume of a %s run at a terminal park = %v, want ErrAttach", c.want, err)
		}
		if err := Drive(context.Background(), dir, stampOf(t, dir), io.Discard); !errors.Is(err, ErrAttach) {
			t.Errorf("a driver on a %s run at a terminal park = %v, want ErrAttach", c.want, err)
		}
		// The test's standard input is not a terminal.
		if _, err := Attach(dir, io.Discard); !errors.Is(err, ErrNoTerminal) {
			t.Errorf("attach of a %s run with no terminal = %v, want ErrNoTerminal", c.want, err)
		}
		info, err = Status(dir)
		wantStatus(t, info, err, c.want)
	}
	if _, err := Rerun(dir, f.spec(gateFlow("x"), nil), LaunchOptions{Wait: true}); err != nil {
		t.Errorf("rerun of a run stopped at a terminal park = %v, want it allowed", err)
	}
}

// J5.5: rerun starts a new run of the same workflow, parameters, project and
// worktree, which names the old run as its parent, and delivers to the same
// branch: a milestone issue's to its release-candidate branch (J3b.9).
func TestRerun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("ran"), nil)
	if err := WriteTarget(dir, "RC/stage-6", "m-1"); err != nil {
		t.Fatal(err)
	}
	first, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, first, err, Completed)

	again, err := Rerun(dir, f.spec(gateFlow("ran"), map[string]string{"ignored": "yes"}), LaunchOptions{Wait: true})
	wantStatus(t, again, err, Completed)
	if again.ID == first.ID || again.Dir == dir || again.Parent != first.ID {
		t.Errorf("rerun = %s (parent %q), want a new run whose parent is %s", again.ID, again.Parent, first.ID)
	}
	if again.Workflow != first.Workflow || again.Project != first.Project || again.Worktree != first.Worktree || again.Params["out"] != f.out || len(again.Params) != 2 {
		t.Errorf("rerun = %+v, want the old run's workflow, project, worktree and params", again.Run)
	}
	if target, err := ReadTarget(again.Dir); err != nil || target == nil || *target != (Target{Branch: "RC/stage-6", By: "m-1"}) {
		t.Errorf("the rerun's target = %+v, %v; want the old run's, RC/stage-6 of m-1", target, err)
	}
	wantOut(t, f, "ran\nran\n")
	if old, err := Status(dir); err != nil || old.Status != Completed {
		t.Errorf("the old run is %q, %v; want it left completed", old.Status, err)
	}
}

// A rerun ends the process groups the old run still records before it creates
// the new run, whatever the status the old run ended with. When one can't be
// ended it creates none, and works once the group is gone. A rerun refused for
// what the new run would start from leaves the old run as it was.
func TestRerunEndsRecordedGroups(t *testing.T) {
	t.Parallel()
	for _, status := range []model.RunStatus{model.StatusStopped, model.StatusFailed, model.StatusCompleted, model.StatusAbandoned} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			dir := f.create(t, gateFlow("ran"), nil)
			leaderless := startLeaderlessGroup(t)
			group, _ := startGroup(t, "exec sleep 60")
			record := func(g model.ProcessGroup) {
				t.Helper()
				if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status, l.Groups = status, []model.ProcessGroup{g} }); err != nil {
					t.Fatal(err)
				}
			}
			rerun := func() (Info, error) {
				return Rerun(dir, f.spec(gateFlow("ran"), nil), LaunchOptions{Wait: true})
			}

			record(leaderless)
			if again, err := rerun(); !errors.Is(err, interactive.ErrLeaderGone) || again.ID != "" {
				t.Fatalf("rerun beside a group it can't end = run %q, %v; want ErrLeaderGone and no run", again.ID, err)
			}
			if list, err := List(f.home); err != nil || len(list) != 1 {
				t.Fatalf("after the refused rerun, runs = %+v, %v; want only the old one", list, err)
			}
			if l := lifecycle(t, dir); len(l.Groups) != 1 || groupGone(leaderless.PGID) {
				t.Errorf("the refused rerun left groups %+v recorded (gone: %v), want the group kept and running", l.Groups, groupGone(leaderless.PGID))
			}
			wantOut(t, f, "")

			// The error says to end the group by hand.
			if err := syscall.Kill(-leaderless.PGID, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			again, err := rerun()
			wantStatus(t, again, err, Completed)
			wantOut(t, f, "ran\n")
			// J5.5: a stopped or failed run is abandoned, then re-run; a
			// completed one stays completed.
			wantOld := map[model.RunStatus]string{model.StatusCompleted: Completed}[status]
			if wantOld == "" {
				wantOld = Abandoned
			}
			if old, err := Status(dir); err != nil || old.Status != wantOld {
				t.Errorf("after the rerun the old run is %q, %v; want %s", old.Status, err, wantOld)
			}

			record(group)
			before := lifecycle(t, dir)
			badPin := f.spec(gateFlow("ran"), nil)
			badPin.Pins.Roles = map[string]config.RolePin{"developer": {Provider: "nobody"}}
			for name, spec := range map[string]Spec{
				"an invalid pin":         badPin,
				"a missing workflow":     {Home: f.home, Content: fstest.MapFS{"workflows/README.md": {}}, Pins: f.spec(gateFlow("ran"), nil).Pins},
				"a new, unset parameter": f.spec(strings.Replace(gateFlow("ran"), "steps:", "  - name: added\nsteps:", 1), nil),
			} {
				if again, err := Rerun(dir, spec, LaunchOptions{Wait: true}); err == nil || again.ID != "" {
					t.Errorf("rerun with %s = run %q, %v; want a refusal and no run", name, again.ID, err)
				}
				if now := lifecycle(t, dir); !reflect.DeepEqual(now, before) || groupGone(group.PGID) {
					t.Fatalf("rerun refused for %s changed the old run from %+v to %+v (group gone: %v)", name, before, now, groupGone(group.PGID))
				}
			}
			again, err = rerun()
			wantStatus(t, again, err, Completed)
			if !groupGone(group.PGID) {
				t.Errorf("the new run ran beside the old run's group %d", group.PGID)
			}
			if l := lifecycle(t, dir); len(l.Groups) != 0 || l.Status != status {
				t.Errorf("after the rerun the old run records %+v, want its status %s and no group", l, status)
			}
		})
	}
}

// J5.6: abandon shows the run abandoned and releases the worktree claim it
// holds; a claim another run holds stays. An abandoned run can't be resumed,
// and abandoning it again changes nothing.
func TestAbandonReleasesClaim(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if out, err := exec.Command("git", "init", "-q", f.worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	gitDir, err := claim.GitDir(f.worktree)
	if err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("x"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	writeClaim := func(owner string) {
		t.Helper()
		if err := os.MkdirAll(claim.Dir(gitDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(claim.Dir(gitDir), "owner.json"), []byte(`{"run_id": "`+owner+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A claim that can't be read fails the release, after the run shows
	// abandoned. Abandoning again, once the claim is fixed, releases it, and
	// writes the closed marker a crash may have lost.
	owner := filepath.Join(claim.Dir(gitDir), "owner.json")
	if err := os.MkdirAll(owner, 0o700); err != nil {
		t.Fatal(err)
	}
	result, err := Abandon(dir)
	if err == nil || result.Status != Abandoned || result.ClaimReleased {
		t.Fatalf("abandon with an unreadable claim = %q (released %v), %v; want abandoned and the release error", result.Status, result.ClaimReleased, err)
	}
	if err := os.Remove(owner); err != nil {
		t.Fatal(err)
	}
	writeClaim(info.ID)
	if err := os.Remove(filepath.Join(dir, runlock.ClosedMarkerName)); err != nil {
		t.Fatal(err)
	}

	result, err = Abandon(dir)
	wantStatus(t, result.Info, err, Abandoned)
	if !result.ClaimReleased {
		t.Error("abandon did not report the claim released")
	}
	if closed, err := runlock.IsClosed(dir); !closed || err != nil {
		t.Errorf("the repeated abandon left the run without its closed marker (%v, %v)", closed, err)
	}
	if _, err := os.Stat(claim.Dir(gitDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the claim folder is still there (%v)", err)
	}
	if !slices.Equal(result.Actions, []string{ActionRerun, ActionDelete}) {
		t.Errorf("abandoned run allows %v, want only rerun and delete", result.Actions)
	}
	if _, err := Resume(dir, LaunchOptions{Wait: true}); !errors.Is(err, ErrClosed) {
		t.Errorf("resume of an abandoned run = %v, want ErrClosed", err)
	}
	if err := Drive(context.Background(), dir, stampOf(t, dir), os.Stderr); !errors.Is(err, ErrClosed) {
		t.Errorf("a driver started on the abandoned run = %v, want ErrClosed", err)
	}
	result, err = Abandon(dir)
	wantStatus(t, result.Info, err, Abandoned)

	// Another run's claim stays when this one is abandoned.
	other := f.create(t, gateFlow("x"), nil)
	writeClaim("someone-else")
	result, err = Abandon(other)
	wantStatus(t, result.Info, err, Abandoned)
	if _, statErr := os.Stat(filepath.Join(claim.Dir(gitDir), "owner.json")); result.ClaimReleased || statErr != nil {
		t.Errorf("abandon released another run's claim (released %v, %v)", result.ClaimReleased, statErr)
	}
}

// J3.8: when the step a resume ran as the challenger runs again as the
// reviewer, or on another model, its start records that, and
// independence.json is written again from the agent that now produces the
// review. Another step's start leaves its decision alone.
func TestStepStartedRewritesIndependence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"reviewer":   {Provider: "codex", Model: "gpt-5.5"},
		"challenger": {Provider: "claude", Model: "claude-opus-5-5"},
	}, Budgets: map[string]int{}, Changes: []profile.PinChange{
		{Key: profile.StepRoleKey("review/review"), From: "reviewer", To: "challenger"},
	}}
	if err := profile.WritePins(dir, pins); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		t.Helper()
		var ind selection.Independence
		data, err := os.ReadFile(filepath.Join(dir, selection.IndependenceFile))
		if err == nil {
			err = json.Unmarshal(data, &ind)
		}
		if err != nil {
			t.Fatal(err)
		}
		return ind.Status
	}
	// The resume's role, applied as its step starts.
	if err := stepStarted(dir, pins, "review/review", model.AgentRun{Role: "challenger", CLI: "claude", Model: "claude-opus-5-5"}, "review/review", "challenger"); err != nil {
		t.Fatal(err)
	}
	if _, err := selection.WriteIndependence(dir, pins); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != selection.Reduced {
		t.Fatalf("independence with the review run as the challenger = %s; want %s", got, selection.Reduced)
	}
	content := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, selection.IndependenceFile))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := content()
	if err := stepStarted(dir, pins, "review/draft", model.AgentRun{Role: "drafter", CLI: "codex"}, "", ""); err != nil || content() != before {
		t.Fatalf("the drafter's start changed independence.json (%v)", err)
	}
	// resume --from review: the review runs again, as its own role.
	reviewer := model.AgentRun{Role: "reviewer", CLI: "codex", Model: "gpt-5.5"}
	if err := stepStarted(dir, pins, "review/review", reviewer, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != selection.Independent {
		t.Fatalf("independence once the review ran again as the reviewer = %s; want %s", got, selection.Independent)
	}
	if l, err := stateio.ReadLifecycle(dir); err != nil || l.AgentRuns["review/review"] != reviewer || l.PinChangesApplied != 1 {
		t.Errorf("lifecycle = %+v, %v; want review/review recorded as the reviewer on codex, and the resume's role applied", l, err)
	}
	// resume --role reviewer --provider claude --from review: the same role,
	// on the challenger's family.
	if err := stepStarted(dir, pins, "review/review", model.AgentRun{Role: "reviewer", CLI: "claude", Model: "claude-sonnet-5-5"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != selection.Reduced {
		t.Fatalf("independence once the review ran again on claude = %s; want %s", got, selection.Reduced)
	}
}

// A run within another, as a milestone run's child, is driven in the calling
// process by DriveHere only while the worktree's claim is lent to it: once
// its milestone run no longer lends it, nothing runs, and the run stays as it
// was (J3b.2).
func TestDriveHereNeedsTheLentClaim(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	gitDir := gitWorktree(t, f)
	spec := f.spec(gateFlow("child"), nil)
	spec.Within = "m-1"
	dir, run, err := Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	stopOnCleanup(t, dir)
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// In order: each case starts from the claim the one before left.
	for _, c := range []struct {
		name  string
		setup func()
	}{
		{"no claim", func() {}},
		{"another run holds", func() { mustDo(t, claim.Take(gitDir, "other")) }},
		{"lent elsewhere", func() {
			_, err := claim.Release(gitDir, "other")
			mustDo(t, err)
			mustDo(t, claim.Take(gitDir, "m-1"))
			mustDo(t, claim.Lend(gitDir, "m-1", "child-2"))
		}},
	} {
		name := c.name
		c.setup()
		info, err := DriveHere(context.Background(), dir)
		if !errors.Is(err, ErrNotLent) {
			t.Fatalf("%s: DriveHere = %q, %v; want ErrNotLent", name, info.Status, err)
		}
		if info, err := Status(dir); err != nil || info.Status != Interrupted {
			t.Fatalf("%s: the run is %q (%v), want it as it was", name, info.Status, err)
		}
		wantOut(t, f, "")
	}
	mustDo(t, claim.Lend(gitDir, "m-1", run.ID))
	info, err := DriveHere(context.Background(), dir)
	wantStatus(t, info, err, Completed)
	wantOut(t, f, "child\n")
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// #218: while a run runs, its status names the step it is in, as its event
// log's last step_start says, even when the state still records the step
// before as done, as a milestone run's while it delivers an issue; a log read
// from its end finds that step past a window of other events. Between two
// steps, and when the log names none, the state's position stands.
func TestRunningStepFromEventLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("unused"), nil)
	if err := stateio.WriteJSONAtomic(filepath.Join(dir, StateFile), &model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
		StepID: "issues", Child: &model.NestedStepState{StepID: "next", Completed: true}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := runlock.Acquire(dir); err != nil {
		t.Fatal(err)
	}
	defer runlock.Delete(dir)
	step := func() string {
		t.Helper()
		info, err := Status(dir)
		if err != nil || info.Status != Running {
			t.Fatalf("status %+v (%v); want running", info, err)
		}
		return info.Step
	}
	if got := step(); got != "issues/next" {
		t.Errorf("with no event log, step %q; want the state's issues/next", got)
	}
	log, err := audit.NewLogger(filepath.Join(dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	log.Emit(audit.Event{Type: audit.EventStepStart, Prefix: "[issues]"})
	log.Emit(audit.Event{Type: audit.EventStepStart, Prefix: "[issues:0, next]"})
	log.Emit(audit.Event{Type: audit.EventStepEnd, Prefix: "[issues:0, next]"})
	if got := step(); got != "issues/next" {
		t.Errorf("between two steps, step %q; want the state's issues/next", got)
	}
	log.Emit(audit.Event{Type: audit.EventStepStart, Prefix: "[issues:0, deliver]"})
	for range 2000 { // more than one window of the log's end
		log.Emit(audit.Event{Type: audit.EventError, Prefix: "[issues:0, deliver]", Data: map[string]any{"error": strings.Repeat("x", 100)}})
	}
	if got := step(); got != "issues/deliver" {
		t.Errorf("while deliver runs, step %q; want issues/deliver", got)
	}
	log.Emit(audit.Event{Type: audit.EventStepEnd, Prefix: "[issues:0, deliver]"})
	log.Emit(audit.Event{Type: audit.EventStepStart, Prefix: "[issues:0, merge]"})
	if got := step(); got != "issues/merge" {
		t.Errorf("while merge runs, step %q; want issues/merge", got)
	}
}
