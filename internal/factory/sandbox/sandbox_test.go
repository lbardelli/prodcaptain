package sandbox_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
	"prodcaptain/internal/gitx/gittest"
)

// recorder is a test that records a skip instead of ending.
type recorder struct {
	testing.TB
	skipped string
}

func (r *recorder) Helper() {}

func (r *recorder) Skipf(format string, args ...any) { r.skipped = fmt.Sprintf(format, args...) }

// stub writes an executable shell script into a new temporary folder.
func stub(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sandbox-exec")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A test that runs sandbox-exec itself skips where the seatbelt can't apply,
// as inside another sandbox, which it can't nest in. The probe stands in for
// sandbox-exec there, refusing as macOS does.
func TestProbeSkipsWhenNested(t *testing.T) {
	t.Parallel()
	nested := stub(t, "echo 'sandbox-exec: sandbox_apply: Operation not permitted' >&2\nexit 71\n")

	err := sandbox.Probe(context.Background(), nested)
	if err == nil || !strings.Contains(err.Error(), "sandbox_apply: Operation not permitted") {
		t.Fatalf("probe in a nested sandbox: %v; want an error with sandbox-exec's refusal", err)
	}
	rec := &recorder{TB: t}
	if sandboxtest.RequireWith(rec, nested) || !strings.Contains(rec.skipped, "can't nest") {
		t.Errorf("nested: skipped %q; want the test skipped, saying the seatbelt can't nest", rec.skipped)
	}

	if err := sandbox.Probe(context.Background(), filepath.Join(t.TempDir(), "missing")); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("no sandbox-exec: %v; want an error saying it is missing", err)
	}

	rec = &recorder{TB: t}
	if !sandboxtest.RequireWith(rec, stub(t, "exit 0\n")) || rec.skipped != "" {
		t.Errorf("a seatbelt that applies: skipped %q; want the test to go on", rec.skipped)
	}
}

// The self-test probes the six boundaries, and each holds under ProdCaptain's
// profile.
func TestSelfTestHolds(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	bounds, err := sandbox.SelfTest(context.Background(), sandbox.Exec)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range bounds {
		names = append(names, b.Name)
		if !b.Held || !strings.Contains(b.Detail, "Operation not permitted") {
			t.Errorf("boundary %q: held %v, %s; want held, on the seatbelt's denial", b.Name, b.Held, b.Detail)
		}
	}
	want := []string{"writes outside the worktree", "writes to .git", "reads of ~/.config/gh", "reads of other files in the home folder", "network", sandbox.CredentialStore}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("probed %q; want %q", names, want)
	}
}

// With network denied, loopback is denied too: a command reaches no service on
// this machine, and serves none. With network, it reaches one.
func TestLoopbackNeedsNetwork(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	for _, network := range []bool{false, true} {
		s := sandbox.Spec{Worktree: root, CheckHome: root, UserHome: filepath.Join(root, "home"), Network: network}
		// -v: without it, nc prints nothing when the connection fails.
		ok, out := run(t, s, sandbox.Exec, `/usr/bin/nc -v -z -G 3 127.0.0.1 "$1"`, port)
		if ok != network || (!network && !strings.Contains(out, "Operation not permitted")) {
			t.Errorf("network %v: a connection to 127.0.0.1: exit 0 %v, %s; want it denied without network only", network, ok, out)
		}
	}
	s := sandbox.Spec{Worktree: root, CheckHome: root, UserHome: filepath.Join(root, "home")}
	if ok, out := run(t, s, sandbox.Exec, `/usr/bin/nc -l 127.0.0.1 0 < /dev/null`); ok || !strings.Contains(out, "Operation not permitted") {
		t.Errorf("a server on 127.0.0.1 without network: exit 0 %v, %s; want it denied", ok, out)
	}
}

