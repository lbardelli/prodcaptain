package runs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/agentcli/codexprobe"
	"prodcaptain/internal/engine/audit"
	engine "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
)

// driverEnv makes the test binary act as a run driver in the folder it names.
const driverEnv = "PRODCAPTAIN_TEST_DRIVER_DIR"

// parentEnv makes the test binary start the driver of the run in the folder
// it names, as `prodcaptain run` does, then wait to be killed.
const parentEnv = "PRODCAPTAIN_TEST_PARENT_OF"

// groupSurvivesEnv makes the test binary, as a run's driver, end each step's
// group but report that it survived: an end its cleanup can't confirm.
const groupSurvivesEnv = "PRODCAPTAIN_TEST_GROUP_SURVIVES"

// driverDiesEnv makes the test binary, as a run's driver, die on SIGTERM
// without recording anything, as a driver that crashes while it stops does.
const driverDiesEnv = "PRODCAPTAIN_TEST_DRIVER_DIES"

// groupSurvives is endGroup for a group whose end cleanup can't confirm.
func groupSurvives(s *engine.AgentGroupSupervisor) error {
	_ = s.EndGroup()
	return fmt.Errorf("%w: injected", engine.ErrAgentGroupSurvived)
}

// CLIEnv makes the test binary act as prodcaptain, through CLIMain. The driver
// that prodcaptain starts is the same binary and inherits it, so it acts as
// prodcaptain too, with every built-in registered.
const CLIEnv = "PRODCAPTAIN_TEST_CLI"

// CLIMain is prodcaptain's main. The package's external tests set it, as they
// may import the app, which imports this package.
var CLIMain func(args []string) int

