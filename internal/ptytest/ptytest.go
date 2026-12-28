// Package ptytest opens pseudo-terminals for tests that run a command as a
// terminal runs it.
package ptytest

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"

	"prodcaptain/internal/factory/sandbox/sandboxtest"
)

// Open opens a pseudo-terminal: its controller, which the test reads and
// writes as the operator's keyboard and screen, and its terminal, which the
// command under test gets. The controller is closed when t ends. A check's
// sandbox denies pseudo-terminals, so inside one t is skipped (ADR-014,
// Nesting).
func Open(t testing.TB) (controller, terminal *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.EPERM) {
		sandboxtest.Require(t)
	}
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
	terminal, err = os.OpenFile(string(name[:bytes.IndexByte(name[:], 0)]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return controller, terminal
}
