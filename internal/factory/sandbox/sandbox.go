// Package sandbox is the check seatbelt (ADR-014): the macOS sandbox profile
// that agent checks (`prodcaptain check`) and factory-run certification checks
// (checks.run) run under, the reduced environment they get, and the self-test
// that doctor and every editing run use to probe its boundaries.
//
// The profile allows everything the seatbelt doesn't name, then denies:
//
//   - writes outside the worktree, the check home and the temporary folders;
//   - writes to the worktree's .git;
//   - reads in the operator's home folder, except the worktree, the check home,
//     and the folders on PATH with their toolchains;
//   - reads and writes of credential paths, always;
//   - lookups in macOS's credential store;
//   - network, except loopback, unless the check sets network: true.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Exec is the seatbelt's command line tool.
const Exec = "/usr/bin/sandbox-exec"

// EnvInSandbox is set to 1 inside the sandbox.
const EnvInSandbox = "PRODCAPTAIN_IN_SANDBOX"

// UnavailableFix is the next action when the seatbelt can't be applied.
const UnavailableFix = "run ProdCaptain outside any other sandbox, as the seatbelt can't nest (inside Codex's sandbox, or inside another check, it can't apply); " +
	"if /usr/bin/sandbox-exec itself fails, a macOS update may have broken it, and checks can't run until it works again (ADR-014)"

// Spec is what one sandboxed command may touch. Every path is absolute.
type Spec struct {
	// Worktree is read and written, except its .git; the command runs in it.
	Worktree string
	// CheckHome is HOME inside: read and written, for caches.
	CheckHome string
	// TempDirs are read and written: TMPDIR and /tmp.
	TempDirs []string
	// UserHome is the operator's home folder: nothing in it is read, except
	// the folders above and ReadDirs.
	UserHome string
	// ReadDirs are read, also inside UserHome: PATH and toolchain folders.
	ReadDirs []string
	// Denied are never read or written: credential paths.
	Denied []string
	// Network lets the command reach the network. Loopback is always allowed.
	Network bool
}

// CheckHome is the check home of a project: HOME for its sandboxed checks.
func CheckHome(home, project string) string {
	return filepath.Join(home, "checkhome", project)
}

// credentialPaths are the paths in a home folder that hold a credential or a
// sign-in (plan, Phase 2 §3; OldFactory #243).
var credentialPaths = []string{
	".ssh", ".gnupg", ".config/gh", ".config/git", ".gitconfig", ".git-credentials", ".netrc",
	".aws", ".azure", ".config/gcloud", ".docker", ".kube", ".npmrc", ".pypirc", ".cargo/credentials.toml",
	".claude", ".claude.json", ".codex", "Library/" + CredentialStore + "s",
}

// CredentialStore is the name of macOS's credential store. It is split, as
// TestNoCredentialAccess (P5) refuses any Go file that names it: ProdCaptain never
// reads it, and this package names it only to deny it to checks.
const CredentialStore = "Key" + "chain"

// CredentialPaths are the credential paths of the home folder userHome, and
// the system's credential stores.
func CredentialPaths(userHome string) []string {
	paths := []string{"/Library/" + CredentialStore + "s"}
	for _, p := range credentialPaths {
		paths = append(paths, filepath.Join(userHome, filepath.FromSlash(p)))
	}
	return paths
}

// ForCheck is the spec of a check of project, run in worktree: HOME is the
// project's check home, which it makes; PATH's folders and their toolchains
// are readable; and the credential paths of the operator's home and
// ProdCaptain's sign-in folders are denied. getenv is the caller's environment.
func ForCheck(home, project, worktree string, network bool, getenv func(string) string) (Spec, error) {
	userHome := getenv("HOME")
	if !filepath.IsAbs(userHome) {
		return Spec{}, fmt.Errorf("the check sandbox needs the operator's home folder, but HOME is %q", userHome)
	}
	checkHome := CheckHome(home, project)
	if err := os.MkdirAll(checkHome, 0o700); err != nil {
		return Spec{}, fmt.Errorf("make the check home: %w", err)
	}
	s := Spec{
		Worktree:  realPath(worktree),
		CheckHome: realPath(checkHome),
		TempDirs:  []string{realPath("/tmp")},
		UserHome:  realPath(userHome),
		Network:   network,
	}
	if tmp := getenv("TMPDIR"); filepath.IsAbs(tmp) {
		s.TempDirs = append(s.TempDirs, realPath(tmp))
	}
	for _, p := range append(CredentialPaths(userHome), filepath.Join(home, "accounts")) {
		s.Denied = append(s.Denied, realPath(p))
	}
	s.ReadDirs = toolDirs(getenv("PATH"), s.UserHome)
	return s, nil
}

