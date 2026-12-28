// Package lima runs a project's runtime (ADR-024): one dedicated Lima VM per
// project, prodcaptain-<project>, under LIMA_HOME=<ProdCaptain home>/lima, with
// a rootless Docker Engine inside it. The operator's own Lima instances and
// Docker Desktop are never touched.
//
// A run starts the VM when a check, task or exec command first needs it
// (Session.Ensure), probes its isolation, sends it the worktree's files
// without git metadata before each command, and stops it, with every service
// it started, when its driver exits (Cleanup). The run's runtime.json records
// what it started, so a crashed driver's leftovers are stopped by the next
// command that settles the run.
package lima

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/agentcli"
)

// EnvLimactl names the limactl to run in place of the one on PATH: a test's
// recording stub.
const EnvLimactl = "PRODCAPTAIN_LIMACTL"

// InstallFix is the next action for a missing or old Lima.
const InstallFix = "brew install lima (or brew upgrade lima), then run prodcaptain doctor"

// The guest's user that runs checks, tasks, exec commands and the containers,
// with no sudo, on a rootless Docker Engine (research note, The VM).
const (
	runnerUser = "runner"
	runnerUID  = 2000
)

// HostAddress is the Mac as the guest reaches it, through Lima's user-mode
// network. The guest's firewall refuses it.
const HostAddress = "192.168.5.2"

// ErrNotFound is a limactl that isn't installed.
var ErrNotFound = errors.New("limactl not found")

// InstanceName is the VM of the project: prodcaptain-<project>.
func InstanceName(project string) string { return "prodcaptain-" + project }

// VM is one project's Lima instance, and the limactl that runs it.
type VM struct {
	// Limactl is the absolute path of the limactl that runs the VM.
	Limactl string
	// Home is the LIMA_HOME of every ProdCaptain VM: <ProdCaptain home>/lima.
	Home string
	// Name is the instance's name, InstanceName(project).
	Name string
	// Tmp is where the VM's settings file is written before it is created.
	Tmp string
	// Env is the environment limactl runs with; LIMA_HOME is set on it.
	Env []string
	// SSH is the ssh that forwards a service's port to the Mac: EnvSSH's
	// stub, else /usr/bin/ssh.
	SSH string
}

// New is the VM of project, for ProdCaptain's home prodcaptainHome, run by
// the limactl getenv finds: EnvLimactl, else limactl on PATH. A limactl that
// isn't found is ErrNotFound.
func New(prodcaptainHome, project string, getenv func(string) string) (VM, error) {
	path, err := Find(getenv)
	if err != nil {
		return VM{}, err
	}
	env := make([]string, 0, 4)
	for _, key := range []string{"PATH", "HOME", "TMPDIR"} {
		if v := getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	ssh := getenv(EnvSSH)
	if ssh == "" {
		ssh = defaultSSH
	}
	return VM{Limactl: path, Home: filepath.Join(prodcaptainHome, "lima"), Name: InstanceName(project),
		Tmp: filepath.Join(prodcaptainHome, "tmp"), Env: env, SSH: ssh}, nil
}

// Find is the limactl getenv's environment runs: EnvLimactl, else limactl on
// its PATH.
func Find(getenv func(string) string) (string, error) {
	if p := getenv(EnvLimactl); p != "" {
		return p, nil
	}
	for _, dir := range filepath.SplitList(getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, "limactl")
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w on PATH: a project with a runtime needs Lima %s or later; %s", ErrNotFound, agentcli.MinLimaVersion, InstallFix)
}

// command is limactl with args, under the VM's LIMA_HOME.
func (v VM) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, v.Limactl, args...) // #nosec G204 -- limactl, or the stub EnvLimactl names
	cmd.Env = append(append([]string{}, v.Env...), "LIMA_HOME="+v.Home)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// run runs limactl with args, its output to out, and fails with the end of
// that output.
func (v VM) run(ctx context.Context, out io.Writer, args ...string) error {
	var tail bytes.Buffer
	cmd := v.command(ctx, args...)
	w := io.MultiWriter(out, &tail)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("limactl %s: %w: %s", strings.Join(args, " "), err, lastLine(tail.String()))
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// Version is limactl's version, X.Y.Z.
func (v VM) Version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := v.command(ctx, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("limactl --version: %w: %s", err, lastLine(string(out)))
	}
	m := versionRe.FindString(string(out))
	if m == "" {
		return "", fmt.Errorf("limactl --version gave no version: %s", lastLine(string(out)))
	}
	return m, nil
}