func TestMain(m *testing.M) {
	if os.Getenv(CLIEnv) != "" && CLIMain != nil {
		os.Exit(CLIMain(os.Args[1:]))
	}
	if dir := os.Getenv(driverEnv); dir != "" {
		os.Exit(drive(dir))
	}
	if then := os.Getenv(watchParentEnv); then != "" {
		os.Exit(watchParent(then))
	}
	// Start runs this binary as `<binary> internal drive <dir> <status>`.
	if len(os.Args) == 5 && os.Args[1] == "internal" && os.Args[2] == "drive" {
		if os.Getenv(groupSurvivesEnv) != "" {
			endGroup = groupSurvives
		}
		ctx, stop := context.Background(), func() {}
		if os.Getenv(driverDiesEnv) == "" { // else SIGTERM ends the process at once
			ctx, stop = engine.ShutdownSignalContext()
		}
		err := Drive(ctx, os.Args[3], os.Args[4], os.Stdout)
		stop()
		if err != nil {
			fmt.Println("prodcaptain:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if dir := os.Getenv(parentEnv); dir != "" {
		info, err := Launch(dir, LaunchOptions{})
		fmt.Println("launched", info.Status, err)
		time.Sleep(time.Hour)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// writerFunc is an output that tests what a process prints, as it prints it.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestProcessRunnerReportsWhatTheProcessDid(t *testing.T) {
	t.Setenv("DROPPED", "leaked")
	dir := t.TempDir()
	script := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var live strings.Builder
	r := &ProcessRunner{Stdout: &live, Stderr: io.Discard}

	shell, err := r.RunShell(`echo " out "; echo err >&2; exit 3`, true, dir)
	if want := (engine.ProcessResult{Started: true, ExitCode: 3, Stdout: "out", Stderr: "err"}); err != nil || shell != want {
		t.Errorf("shell = %+v, %v; want %+v", shell, err, want)
	}
	if live.String() != " out \n" {
		t.Errorf("live output = %q", live.String())
	}
	if hidden, err := r.RunShell("echo out", false, dir); err != nil || hidden.Stdout != "" {
		t.Errorf("shell without capture = %+v, %v", hidden, err)
	}
	if got, err := r.RunScript(script, []byte("input"), true, dir); err != nil || got.Stdout != "input" {
		t.Errorf("script = %+v, %v; want its stdin back", got, err)
	}

	started := false
	agent, err := r.RunAgent(&engine.AgentProcessOptions{
		Args:          []string{"sh", "-c", `pwd -P; echo "$ADDED,$DROPPED,$PRODCAPTAIN_EXECUTABLE"`},
		CaptureStdout: true, Workdir: dir, Env: []string{"ADDED=yes"}, DropEnv: []string{"DROPPED"},
		OnStarted: func() { started = true },
	})
	self, _ := os.Executable()
	realDir, _ := filepath.EvalSymlinks(dir)
	if want := realDir + "\nyes,," + self + "\n"; err != nil || agent.Stdout != want || !started {
		t.Errorf("agent = %+v, %v, started %v; want stdout %q", agent, err, started, want)
	}
	if missing, err := r.RunAgent(&engine.AgentProcessOptions{Args: []string{filepath.Join(dir, "no-such-cli")}}); err == nil || missing.Started {
		t.Errorf("missing CLI = %+v, %v; want an error before the start", missing, err)
	}
}

// A step that runs too long is ended with every process it started.
func TestProcessRunnerTimeoutEndsTheWholeGroup(t *testing.T) {
	r := &ProcessRunner{Timeout: time.Second, Stdout: io.Discard, Stderr: io.Discard}

	result, err := r.RunShell(`sleep 600 & echo $!; wait`, true, t.TempDir())

	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, engine.ErrRunInterrupted) || !strings.Contains(err.Error(), "timed out after 1s") {
		t.Fatalf("error = %v, want a timeout that is not an interruption", err)
	}
	child, parseErr := strconv.Atoi(result.Stdout)
	if parseErr != nil {
		t.Fatalf("stdout = %q, want the child's PID", result.Stdout)
	}
	waitFor(t, "the step's child to end", func() bool { return gone(child) })
}

// R1-3: the Codex quota probe's server runs as the turn's agent child does,
// in its own process group that the driver records while it runs. The probe
// returns by its deadline even when a process the server started keeps its
// output open, and nothing the server started outlives it.
func TestQuotaProbeRunsSupervised(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		// stop ends the probe's context once the server has started, as a
		// Stop or a deadline does, instead of waiting for the probe itself.
		stop   bool
		reason string // what the probe's error must say, when not empty
	}{
		{"the server exits, its child holding its output", `sleep 600 & echo $! > "$0.pid"; exit 0`, false, ""},
		// R5-1: the stop comes only once the server has started, so a slow
		// start can't fail the test.
		// The pid file appears whole (mv), so the stop never sees it empty.
		{"the server never answers", `sleep 600 & echo $! > "$0.tmp"; mv "$0.tmp" "$0.pid"; wait`, true, ""},
		// R2-1: the probe ends the server once it has the error, while the run
		// is live; the error names the server's answer, never a cancellation
		// or an interruption.
		{"the server answers with an error", `sleep 600 & echo $! > "$0.pid"; read l; echo '{"id":1,"result":{}}'; read l; read l; echo '{"id":2,"error":{"code":-32600,"message":"usageUnavailable"}}'; wait`, false, "error -32600: usageUnavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := filepath.Join(t.TempDir(), "codex")
			if err := os.WriteFile(server, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil { // #nosec G306 -- an executable stub
				t.Fatal(err)
			}
			var told []bool
			r := &ProcessRunner{Stdout: io.Discard, Stderr: io.Discard, Groups: func(_ model.ProcessGroup, running bool) error {
				told = append(told, running)
				return nil
			}}
			run := engine.AgentChildRun(r, &engine.AgentProcessOptions{
				Supervision: engine.AgentProcessSupervision{ProcessGroup: true, TerminationGrace: 200 * time.Millisecond},
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stopped := make(chan time.Time, 1)
			if tc.stop {
				go func() {
					for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
						if _, err := os.Stat(server + ".pid"); err == nil {
							break
						}
					}
					stopped <- time.Now()
					cancel()
				}()
			}
			start := time.Now()
			result, err := codexprobe.Probe(ctx, codexprobe.Run(run), server, nil)
			end := time.Now()
			// Bounded: by the stop, when there is one, else by the probe's own
			// end of the server once it has its answer.
			from, limit := start, 20*time.Second
			if tc.stop {
				from, limit = <-stopped, 20*time.Second
			}
			if took := end.Sub(from); err == nil || result.Confirmed || took > limit {
				t.Fatalf("Probe = %+v, %v after %s; want an error within %s", result, err, took, limit)
			}
			if tc.reason != "" && (!strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "cancel") || strings.Contains(err.Error(), "interrupt")) {
				t.Fatalf("Probe error = %q; want %q, and no cancellation or interruption", err, tc.reason)
			}
			data, readErr := os.ReadFile(server + ".pid")
			child, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if readErr != nil || parseErr != nil {
				t.Fatalf("the server's child: %q, %v, %v", data, readErr, parseErr)
			}
			waitFor(t, "the server's child to end", func() bool { return gone(child) })
			if !slices.Equal(told, []bool{true, false}) {
				t.Fatalf("Groups was told running = %v, want the group recorded, then removed", told)
			}
		})
	}
}

// A step that ended by itself leaves nothing running either, however it ended.
func TestProcessRunnerEndsWhatACompletedStepLeftRunning(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		exitCode      int
	}{
		{"exit 0", `sleep 600 >/dev/null 2>&1 & echo $!`, 0},
		{"exit 3", `sleep 600 >/dev/null 2>&1 & echo $!; exit 3`, 3},
		// The child keeps the step's output open.
		{"exit 0, output held", `sleep 600 & echo $!`, 0},
		{"exit 3, output held", `sleep 600 & echo $!; exit 3`, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &ProcessRunner{Stdout: io.Discard, Stderr: io.Discard}
			result, err := r.RunAgent(&engine.AgentProcessOptions{
				Args: []string{"sh", "-c", tc.command}, CaptureStdout: true,
				Supervision: engine.AgentProcessSupervision{TerminationGrace: 200 * time.Millisecond},
			})
			child, parseErr := strconv.Atoi(strings.TrimSpace(result.Stdout))
			if parseErr != nil {
				t.Fatalf("stdout = %q, %v; want the child's PID", result.Stdout, err)
			}
			if !gone(child) {
				_ = syscall.Kill(child, syscall.SIGKILL)
				t.Errorf("child %d still runs after its step returned", child)
			}
			if err != nil || result.ExitCode != tc.exitCode {
				t.Errorf("result = %+v, %v; want exit code %d", result, err, tc.exitCode)
			}
		})
	}
}

