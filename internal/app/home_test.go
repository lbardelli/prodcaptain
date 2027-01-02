package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/selection"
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
// doctor reports the same problem, with the same fix, as its home check; it
// reports each check that reads or writes under the home as not run, giving
// that problem, and still runs the others.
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
		{"check", "x"},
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

	var out bytes.Buffer
	code := run([]string{"doctor", "--json"}, &out, io.Discard, env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] },
		// The real seatbelt can't nest where the test runs, as in TestDoctor.
		sandboxSelfTest: func(context.Context) ([]sandbox.Boundary, error) {
			return []sandbox.Boundary{{Name: "network", Held: true}}, nil
		}})
	stdout := out.String()
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem {
		t.Fatalf("doctor: exit %d, %s; want exit 1 and %s", code, stdout, KindSetupProblem)
	}
	var rep struct {
		Checks []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			Summary  string `json:"summary"`
			Problems []struct {
				Message string `json:"message"`
				Fix     string `json:"fix"`
			} `json:"problems"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(d.Error.Detail, &rep); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range rep.Checks {
		ids = append(ids, c.ID)
	}
	if want := doctor.Default.IDs(false); !reflect.DeepEqual(ids, want) {
		t.Fatalf("doctor reported the checks %v; want every check, %v", ids, want)
	}
	home := rep.Checks[slices.Index(ids, "home")]
	if home.Status != "problem" || len(home.Problems) == 0 {
		t.Fatalf("doctor's home check: %+v; want a problem", home)
	}
	// The checks that read or write under ProdCaptain's home, and how doctor
	// reports each one it doesn't run: the newer-release check as the
	// "couldn't check" warning a failed check gives (SEC-2).
	usesHome := map[string]string{"tool.claude": "skipped", "tool.codex": "skipped", "profiles": "skipped",
		"leak_check": "skipped", "cli.newer_release": "warning", "accounts": "skipped",
		"cli.unused": "skipped", "profiles.documents": "skipped", "accounts.signin": "skipped", "runtime": "skipped", "devices": "skipped", "ci.local": "skipped", "models": "skipped"}
	// The other checks run, and find what this machine has: no PATH, so no
	// git, gh or Node, and the sandbox stand-in above.
	ran := map[string]string{"platform": "ok", "tool.git": "problem", "tool.gh": "problem", "tool.node": "warning",
		"gh.auth": "problem", "gh.project": "problem", "sandbox": "ok", "skills": "ok", "api_keys": "ok"}
	// The API-billing variables are this process's own.
	if len(selection.BillingVars(os.Environ())) > 0 {
		ran["api_keys"] = "warning"
	}
	for _, c := range rep.Checks {
		notRun := strings.Contains(c.Summary, "until the home check's problem is fixed: "+home.Summary)
		if status, ok := usesHome[c.ID]; ok && (c.Status != status || !notRun) {
			t.Errorf("doctor's %s check: %s, %q; want %s, not run because of the home problem %q", c.ID, c.Status, c.Summary, status, home.Summary)
		}
		if status, ok := ran[c.ID]; ok && (c.Status != status || notRun) {
			t.Errorf("doctor's %s check: %s, %q; want it run, giving %s, as it doesn't use ProdCaptain's home", c.ID, c.Status, c.Summary, status)
		}
		if _, ok := usesHome[c.ID]; !ok && c.ID != "home" && ran[c.ID] == "" {
			t.Errorf("doctor's %s check is in neither list of this test: add it to usesHome or ran", c.ID)
		}
	}
	if c := rep.Checks[slices.Index(ids, doctor.NewerReleaseCheck)]; !strings.HasPrefix(c.Summary, "couldn't check") {
		t.Errorf("doctor's %s check: %q; want the \"couldn't check\" warning (SEC-2)", c.ID, c.Summary)
	}
	_, refused, _ := invoke(t, "darwin", "arm64", vars, "", "runs", "--json")
	msg := decode(t, refused).Error.Message
	for _, p := range home.Problems {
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
