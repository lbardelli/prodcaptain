package app

import (
	"strings"
	"testing"
)

// A test binary is a source build: prodcaptain update refuses it, in the
// envelope, with the source build's way to update as the next action, and a
// second tag or a flag is a usage error.
func TestUpdateCommand(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"PATH": "/usr/bin:/bin"}
	code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "update", "v1.0.0", "--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindUpdateRefused || !strings.Contains(d.Error.Next, "go build") {
		t.Errorf("update on a source build: exit %d, %s; want %s whose next action rebuilds from the checkout", code, stdout, KindUpdateRefused)
	}
	for _, args := range [][]string{{"update", "v1.0.0", "v1.1.0"}, {"update", "--force"}} {
		if code, _, stderr := invoke(t, "darwin", "arm64", vars, "", args...); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
			t.Errorf("%v: exit %d, %q; want %s", args, code, stderr, KindInvalidInput)
		}
	}
}
