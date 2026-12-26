package app

import (
	"strings"
	"testing"
)

// A test binary is a source build: acceptance refuses it, in the envelope,
// naming the release build it needs, before it reads a spec or writes
// anything. A missing subcommand, an unknown flag, a flag without its value
// and verify --wait are usage errors.
func TestAcceptanceCommand(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	vars := map[string]string{"PATH": "/usr/bin:/bin", "HOME": home}
	for _, sub := range []string{"run", "verify"} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "acceptance", sub, "--spec", "/nowhere/spec.json", "--json")
		d := decode(t, stdout)
		if code != 1 || d.Error == nil || d.Error.Kind != KindAcceptanceRefused || !strings.Contains(d.Error.Message, "tools/release build") {
			t.Errorf("acceptance %s on a source build: exit %d, %s; want %s naming the release build", sub, code, stdout, KindAcceptanceRefused)
		}
	}
	for _, args := range [][]string{
		{"acceptance"},
		{"acceptance", "check"},
		{"acceptance", "run", "--force"},
		{"acceptance", "run", "--spec"},
		{"acceptance", "verify", "--wait"},
	} {
		if code, _, stderr := invoke(t, "darwin", "arm64", vars, "", args...); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
			t.Errorf("%v: exit %d, %q; want %s", args, code, stderr, KindInvalidInput)
		}
	}
}
