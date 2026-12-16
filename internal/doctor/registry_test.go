package doctor

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/steps"
)

// stubTools writes an executable for each name into a new folder, printing
// its --version line, and returns the folder.
func stubTools(t *testing.T, versions map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, version := range versions {
		// printf is a shell builtin, so the stub needs nothing on PATH.
		script := "#!/bin/sh\nprintf '%s\\n' '" + strings.ReplaceAll(version, "\n", "' '") + "'\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// testEnv is a machine with the given PATH and a fresh home.
func testEnv(t *testing.T, path string) Env {
	t.Helper()
	userHome := t.TempDir()
	vars := map[string]string{"PATH": path, "HOME": userHome}
	return Env{GOOS: "darwin", GOARCH: "arm64", Getenv: func(k string) string { return vars[k] }, Home: filepath.Join(userHome, ".prodcaptain")}
}

func byID(results []Result) map[string]Result {
	m := map[string]Result{}
	for _, r := range results {
		m[r.ID] = r
	}
	return m
}

// doctor and preflight.run take their checks from the same registry entries:
// one entry's function runs for both, and gives both the same result.
// doctor never runs a run-only check; preflight.run runs one when its run
// needs it.
func TestDoctorAndPreflightShareRegistry(t *testing.T) {
	t.Parallel()
	calls := map[string]int{}
	r := &Registry{}
	r.Add(Check{ID: "shared", Run: func(_ context.Context, e Env) Result {
		calls["shared"]++
		return Result{Status: StatusWarning, Summary: "seen " + e.Home, Problems: []Problem{{Message: "m", Fix: "f"}}}
	}})
	r.Add(Check{ID: "run.only", RunOnly: true, Run: func(context.Context, Env) Result {
		calls["run.only"]++
		return Result{Status: StatusOK}
	}})
	env := func() Env { return Env{Home: "/h"} }

	rep := r.Doctor(context.Background(), env())
	if len(rep.Checks) != 1 || rep.Checks[0].ID != "shared" || rep.Warnings != 1 || calls["shared"] != 1 || calls["run.only"] != 0 {
		t.Fatalf("doctor: %+v, calls %v; want only the shared check, run once", rep, calls)
	}
	res, err := r.Preflight(env)(context.Background(), steps.Input{With: map[string]string{"checks": "shared, run.only", "class": ClassReadOnly}})
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("preflight: %+v, %v; want ok (a warning refuses nothing)", res, err)
	}
	got := res.Output.(Report).Checks
	if calls["shared"] != 2 || calls["run.only"] != 1 || !reflect.DeepEqual(got[0], rep.Checks[0]) {
		t.Errorf("preflight ran %v and gave %+v; want each entry run once more, and doctor's result %+v", calls, got[0], rep.Checks[0])
	}

	// The shared registry: doctor runs every entry that isn't run-only, and
	// preflight.run gives the same result for the same entry.
	e := testEnv(t, stubTools(t, map[string]string{"git": "git version 2.50.1"}))
	all := Default.Doctor(context.Background(), e)
	var ids []string
	for _, c := range all.Checks {
		ids = append(ids, c.ID)
	}
	if want := Default.IDs(false); !reflect.DeepEqual(ids, want) || strings.Contains(strings.Join(ids, ","), "worktree.clean") {
		t.Fatalf("doctor ran %v; want %v, without worktree.clean", ids, want)
	}
	pre, err := Default.Preflight(func() Env { return e })(context.Background(), steps.Input{With: map[string]string{"checks": "tool.git", "class": ClassReadOnly}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := pre.Output.(Report).Checks[0], byID(all.Checks)["tool.git"]; !reflect.DeepEqual(got, want) {
		t.Errorf("preflight tool.git %+v; doctor's %+v", got, want)
	}

	// An unknown check is an error, not a pass.
	if _, err := r.Preflight(env)(context.Background(), steps.Input{With: map[string]string{"checks": "nope", "class": ClassReadOnly}}); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("unknown check: %v; want an error naming it", err)
	}
}

// Each tool is found on PATH with its version, or reported missing with its
// fix. Codex is not looked for inside the VS Code OpenAI extension, and a
// missing Node is a warning only.
func TestToolChecks(t *testing.T) {
	t.Parallel()
	bin := stubTools(t, map[string]string{"git": "git version 2.50.1", "gh": "gh version 2.107.0 (2026-12-01)\nhttps://github.com/cli/cli", "claude": "2.1.332 (Claude Code)"})
	e := testEnv(t, bin)
	// Codex inside the VS Code extension, where OldFactory looked, is not found.
	write(t, e.Getenv("HOME"), map[string]string{".vscode/extensions/openai.chatgpt-1.0.0-darwin-arm64/bin/macos-aarch64/codex": "#!/bin/sh\necho codex-cli 0.1\n"})

	results, err := Default.Run(context.Background(), e, []string{"tool.git", "tool.gh", "tool.claude", "tool.codex", "tool.node"})
	if err != nil {
		t.Fatal(err)
	}
	got := byID(results)
	for id, version := range map[string]string{"tool.git": "git version 2.50.1", "tool.gh": "gh version 2.107.0 (2026-12-01)", "tool.claude": "2.1.332 (Claude Code)"} {
		name := strings.TrimPrefix(id, "tool.")
		if r := got[id]; r.Status != StatusOK || r.Summary != version+" at "+filepath.Join(bin, name) || len(r.Problems) != 0 {
			t.Errorf("%s: %+v; want ok, %q at its stub", id, r, version)
		}
	}
	for id, status := range map[string]string{"tool.codex": StatusProblem, "tool.node": StatusWarning} {
		r := got[id]
		if r.Status != status || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Message, "not found on PATH") || r.Problems[0].Fix == "" {
			t.Errorf("%s: %+v; want %s, not found on PATH, with a fix", id, r, status)
		}
	}
	if fix := got["tool.node"].Problems[0].Fix; !strings.Contains(fix, "nodejs.org") {
		t.Errorf("node's fix %q; want the official installer", fix)
	}
	if rep := newReport(results); rep.Problems != 1 || rep.Warnings != 1 {
		t.Errorf("report counts %d problems, %d warnings; want 1 and 1", rep.Problems, rep.Warnings)
	}
}

// The profiles check reads every profile: one that fails validation, or
// whose worktree is gone, is a problem with a fix naming its file. With a
// worktree given, only that checkout's profile is read.
func TestProfilesCheck(t *testing.T) {
	t.Parallel()
	e := testEnv(t, "")
	if r := checkProfiles(context.Background(), e); r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Fix, "prodcaptain profile import") {
		t.Errorf("no profiles: %+v; want a warning to import one", r)
	}
	good := gitTree(t, nil, nil)
	profileDoc := func(id, worktree string) string {
		return `{"version": 1, "id": "` + id + `", "worktree": ` + strconv.Quote(worktree) + `, "lifecycle": "inception", "context": {"docs": []}}`
	}
	write(t, e.Home, map[string]string{
		"projects/good.json": profileDoc("good", good),
		"projects/gone.json": profileDoc("gone", filepath.Join(good, "gone")),
		"projects/bad.json":  `{"version": 1, "id": "bad", "worktree": "/w", "lifecycle": "nope"}`,
	})
	r := checkProfiles(context.Background(), e)
	if r.Status != StatusProblem || len(r.Problems) != 2 {
		t.Fatalf("profiles: %+v; want two problems", r)
	}
	for _, p := range r.Problems {
		if !strings.Contains(p.Message+p.Fix, "bad.json") && !strings.Contains(p.Message+p.Fix, "gone.json") {
			t.Errorf("problem %+v names neither faulty file", p)
		}
	}

	e.Worktree = good
	if r := checkProfiles(context.Background(), e); r.Status != StatusOK || r.Summary != "1 valid, each worktree present" {
		t.Errorf("the checkout's own profile: %+v; want ok", r)
	}
}

// preflight.run on an edit run refuses a worktree with changes, naming the
// fix, and passes once it is clean. A read-only run doesn't check it.
func TestPreflightCleanWorktree(t *testing.T) {
	t.Parallel()
	root := gitTree(t, map[string]string{"a.txt": "a\n"}, map[string]string{"new.txt": "new\n"})
	pre := Default.Preflight(func() Env { return testEnv(t, "") })
	in := steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root}

	res, err := pre(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "worktree.clean") || !strings.Contains(res.Outcome.Next, "git status") || res.Captures["problems"] != "1" {
		t.Fatalf("dirty, edit: %+v, %v; want blocked by worktree.clean with its fix", res, err)
	}
	in.With["class"] = ClassReadOnly
	if res, err := pre(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("dirty, read-only: %+v, %v; want ok", res, err)
	}
	git(t, root, "add", "-A")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
	in.With["class"] = ClassEdit
	if res, err := pre(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("clean, edit: %+v, %v; want ok", res, err)
	}
	in.With["class"] = "other"
	if _, err := pre(context.Background(), in); err == nil {
		t.Error("an unknown class must be an error")
	}
}