// The step's own process holds the group's ID until the group has ended, so
// the signals cannot reach another group that reused the ID.
func TestProcessRunnerEndsTheGroupBeforeItsIDIsFree(t *testing.T) {
	sandboxtest.Require(t) // the step runs ps, which a check's sandbox denies
	dir := t.TempDir()
	child := `trap 'ps -o stat= -p "$1" > stat; exit 0' TERM; : > ready; while :; do sleep 0.02; done`
	r := &ProcessRunner{Stdout: io.Discard, Stderr: io.Discard}
	result, err := r.RunShell(`sh -c '`+strings.ReplaceAll(child, "'", `'\''`)+`' child $$ >/dev/null 2>&1 & while [ ! -e ready ]; do sleep 0.02; done`, true, dir)
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("step = %+v, %v", result, err)
	}
	if stat, err := os.ReadFile(filepath.Join(dir, "stat")); err != nil || !strings.HasPrefix(string(stat), "Z") {
		t.Fatalf("at SIGTERM the step's process was %q, %v; want it ended and not reaped (Z)", stat, err)
	}
}

// A process that ended in time keeps its result, although ending what it left
// running goes past the timeout.
func TestProcessRunnerCleanupDoesNotTurnAnExitIntoATimeout(t *testing.T) {
	r := &ProcessRunner{Timeout: 2 * time.Second, Stdout: io.Discard, Stderr: io.Discard}
	start := time.Now()
	result, err := r.RunAgent(&engine.AgentProcessOptions{
		Args:    []string{"sh", "-c", `sh -c 'trap "" TERM; : > ready; while :; do sleep 0.02; done' & while [ ! -e ready ]; do sleep 0.02; done; exit 3`},
		Workdir: t.TempDir(), Supervision: engine.AgentProcessSupervision{TerminationGrace: 2200 * time.Millisecond},
	})
	if err != nil || result.ExitCode != 3 {
		t.Errorf("result = %+v, %v; want exit code 3", result, err)
	}
	if took := time.Since(start); took < r.Timeout {
		t.Errorf("cleanup ended after %s, before the timeout this test needs to pass", took)
	}
}

