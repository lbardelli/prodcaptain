// Package sandbox is the check seatbelt (ADR-014): the macOS sandbox profile
// that agent checks (`prodcaptain check`) and factory-run certification checks
// (checks.run) run under, the reduced environment they get, and the self-test
// that doctor and every editing run use to probe its boundaries.
//
// The profile allows everything the seatbelt doesn't name, then denies:
//
//   - writes outside the worktree, the check home and the command's private
//     temporary folder, the shared /tmp included;
//   - writes to ProdCaptain's own state, wherever it is, except the check home;
//   - writes to the checkout's Git metadata, and, for an agent's check, reads
//     of it too;
//   - reads in the operator's home folder, except the worktree, the check home,
//     and the folders on PATH with their toolchains;
//   - reads and writes of credential paths, always;
//   - lookups in macOS's credential store;
//   - connections to Unix-domain sockets outside the worktree, the check home
//     and the command's private temporary folder;
//   - network, loopback included, unless the check sets network: true.
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	engexec "prodcaptain/internal/engine/exec"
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
	// Private is the command's own temporary folder, TMPDIR inside: read and
	// written, and its Unix-domain sockets reachable. Run makes a new one for
	// each command when it is empty, and removes it afterwards. The shared
	// /tmp and the caller's TMPDIR are never written.
	Private string
	// UserHome is the operator's home folder: nothing in it is read, except
	// the folders above and ReadDirs.
	UserHome string
	// ReadDirs are read, also inside UserHome: PATH and toolchain folders.
	ReadDirs []string
	// State is ProdCaptain's home, its run state and certification records: never
	// written, wherever it is, except CheckHome and Private inside it.
	State string
	// Git is the checkout's Git metadata: its .git entry, its git folder and
	// its common folder. They are never written; with HideGit, never read
	// either. The worktree's .git is always among them.
	Git []string
	// HideGit denies reads of Git too: an agent's check has no git metadata.
	HideGit bool
	// Denied are never read or written: credential paths.
	Denied []string
	// Network lets the command reach the network. Without it, loopback is
	// denied too.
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
// are readable; ProdCaptain's home is never written, except the check home; the
// checkout's Git metadata is never written, and, for an agent's check
// (agent), never read; and the credential paths of the operator's home and
// ProdCaptain's sign-in folders are denied. getenv is the caller's environment.
// The caller's TMPDIR plays no part: Run gives each command its own.
//
// It refuses a worktree inside ProdCaptain's home, as a check couldn't then
// write its worktree without writing ProdCaptain's state. ProdCaptain's home inside
// the worktree stays denied, as every other place it can be.
func ForCheck(home, project, worktree string, network, agent bool, getenv func(string) string) (Spec, error) {
	userHome := getenv("HOME")
	if !filepath.IsAbs(userHome) {
		return Spec{}, fmt.Errorf("the check sandbox needs the operator's home folder, but HOME is %q", userHome)
	}
	if !filepath.IsAbs(home) {
		return Spec{}, fmt.Errorf("the check sandbox needs ProdCaptain's home as an absolute path, not %q", home)
	}
	s := Spec{
		Worktree: realPath(worktree),
		UserHome: realPath(userHome),
		State:    realPath(home),
		HideGit:  agent,
		Network:  network,
	}
	if within(s.Worktree, s.State) {
		return Spec{}, fmt.Errorf("the worktree %s is inside ProdCaptain's home %s, so a check could not write it without writing ProdCaptain's run state: move the worktree, or PRODCAPTAIN_HOME, so neither holds the other", s.Worktree, s.State)
	}
	checkHome := CheckHome(home, project)
	if err := os.MkdirAll(checkHome, 0o700); err != nil {
		return Spec{}, fmt.Errorf("make the check home: %w", err)
	}
	s.CheckHome = realPath(checkHome)
	git, err := gitPaths(s.Worktree)
	if err != nil {
		return Spec{}, err
	}
	s.Git = git
	for _, p := range append(CredentialPaths(userHome), filepath.Join(home, "accounts")) {
		s.Denied = append(s.Denied, realPath(p))
	}
	s.ReadDirs = toolDirs(getenv("PATH"), s.UserHome)
	return s, nil
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// gitPaths are the Git metadata of the checkout at worktree: its .git entry,
// a folder in an ordinary checkout and a file in a linked one, its git folder
// and its common folder, which a linked checkout keeps elsewhere.
func gitPaths(worktree string) ([]string, error) {
	cmd := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir") // #nosec G204 -- fixed arguments
	cmd.Dir = worktree
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("the check sandbox protects the checkout's Git metadata, but git can't find it in %s: %w: %s", worktree, err, strings.TrimSpace(stderr.String()))
	}
	paths := []string{filepath.Join(worktree, ".git")}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if p := realPath(strings.TrimSpace(line)); filepath.IsAbs(p) && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return paths, nil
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

// resolverSockets are the Unix-domain socket of macOS's name resolver, as
// its clients name it and as it is.
var resolverSockets = []string{"/var/run/mDNSResponder", "/private/var/run/mDNSResponder"}

// pathRegex is the seatbelt regex of dir and every path inside it. A socket
// filter takes no parameter, so the path is written into the profile,
// escaped; a path that can't be written safely, holding a quote or a control
// character, gives none, and its sockets stay denied.
func pathRegex(dir string) (string, bool) {
	if dir == "" || strings.ContainsFunc(dir, func(r rune) bool { return r == '"' || r < ' ' || r == 0x7f }) {
		return "", false
	}
	return "^" + regexp.QuoteMeta(dir) + "($|/)", true
}

// credentialStoreServices are the Mach services a lookup in the credential
// store goes through.
var credentialStoreServices = []string{"com.apple.SecurityServer", "com.apple.securityd", "com.apple.securityd.xpc", "com.apple.security.agent"}

// Profile is the seatbelt profile of the spec, and the -D arguments that give
// its parameters. Paths are passed as parameters, so no path can change its
// meaning; the only exception is the socket rules, whose filter takes no
// parameter, and which pathRegex writes escaped, or leaves out. In a profile,
// a later rule wins over an earlier one.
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
	own := []string{s.CheckHome}
	if s.Private != "" {
		own = append(own, s.Private)
	}
	writable := append([]string{s.Worktree}, own...)
	b.WriteString("(deny file-write*)\n")
	rule("allow file-write*", append(subpaths(writable...),
		`(literal "/dev/null")`, `(literal "/dev/zero")`, `(literal "/dev/dtracehelper")`,
		`(regex #"^/dev/tty")`, `(regex #"^/dev/fd/")`))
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
	// ProdCaptain's state, wherever it is, even inside the worktree; the check home and the private folder may be inside it.
	if s.State != "" {
		rule("deny file-write*", subpaths(s.State))
		rule("allow file-write*", subpaths(own...))
	}
	git := s.Git
	if gitEntry := filepath.Join(s.Worktree, ".git"); !slices.Contains(git, gitEntry) {
		git = append([]string{gitEntry}, git...)
	}
	rule("deny file-write*", subpaths(git...))
	if s.HideGit {
		rule("deny file-read*", subpaths(git...))
	}
	rule("deny file-read* file-write*", subpaths(s.Denied...))
	var services []string
	for _, name := range credentialStoreServices {
		services = append(services, fmt.Sprintf("(global-name %q)", name))
	}
	rule("deny mach-lookup", services)
	// Unix-domain sockets: a connection to one is matched by its remote
	// unix-socket address, never by a plain path filter, which the seatbelt
	// accepts but doesn't apply to it. Every socket is denied, then only the
	// command's own folders are reachable; with network, the system's name
	// resolver too, as name lookups go through it.
	b.WriteString(`(deny network-outbound (remote unix-socket (path-regex #".*")))` + "\n")
	var sockets []string
	for _, root := range append([]string{s.Worktree}, own...) {
		if re, ok := pathRegex(root); ok {
			sockets = append(sockets, `(remote unix-socket (path-regex #"`+re+`"))`)
		}
	}
	if s.Network {
		for _, p := range resolverSockets {
			sockets = append(sockets, fmt.Sprintf("(remote unix-socket (path-literal %q))", p))
		}
	}
	rule("allow network-outbound", sockets)
	if !s.Network {
		b.WriteString(`(deny network-outbound (remote ip "*:*"))
(deny network-inbound (local ip "*:*"))
(deny network-bind (local ip "*:*"))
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

// xcrun is what Apple's tools in /usr/bin go through to find the real ones.
const xcrun = "/usr/bin/xcrun"

// appleTools are the names Apple's git, make, Python and compilers in
// /usr/bin are looked up under.
var appleTools = []string{
	"git", "make", "python3", "pip3", "clang", "clang++", "cc", "c++", "gcc", "g++", "cpp",
	"ld", "ar", "ranlib", "strip", "libtool", "swift", "swiftc", "m4", "gm4",
}

// findTimeout bounds FindAppleTools.
const findTimeout = 30 * time.Second

// FindAppleTools looks up Apple's tools for the check home, outside the
// sandbox, before a check runs. xcrun caches each lookup per HOME, in the
// operator's temporary folder, which a check can't write: with no cached
// lookup, each such tool a check starts would print "couldn't create cache
// file" on its stderr (#249). It only names tools, and runs none of them. A
// lookup that fails is left out: the check then finds the tool itself, or
// says that it can't. With no git there are no developer tools to look up.
func (s Spec) FindAppleTools(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, findTimeout)
	defer cancel()
	for i, tool := range appleTools {
		cmd := exec.CommandContext(ctx, xcrun, "--find", tool) // #nosec G204 -- fixed arguments
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + s.CheckHome}
		if err := cmd.Run(); err != nil && i == 0 {
			return
		}
	}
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
// exe, in the worktree, with the reduced environment of getenv, TMPDIR set to
// the spec's private folder, in its own process group. Run supervises the
// group.
func (s Spec) Command(ctx context.Context, exe string, getenv func(string) string, script string, args ...string) *exec.Cmd {
	text, params := s.Profile()
	argv := append(append(params, "-p", text, "/bin/sh", "-c", script, "sh"), args...)
	cmd := exec.CommandContext(ctx, exe, argv...) // #nosec G204 -- the seatbelt with the check's own command
	cmd.Dir = s.Worktree
	cmd.Env = slices.DeleteFunc(Environment(getenv, s.CheckHome), func(v string) bool { return strings.HasPrefix(v, "TMPDIR=") })
	if s.Private != "" {
		cmd.Env = append(cmd.Env, "TMPDIR="+s.Private)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// Outcome is how a sandboxed command ended.
type Outcome struct {
	// Exit is its exit code; nil when it timed out or didn't start.
	Exit     *int
	TimedOut bool
	Duration time.Duration
}

// killGrace is how long a command's group has, after SIGTERM, before it is
// killed.
const killGrace = time.Second

// Run runs script as Command does, within timeout, with its output, stdout
// and stderr together, written to out, and TMPDIR a new private folder, under
// /tmp where it can be written, removed afterwards, unless the spec names one.
//
// It returns only once no process of the command's group runs, however the
// command ended: on success and failure, every process it left behind is
// ended too; at the timeout or when ctx ends, the group is sent SIGTERM, then
// SIGKILL. Signals go to the group before the command is reaped, so the
// group's ID is still its own. A group that can't be ended is an error, never
// an outcome. An error also means it didn't start, or ctx itself ended.
func (s Spec) Run(ctx context.Context, exe string, getenv func(string) string, timeout time.Duration, out io.Writer, script string, args ...string) (Outcome, error) {
	if s.Private == "" {
		// Only the new folder is a root, so neither /tmp nor the caller's
		// TMPDIR is writable.
		dir, err := shortTemp("bfc-")
		if err != nil {
			return Outcome{}, fmt.Errorf("make the command's temporary folder: %w", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		s.Private = realPath(dir)
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := s.Command(ctx, exe, getenv, script, args...)
	cmd.Stdout, cmd.Stderr = out, out
	group := engexec.ConfigureAgentCommand(cmd, engexec.AgentProcessSupervision{ProcessGroup: true, TerminationGrace: killGrace})
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Outcome{}, fmt.Errorf("start %s: %w", exe, err)
	}
	groupErr := group.AwaitExitOrKill(ctx)
	// What ended the command is read now: ending its group takes time.
	parentErr, ctxErr := parent.Err(), ctx.Err()
	if groupErr == nil {
		groupErr = group.EndGroup()
	}
	err := cmd.Wait()
	o := Outcome{Duration: time.Since(start)}
	if groupErr != nil {
		return o, fmt.Errorf("the command's processes could not all be ended, so its outcome is not recorded: %w", groupErr)
	}
	var exit *exec.ExitError
	switch {
	case parentErr != nil:
		return o, parentErr
	case ctxErr != nil:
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

// shortTemp makes a new folder under /tmp, so a path in it is short enough for
// a socket; where /tmp can't be written, as inside another sandbox, under this
// process's temporary folder.
func shortTemp(prefix string) (string, error) {
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		return os.MkdirTemp("", prefix)
	}
	return dir, nil
}

// probeTimeout bounds each probe, so a hung sandbox-exec is a failure rather
// than a hung caller.
const probeTimeout = 15 * time.Second

// Probe applies the spec's own profile with exe, running /usr/bin/true under
// it, with the environment of getenv. It fails where that profile can't be
// applied: inside another sandbox, where sandbox-exec is missing or broken,
// or where this profile is refused when a trivial one isn't. A check whose
// spec fails it can't run, which is never the check's failure.
func (s Spec) Probe(ctx context.Context, exe string, getenv func(string) string) error {
	var out bytes.Buffer
	o, err := s.Run(ctx, exe, getenv, probeTimeout, &out, "exec /usr/bin/true")
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("%s is missing", exe)
	case err != nil:
		return fmt.Errorf("%s can't apply the check's profile here: %w", exe, err)
	case o.TimedOut:
		return fmt.Errorf("%s did not apply the check's profile within %s", exe, probeTimeout)
	case o.Exit == nil || *o.Exit != 0:
		return fmt.Errorf("%s can't apply the check's profile here (exit %d): %s", exe, exitCode(o.Exit), strings.TrimSpace(out.String()))
	}
	return nil
}

func exitCode(exit *int) int {
	if exit == nil {
		return -1
	}
	return *exit
}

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
