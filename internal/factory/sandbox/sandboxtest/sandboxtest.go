// Package sandboxtest is for tests that run sandbox-exec themselves. The
// seatbelt can't nest, so inside a sandbox, such as a check's, they can't
// run: each first probes it with a trivial profile, and skips when the probe
// fails (ADR-014, Nesting). PRODCAPTAIN_IN_SANDBOX alone isn't enough, as an
// earlier factory's sandbox doesn't set it. The release tool runs the full
// set unsandboxed, so none is skipped there.
package sandboxtest

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"prodcaptain/internal/factory/sandbox"
)

// Require skips t unless sandbox-exec can apply a profile here.
func Require(t testing.TB) {
	t.Helper()
	RequireWith(t, sandbox.Exec)
}

// RequireWith is Require with exe as sandbox-exec. It reports whether t
// may go on.
func RequireWith(t testing.TB, exe string) bool {
	t.Helper()
	if err := sandbox.Probe(context.Background(), exe); err != nil {
		t.Skipf("skipped: the seatbelt can't be applied here, as it can't nest inside another sandbox (%v)", err)
		return false
	}
	return true
}

// SocketRoot is the folder a test's check service keeps its sockets in: the
// temporary folder, the only one where a check's sandbox lets a test bind a
// socket, or /tmp, as in a real run, when a socket's path there would exceed
// macOS's limit of 103 bytes. A sandbox's own temporary folder is short enough;
// a Mac's default one, resolved, is not.
func SocketRoot() string {
	dir := os.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return dir
	}
	name := "0123456789abcdef01234567.check.sock"
	if len(filepath.Join(resolved, "prodcaptain-"+strconv.Itoa(os.Getuid()), name)) > 103 {
		return "/tmp"
	}
	return dir
}
