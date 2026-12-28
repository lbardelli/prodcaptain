package devices

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"golang.org/x/sys/unix"
)

// endCompanions ends every idb_companion of the simulator udid. idb starts
// one for a simulator when it first reaches it, and leaves it running: once
// that simulator shuts down, the companion's connections are dead, and idb
// would still send the next boot's taps through it. `idb disconnect` makes idb
// forget it, so that it starts another, but leaves the process. The simulator
// is the run's, so its companions are too.
func endCompanions(ctx context.Context, idb, udid string, out io.Writer) {
	if idb != "" {
		if got, err := output(ctx, idb, "disconnect", udid); err != nil {
			fmt.Fprintf(out, "prodcaptain: idb did not forget the simulator's idb_companion: %v: %s\n", err, tail(got))
		}
	}
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		fmt.Fprintf(out, "prodcaptain: could not look for the simulator's idb_companion: %v\n", err)
		return
	}
	for _, p := range procs {
		pid := int(p.Proc.P_pid)
		if raw, err := unix.SysctlRaw("kern.procargs2", pid); err == nil && isCompanion(raw, udid) {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}

// isCompanion reports whether raw, a process's kern.procargs2, is an
// idb_companion of udid: its arguments hold the companion, then --udid udid.
func isCompanion(raw []byte, udid string) bool {
	var args []string
	for _, a := range bytes.Split(raw, []byte{0}) {
		args = append(args, string(a))
	}
	i := slices.IndexFunc(args, func(a string) bool { return filepath.Base(a) == "idb_companion" })
	if i < 0 {
		return false
	}
	j := slices.Index(args[i:], "--udid")
	return j >= 0 && i+j+1 < len(args) && args[i+j+1] == udid
}
