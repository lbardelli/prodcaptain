//go:build darwin

package exec

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// siginfo is the start of macOS's siginfo_t, with room for the rest of it.
type siginfo struct {
	_, _, code int32
	_          [29]int32
}

// cldDumped is the last si_code of a process that ended: CLD_EXITED,
// CLD_KILLED and CLD_DUMPED are 1 to 3.
const cldDumped = 3

// waitForExit blocks until the child pid has ended, and leaves it unreaped.
func waitForExit(pid int) error {
	const idPID = 1 // P_PID
	for {
		var info siginfo
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, idPID, uintptr(pid), uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0) // #nosec G103 -- x/sys has no waitid for macOS
		switch {
		case errno == syscall.EINTR:
		case errno != 0:
			return fmt.Errorf("wait for process %d to end: %w", pid, errno)
		case info.code <= cldDumped:
			return nil
		default:
			// macOS also reports a child that is only stopped.
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// groupEnded reports whether no process of the group runs any more. macOS
// answers EPERM for a group that holds only unreaped processes, and also for
// one whose processes belong to another user, which do count.
func groupEnded(processGroupID int) bool {
	err := signalProcess(-processGroupID, 0)
	if !errors.Is(err, syscall.EPERM) {
		return errors.Is(err, syscall.ESRCH)
	}
	members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", processGroupID)
	if err != nil {
		return false
	}
	const zombie = 5 // SZOMB
	for i := range members {
		if members[i].Proc.P_stat != zombie {
			return false
		}
	}
	return true
}
