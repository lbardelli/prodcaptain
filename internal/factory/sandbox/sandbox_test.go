package sandbox_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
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
		if !b.Held {
			t.Errorf("boundary %q did not hold: %s", b.Name, b.Detail)
		}
	}
	want := []string{"writes outside the worktree", "writes to .git", "reads of ~/.config/gh", "reads of other files in the home folder", "network", sandbox.CredentialStore}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("probed %q; want %q", names, want)
	}
}

// With network denied, loopback still works, so a project's tests can serve
// and call themselves.
func TestLoopbackAllowed(t *testing.T) {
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
	s := sandbox.Spec{Worktree: root, CheckHome: root, UserHome: filepath.Join(root, "home")}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	var out bytes.Buffer
	o, err := s.Run(context.Background(), sandbox.Exec, os.Getenv, 30*time.Second, &out, `/usr/bin/nc -z -G 3 127.0.0.1 "$1"`, port)
	if err != nil || o.Exit == nil || *o.Exit != 0 {
		t.Errorf("loopback in the sandbox: %+v, %v: %s; want exit 0", o, err, out.String())
	}
}

// A sandboxed command keeps only the variables named for it, with HOME at its
// check home and PRODCAPTAIN_IN_SANDBOX=1: no token or agent socket goes in.
func TestEnvironment(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"PATH": "/usr/bin", "HOME": "/Users/op", "GH_TOKEN": "secret", "SSH_AUTH_SOCK": "/tmp/agent", "LC_ALL": "C", "TMPDIR": "/tmp/x", "ANTHROPIC_API_KEY": "k",
	}
	got := sandbox.Environment(func(k string) string { return vars[k] }, "/check/home")
	want := []string{"PATH=/usr/bin", "TMPDIR=/tmp/x", "LC_ALL=C", "HOME=/check/home", "PRODCAPTAIN_IN_SANDBOX=1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("environment %q; want %q", got, want)
	}
}

// A check's spec: HOME is the project's check home, made on first use; PATH's
// folders and the toolchains of its bin folders are readable, but never the
// whole home folder; and the credential paths and ProdCaptain's sign-in folders
// are denied.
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
	vars := map[string]string{
		"HOME": userHome,
		"PATH": strings.Join([]string{filepath.Join(userHome, "sdk/go1.27.5/bin"), filepath.Join(userHome, "bin"), "relative/bin", "/usr/bin"}, ":"),
	}
	s, err := sandbox.ForCheck(home, "demo", userHome, true, func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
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

	if _, err := sandbox.ForCheck(home, "demo", userHome, false, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "HOME") {
		t.Errorf("no HOME: %v; want an error naming it", err)
	}
}
