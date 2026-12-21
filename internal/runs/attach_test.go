package runs_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"prodcaptain/internal/engine/metrics"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/runs"
)

// J10.2, J8.3, ADR-009: resume --attach, end to end. The prodcaptain command
// runs in a pseudo-terminal of its own, as in the terminal the extension
// opens, with the stub agents, real git and the shipped run-skill workflow.

// interactiveRun starts an interactive run-skill of project-intake, whose
// capabilities include interactive, and returns it once the driver has
// parked it at the interactive step. The agent writes a done handoff.
func interactiveRun(t *testing.T, p *project) runs.Info {
	t.Helper()
	done := "echo '" + handoffJSON("done", "Wrote the brief.") + "' > \"$handoff\"\n"
	write(t, filepath.Join(p.stub, "work.sh"), done, 0o600)
	write(t, filepath.Join(p.stub, "codex-work.sh"), "handoff=$(printf '%s\\n' \"$args\" | sed -n 's/^Output: write .\\(.*\\). as one JSON document.*/\\1/p')\n"+done, 0o600)
	r := p.start(t, "run-skill", "skill=project-intake", "class=interactive", "--wait")
	want(t, r, string(model.ParkTerminal), "interactive/implement", "is interactive: it runs in a terminal")
	if r.Park.Next != "prodcaptain resume "+r.ID+" --attach" {
		t.Fatalf("the park's next action is %q; want prodcaptain resume %s --attach", r.Park.Next, r.ID)
	}
	if n := len(p.agentLaunches(t, "claude")) + len(p.agentLaunches(t, "codex")); n != 0 {
		t.Fatalf("the driver launched %d agents; want none before the attach", n)
	}
	return r
}

