// Package runs holds the run model around the engine (ADR-002, ADR-003): the
// run folder with its snapshot and pins, the detached driver that executes a
// run under its lock, the status worked out from the lock and state.json, and
// the run commands stop, resume, rerun and abandon.
package runs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	engine "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
)

// DefaultStepTimeout is how long one step's process may run when the run sets
// no timeout.
const DefaultStepTimeout = 30 * time.Minute

// ProcessRunner starts the engine's step processes (change E7). Each process
// gets its own process group and its own timeout. When the process ends, the
// run's context is canceled or the timeout expires, the whole group gets
// SIGTERM, then SIGKILL after the grace period, so no process of the group
// outlives its step.
//
// The driver cancels the context on a shutdown signal
// (engine.ShutdownSignalContext), and passes the same context to the engine
// in runner.Options.
type ProcessRunner struct {
	// Context is the run's context. Agent processes use the one the engine
	// gives them, which is the same. Nil never cancels.
	Context context.Context
	// Timeout limits each step's process. Zero means DefaultStepTimeout.
	Timeout time.Duration
	// AgentTimeout limits each agent's process. Zero means Timeout.
	AgentTimeout time.Duration
	// Stdout and Stderr receive the processes' live output. Nil means the
	// driver's own.
	Stdout, Stderr io.Writer
	// Groups, when set, is told of each process group when its leader has
	// started, and again once cleanup has confirmed that the whole group has
	// ended. The driver records them in the run's state, so a later stop or
	// resume can end the groups a crashed driver left behind. A group whose end
	// cleanup can't confirm stays recorded. When the started group's identity
	// can't be read, or Groups fails to record it, the group is ended and the
	// step fails: a step's process runs only while its group is recorded.
	Groups func(group model.ProcessGroup, running bool) error
}

// endGroup ends a step's process group once its leader has exited, as
// AgentGroupSupervisor.EndGroup does. It is a variable so a test can make the
// group's end unconfirmed.
var endGroup = (*engine.AgentGroupSupervisor).EndGroup

var _ engine.ProcessRunner = (*ProcessRunner)(nil)

// process is one step's process, whatever its kind.
type process struct {
	ctx            context.Context
	args           []string
	stdin          io.Reader
	env            []string
	dir            string
	capture        bool
	supervision    engine.AgentProcessSupervision
	stdout, stderr io.Writer
	started        func()
	timeout        time.Duration
}

// RunAgent runs one agent CLI.
func (r *ProcessRunner) RunAgent(options *engine.AgentProcessOptions) (engine.ProcessResult, error) {
	stdout, closeStdout := wrapWriter(r.out(), options.StdoutWrapper)
	defer closeStdout()
	stderr, closeStderr := wrapWriter(r.err(), options.StderrWrapper)
	defer closeStderr()
	ctx := options.Context
	if ctx == nil {
		ctx = r.Context
	}
	return r.run(&process{
		ctx: ctx, args: options.Args, stdin: options.Stdin, dir: options.Workdir, capture: options.CaptureStdout,
		env:         engine.BuildAgentEnvironment(baseEnvironment(), options.DropEnv, options.Env),
		supervision: options.Supervision, stdout: stdout, stderr: stderr, started: options.NotifyStarted,
		timeout: r.AgentTimeout,
	})
}

// RunShell runs a shell command. Captured output is trimmed.
func (r *ProcessRunner) RunShell(cmd string, captureStdout bool, workdir string) (engine.ProcessResult, error) {
	result, err := r.run(&process{
		ctx: r.Context, args: []string{"sh", "-c", cmd}, dir: workdir, capture: captureStdout,
		env: baseEnvironment(), stdout: r.out(), stderr: r.err(),
	})
	result.Stdout, result.Stderr = strings.TrimSpace(result.Stdout), strings.TrimSpace(result.Stderr)
	return result, err
}

// RunScript runs a workflow's script with stdin as its input.
func (r *ProcessRunner) RunScript(path string, stdin []byte, captureStdout bool, workdir string) (engine.ProcessResult, error) {
	return r.run(&process{
		ctx: r.Context, args: []string{path}, stdin: bytes.NewReader(stdin), dir: workdir, capture: captureStdout,
		env: baseEnvironment(), stdout: r.out(), stderr: r.err(),
	})
}

