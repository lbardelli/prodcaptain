//go:build darwin || linux

package control

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func controlPlatformError() error { return nil }

// ensurePrivateDir creates path as the user's private folder, or checks the
// one that exists (change E10). The folder is in /tmp, where any user can
// create it first, so one that is a link, belongs to another user or is open
// to others is refused, never repaired.
func ensurePrivateDir(path string, uid int) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a real folder; remove it and try again", path)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int64(stat.Uid) != int64(uid) {
		return fmt.Errorf("%s belongs to another user", path)
	}
	if mode := info.Mode(); mode.Perm() != 0o700 || mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return fmt.Errorf("%s has mode %04o, want 0700; remove it and try again", path, mode.Perm())
	}
	return nil
}
