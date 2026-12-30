package checks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/profile"
)

const ciWithDatabase = `name: ci
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:16
    steps:
      - uses: actions/checkout@v4
      - name: seed
        run: psql -f seed.sql
      - run: go test ./...
`

// J1.7, #349: each check is diagnosed on a separate copy of the code: ready,
// repairable (its repair, tried on the copy, makes it pass), in need of the
// operator, or failing because of the project's code. The worktree, with its
// uncommitted work, is never touched, and the diagnosis is the last known one.
func TestDiagnoseStates(t *testing.T) {
	t.Parallel()
	f := setup(t,
		check("fine", "touch ran.marker; true", true, ""),
		check("broken", "echo 'assertion failed: want 1, got 2'; exit 1", true, ""),
		check("tool", "echo 'sh: frobnicate: command not found'; exit 127", false, ""),
		check("temp", "if [ -n \"$JAVA_TOOL_OPTIONS\" ]; then exit 0; fi; echo 'Could not create temporary directory /var/folders/x: Operation not permitted'; exit 1", true, ""),
		// As a run settles them: a network the sandbox refused the check
		// itself is the operator's, a quoted network error the code's.
		check("refused", "echo 'dial tcp: lookup proxy.golang.org: no such host'; exit 1", true, ""),
		check("quoted", "echo 'want error: no such host, got nil'; exit 1", true, ""),
	)
	f.r.Exe = stub(t, passthrough)
	wt := f.in.ProjectRoot
	writeFile(t, filepath.Join(wt, "wip.txt"), "uncommitted work\n")
	// An earlier diagnosis's output of checks that no longer fail because of
	// the code.
	for _, id := range []string{"fine", "tool"} {
		writeFile(t, outputPath(f.home, "demo", id), "an old failure\n")
	}
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.r.Diagnose(context.Background(), DiagnoseOptions{Home: f.home, Profile: p, Worktree: wt})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range d.Checks {
		got[c.ID] = c.State
		if c.Reason == "" {
			t.Errorf("check %s has no reason", c.ID)
		}
	}
	want := map[string]string{"fine": StateReady, "broken": StateCode, "tool": StateOperator, "temp": StateRepairable,
		"refused": StateOperator, "quoted": StateCode}
	for id, state := range want {
		if got[id] != state {
			t.Errorf("check %s = %q; want %q (all: %v)", id, got[id], state, got)
		}
	}
	kept := map[string]string{"broken": "want 1, got 2", "quoted": "want error: no such host"}
	for _, c := range d.Checks {
		out := outputPath(f.home, "demo", c.ID)
		data, err := os.ReadFile(out)
		if text, ok := kept[c.ID]; ok {
			// What a failing check reported can be read after the diagnosis.
			if err != nil || !strings.Contains(string(data), text) || !strings.Contains(c.Next, out) {
				t.Errorf("%s's output = %q, %v, next %q; want it kept and named", c.ID, data, err, c.Next)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			// Only a code failure's output is kept, never an older one.
			t.Errorf("%s (%s) left output %q, %v; want none", c.ID, c.State, data, err)
		}
		if (c.Next == NetworkHint) != (c.ID == "refused") {
			t.Errorf("%s's next = %q; want the network advice only for the check the sandbox refused", c.ID, c.Next)
		}
		if c.ID == "temp" && c.Repair != "temp-folder" {
			t.Errorf("temp's repair = %q; want temp-folder", c.Repair)
		}
	}
	// Nothing the checks wrote reached the worktree, and its own work stayed.
	if _, err := os.Stat(filepath.Join(wt, "ran.marker")); err == nil {
		t.Error("a check wrote in the worktree: the diagnosis must run on a copy")
	}
	if data, err := os.ReadFile(filepath.Join(wt, "wip.txt")); err != nil || string(data) != "uncommitted work\n" {
		t.Errorf("uncommitted file = %q, %v; want it untouched", data, err)
	}
	// Diagnosing saved no repair and left no copy behind.
	if len(readSaved(f.home, "demo")) != 0 {
		t.Errorf("saved repairs = %+v; diagnose repairs nothing", readSaved(f.home, "demo"))
	}
	last, err := ReadDiagnosis(f.home, "demo")
	if err != nil || last == nil || len(last.Checks) != 6 {
		t.Errorf("last diagnosis = %+v, %v; want the 6 checks", last, err)
	}
}

// J1.7, #350: a diagnosis says which check it is on, before each one runs,
// so the setup view can show it; stopped, it stops before the next check,
// counts none of them and saves nothing, so the last known results stay.
func TestDiagnoseSaysWhichCheckItIsOnAndStops(t *testing.T) {
	t.Parallel()
	f := setup(t, check("lint", "true", true, ""), check("unit", "true", true, ""), check("ui", "true", false, ""))
	f.r.Exe = stub(t, passthrough)
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	o := DiagnoseOptions{Home: f.home, Profile: p, Worktree: f.in.ProjectRoot, Progress: func(check string, n, of int) {
		seen = append(seen, fmt.Sprintf("%s %d/%d", check, n, of))
	}}
	if _, err := f.r.Diagnose(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if want := []string{"lint 1/3", "unit 2/3", "ui 3/3"}; !slices.Equal(seen, want) {
		t.Errorf("progress = %q; want %q", seen, want)
	}
	before, err := ReadDiagnosis(f.home, "demo")
	if err != nil || before == nil {
		t.Fatalf("last diagnosis = %+v, %v", before, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen = nil
	o.Progress = func(check string, n, of int) {
		seen = append(seen, check)
		if check == "unit" {
			cancel() // Stop, while unit runs
		}
	}
	if _, err := f.r.Diagnose(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped diagnosis = %v; want it to end as stopped", err)
	}
	if !slices.Equal(seen, []string{"lint", "unit"}) {
		t.Errorf("checks begun = %q; want none after the stop", seen)
	}
	after, err := ReadDiagnosis(f.home, "demo")
	if err != nil || after == nil || !after.At.Equal(before.At) {
		t.Errorf("last diagnosis after the stop = %+v, %v; want the one before it, unchanged", after, err)
	}
}

// J5.11, #349: for a blocked run, the copy holds the run's own files: its
// saved patch is applied on the copy, so a check the run's change breaks or
// fixes shows as it will run.
func TestDiagnoseForARunUsesItsPatch(t *testing.T) {
	t.Parallel()
	f := setup(t, check("needs-new-file", "test -f new.txt", true, ""))
	f.r.Exe = stub(t, passthrough)
	wt := f.in.ProjectRoot
	runDir := t.TempDir()
	writeFile(t, filepath.Join(runDir, pendingDir, pendingPatch),
		"diff --git a/new.txt b/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hi\n")
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	state := func(o DiagnoseOptions) string {
		d, err := f.r.Diagnose(context.Background(), o)
		if err != nil || len(d.Checks) != 1 {
			t.Fatalf("diagnose: %+v, %v", d, err)
		}
		return d.Checks[0].State
	}
	out := outputPath(f.home, "demo", "needs-new-file")
	if s := state(DiagnoseOptions{Home: f.home, Profile: p, Worktree: wt}); s != StateCode {
		t.Errorf("without the run's files: %q; want code (new.txt is missing)", s)
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("the code failure's output: %v; want it kept", err)
	}
	if s := state(DiagnoseOptions{Home: f.home, Profile: p, Worktree: wt, For: "run-9", RunDir: runDir}); s != StateReady {
		t.Errorf("with the run's patch: %q; want ready", s)
	}
	// The check passes now: what it reported before is no longer current.
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the output of a check that now passes: %v; want it removed", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "new.txt")); err == nil {
		t.Error("the patch was applied in the worktree; it must go on the copy only")
	}
}

// J1.7, #349: a diagnosed check sees the git state a run's worktree has: the
// project's files in the index and a HEAD commit, not an empty repository.
func TestDiagnoseCopyHasGitState(t *testing.T) {
	t.Parallel()
	f := setup(t, check("git-state", `test -n "$(git ls-files)" && git rev-parse -q --verify HEAD`, true, ""))
	f.r.Exe = stub(t, passthrough)
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.r.Diagnose(context.Background(), DiagnoseOptions{Home: f.home, Profile: p, Worktree: f.in.ProjectRoot})
	if err != nil || len(d.Checks) != 1 {
		t.Fatalf("diagnose: %+v, %v", d, err)
	}
	if d.Checks[0].State != StateReady {
		t.Errorf("state %q (%s); want ready: the copy's index or HEAD is empty", d.Checks[0].State, d.Checks[0].Reason)
	}
}

// J1.7, #349: the project's tests, CI and setup docs are compared with its
// checks. What no check runs is proposed with its settings, a suite that
// needs a database is shown even when a check has its command, and a check
// with a runtime or setup tasks covers it.
func TestUncoveredShowsWhatNoCheckCovers(t *testing.T) {
	t.Parallel()
	wt := t.TempDir()
	writeFile(t, filepath.Join(wt, ".github", "workflows", "ci.yml"), ciWithDatabase)
	writeFile(t, filepath.Join(wt, "package.json"), `{"scripts": {"test": "node --test", "test:e2e": "playwright test"}}`)
	writeFile(t, filepath.Join(wt, "Makefile"), "test:\n\tgo test ./...\n\nbuild:\n\ttrue\n")
	writeFile(t, filepath.Join(wt, "README.md"), "Run `pytest -q` before you push.\n")

	plain := profile.Check{ID: "go", Command: "GOFLAGS=-count=1 go test -json ./...", Required: true}
	got := Uncovered(wt, []profile.Check{plain}, []profile.Task{{ID: "db-reset", Command: "psql -f seed.sql"}})
	byID := map[string]ProposedCheck{}
	for _, u := range got {
		byID[u.ID] = u
	}
	db, ok := byID["go-test-postgres"]
	if !ok {
		t.Fatalf("proposals = %+v; want the go test suite that needs postgres, though a check runs `go test`", got)
	}
	if !slices.Equal(db.Services, []string{"postgres"}) || !slices.Equal(db.Setup, []string{"db-reset"}) || len(db.Seed) != 1 ||
		db.Runner != "go" || db.Source != filepath.Join(".github", "workflows", "ci.yml") || db.Why == "" {
		t.Errorf("the database suite = %+v; want postgres, the db-reset task, the seed command, its runner and source", db)
	}
	for _, id := range []string{"npm-test", "npm-test-e2e", "pytest", "make-test"} {
		if _, ok := byID[id]; !ok {
			t.Errorf("proposals lack %s: %+v", id, got)
		}
	}
	if len(got) != 5 {
		t.Errorf("proposals = %+v; want exactly the database suite and the four commands no check runs", got)
	}

	// With a runtime and setup, the same check covers the database suite.
	rich := plain
	rich.Runtime, rich.Setup = true, []string{"db-reset"}
	for _, u := range Uncovered(wt, []profile.Check{rich}, nil) {
		if u.ID == "go-test-postgres" {
			t.Errorf("proposals still list %+v; a runtime check with setup covers it", u)
		}
	}
	// A check the operator confirmed with services covers it as well.
	conf := plain
	conf.Services = []string{"postgres"}
	for _, u := range Uncovered(wt, []profile.Check{conf}, nil) {
		if u.ID == "go-test-postgres" {
			t.Errorf("proposals still list %+v; a check confirmed with its services covers it", u)
		}
	}
}
