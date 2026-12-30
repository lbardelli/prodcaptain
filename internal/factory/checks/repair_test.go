package checks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tempCheck fails with the words of a refused temp folder until the repair
// of the temp folder gives it its environment, and logs each attempt.
func tempCheck(log string) string {
	return "echo run >> '" + log + "'; if [ -n \"$JAVA_TOOL_OPTIONS\" ]; then exit 0; fi; " +
		"echo 'Could not create temporary directory /var/folders/x: Operation not permitted'; exit 1"
}

func mustRequirements(t *testing.T, home string) []Requirement {
	t.Helper()
	reqs, err := ReadRequirements(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	return reqs
}

func attempts(t *testing.T, log string) int {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "run")
}

// A setup failure is repaired and the check runs again; the repair is saved,
// so the next run starts with it; when the versions it depended on change, it
// is tried again before it is trusted (#355).
func TestSetupFailureIsRepairedAndRemembered(t *testing.T) {
	t.Parallel()
	f, _ := prepareFixture(t, true)
	log := filepath.Join(f.userHome, "attempts.log")
	writeProfile(t, f.home, f.in.ProjectRoot, check("build", tempCheck(log), true, ""))
	ctx := context.Background()

	res, err := f.r.Run(ctx, f.in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Captures["failed"] != "0" || attempts(t, log) != 2 {
		t.Fatalf("first run: failed=%s attempts=%d; want the check repaired and passed on its second attempt", res.Captures["failed"], attempts(t, log))
	}
	if _, ok := readSaved(f.home, "demo")["temp-folder"]; !ok {
		t.Fatalf("saved repairs = %+v; want temp-folder", readSaved(f.home, "demo"))
	}

	if res, err = f.r.Run(ctx, f.in); err != nil || res.Captures["failed"] != "0" || attempts(t, log) != 3 {
		t.Fatalf("second run: %v, failed=%s attempts=%d; want one attempt, started with the saved repair", err, res.Captures["failed"], attempts(t, log))
	}

	// The versions the repair depended on changed: it is tried again.
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".nvmrc"), "22\n")
	if res, err = f.r.Run(ctx, f.in); err != nil || res.Captures["failed"] != "0" || attempts(t, log) != 5 {
		t.Fatalf("third run: %v, failed=%s attempts=%d; want the repair tried again (two attempts)", err, res.Captures["failed"], attempts(t, log))
	}
}

// The words of a refused temp folder, as real tools print them.
func TestTempRefused(t *testing.T) {
	t.Parallel()
	for output, want := range map[string]bool{
		// Gradle 8.14, where File.createTempFile is refused.
		"> java.io.IOException: Operation not permitted":                        true,
		"mktemp: mkstemp failed on /var/folders/x/T/a: Operation not permitted": true,
		"java.io.IOException: Stream closed":                                    false,
		"open /Users/someone/file: operation not permitted":                     false,
	} {
		if got := tempRefused(output); got != want {
			t.Errorf("tempRefused(%q) = %v; want %v", output, got, want)
		}
	}
}

// A repair never changes a check's command: when only a new command would
// work, the run records a proposal, and the failure goes to the coding agent.
func TestRepairProposesACommandChange(t *testing.T) {
	t.Parallel()
	f, _ := prepareFixture(t, true)
	cmd := "echo 'mkdir: /tmp/out: Operation not permitted'; exit 1 # writes /tmp"
	writeProfile(t, f.home, f.in.ProjectRoot, check("build", cmd, true, ""))
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	got := res.Output.(RunOutput).Checks[1]
	if got.Status != StatusFail || got.Class != ClassCode {
		t.Errorf("the check = %+v; want FAIL as code: nothing in the environment could be repaired", got)
	}
	props, err := ReadProposals(f.home, "demo")
	if err != nil || len(props) != 1 || props[0].Check != "build" || !strings.Contains(props[0].Text, "$TMPDIR") {
		t.Errorf("proposals = %+v, %v; want one for build naming $TMPDIR", props, err)
	}
	for _, q := range mustRequirements(t, f.home) {
		if strings.Contains(q.Text, "$TMPDIR") {
			t.Errorf("requirement %+v; a proposal is not an outstanding requirement", q)
		}
	}
}

// A fresh check environment empties the check home, and a check that then
// passes counts as repaired; a stale CMake cache of another folder is removed.
func TestBuiltInRepairs(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "cache"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := emptyCheckHome(repairEnv{checkHome: home})
	if err != nil || !got.changed {
		t.Fatalf("emptyCheckHome = %+v, %v; want changed", got, err)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("check home holds %d entries; want none", len(entries))
	}

	wt := t.TempDir()
	build := filepath.Join(wt, "build")
	writeFile(t, filepath.Join(build, "CMakeCache.txt"), "CMAKE_HOME_DIRECTORY:INTERNAL=/elsewhere\n")
	writeFile(t, filepath.Join(build, "CMakeFiles", "x"), "x")
	e := repairEnv{worktree: wt, ignored: func(rel string) bool { return strings.HasPrefix(rel, "build") }}
	if got, err := removeStaleCMakeCaches(e); err != nil || !got.changed {
		t.Fatalf("removeStaleCMakeCaches = %+v, %v; want changed", got, err)
	}
	if _, err := os.Stat(filepath.Join(build, "CMakeCache.txt")); err == nil {
		t.Errorf("the stale cache is still there")
	}
	// A cache of this folder, or one git doesn't ignore, stays.
	writeFile(t, filepath.Join(build, "CMakeCache.txt"), "CMAKE_HOME_DIRECTORY:INTERNAL="+wt+"\n")
	if got, _ := removeStaleCMakeCaches(e); got.changed {
		t.Errorf("a cache made for this folder was removed")
	}
	writeFile(t, filepath.Join(build, "CMakeCache.txt"), "CMAKE_HOME_DIRECTORY:INTERNAL=/elsewhere\n")
	if got, _ := removeStaleCMakeCaches(repairEnv{worktree: wt, ignored: func(string) bool { return false }}); got.changed {
		t.Errorf("a cache git doesn't ignore was removed")
	}
}
