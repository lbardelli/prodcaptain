package app

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// tree lists every entry under root, so a test can tell that a refused
// command wrote nothing there.
func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out = append(out, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// homeRefusal runs commands that write under ProdCaptain's home, and one that
// only reads it, with vars, and checks that each refuses as invalid input
// with every phrase in want, writing nothing under the folders in watch.
// doctor reports the same problem, with the same fix, as its home check.
func homeRefusal(t *testing.T, vars map[string]string, watch []string, want ...string) {
	t.Helper()
	before := map[string][]string{}
	for _, w := range watch {
		before[w] = tree(t, w)
	}
	for _, args := range [][]string{
		{"config", "set", "roles.implementer.effort", "high"},
		{"account", "add", "claude"},
		{"account", "status"},
		{"profile", "show"},
		{"runs"},
	} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", append(args, "--json")...)
		d := decode(t, stdout)
		if code != 1 || d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Fatalf("%v: exit %d, %s; want exit 1 and %s", args, code, stdout, KindInvalidInput)
		}
		for _, w := range want {
			if !strings.Contains(d.Error.Message, w) {
				t.Errorf("%v: message %q; want it to name %q", args, d.Error.Message, w)
			}
		}
	}
	for _, w := range watch {
		if after := tree(t, w); !reflect.DeepEqual(after, before[w]) {
			t.Errorf("refused commands wrote under %s: %v, was %v", w, after, before[w])
		}
	}

	code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "doctor", "--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem {
		t.Fatalf("doctor: exit %d, %s; want exit 1 and %s", code, stdout, KindSetupProblem)
	}
	var rep struct {
		Checks []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			Problems []struct {
				Message string `json:"message"`
				Fix     string `json:"fix"`
			} `json:"problems"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(d.Error.Detail, &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Checks) != 1 || rep.Checks[0].ID != "home" || rep.Checks[0].Status != "problem" || len(rep.Checks[0].Problems) == 0 {
		t.Fatalf("doctor reported %+v; want the home check alone, as a problem", rep.Checks)
	}
	_, refused, _ := invoke(t, "darwin", "arm64", vars, "", "runs", "--json")
	msg := decode(t, refused).Error.Message
	for _, p := range rep.Checks[0].Problems {
		if !strings.Contains(msg, p.Message+": "+p.Fix) {
			t.Errorf("doctor's problem %q with fix %q is not the refusal %q", p.Message, p.Fix, msg)
		}
	}
	for _, w := range watch {
		if after := tree(t, w); !reflect.DeepEqual(after, before[w]) {
			t.Errorf("doctor wrote under %s: %v, was %v", w, after, before[w])
		}
	}
}

// A ProdCaptain home at or under a sign-in folder is refused before any write,
// and doctor reports it (P5).
func TestHomeUnderSignInFolderRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		home  func(user, codex string) string
		codex bool
		want  string
	}{
		{"at ~/.claude", func(u, _ string) string { return filepath.Join(u, ".claude") }, false, "Claude Code's sign-in folder"},
		{"under ~/.claude", func(u, _ string) string { return filepath.Join(u, ".claude", "x") }, false, "Claude Code's sign-in folder"},
		{"under $CODEX_HOME", func(_, c string) string { return filepath.Join(c, "prodcaptain") }, true, "the sign-in folder CODEX_HOME names"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			user, codex := t.TempDir(), t.TempDir()
			home := c.home(user, codex)
			vars := map[string]string{"HOME": user, "PRODCAPTAIN_HOME": home}
			if c.codex {
				vars["CODEX_HOME"] = codex
			}
			homeRefusal(t, vars, []string{user, codex}, "PRODCAPTAIN_HOME", home, c.want, "set PRODCAPTAIN_HOME to a folder outside every sign-in folder")
		})
	}

	// ~/.prodcaptain itself, inside the folder CLAUDE_CONFIG_DIR names.
	user := t.TempDir()
	vars := map[string]string{"HOME": user, "CLAUDE_CONFIG_DIR": user}
	homeRefusal(t, vars, []string{user}, filepath.Join(user, ".prodcaptain"), "from HOME", "the sign-in folder CLAUDE_CONFIG_DIR names", "set CLAUDE_CONFIG_DIR or CODEX_HOME")

	// A home beside the sign-in folders is not refused.
	vars = map[string]string{"HOME": t.TempDir(), "CODEX_HOME": t.TempDir(), "CLAUDE_CONFIG_DIR": t.TempDir()}
	if code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "runs", "--json"); code != 0 {
		t.Fatalf("a home outside every sign-in folder: exit %d, %s; want exit 0", code, stdout)
	}
}

// A folder variable that is set but not absolute is refused before any
// write, and doctor reports it.
func TestRelativeFolderVariableRefused(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"HOME", "PRODCAPTAIN_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Run(v, func(t *testing.T) {
			t.Parallel()
			user := t.TempDir()
			rel := "relative-" + strings.ToLower(v) + "-folder"
			vars := map[string]string{"HOME": user}
			vars[v] = rel
			homeRefusal(t, vars, []string{user}, v, `"`+rel+`"`, "not absolute", "set "+v+" to an absolute path")
			// Nothing was made where the relative value points, from the
			// test's working directory.
			if _, err := os.Lstat(rel); !os.IsNotExist(err) {
				t.Errorf("%s=%s: %s exists in the working directory (%v); want nothing written there", v, rel, rel, err)
			}
		})
	}
}