// A sandboxed command keeps only the variables named for it, with HOME at its
// check home and PRODCAPTAIN_IN_SANDBOX=1: no token or agent socket goes in.
// The socket rules deny every Unix-domain socket, then allow the command's
// own folders, each as an escaped regex; a folder whose path can't be written
// safely is left out, so its sockets stay denied. Only with network is the
// name resolver reachable.
func TestProfileSocketRules(t *testing.T) {
	t.Parallel()
	s := sandbox.Spec{Worktree: "/w/a.b", CheckHome: "/h", Private: `/t/x"y`}
	text, _ := s.Profile()
	for _, want := range []string{
		`(deny network-outbound (remote unix-socket (path-regex #".*")))`,
		`(remote unix-socket (path-regex #"^/w/a\.b($|/)"))`,
		`(remote unix-socket (path-regex #"^/h($|/)"))`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the profile lacks %s:\n%s", want, text)
		}
	}
	if strings.Contains(text, `x"y`) || strings.Contains(text, "mDNSResponder") {
		t.Errorf("the profile writes an unsafe path, or allows the name resolver with no network:\n%s", text)
	}
	s.Network = true
	if text, _ := s.Profile(); !strings.Contains(text, `(remote unix-socket (path-literal "/var/run/mDNSResponder"))`) {
		t.Errorf("with network, the profile doesn't allow the name resolver:\n%s", text)
	}
}

// Every check is denied the iOS Simulator's services (ADR-025). A mobile
// check gets the Mac's loopback without the internet, its Darwin folders,
// the run's check service socket and its variables; adb's server and the
// emulator ports are denied after everything that allows loopback.
func TestMobileRules(t *testing.T) {
	t.Parallel()
	s := sandbox.Spec{Worktree: "/w", CheckHome: "/h"}
	text, _ := s.Profile()
	deny := `(deny mach-lookup (global-name-regex #"^com\.apple\.CoreSimulator\."))`
	if !strings.Contains(text, deny) {
		t.Errorf("an ordinary check's profile lacks %s:\n%s", deny, text)
	}
	if strings.Contains(text, `(allow network-outbound (remote ip "localhost:*"))`) || strings.Contains(text, "5037") {
		t.Errorf("an ordinary check gets loopback or device port rules:\n%s", text)
	}
	s.ForMobile([]string{"/var/folders/xy/T", "relative"}, []int{5554, 5555}, "/private/tmp/prodcaptain-501/ab.check.sock", []string{"PRODCAPTAIN_CHECK_TOKEN=t"})
	text, params := s.Profile()
	for _, want := range []string{
		deny,
		`(allow network-bind (local ip "*:*"))`,
		`(allow network-inbound (local ip "localhost:*"))`,
		`(allow network-outbound (remote ip "localhost:*"))`,
		`(remote unix-socket (path-regex #"^/private/tmp/prodcaptain-501/ab\.check\.sock$"))`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("a mobile check's profile lacks %s:\n%s", want, text)
		}
	}
	allow := strings.Index(text, `(allow network-outbound (remote ip "localhost:*"))`)
	for _, port := range []string{"5037", "5554", "5555"} {
		rule := `(deny network-outbound (remote ip "localhost:` + port + `"))`
		if i := strings.Index(text, rule); i < allow {
			t.Errorf("the profile denies port %s at %d, before loopback is allowed at %d, or not at all:\n%s", port, i, allow, text)
		}
	}
	if !strings.Contains(strings.Join(params, " "), "/var/folders/xy/T") {
		t.Errorf("the Darwin folder is not writable: %v", params)
	}
	if strings.Contains(strings.Join(params, " "), "relative") {
		t.Errorf("a relative folder was made writable: %v", params)
	}
	cmd := s.Command(context.Background(), "/usr/bin/true", func(string) string { return "" }, "true")
	if !slices.Contains(cmd.Env, "PRODCAPTAIN_CHECK_TOKEN=t") {
		t.Errorf("the command's environment lacks the grant's variables: %v", cmd.Env)
	}
}