// A canceled run is an interruption even when the process turns SIGTERM into
// a clean exit: the step did not finish.
func TestProcessRunnerCancelIsAnInterruption(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := writerFunc(func(p []byte) (int, error) { cancel(); return len(p), nil })
	r := &ProcessRunner{Context: ctx, Stdout: ready, Stderr: io.Discard}

	result, err := r.RunShell(`trap 'exit 0' TERM; echo ready; while :; do sleep 0.02; done`, true, t.TempDir())
	if !errors.Is(err, engine.ErrRunInterrupted) || result.ExitCode == 0 {
		t.Fatalf("result = %+v, %v; want an interruption", result, err)
	}
	if result, err := r.RunShell("echo started", true, t.TempDir()); !errors.Is(err, engine.ErrRunInterrupted) || result.Started {
		t.Fatalf("after the cancel = %+v, %v; want nothing started", result, err)
	}
}

// A step's group stays recorded until cleanup confirms that it has ended: a
// group whose end is unconfirmed is never removed from the run's state.
// Not parallel: it replaces endGroup.
func TestProcessRunnerRemovesOnlyAnEndedGroup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		end     func(*engine.AgentGroupSupervisor) error
		want    []bool
		wantErr error
	}{
		{"end confirmed", endGroup, []bool{true, false}, nil},
		{"end unconfirmed", groupSurvives, []bool{true}, engine.ErrAgentGroupSurvived},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual := endGroup
			t.Cleanup(func() { endGroup = actual })
			endGroup = tc.end
			var told []bool
			r := &ProcessRunner{Stdout: io.Discard, Stderr: io.Discard, Groups: func(g model.ProcessGroup, running bool) error {
				if g.PGID <= 0 || g.StartTime == "" {
					t.Errorf("group %+v has no usable identity", g)
				}
				told = append(told, running)
				return nil
			}}
			if _, err := r.RunShell("true", false, t.TempDir()); !errors.Is(err, tc.wantErr) {
				t.Errorf("step = %v, want %v", err, tc.wantErr)
			}
			if !slices.Equal(told, tc.want) {
				t.Errorf("Groups was told running = %v, want %v", told, tc.want)
			}
		})
	}
}

// A step's process runs only while its group is recorded: when recording it
// fails, the group is ended and the step fails, before the step goes on.
func TestProcessRunnerEndsAGroupItCannotRecord(t *testing.T) {
	failure := errors.New("injected record failure")
	var group model.ProcessGroup
	r := &ProcessRunner{Stdout: io.Discard, Stderr: io.Discard, Groups: func(g model.ProcessGroup, running bool) error {
		if !running {
			t.Errorf("Groups was told that group %d ended, which it never recorded", g.PGID)
		}
		group = g
		return failure
	}}
	start := time.Now()
	_, err := r.RunShell("sleep 600 & wait", false, t.TempDir())
	if !errors.Is(err, failure) {
		t.Fatalf("step = %v, want the record failure", err)
	}
	if took := time.Since(start); took > time.Minute {
		t.Errorf("the step ran %s after its group could not be recorded", took)
	}
	if group.PGID <= 0 || !errors.Is(syscall.Kill(-group.PGID, 0), syscall.ESRCH) {
		t.Errorf("the unrecorded group %d is still running", group.PGID)
	}
}