// AtLeast reports whether version, X.Y.Z, is min or later.
func AtLeast(version, min string) bool {
	have, want := versionRe.FindStringSubmatch(version), versionRe.FindStringSubmatch(min)
	if have == nil || want == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		h, _ := strconv.Atoi(have[i])
		w, _ := strconv.Atoi(want[i])
		if h != w {
			return h > w
		}
	}
	return true
}

// CheckVersion refuses a limactl older than agentcli.MinLimaVersion, with
// the fix.
func (v VM) CheckVersion(ctx context.Context) (string, error) {
	version, err := v.Version(ctx)
	if err != nil {
		return "", fmt.Errorf("%w; %s", err, InstallFix)
	}
	if !AtLeast(version, agentcli.MinLimaVersion) {
		return version, fmt.Errorf("the installed Lima %s is older than %s, the oldest a project's runtime runs on; %s", version, agentcli.MinLimaVersion, InstallFix)
	}
	return version, nil
}

// The VM's statuses, as limactl list names them; StatusAbsent is a VM
// that doesn't exist.
const (
	StatusAbsent  = ""
	StatusRunning = "Running"
	StatusStopped = "Stopped"
)

// Status is the VM's status: StatusAbsent, StatusRunning, StatusStopped or
// another that limactl gives, such as Broken.
func (v VM) Status(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var stderr bytes.Buffer
	cmd := v.command(ctx, "list", "--json")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("limactl list --json: %w: %s", err, lastLine(stderr.String()))
	}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		var inst struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		if json.Unmarshal(scanner.Bytes(), &inst) == nil && inst.Name == v.Name {
			if inst.Status == "" {
				return "Unknown", nil
			}
			return inst.Status, nil
		}
	}
	return StatusAbsent, scanner.Err()
}

// create creates and starts the VM from its settings, with the network on,
// as its first start installs Docker Engine.
func (v VM) create(ctx context.Context, settings string, out io.Writer) error {
	if err := os.MkdirAll(v.Tmp, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(v.Tmp, v.Name+"-*.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.WriteString(settings); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(v.Home, 0o700); err != nil {
		return err
	}
	return v.run(ctx, out, "start", "--tty=false", "--name="+v.Name, f.Name())
}

// setNetwork turns the stopped VM's internet on or off, for its next start,
// whose provisioning sets its firewall.
func (v VM) setNetwork(ctx context.Context, on bool, out io.Writer) error {
	value := "off"
	if on {
		value = "on"
	}
	return v.run(ctx, out, "edit", "--tty=false", "--set", `.param.network="`+value+`"`, v.Name)
}

// start starts the stopped VM.
func (v VM) start(ctx context.Context, out io.Writer) error {
	return v.run(ctx, out, "start", "--tty=false", v.Name)
}

// Stop stops the VM, which stops every container and service in it.
func (v VM) Stop(ctx context.Context, out io.Writer) error {
	return v.run(ctx, out, "stop", v.Name)
}

// shellArgs are the arguments of a command run in the guest as runner, with
// the login environment of a user session and the rootless Docker Engine's
// socket, reading its script on standard input: sudo -i quotes its arguments
// again, so a script given as an argument would lose its quotes (research
// note, Commands).
func (v VM) shellArgs() []string {
	uid := strconv.Itoa(runnerUID)
	return []string{"shell", "--workdir", "/", v.Name, "sudo", "-u", runnerUser, "-i", "env",
		"XDG_RUNTIME_DIR=/run/user/" + uid, "DOCKER_HOST=unix:///run/user/" + uid + "/docker.sock", "bash", "-s"}
}

// Shell runs script in the guest as runner, then gives it the rest of stdin
// (nil for none), with its output to out. It returns the script's exit status;
// an error is a guest that couldn't be reached.
func (v VM) Shell(ctx context.Context, script string, stdin io.Reader, out io.Writer) (int, error) {
	return v.shell(ctx, script, stdin, out, out)
}

// shell is Shell with standard output and standard error apart.
func (v VM) shell(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := v.command(ctx, v.shellArgs()...)
	in := io.Reader(strings.NewReader(script))
	if stdin != nil {
		in = io.MultiReader(in, stdin)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, stdout, stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case ctx.Err() != nil:
		return -1, ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode(), nil
	}
	return -1, fmt.Errorf("run a command in the VM %s: %w", v.Name, err)
}

// Root runs args in the guest as Lima's own user, which has sudo: what the
// run sets up there, never a project's command.
func (v VM) Root(ctx context.Context, out io.Writer, args ...string) error {
	return v.run(ctx, out, append([]string{"shell", "--workdir", "/", v.Name}, args...)...)
}

// Quote is s in single quotes, for bash.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