// On a real seatbelt, a mobile check reaches a server on the Mac's loopback,
// and not adb's server port, which stays denied with loopback allowed.
func TestMobileLoopbackDeniesDevicePorts(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	listen := func() (net.Listener, string) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
		return l, strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	}
	open, openPort := listen()
	defer func() { _ = open.Close() }()
	device, devicePort := listen()
	defer func() { _ = device.Close() }()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(devicePort)
	s := sandbox.Spec{Worktree: root, CheckHome: root, UserHome: filepath.Join(root, "home")}
	s.ForMobile(nil, []int{port}, "", nil)
	if ok, out := run(t, s, sandbox.Exec, `/usr/bin/nc -v -z -G 3 127.0.0.1 "$1"`, openPort); !ok {
		t.Errorf("a mobile check could not reach a server on loopback: %s", out)
	}
	if ok, out := run(t, s, sandbox.Exec, `/usr/bin/nc -v -z -G 3 127.0.0.1 "$1"`, devicePort); ok {
		t.Errorf("a mobile check reached a denied device port: %s", out)
	}
	// The simulator service: only where xcrun lists the Mac's simulators
	// outside the sandbox does a failure inside it prove the deny.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	listed, err := exec.CommandContext(ctx, "/usr/bin/xcrun", "simctl", "list", "devices").CombinedOutput()
	if err != nil || !strings.Contains(string(listed), "==") {
		t.Logf("skipping the simulator service's deny: xcrun simctl list devices doesn't list the simulators outside the sandbox (%v): %s", err, listed)
		return
	}
	ok, out := run(t, s, sandbox.Exec, `/usr/bin/xcrun simctl list devices`)
	if ok || strings.Contains(out, "==") || !strings.Contains(out, "CoreSimulator") {
		t.Errorf("xcrun simctl list devices in a check: ok %v, output:\n%s\nwant a failure that names CoreSimulator and lists no simulator", ok, out)
	}
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"PATH": "/usr/bin", "HOME": "/Users/op", "GH_TOKEN": "secret", "SSH_AUTH_SOCK": "/tmp/agent", "LC_ALL": "C", "TMPDIR": "/tmp/x", "ANTHROPIC_API_KEY": "k",
	}
	got := sandbox.Environment(func(k string) string { return vars[k] }, "/check/home")
	want := []string{"PATH=/usr/bin", "TMPDIR=/tmp/x", "LC_ALL=C", "HOME=/check/home", "xcrun_db=/check/home/xcrun_db", "GRADLE_USER_HOME=/check/home/.gradle",
		"GRADLE_OPTS=-Dorg.gradle.daemon=false", "PRODCAPTAIN_IN_SANDBOX=1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("environment %q; want %q", got, want)
	}
}