const driverWorkflow = `name: driven
steps:
  - id: first
    command: echo first >> log
  - id: long
    command: "[ -e resumed ] || { sleep 600 & echo $! > child.tmp; mv child.tmp child.pid; wait; }"
  - id: last
    command: echo last >> log
`

// drive is what a run driver does: it runs the workflow until it ends or the
// process gets a shutdown signal.
func drive(dir string) int {
	ctx, stop := engine.ShutdownSignalContext()
	defer stop()
	path := filepath.Join(dir, "driven-v1.0.yaml")
	workflow, err := loader.LoadWorkflow(path, loader.Options{})
	if err != nil {
		fmt.Println(err)
		return 1
	}
	result, err := runner.RunWorkflow(&workflow, nil, &runner.Options{
		WorkflowFile: path, WorkingDir: dir, SessionDir: filepath.Join(dir, "run"),
		Context: ctx, ProcessRunner: &ProcessRunner{Context: ctx},
	})
	fmt.Println("result:", result, err)
	return 0
}

// SIGTERM to the driver stops the run, not only the driver: the step's
// processes end, and a resume runs the interrupted step again.
func TestDriverSignalStopsTheRunAndItResumes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "driven-v1.0.yaml")
	if err := os.WriteFile(path, []byte(driverWorkflow), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	driver := exec.Command(self)
	driver.Dir = dir // the steps run where the driver does
	driver.Env = append(os.Environ(), driverEnv+"="+dir)
	driver.Stdout, driver.Stderr = &output, &output
	if err := driver.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // a failed test leaves no step behind either
		_ = driver.Process.Signal(syscall.SIGTERM)
		_ = driver.Wait()
	})
	pidFile := filepath.Join(dir, "child.pid")
	waitFor(t, "the long step to start", func() bool { _, err := os.Stat(pidFile); return err == nil })
	text, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(text)))
	if err != nil {
		t.Fatal(err)
	}

	if err := driver.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := driver.Wait(); err != nil || !strings.Contains(output.String(), "result: "+string(runner.ResultStopped)+" <nil>") {
		t.Fatalf("driver: %v, output:\n%s", err, output.String())
	}
	waitFor(t, "the long step's child to end", func() bool { return gone(child) })
	statePath := filepath.Join(dir, "run", "state.json")
	if state, err := stateio.ReadState(statePath); err != nil || state.Completed || state.CurrentStep.Nested == nil || state.CurrentStep.Nested.StepID != "long" {
		t.Fatalf("state = %+v, %v; want the run open at step long", state, err)
	}

	events, err := os.ReadFile(filepath.Join(dir, "run", audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	ends := map[string]any{}
	for line := range strings.Lines(string(events)) {
		if record, err := audit.ParseRecord([]byte(line)); err != nil {
			t.Fatal(err)
		} else if record.Type == audit.EventStepEnd {
			ends[strings.Join(record.Path, "/")] = record.Data["outcome"]
		}
	}
	if ends["first"] != "success" || ends["long"] != "aborted" {
		t.Fatalf("step ends = %v, want first success and long aborted", ends)
	}

	if err := os.WriteFile(filepath.Join(dir, "resumed"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	result, err := runner.ResumeWorkflow(statePath, &runner.Options{
		WorkingDir: dir, ProcessRunner: &ProcessRunner{Stdout: io.Discard, Stderr: io.Discard}, Log: &runner.DiscardLogger{},
	})
	if err != nil || result != runner.ResultSuccess {
		t.Fatalf("resume = %v, %v", result, err)
	}
	if log, _ := os.ReadFile(filepath.Join(dir, "log")); string(log) != "first\nlast\n" {
		t.Fatalf("steps run = %q, want first once and last once", log)
	}
}