func (r *ProcessRunner) run(p *process) (result engine.ProcessResult, err error) {
	parent := p.ctx
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return engine.ProcessResult{}, engine.ErrRunInterrupted
	}
	if len(p.args) == 0 {
		return engine.ProcessResult{}, errors.New("no command to run")
	}
	timeout := p.timeout
	if timeout <= 0 {
		timeout = r.Timeout
	}
	if timeout <= 0 {
		timeout = DefaultStepTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	c := exec.CommandContext(ctx, p.args[0], p.args[1:]...) // #nosec G204 -- the engine built this command from the run's workflow
	p.supervision.ProcessGroup = true
	supervisor := engine.ConfigureAgentCommand(c, p.supervision)
	c.Stdin, c.Env = p.stdin, p.env
	if p.dir != "" {
		c.Dir = filepath.Clean(p.dir)
	}
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = p.stdout, p.stderr
	if p.capture {
		c.Stdout, c.Stderr = io.MultiWriter(p.stdout, &stdout), io.MultiWriter(p.stderr, &stderr)
	}

	if err := c.Start(); err != nil {
		if parent.Err() != nil {
			return engine.ProcessResult{}, engine.ErrRunInterrupted
		}
		return engine.ProcessResult{}, err
	}
	pid := c.Process.Pid
	group := model.ProcessGroup{ProcessIdentity: model.ProcessIdentity{PID: pid}, PGID: pid}
	if r.Groups != nil {
		var recordErr error
		if group.StartTime, recordErr = interactive.ReadProcessIdentity(pid); recordErr == nil && group.StartTime == "" {
			recordErr = errors.New("its start time is unknown")
		}
		if recordErr == nil {
			recordErr = r.Groups(group, true)
		}
		if recordErr != nil {
			endErr := endGroup(supervisor)
			_ = c.Wait()
			return engine.ProcessResult{Started: true, ExitCode: -1}, errors.Join(
				fmt.Errorf("record the step's process group %d, so it was ended: %w", pid, recordErr), endErr)
		}
	}
	if p.started != nil {
		p.started()
	}
	groupErr := supervisor.AwaitExit()
	// Read now what ended the process: ending its group takes time, in which
	// the run can be canceled or the timeout can expire.
	parentErr, ctxErr := parent.Err(), ctx.Err()
	if groupErr == nil {
		groupErr = endGroup(supervisor)
	}
	waitErr := c.Wait()
	if r.Groups != nil && groupErr == nil {
		// The group's end is confirmed. A failure to remove it leaves a record
		// of an ended group, which cleanup recognizes by its start time.
		_ = r.Groups(group, false)
	}
	result = engine.ProcessResult{Started: true, ExitCode: -1, Stdout: stdout.String(), Stderr: stderr.String()}

	// Wait returns nil only when the process succeeded on its own: one that
	// exits with 0 after the SIGTERM still returns the context's error.
	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
		result.ExitCode = 0
		return result, groupErr
	case parentErr != nil:
		return result, errors.Join(engine.ErrRunInterrupted, groupErr)
	case ctxErr != nil:
		return result, errors.Join(fmt.Errorf("%s timed out after %s: %w", filepath.Base(p.args[0]), timeout, ctxErr), groupErr)
	case errors.As(waitErr, &exitErr):
		result.ExitCode = exitErr.ExitCode()
		return result, groupErr
	default:
		return result, errors.Join(waitErr, groupErr)
	}
}

func (r *ProcessRunner) out() io.Writer {
	if r.Stdout != nil {
		return r.Stdout
	}
	return os.Stdout
}

func (r *ProcessRunner) err() io.Writer {
	if r.Stderr != nil {
		return r.Stderr
	}
	return os.Stderr
}

// baseEnvironment is the driver's environment with PRODCAPTAIN_EXECUTABLE naming
// this binary, so an agent always calls back the one that runs its step.
func baseEnvironment() []string {
	self, err := os.Executable()
	if err != nil {
		return os.Environ()
	}
	return engine.BuildAgentEnvironment(os.Environ(), nil, []string{"PRODCAPTAIN_EXECUTABLE=" + self})
}

func wrapWriter(w io.Writer, wrap func(io.Writer) io.Writer) (wrapped io.Writer, closeWriter func()) {
	if wrap == nil {
		return w, func() {}
	}
	wrapped = wrap(w)
	return wrapped, func() {
		if closer, ok := wrapped.(io.Closer); ok {
			_ = closer.Close()
		}
	}
}