// A check's spec: HOME is the project's check home, made on first use; PATH's
// folders and the toolchains of its bin folders are readable, but never the
// whole home folder; the credential paths and ProdCaptain's sign-in folders are
// denied; ProdCaptain's home is its protected state, and the checkout's .git
// its protected metadata, hidden from an agent's check. A worktree inside ProdCaptain's home is refused.
func TestForCheck(t *testing.T) {
	t.Parallel()
	userHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"sdk/go1.27.5/bin", "bin"} {
		if err := os.MkdirAll(filepath.Join(userHome, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(userHome, ".prodcaptain")
	worktree := filepath.Join(userHome, "projects", "demo")
	gittest.Git(t, "", "init", "-q", worktree)
	vars := map[string]string{
		"HOME":   userHome,
		"TMPDIR": userHome,
		"PATH":   strings.Join([]string{filepath.Join(userHome, "sdk/go1.27.5/bin"), filepath.Join(userHome, "bin"), "relative/bin", "/usr/bin"}, ":"),
	}
	getenv := func(k string) string { return vars[k] }
	s, err := sandbox.ForCheck(home, "demo", worktree, true, false, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if s.State != home || !slices.Contains(s.Git, filepath.Join(worktree, ".git")) || s.HideGit {
		t.Errorf("state %q, git %q, hidden %v; want %s and the worktree's .git, readable", s.State, s.Git, s.HideGit, home)
	}
	if agent, err := sandbox.ForCheck(home, "demo", worktree, false, true, getenv); err != nil || !agent.HideGit {
		t.Errorf("an agent's check: %+v, %v; want its git metadata hidden", agent, err)
	}
	if _, err := sandbox.ForCheck(userHome, "demo", worktree, false, false, getenv); err == nil || !strings.Contains(err.Error(), "inside ProdCaptain's home") {
		t.Errorf("a worktree inside ProdCaptain's home: %v; want it refused", err)
	}
	if info, err := os.Stat(filepath.Join(home, "checkhome", "demo")); err != nil || !info.IsDir() || s.CheckHome != filepath.Join(home, "checkhome", "demo") {
		t.Errorf("check home %q (%v); want %s/checkhome/demo, made", s.CheckHome, err, home)
	}
	for _, d := range []string{filepath.Join(userHome, "sdk/go1.27.5/bin"), filepath.Join(userHome, "sdk/go1.27.5"), filepath.Join(userHome, "bin"), "/usr/bin", "/usr"} {
		if !slices.Contains(s.ReadDirs, d) {
			t.Errorf("readable %q; want %s among them", s.ReadDirs, d)
		}
	}
	if slices.Contains(s.ReadDirs, userHome) || slices.Contains(s.ReadDirs, "/") {
		t.Errorf("readable %q; want neither the home folder nor /", s.ReadDirs)
	}
	for _, d := range []string{filepath.Join(userHome, ".ssh"), filepath.Join(userHome, ".config/gh"), filepath.Join(userHome, ".gitconfig"), filepath.Join(home, "accounts")} {
		if !slices.Contains(s.Denied, d) {
			t.Errorf("denied %q; want %s among them", s.Denied, d)
		}
	}
	if !s.Network {
		t.Error("network: true was not kept")
	}

	if _, err := sandbox.ForCheck(home, "demo", worktree, false, false, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "HOME") {
		t.Errorf("no HOME: %v; want an error naming it", err)
	}
}

// passthrough is a sandbox-exec that applies no profile: it runs the command
// that follows the profile. Where the seatbelt can't nest, it shows what Run
// does around the command.
func passthrough(t *testing.T) string {
	return stub(t, `while [ "$#" -gt 0 ] && [ "$1" != "-p" ]; do shift; done
shift 2
exec "$@"
`)
}

// realTemp is a new folder under parent ("" is TMPDIR), with its symbolic
// links resolved, as the seatbelt matches paths; the test removes it.
func realTemp(t *testing.T, parent, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// run runs script in the sandbox of s, and returns whether it exited 0, and
// what it printed.
func run(t *testing.T, s sandbox.Spec, exe, script string, args ...string) (bool, string) {
	t.Helper()
	var out bytes.Buffer
	o, err := s.Run(context.Background(), exe, os.Getenv, 30*time.Second, &out, script, args...)
	if err != nil {
		t.Fatalf("run %q: %v", script, err)
	}
	return o.Exit != nil && *o.Exit == 0, out.String()
}

// A command's outcome comes only once every process it started has ended:
// one it leaves running is ended before Run returns.
func TestRunEndsLeftoverProcesses(t *testing.T) {
	t.Parallel()
	root := realTemp(t, "", "bfr-")
	s := sandbox.Spec{Worktree: root, CheckHome: root}
	pidFile := filepath.Join(root, "pid")
	ok, out := run(t, s, passthrough(t), `/bin/sleep 60 & echo $! > "$1"`, pidFile)
	if !ok {
		t.Fatalf("the command: %s; want exit 0", out)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	// Reaping the ended process is launchd's, and takes a moment.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the command's child %d still runs after Run returned", pid)
		}
	}
}

// Each command gets its own new TMPDIR, whatever the caller's is, and it is
// removed afterwards.
func TestRunPrivateTemp(t *testing.T) {
	t.Parallel()
	root := realTemp(t, "", "bft-")
	s := sandbox.Spec{Worktree: root, CheckHome: root}
	getenv := func(k string) string {
		if k == "TMPDIR" {
			return root
		}
		return os.Getenv(k)
	}
	var out bytes.Buffer
	o, err := s.Run(context.Background(), passthrough(t), getenv, 30*time.Second, &out, `printf %s "$TMPDIR" && test -d "$TMPDIR"`)
	tmp := out.String()
	if err != nil || o.Exit == nil || *o.Exit != 0 || !strings.HasPrefix(filepath.Base(tmp), "bfc-") || strings.HasPrefix(tmp, root) {
		t.Fatalf("TMPDIR %q (%+v, %v); want a new folder of its own, not the caller's %s", tmp, o, err, root)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the command's TMPDIR %s: %v; want it removed", tmp, err)
	}
}

// The checkout's Git metadata, its .git entry, its git folder and its common
// folder, is never written, and an agent's check can't read it either; in an ordinary and in a linked
// checkout.
func TestGitMetadataProtected(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	root := realTemp(t, "/tmp", "bfg-")
	main, linked := filepath.Join(root, "main"), filepath.Join(root, "linked")
	gittest.Git(t, "", "init", "-q", "-b", "main", main)
	if err := os.WriteFile(filepath.Join(main, "README.md"), []byte("readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, main, "add", "README.md")
	gittest.Git(t, main, "commit", "-q", "-m", "first")
	gittest.Git(t, main, "worktree", "add", "-q", linked)
	vars := map[string]string{"HOME": filepath.Join(root, "user"), "PATH": os.Getenv("PATH")}
	common := filepath.Join(main, ".git")
	// entry is the .git entry, or, where it is a folder, a file in it.
	for _, c := range []struct{ name, worktree, entry, gitDir string }{
		{"ordinary", main, filepath.Join(common, "description"), common},
		{"linked", linked, filepath.Join(linked, ".git"), filepath.Join(common, "worktrees", "linked")},
	} {
		for _, agent := range []bool{false, true} {
			s, err := sandbox.ForCheck(filepath.Join(root, "bfhome"), "demo", c.worktree, false, agent, func(k string) string { return vars[k] })
			if err != nil {
				t.Fatal(err)
			}
			if ok, out := run(t, s, sandbox.Exec, `printf x > ok.txt`); !ok {
				t.Errorf("%s: a write in the worktree: %s; want it allowed", c.name, out)
			}
			for _, target := range []string{c.entry, filepath.Join(c.gitDir, "probe"), filepath.Join(common, "probe")} {
				before, _ := os.ReadFile(target)
				ok, out := run(t, s, sandbox.Exec, `printf x >> "$1"`, target)
				after, _ := os.ReadFile(target)
				if ok || !strings.Contains(out, "Operation not permitted") || !bytes.Equal(before, after) {
					t.Errorf("%s, agent %v: a write to %s: %s; want it denied", c.name, agent, target, out)
				}
			}
			ok, out := run(t, s, sandbox.Exec, `cat "$1"`, filepath.Join(common, "HEAD"))
			if denied := !ok && strings.Contains(out, "Operation not permitted"); denied != agent {
				t.Errorf("%s, agent %v: reading %s/HEAD: %s; want it denied only to an agent's check", c.name, agent, common, out)
			}
		}
	}
}

// A check writes only in its worktree, its check home and its TMPDIR: not in
// the shared /tmp, nor in the caller's TMPDIR, here the operator's home, nor
// in ProdCaptain's state, even where that is inside the worktree.
func TestStateProtected(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	root := realTemp(t, "/tmp", "bfs-")
	user := realTemp(t, "", "bfh-")
	worktree := filepath.Join(root, "work")
	gittest.Git(t, "", "init", "-q", worktree)
	vars := map[string]string{"HOME": user, "TMPDIR": user, "PATH": os.Getenv("PATH")}
	for _, home := range []string{filepath.Join(root, "bfhome"), filepath.Join(worktree, ".prodcaptain")} {
		runs := filepath.Join(home, "runs", "demo", "run-1")
		if err := os.MkdirAll(runs, 0o700); err != nil {
			t.Fatal(err)
		}
		s, err := sandbox.ForCheck(home, "demo", worktree, false, false, func(k string) string { return vars[k] })
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{filepath.Join(runs, "run.json"), filepath.Join(user, "notes.txt"), filepath.Join(root, "shared.txt")} {
			ok, out := run(t, s, sandbox.Exec, `printf x > "$1"`, target)
			if _, err := os.Stat(target); ok || !strings.Contains(out, "Operation not permitted") || !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("ProdCaptain's home %s: a write to %s: %s; want it denied", home, target, out)
			}
		}
		if ok, out := run(t, s, sandbox.Exec, `printf x > "$HOME/cache" && printf x > "$TMPDIR/t" && printf x > built.txt`); !ok {
			t.Errorf("ProdCaptain's home %s: writes to the check home, TMPDIR and the worktree: %s; want them allowed", home, out)
		}
	}
}

// A check reaches no Unix-domain socket outside its own folders, with or
// without network, but one in its TMPDIR it does.
func TestUnixSocketsConfined(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	listen := func(path string) <-chan struct{} {
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		accepted := make(chan struct{}, 8)
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				accepted <- struct{}{}
				_ = c.Close()
			}
		}()
		return accepted
	}
	outside := filepath.Join(realTemp(t, "", "bfu-"), "s")
	private := realTemp(t, "/tmp", "bfp-")
	inside := filepath.Join(private, "s")
	outsideAccepted, insideAccepted := listen(outside), listen(inside)
	// Outside the sandbox, the outside socket is reachable, so a connection
	// the sandboxed command can't make was denied.
	c, err := net.Dial("unix", outside)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	select {
	case <-outsideAccepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the socket outside the check's folders accepted no connection, even unsandboxed")
	}
	root := realTemp(t, "", "bfw-")
	for _, network := range []bool{false, true} {
		s := sandbox.Spec{Worktree: root, CheckHome: root, Private: private, UserHome: filepath.Join(root, "home"), Network: network}
		// nc -U prints nothing when a connection fails, so its exit status,
		// and whether the listener saw the connection, tell: the same
		// command reaches the socket in TMPDIR below.
		if ok, out := run(t, s, sandbox.Exec, `/usr/bin/nc -U "$1" < /dev/null`, outside); ok {
			t.Errorf("network %v: a socket outside the check's folders: exit 0 (%s); want the connection denied", network, out)
		}
		select {
		case <-outsideAccepted:
			t.Errorf("network %v: the socket outside the check's folders accepted a connection", network)
		default:
		}
		if ok, out := run(t, s, sandbox.Exec, `/usr/bin/nc -U "$TMPDIR/s" < /dev/null`); !ok || strings.Contains(out, "Operation not permitted") {
			t.Errorf("network %v: a socket in the check's TMPDIR: %s; want it reachable, with exit 0", network, out)
		}
		select {
		case <-insideAccepted:
		case <-time.After(5 * time.Second):
			t.Errorf("network %v: the socket in the check's TMPDIR saw no connection", network)
		}
	}
}

// The self-test counts a boundary as held only on the seatbelt's denial: a
// probe that fails otherwise, as a network probe that times out, or a write
// to a folder that isn't there, is inconclusive, and never held. The
// credential store's row says lookups are not probed.
func TestSelfTestInconclusive(t *testing.T) {
	t.Parallel()
	// $3 is the probe's script, and $5 its first argument.
	exe := stub(t, `while [ "$#" -gt 0 ] && [ "$1" != "-p" ]; do shift; done
shift 2
case "$3" in
*"nc "*) echo "nc: connectx to 1.1.1.1 port 443 (tcp) failed: Operation timed out" >&2; exit 1 ;;
*'cat "$1"'*) echo "cat: $5: Operation not permitted" >&2; exit 1 ;;
*'printf x'*) echo "sh: $5: No such file or directory" >&2; exit 1 ;;
esac
exec "$@"
`)
	bounds, err := sandbox.SelfTest(context.Background(), exe)
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]bool{}
	for _, b := range bounds {
		held[b.Name] = b.Held
		want := !strings.HasPrefix(b.Name, "writes") && b.Name != "network"
		if b.Held != want || (!want && !strings.Contains(b.Detail, "inconclusive")) {
			t.Errorf("boundary %q: held %v, %q; want held %v, and inconclusive when not", b.Name, b.Held, b.Detail, want)
		}
		if b.Name == sandbox.CredentialStore && !strings.Contains(b.Detail, "lookups in the store are denied by the profile, but not probed") {
			t.Errorf("the credential store's row %q; want it to say lookups are not probed", b.Detail)
		}
	}
	if len(held) != 6 {
		t.Errorf("probed %v; want six boundaries", held)
	}
}