// interactiveProject is a project with a check, as the edit class's
// preflight reads, and the given profile fields.
func interactiveProject(t *testing.T, fields string) *project {
	t.Helper()
	return newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]`+fields)
}

// attached is what one resume --attach did: its exit status, PID and what it
// printed on its terminal.
type attached struct {
	err    error
	pid    int
	output string
}

// attach runs prodcaptain resume <id> --attach, as a terminal runs it: in a
// session of its own whose controlling terminal is a new pseudo-terminal, on
// its standard input and outputs. It waits for it to exit.
func (p *project) attach(t *testing.T, id string) attached {
	t.Helper()
	return p.attachHangingUp(t, id, "")
}

// attachHangingUp is attach, which closes the terminal, as closing its
// window does, once the file hangup exists; "" never closes it.
func (p *project) attachHangingUp(t *testing.T, id, hangup string) attached {
	t.Helper()
	controller, terminal := openPTY(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "resume", id, "--attach") // #nosec G204 -- this test binary, as prodcaptain
	cmd.Dir, cmd.Env = p.worktree, p.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, terminal, terminal
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	var mu sync.Mutex
	var out bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 4096)
		for {
			n, err := controller.Read(buf)
			mu.Lock()
			out.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = terminal.Close()
	if hangup != "" {
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(hangup); err == nil {
				break
			}
			if time.Now().After(deadline) {
				_ = cmd.Process.Kill()
				t.Fatalf("%s never appeared", hangup)
			}
		}
		_ = controller.Close()
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-exited:
	case <-time.After(2 * time.Minute):
		_ = cmd.Process.Kill()
		<-exited
		t.Fatal("resume --attach did not exit within 2 minutes")
	}
	select {
	case <-read:
	case <-time.After(2 * time.Second): // a process of the session may hold the terminal
	}
	_ = controller.Close()
	<-read
	mu.Lock()
	defer mu.Unlock()
	return attached{err: waitErr, pid: cmd.Process.Pid, output: out.String()}
}

// openPTY opens a pseudo-terminal: its controller, which the test reads, and
// its terminal, which the attach process gets.
func openPTY(t *testing.T) (controller, terminal *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Non-blocking, so the runtime poller reads it and a Close takes effect
	// at once, as a terminal window's does, even while a Read waits.
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	controller = os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { _ = controller.Close() })
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(fd, req, 0); err != nil {
			t.Fatal(err)
		}
	}
	var name [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		t.Fatal(errno)
	}
	path := string(name[:bytes.IndexByte(name[:], 0)])
	terminal, err = os.OpenFile(path, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return controller, terminal
}

// settled is the run's status once no driver holds it, after an attach
// started one.
func settled(t *testing.T, r runs.Info) runs.Info {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		info, err := runs.Status(r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Status != runs.Running {
			return info
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s still runs after a minute", r.ID)
		}
	}
}

// driverLog is the run's driver.log, which holds the attach's engine output
// and the driver's.
func driverLog(t *testing.T, r runs.Info) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.Dir, runs.DriverLog))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// terminalSpec is what resume --json answers on the run: the arguments and
// folder of the terminal it opens, or none when it answers with no terminal.
func (p *project) terminalSpec(t *testing.T, id string) (args string, cwd string) {
	t.Helper()
	var spec struct {
		Result struct {
			Terminal *struct {
				ShellArgs []string `json:"shellArgs"`
				Cwd       string   `json:"cwd"`
			} `json:"terminal"`
		} `json:"result"`
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "resume", id, "--json") // #nosec G204 -- this test binary, as prodcaptain
	cmd.Dir, cmd.Env = p.worktree, p.env
	out, _ := cmd.Output()
	if err := json.Unmarshal(out, &spec); err != nil || spec.Result.Terminal == nil {
		return "", ""
	}
	return strings.Join(spec.Result.Terminal.ShellArgs, " "), spec.Result.Terminal.Cwd
}

// stepSessions are the run's executions, from its metrics: the number of
// them, and the execution each step last succeeded in, by step ID.
func stepSessions(t *testing.T, r runs.Info) (int, map[string]string, metrics.Artifact) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.Dir, metrics.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var artifact metrics.Artifact
	if err := json.Unmarshal(data, &artifact); err != nil {
		t.Fatal(err)
	}
	session := map[string]string{}
	for _, s := range artifact.Steps {
		if s.Outcome == "success" {
			session[s.ID] = s.ExecutionSessionID
		}
	}
	return len(artifact.Sessions), session, artifact
}

// ranAlone fails unless implement, guard-after and handoff all succeeded:
// implement in an execution of its own, the attach's, and the steps after it
// together in another, the driver's.
func ranAlone(t *testing.T, session map[string]string) {
	t.Helper()
	attach, driver := session["implement"], session["guard-after"]
	if attach == "" || driver == "" || session["handoff"] != driver || driver == attach || session["guard-before"] == attach {
		t.Errorf("the steps ran in the executions %v; want implement alone in the attach, and the steps after it in the driver", session)
	}
}

// interactiveLaunches are the provider's agent launches that ran in a
// terminal, with no -p (Claude) or --no-alt-screen (Codex).
func (p *project) interactiveLaunches(t *testing.T, provider string) []string {
	t.Helper()
	var out []string
	for _, l := range p.agentLaunches(t, provider) {
		if !strings.Contains(l, "\n-p\n") && !strings.Contains(l, "\nexec\n") {
			out = append(out, l)
		}
	}
	return out
}

// TestAttachRunsOneNestedStep: the driver parks run-skill's interactive class
// at its nested step interactive/implement, and resume --json answers with
// the terminal that attaches it. resume --attach runs that one step: the
// agent starts once, in the terminal, ends the step with prodcaptain step
// complete, and the attach stops after it (E3). The driver then runs the
// rest: the git-move guard, the handoff and the summary. E13: Claude's
// status line, fed the recorded payloads, records the step's usage through
// prodcaptain internal statusline-record, and the step's metrics show it.
func TestAttachRunsOneNestedStep(t *testing.T) {
	t.Parallel()
	p := interactiveProject(t, "")
	for _, name := range []string{"statusline-1-baseline.json", "statusline-2-final.json"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(p.stub, name), string(data), 0o600)
	}
	r := interactiveRun(t, p)

	if args, cwd := p.terminalSpec(t, r.ID); args != "resume "+r.ID+" --attach" || cwd != p.worktree {
		t.Fatalf("the terminal runs %q in %s; want resume %s --attach in the worktree %s", args, cwd, r.ID, p.worktree)
	}

	a := p.attach(t, r.ID)
	if a.err != nil || !strings.Contains(a.output, "step interactive/implement completed") {
		t.Fatalf("resume --attach = %v; printed:\n%s", a.err, a.output)
	}
	end := settled(t, r)
	want(t, end, runs.Completed, "", "")
	launches := p.interactiveLaunches(t, "claude")
	if len(launches) != 1 || len(p.agentLaunches(t, "claude")) != 1 {
		t.Fatalf("claude launched %d times, %d in a terminal; want once, in it:\n%s", len(p.agentLaunches(t, "claude")), len(launches), strings.Join(launches, ""))
	}
	for _, w := range []string{"Permission class: interactive\n", "--allowedTools\n", "turn-committed", "statusline-record --report "} {
		if !strings.Contains(launches[0], w) {
			t.Errorf("the interactive launch lacks %q:\n%s", w, launches[0])
		}
	}
	log := driverLog(t, r)
	if !strings.Contains(log, `prodcaptain: stopped after step "interactive/implement" (--until).`) || strings.Count(log, "parked the run (terminal)") != 1 {
		t.Errorf("driver.log lacks the attach's stop after its step, or the run parked at it other than once:\n%s", log)
	}

	// Three executions: the driver that parked the run, the attach that ran
	// the step and stopped after it, and the driver that ran the rest.
	executions, session, artifact := stepSessions(t, r)
	if executions != 3 {
		t.Errorf("the run had %d executions; want 3: the driver, the attach, the driver", executions)
	}
	ranAlone(t, session)
	var step *metrics.StepRecord
	for i := range artifact.Steps {
		if s := &artifact.Steps[i]; s.ID == "implement" && s.AgentInvoked && s.Outcome == "success" {
			step = s
		}
	}
	if step == nil || step.Usage == nil || step.Usage.Tokens[model.TokenOutput] != 8 {
		t.Fatalf("the interactive step's metrics are %+v; want its usage, 8 output tokens", step)
	}
	if c := step.EstimatedAPICostUSD; c == nil || *c < 0.419 || *c > 0.421 {
		t.Fatalf("the interactive step's cost is %v (%s); want 0.42, from the status line's reports", c, step.CostUnavailableReason)
	}
}

// TestAttachStartsDriverAfter: the attach starts the detached driver only
// once its step ran and completed, then exits, and the driver, an execution
// of its own, finishes the run. An attach whose step did not complete, because
// the agent exited without prodcaptain step complete, its terminal closed, or
// the step failed, here on the sign-in check of its launch, starts no driver
// and leaves the run stopped or failed at the step, still parked there. Its
// reason names resume --attach, a failure's after what failed, and one
// Resume, resume --json, opens its terminal again (J8.3).
func TestAttachStartsDriverAfter(t *testing.T) {
	t.Parallel()
	p := interactiveProject(t, "")
	r := interactiveRun(t, p)
	terminal := "resume " + r.ID + " --attach"

	for _, c := range []struct {
		name, file, hangup string
		status             string
	}{
		{"the agent exits without step complete", "no-complete", "", runs.Stopped},
		{"the terminal closes before the step completes", "hang", filepath.Join(p.stub, "hung"), runs.Stopped},
		{"the step fails", "signed-out", "", runs.Failed},
	} {
		write(t, filepath.Join(p.stub, c.file), "", 0o600)
		a := p.attachHangingUp(t, r.ID, c.hangup)
		if err := os.Remove(filepath.Join(p.stub, c.file)); err != nil {
			t.Fatal(err)
		}
		var exit *exec.ExitError
		if c.hangup == "" && (!errors.As(a.err, &exit) || !strings.Contains(a.output, "did not complete") || !strings.Contains(a.output, terminal)) {
			t.Fatalf("%s: attach = %v; want a failure naming %s; printed:\n%s", c.name, a.err, terminal, a.output)
		}
		if a.err == nil || strings.Contains(a.output, "continues in its driver") {
			t.Fatalf("%s: attach = %v; want a failure and no driver; printed:\n%s", c.name, a.err, a.output)
		}
		now, err := runs.Status(r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		want(t, now, c.status, "interactive/implement", "")
		if now.Park == nil || now.Park.Kind != model.ParkTerminal || now.Park.Next != "prodcaptain "+terminal {
			t.Fatalf("%s: the run keeps the park %+v; want the terminal park at its step", c.name, now.Park)
		}
		if !strings.Contains(now.Reason, "prodcaptain "+terminal) || (c.status == runs.Failed && !strings.Contains(now.Reason, "signed in")) {
			t.Fatalf("%s: the run's reason is %q; want what failed, if anything, then prodcaptain %s", c.name, now.Reason, terminal)
		}
		if log := driverLog(t, r); strings.Contains(log, `stopped after step "interactive/implement"`) {
			t.Fatalf("%s: the attach stopped after its step, which never completed:\n%s", c.name, log)
		}
		// One Resume opens the terminal at the same step.
		if args, cwd := p.terminalSpec(t, r.ID); args != terminal || cwd != p.worktree {
			t.Fatalf("%s: resume --json opens %q in %q; want %s in the worktree", c.name, args, cwd, terminal)
		}
	}

	a := p.attach(t, r.ID)
	// Whether the attach names the driver depends on whether launch saw it
	// run; the metrics below prove the driver ran the rest.
	if a.err != nil || !strings.Contains(a.output, "step interactive/implement completed") || strings.Contains(a.output, "(PID 0)") {
		t.Fatalf("resume --attach = %v; want its step completed, and no driver named PID 0; printed:\n%s", a.err, a.output)
	}
	want(t, settled(t, r), runs.Completed, "", "")
	executions, session, _ := stepSessions(t, r)
	if executions != 6 {
		t.Errorf("the run had %d executions; want 6: the driver, four attaches, the driver", executions)
	}
	ranAlone(t, session)
	if n := len(p.interactiveLaunches(t, "claude")); n != 3 {
		t.Fatalf("claude ran %d times in a terminal; want three times, once per attach that launched it", n)
	}
}

// TestCodexNotifyOnCommandLine: an interactive step on Codex gets its
// turn-committed notification through -c notify=[…] on its command line,
// never through a config.toml in its CODEX_HOME (ADR-009).
func TestCodexNotifyOnCommandLine(t *testing.T) {
	t.Parallel()
	p := interactiveProject(t, `, "roles": {"implementer": {"cli": "codex", "model": "gpt-5.2-codex"}}`)
	r := interactiveRun(t, p)
	a := p.attach(t, r.ID)
	if a.err != nil {
		t.Fatalf("resume --attach = %v; printed:\n%s", a.err, a.output)
	}
	want(t, settled(t, r), runs.Completed, "", "")
	launches := p.interactiveLaunches(t, "codex")
	if len(launches) != 1 {
		t.Fatalf("codex ran %d times in a terminal; want once", len(launches))
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	notify, _ := json.Marshal([]string{self, "internal", "turn-committed"})
	if !strings.Contains(launches[0], "\n-c\nnotify="+string(notify)+"\n") {
		t.Fatalf("the interactive codex launch lacks -c notify=%s:\n%s", notify, launches[0])
	}
	// The test's own folder holds HOME, and so Codex's default CODEX_HOME,
	// ~/.codex, and every other folder the run uses.
	root := filepath.Dir(p.stub)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == "config.toml" {
			t.Errorf("the attach wrote %s", path)
		}
		return nil
	})
	if _, err := os.Stat(filepath.Join(root, ".codex")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// TestAttachRunsUnderItsAccount: an interactive step on Claude account 2,
// which the project's account order puts first, runs through resume
// --attach's real launcher with account 2's sign-in folder in
// CLAUDE_CONFIG_DIR, after a sign-in check on that account (ADR-008, P9).
func TestAttachRunsUnderItsAccount(t *testing.T) {
	t.Parallel()
	p := interactiveProject(t, "")
	folder := p.onTwoAccounts(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	order := exec.Command(self, "account", "order", "claude", "2", "1") // #nosec G204 -- this test binary, as prodcaptain
	order.Dir, order.Env = p.worktree, p.env
	if out, err := order.CombinedOutput(); err != nil {
		t.Fatalf("account order claude 2 1: %v\n%s", err, out)
	}
	r := interactiveRun(t, p)
	a := p.attach(t, r.ID)
	if a.err != nil {
		t.Fatalf("resume --attach = %v; printed:\n%s", a.err, a.output)
	}
	want(t, settled(t, r), runs.Completed, "", "")
	launches := p.interactiveLaunches(t, "claude")
	if len(launches) != 1 || entryAccount(launches[0]) != folder {
		t.Fatalf("the interactive step ran %d times, with CLAUDE_CONFIG_DIR %q; want once, with account 2's folder %s", len(launches), entryAccount(launches[len(launches)-1]), folder)
	}
	p.wantBillingChecked(t)
}
