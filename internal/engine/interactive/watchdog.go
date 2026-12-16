//go:build darwin || linux

package interactive

import (
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/sys/unix"
)

// RunWatchdog waits for EOF from the runner-only pipe and then cleans up a
// still-matching child. A mismatched start identity is treated as PID reuse
// and is never signaled.
func RunWatchdog(parent io.Reader, metadata ProcessMetadata, grace time.Duration) error {
	if metadata.ChildPID <= 0 || metadata.PGID <= 0 || metadata.StartTime == "" {
		return errors.New("watchdog requires pid, pgid, and start time")
	}
	if grace <= 0 {
		grace = DefaultTerminationGrace
	}
	if _, err := io.Copy(io.Discard, parent); err != nil {
		return fmt.Errorf("watchdog parent pipe: %w", err)
	}
	return CleanupProcess(metadata, grace)
}

// killedGroupWait is how long CleanupProcess waits for a group it sent SIGKILL
// to disappear.
const killedGroupWait = 5 * time.Second

// ErrLeaderGone is returned by CleanupProcess for a process group that still
// has members after its leader exited.
var ErrLeaderGone = errors.New("its leader has exited, so its start time can't be checked, but it still has running processes, which were not signaled")

// CleanupProcess terminates metadata's process group only while pid and start
// identity still match. It is shared by the watchdog and resume cleanup. Once
// the group is signaled, it reports success only when no member of the group
// is left: a member that outlives its leader, or ignores SIGTERM, gets SIGKILL
// at the end of the grace period. A group whose leader exited before that
// can't be identified, so it is never signaled: when it is not gone within the
// grace period, the error is ErrLeaderGone.
func CleanupProcess(metadata ProcessMetadata, grace time.Duration) error {
	if grace <= 0 {
		grace = DefaultTerminationGrace
	}
	if !ProcessIdentityMatches(metadata.ChildPID, metadata.StartTime) {
		// A PID that names another process now was free to be reused, which it
		// is only once the recorded group has no member left.
		if started, err := ReadProcessIdentity(metadata.ChildPID); err == nil && metadata.StartTime != "" && started != metadata.StartTime {
			return nil
		}
		if groupGoneWithin(metadata.PGID, grace) {
			return nil
		}
		return fmt.Errorf("process group %d: %w; check it with pgrep -lg %d, then end it with kill -KILL -- -%d",
			metadata.PGID, ErrLeaderGone, metadata.PGID, metadata.PGID)
	}
	if err := unix.Kill(-metadata.PGID, unix.SIGTERM); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("terminate stale child process group: %w", err)
	}
	if groupGoneWithin(metadata.PGID, grace) {
		return nil
	}
	if err := unix.Kill(-metadata.PGID, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("kill stale child process group: %w", err)
	}
	if !groupGoneWithin(metadata.PGID, killedGroupWait) {
		return fmt.Errorf("stale child process group %d is still running after SIGKILL", metadata.PGID)
	}
	return nil
}

// groupGoneWithin waits up to wait for no process of group pgid to be left.
func groupGoneWithin(pgid int, wait time.Duration) bool {
	for deadline := time.Now().Add(wait); ; time.Sleep(25 * time.Millisecond) {
		if errors.Is(unix.Kill(-pgid, 0), unix.ESRCH) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}