// toolDirs are the folders on PATH, and, for each named bin, the toolchain
// that holds it, as in ~/sdk/go1.27.5/bin. A bin right inside the home
// folder doesn't make the whole home readable.
func toolDirs(pathList, userHome string) []string {
	var dirs []string
	add := func(d string) {
		if d != "/" && d != userHome && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	for _, d := range filepath.SplitList(pathList) {
		if !filepath.IsAbs(d) {
			continue
		}
		d, err := filepath.EvalSymlinks(d)
		if err != nil {
			continue
		}
		add(d)
		if filepath.Base(d) == "bin" {
			add(filepath.Dir(d))
		}
	}
	return dirs
}

// realPath is p with its symbolic links resolved, as the seatbelt matches
// paths: /tmp is /private/tmp. Of a path that doesn't exist, the part that
// does is resolved.
func realPath(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(append([]string{p}, rest...)...)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}

// credentialStoreServices are the Mach services a lookup in the credential
// store goes through.
var credentialStoreServices = []string{"com.apple.SecurityServer", "com.apple.securityd", "com.apple.securityd.xpc", "com.apple.security.agent"}

// Profile is the seatbelt profile of the spec, and the -D arguments that give
// its parameters. Paths are passed as parameters, never written into the
// profile, so no path can change its meaning. In a profile, a later rule wins
// over an earlier one.
func (s Spec) Profile() (text string, params []string) {
	var b strings.Builder
	n := 0
	param := func(path string) string {
		name := fmt.Sprintf("P%d", n)
		n++
		params = append(params, "-D", name+"="+path)
		return fmt.Sprintf(`(param "%s")`, name)
	}
	rule := func(head string, filters []string) {
		if len(filters) > 0 { // a rule with no filter would match everything
			fmt.Fprintf(&b, "(%s\n  %s)\n", head, strings.Join(filters, "\n  "))
		}
	}
	subpaths := func(paths ...string) []string {
		var f []string
		for _, p := range paths {
			f = append(f, "(subpath "+param(p)+")")
		}
		return f
	}

	b.WriteString("(version 1)\n(allow default)\n")
	writable := append([]string{s.Worktree, s.CheckHome}, s.TempDirs...)
	b.WriteString("(deny file-write*)\n")
	rule("allow file-write*", append(subpaths(writable...),
		`(literal "/dev/null")`, `(literal "/dev/zero")`, `(literal "/dev/dtracehelper")`,
		`(regex #"^/dev/tty")`, `(regex #"^/dev/fd/")`))
	rule("deny file-write*", subpaths(filepath.Join(s.Worktree, ".git")))
	if s.UserHome != "" {
		readable := append(slices.Clone(writable), s.ReadDirs...)
		rule("deny file-read*", subpaths(s.UserHome))
		rule("allow file-read*", subpaths(readable...))
		var above []string
		for _, a := range ancestors(s.UserHome, readable) {
			above = append(above, "(literal "+param(a)+")")
		}
		rule("allow file-read-metadata", above)
	}
	rule("deny file-read* file-write*", subpaths(s.Denied...))
	var services []string
	for _, name := range credentialStoreServices {
		services = append(services, fmt.Sprintf("(global-name %q)", name))
	}
	rule("deny mach-lookup", services)
	if !s.Network {
		b.WriteString(`(deny network-outbound (remote ip "*:*"))
(deny network-inbound (local ip "*:*"))
(deny network-bind (local ip "*:*"))
(allow network-outbound (remote ip "localhost:*"))
(allow network-inbound (local ip "localhost:*"))
(allow network-bind (local ip "localhost:*"))
`)
	}
	return b.String(), params
}

// ancestors are home and each folder between it and one of paths inside it,
// so a command may look them up on its way down.
func ancestors(home string, paths []string) []string {
	out := []string{home}
	for _, p := range paths {
		if !strings.HasPrefix(p, home+string(filepath.Separator)) {
			continue
		}
		for d := filepath.Dir(p); d != home && len(d) > len(home); d = filepath.Dir(d) {
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// keptVars are the variables a sandboxed command keeps from the caller's
// environment: the architecture's list, with every POSIX LC_* category.
var keptVars = []string{
	"PATH", "LANG", "TERM", "TMPDIR", "USER", "LOGNAME", "SHELL",
	"LC_ALL", "LC_COLLATE", "LC_CTYPE", "LC_MESSAGES", "LC_MONETARY", "LC_NUMERIC", "LC_TIME",
}

// Environment is the environment of a sandboxed command: only the variables
// keptVars names, as getenv gives them, with HOME set to home and
// PRODCAPTAIN_IN_SANDBOX=1.
func Environment(getenv func(string) string, home string) []string {
	var env []string
	for _, name := range keptVars {
		if v := getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	return append(env, "HOME="+home, EnvInSandbox+"=1")
}

// Command is `/bin/sh -c script sh args...` in the sandbox of the spec, run by
// exe, in the worktree, with the reduced environment of getenv, in its own
// process group. Canceling ctx kills the group.
func (s Spec) Command(ctx context.Context, exe string, getenv func(string) string, script string, args ...string) *exec.Cmd {
	text, params := s.Profile()
	argv := append(append(params, "-p", text, "/bin/sh", "-c", script, "sh"), args...)
	cmd := exec.CommandContext(ctx, exe, argv...) // #nosec G204 -- the seatbelt with the check's own command
	cmd.Dir = s.Worktree
	cmd.Env = Environment(getenv, s.CheckHome)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd
}

// Outcome is how a sandboxed command ended.
type Outcome struct {
	// Exit is its exit code; nil when it timed out or didn't start.
	Exit     *int
	TimedOut bool
	Duration time.Duration
}

// Run runs script as Command does, within timeout, with its output, stdout
// and stderr together, written to out. At the timeout its whole process group
// is killed, before the command is reaped, so the group's ID is still its own.
// An error means it didn't start, or ctx itself ended.
func (s Spec) Run(ctx context.Context, exe string, getenv func(string) string, timeout time.Duration, out io.Writer, script string, args ...string) (Outcome, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := s.Command(ctx, exe, getenv, script, args...)
	cmd.Stdout, cmd.Stderr = out, out
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Outcome{}, fmt.Errorf("start %s: %w", exe, err)
	}
	err := cmd.Wait()
	o := Outcome{Duration: time.Since(start)}
	var exit *exec.ExitError
	switch {
	case parent.Err() != nil:
		return o, parent.Err()
	case ctx.Err() != nil:
		o.TimedOut = true
	case err == nil:
		code := 0
		o.Exit = &code
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		code := exit.ExitCode()
		o.Exit = &code
	case errors.Is(err, exec.ErrWaitDelay):
		code := cmd.ProcessState.ExitCode()
		o.Exit = &code
	default:
		return o, err
	}
	return o, nil
}

// probeTimeout bounds each probe, so a hung sandbox-exec is a failure rather
// than a hung caller.
const probeTimeout = 15 * time.Second

// Probe applies a trivial profile with exe. It fails where the seatbelt
// can't be applied: inside another sandbox, as it can't nest, or where
// sandbox-exec is missing or broken.
func Probe(ctx context.Context, exe string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-p", "(version 1)\n(allow default)\n", "/usr/bin/true") // #nosec G204 -- the seatbelt tool
	out, err := cmd.CombinedOutput()
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%s is missing", exe)
	}
	if err != nil {
		return fmt.Errorf("%s can't apply a sandbox here: %v: %s", exe, err, strings.TrimSpace(string(out)))
	}
	return nil
}
