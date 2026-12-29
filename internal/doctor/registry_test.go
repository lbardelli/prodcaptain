package doctor

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"prodcaptain"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/workflowcatalog"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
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

// testEnv is a machine with the given PATH and a fresh home, whose check
// sandbox holds: whether the real seatbelt applies depends on where the test
// runs, as it can't nest (TestSandboxSelfTest probes it).
func testEnv(t *testing.T, path string) Env {
	t.Helper()
	userHome := t.TempDir()
	vars := map[string]string{"PATH": path, "HOME": userHome}
	// Each pin is the newest release, found now: the newer-release check asks
	// no vendor (TestNewerRelease asks a local one).
	pinned := map[string]string{}
	for provider, pin := range agentcli.Pins {
		pinned[provider] = pin.Version
	}
	if err := RecordReleases(filepath.Join(userHome, ".prodcaptain"), pinned, time.Now()); err != nil {
		t.Fatal(err)
	}
	return Env{GOOS: "darwin", GOARCH: "arm64", Getenv: func(k string) string { return vars[k] }, Home: filepath.Join(userHome, ".prodcaptain"),
		SandboxSelfTest: func(context.Context) ([]sandbox.Boundary, error) {
			return []sandbox.Boundary{{Name: "network", Held: true}}, nil
		}}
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
	env := func() (Env, error) { return Env{Home: "/h"}, nil }

	rep := r.Doctor(context.Background(), Env{Home: "/h"})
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

	// The shared registry: doctor runs every entry that isn't run-only.
	e := testEnv(t, stubTools(t, map[string]string{"git": "git version 2.50.1"}))
	all := Default.Doctor(context.Background(), e)
	var ids []string
	for _, c := range all.Checks {
		ids = append(ids, c.ID)
	}
	if want := Default.IDs(false); !reflect.DeepEqual(ids, want) || strings.Contains(strings.Join(ids, ","), "worktree.clean") {
		t.Fatalf("doctor ran %v; want %v, without worktree.clean", ids, want)
	}

	// The built-in workflows call, preflight.run, gives doctor's result for
	// the same entry on the same machine.
	Register()
	builtin, found := steps.Lookup(PreflightName)
	if !found {
		t.Fatalf("Register() left no built-in %s", PreflightName)
	}
	machine, err := processEnv()
	if err != nil {
		t.Fatal(err)
	}
	pre, err := builtin(context.Background(), steps.Input{With: map[string]string{"checks": "tool.git", "class": ClassReadOnly}})
	if err != nil {
		t.Fatal(err)
	}
	// Only that entry runs on the real machine: doctor's others would reach
	// GitHub (gh.auth) or run every CLI.
	mine, err := Default.Run(context.Background(), machine, []string{"tool.git"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := pre.Output.(Report).Checks[0], mine[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("%s tool.git %+v; doctor's %+v", PreflightName, got, want)
	}

	// An unknown check is an error, not a pass.
	if _, err := r.Preflight(env)(context.Background(), steps.Input{With: map[string]string{"checks": "nope", "class": ClassReadOnly}}); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("unknown check: %v; want an error naming it", err)
	}

	// Run start gives doctor's result for the same entry. A prerequisite
	// that is unknown, or that only a run can run, is an error naming it, and
	// nothing runs.
	start, err := r.Prerequisites(context.Background(), Env{Home: "/h"}, []string{"shared"})
	if err != nil || len(start.Checks) != 1 || !reflect.DeepEqual(start.Checks[0], rep.Checks[0]) || start.Warnings != 1 {
		t.Errorf("run start: %+v, %v; want doctor's result %+v", start, err, rep.Checks[0])
	}
	before := maps.Clone(calls)
	for _, id := range []string{"nope", "run.only"} {
		if _, err := r.Prerequisites(context.Background(), Env{}, []string{"shared", id}); err == nil || !strings.Contains(err.Error(), strconv.Quote(id)) {
			t.Errorf("prerequisite %s: %v; want an error naming it", id, err)
		}
	}
	if !maps.Equal(calls, before) {
		t.Errorf("refused prerequisites ran checks: %v, was %v", calls, before)
	}
}

// Every shipped workflow's prerequisites are checks run start can run.
func TestShippedPrerequisites(t *testing.T) {
	t.Parallel()
	files, err := fs.Glob(prodcaptain.Content, "workflows/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no shipped workflows: %v", err)
	}
	for _, file := range files {
		def, err := workflowcatalog.Parse(file)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := runs.Prerequisites(prodcaptain.Content, def.LogicalName)
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		if err := Default.CheckPrerequisites(ids); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}

	// run-skill's preflight step left these checks to its prerequisites.
	ids, err := runs.Prerequisites(prodcaptain.Content, "run-skill")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"platform", "tool.git", "profiles"} {
		if !slices.Contains(ids, id) {
			t.Errorf("run-skill prerequisites %q; want %s among them", ids, id)
		}
	}
}

// A run needs only the CLIs its roles are pinned to: a role's missing CLI
// parks the run with its fix, and one no role uses is not asked for. A CLI's
// override variable names the program checked in place of the one on PATH.
func TestPreflightRoleTools(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pins := profile.NewPins(profile.Defaults(), []byte(`{"id": "demo"}`)) // implementer on claude, reviewer on codex
	if err := profile.WritePins(dir, pins); err != nil {
		t.Fatal(err)
	}
	e := testEnv(t, stubTools(t, map[string]string{"claude": "2.1.332 (Claude Code)"}))
	run := func(roles string) steps.Result {
		t.Helper()
		res, err := Default.Preflight(func() (Env, error) { return e, nil })(context.Background(),
			steps.Input{RunDir: dir, With: map[string]string{"roles": roles, "class": ClassReadOnly}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	check := func(roles string) steps.Outcome { t.Helper(); return run(roles).Outcome }
	if o := check("implementer"); o.Status != steps.StatusOK {
		t.Errorf("implementer on claude: %+v; want ok, with codex not asked for", o)
	}
	if o := check("implementer, reviewer"); o.Status != steps.StatusBlocked || !strings.Contains(o.Reason, "tool.codex: codex not found") || !strings.Contains(o.Next, "prodcaptain install-cli codex") {
		t.Errorf("reviewer on a missing codex: %+v; want blocked with the install fix", o)
	}
	getenv, stub := e.Getenv, filepath.Join(stubTools(t, map[string]string{"codex": "codex-cli 0.177.4"}), "codex")
	e.Getenv = func(k string) string {
		if k == "PRODCAPTAIN_"+strings.ToUpper(filepath.Base(stub)) {
			return stub
		}
		return getenv(k)
	}
	if o := check("reviewer"); o.Status != steps.StatusOK {
		t.Errorf("reviewer on PRODCAPTAIN_CODEX: %+v; want ok", o)
	}

	// A CLI found, but not exactly at its pin (a prerelease of it included),
	// still runs, with a warning naming both versions (ADR-015); at the pin,
	// the warning goes (J3.1, the pinned CLIs). Here the override selects it,
	// so the warning names the override, and its fix unsets it: no install
	// changes what an override selects.
	for _, c := range []struct{ name, version, pin string }{
		{"claude", "2.1.331 (Claude Code)", PinnedClaudeVersion}, {"codex", "codex-cli 0.178.0", PinnedCodexVersion},
		{"codex", "codex-cli dev", PinnedCodexVersion}, {"codex", "codex-cli 0.177.4-alpha.1", PinnedCodexVersion}, {"codex", "codex-cli 0.177.4.1", PinnedCodexVersion},
	} {
		role := map[string]string{"claude": "implementer", "codex": "reviewer"}[c.name]
		variable := "PRODCAPTAIN_" + strings.ToUpper(c.name)
		stub = filepath.Join(stubTools(t, map[string]string{c.name: c.version}), c.name)
		res := run(role)
		r := byID(res.Output.(Report).Checks)["tool."+c.name]
		if res.Outcome.Status != steps.StatusOK || res.Captures["warnings"] != "1" || r.Status != StatusWarning || len(r.Problems) != 1 ||
			r.Summary != "a run launches "+c.name+" at "+stub+" (selected by "+variable+"="+stub+"), which is \""+c.version+"\", not the pinned "+c.name+" "+c.pin+". It still runs, but on that version a quota signal stops the run and never switches accounts" ||
			r.Problems[0].Fix != "unset "+variable {
			t.Errorf("%s %q: %+v, %+v; want ok, with a warning naming the pin and the override, fixed by unsetting it", c.name, c.version, res.Outcome, r)
		}
		stub = filepath.Join(stubTools(t, map[string]string{c.name: c.name + " " + c.pin}), c.name)
		if res := run(role); res.Outcome.Status != steps.StatusOK || res.Captures["warnings"] != "0" {
			t.Errorf("%s at its pin: %+v; want ok, with no warning", c.name, res)
		}
	}
}

// preflight.run's home is PRODCAPTAIN_HOME, else ~/.prodcaptain. With neither
// variable set it has none: it is an error, and no check runs on an empty
// home.
func TestPreflightHome(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		vars map[string]string
		want string
	}{
		{map[string]string{"PRODCAPTAIN_HOME": "/b", "HOME": "/u"}, "/b"},
		{map[string]string{"HOME": "/u"}, "/u/.prodcaptain"},
	} {
		if e, err := envFrom(func(k string) string { return c.vars[k] }); err != nil || e.Home != c.want {
			t.Errorf("%v: home %q, %v; want %q", c.vars, e.Home, err, c.want)
		}
	}
	none := func(string) string { return "" }
	if _, err := envFrom(none); err == nil || !strings.Contains(err.Error(), "PRODCAPTAIN_HOME") {
		t.Fatalf("no home: %v; want an error naming PRODCAPTAIN_HOME", err)
	}
	ran := false
	r := &Registry{}
	r.Add(Check{ID: "c", Run: func(context.Context, Env) Result { ran = true; return ok("") }})
	if _, err := r.Preflight(func() (Env, error) { return envFrom(none) })(context.Background(), steps.Input{With: map[string]string{"checks": "c", "class": ClassReadOnly}}); err == nil || ran {
		t.Errorf("preflight with no home: %v, check ran %v; want an error and no check run", err, ran)
	}
}

// The leak check scans ProdCaptain's own source checkout only, and shows each
// match's place. Elsewhere it is skipped; a checkout it cannot inspect is a
// problem with a fix, and following the fix clears it.
func TestLeakCheckRegistry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := testEnv(t, "")
	write(t, e.Home, map[string]string{"leak-terms.txt": "acmecorp\n"})

	src := gitTree(t, map[string]string{"go.mod": "module prodcaptain\n\ngo 1.27.0\n", "internal/a.go": "package a // acmecorp\n"}, map[string]string{"cmd/b.go": "x\nAcmeCorp\n"})
	e.Dir = src
	places := []string{"internal/a.go:1 (staged)", "internal/a.go:1 (working copy)", "cmd/b.go:2 (working copy)"}
	r := checkLeak(ctx, e)
	if r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Fix != LeakFix {
		t.Fatalf("source with terms: %+v; want one problem with the leak fix", r)
	}
	for _, p := range places {
		if !strings.Contains(r.Problems[0].Message, p) {
			t.Errorf("problem %q; want it to show %s", r.Problems[0].Message, p)
		}
	}
	res, err := Default.Preflight(func() (Env, error) { return e, nil })(ctx, steps.Input{With: map[string]string{"checks": "leak_check", "class": ClassReadOnly}, WorkingDir: src})
	if err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("preflight on leaks: %+v, %v; want blocked", res, err)
	}
	for _, p := range places {
		if !strings.Contains(res.Outcome.Reason, p) {
			t.Errorf("blocked reason %q; want it to show %s", res.Outcome.Reason, p)
		}
	}
	write(t, src, map[string]string{"internal/a.go": "package a\n", "cmd/b.go": "x\n"})
	git(t, src, "add", "-A")
	if r := checkLeak(ctx, e); r.Status != StatusOK {
		t.Errorf("terms removed: %+v; want ok", r)
	}

	// Another project's checkout, one with no go.mod, and a folder outside
	// any checkout are skipped, even holding a term.
	other := gitTree(t, map[string]string{"go.mod": "module example.com/acmecorp\n", "internal/a.go": "acmecorp\n"}, nil)
	noMod := gitTree(t, map[string]string{"internal/a.go": "acmecorp\n"}, nil)
	outside := t.TempDir()
	write(t, outside, map[string]string{"internal/a.go": "acmecorp\n"})
	for _, dir := range []string{other, noMod, outside} {
		e.Dir = dir
		if r := checkLeak(ctx, e); r.Status != StatusSkipped || len(r.Problems) != 0 {
			t.Errorf("%s: %+v; want skipped", dir, r)
		}
	}

	// A go.mod it cannot read confirms nothing.
	e.Dir = other
	gomod := filepath.Join(other, "go.mod")
	if err := os.Chmod(gomod, 0); err != nil {
		t.Fatal(err)
	}
	if r := checkLeak(ctx, e); r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Fix != fixFile {
		t.Errorf("unreadable go.mod: %+v; want a problem with its fix", r)
	}
	if err := os.Chmod(gomod, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := checkLeak(ctx, e); r.Status != StatusSkipped {
		t.Errorf("go.mod readable again: %+v; want skipped", r)
	}

	// A checkout git cannot inspect is a problem, not a skip, also from a
	// subfolder reached through a symbolic link whose own parents hold no
	// .git.
	broken := t.TempDir()
	write(t, broken, map[string]string{".git": "gitdir: " + filepath.Join(broken, "missing") + "\n", "sub/a.go": "x\n"})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(broken, "sub"), link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{broken, link} {
		e.Dir = dir
		if r := checkLeak(ctx, e); r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Fix == "" || !strings.Contains(r.Problems[0].Message, "could not inspect") {
			t.Errorf("broken checkout from %s: %+v; want a problem with a fix", dir, r)
		}
	}
	if err := os.Remove(filepath.Join(broken, ".git")); err != nil {
		t.Fatal(err)
	}
	git(t, broken, "init", "-q")
	for _, dir := range []string{broken, link} {
		e.Dir = dir
		if r := checkLeak(ctx, e); r.Status != StatusSkipped {
			t.Errorf("checkout repaired, from %s: %+v; want skipped (not ProdCaptain's source)", dir, r)
		}
	}
}

// Each tool is found on PATH with its version, or reported missing with its
// fix. Codex is not looked for inside the VS Code OpenAI extension, and a
// missing Node is a warning only.
func TestToolChecks(t *testing.T) {
	t.Parallel()
	bin := stubTools(t, map[string]string{"git": "git version 2.50.1", "gh": "gh version 2.107.0 (2026-12-01)\nhttps://github.com/cli/cli", "claude": "2.1.332 (Claude Code)"})
	e := testEnv(t, bin)
	// Codex inside the VS Code extension, where OldFactory looked, is not found,
	// though a lookup there would find an executable.
	extCodex := ".vscode/extensions/openai.chatgpt-1.0.0-darwin-arm64/bin/macos-aarch64/codex"
	write(t, e.Getenv("HOME"), map[string]string{extCodex: "#!/bin/sh\necho codex-cli 0.1\n"})
	if err := os.Chmod(filepath.Join(e.Getenv("HOME"), filepath.FromSlash(extCodex)), 0o755); err != nil {
		t.Fatal(err)
	}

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

// doctor checks ProdCaptain's copy of an agent CLI, the one a run launches,
// before another version on PATH (J1.2, ADR-015).
func TestToolChecksProdCaptainCopy(t *testing.T) {
	t.Parallel()
	e := testEnv(t, stubTools(t, map[string]string{"claude": "2.1.300 (Claude Code)"}))
	dir := agentcli.VersionDir(agentcli.Home(e.Getenv), "claude", PinnedClaudeVersion)
	write(t, dir, map[string]string{"claude": "#!/bin/sh\necho '" + PinnedClaudeVersion + " (Claude Code)'\n", agentcli.InstallFile: "{}\n"})
	if err := os.Chmod(filepath.Join(dir, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	results, err := Default.Run(context.Background(), e, []string{"tool.claude"})
	if err != nil {
		t.Fatal(err)
	}
	if r := results[0]; r.Status != StatusOK || r.Summary != PinnedClaudeVersion+" (Claude Code) at "+filepath.Join(dir, "claude") {
		t.Errorf("tool.claude: %+v; want ok at ProdCaptain's copy", r)
	}
}

// doctor's version check of an agent CLI runs with that provider's
// update-disabling setting (ADR-015); another tool's runs as it is.
func TestToolChecksDisableUpdates(t *testing.T) {
	// The checks pass the caller's environment on, and a Claude child of
	// ProdCaptain's runs with DISABLE_UPDATES=1: clear it, so the test sees only
	// what doctor sets. t.Setenv rules out t.Parallel.
	t.Setenv("DISABLE_UPDATES", "")
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	for name, version := range map[string]string{"claude": PinnedClaudeVersion + " (Claude Code)", "codex": "codex-cli " + PinnedCodexVersion, "git": "git version 2.50.1"} {
		write(t, bin, map[string]string{name: "#!/bin/sh\necho \"" + name + " DISABLE_UPDATES=$DISABLE_UPDATES $*\" >> '" + log + "'\necho '" + version + "'\n"})
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e := testEnv(t, bin)
	if _, err := Default.Run(context.Background(), e, []string{"tool.claude", "tool.codex", "tool.git"}); err != nil {
		t.Fatal(err)
	}
	// Every run of an agent CLI, the Resolve probe's and doctor's own, has
	// its setting; git runs as it is.
	data, _ := os.ReadFile(log)
	want := map[string]string{
		"claude": "claude DISABLE_UPDATES=1 --version",
		"codex":  "codex DISABLE_UPDATES= -c check_for_update_on_startup=false --version",
		"git":    "git DISABLE_UPDATES= --version",
	}
	runs := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		name, _, _ := strings.Cut(line, " ")
		runs[name]++
		if line != want[name] {
			t.Errorf("%s ran as %q, want %q", name, line, want[name])
		}
	}
	// Resolve probes each agent CLI, then doctor runs it again.
	if runs["claude"] != 2 || runs["codex"] != 2 || runs["git"] != 1 {
		t.Errorf("the version checks ran %v times, want claude and codex twice and git once", runs)
	}
}

// PRODCAPTAIN_GH names the gh doctor checks, the one ghx runs, in place of gh
// on PATH.
func TestToolGHOverride(t *testing.T) {
	t.Parallel()
	stub := filepath.Join(stubTools(t, map[string]string{"gh": "gh version 2.107.0 (stub)"}), "gh")
	e := testEnv(t, t.TempDir())
	getenv := e.Getenv
	e.Getenv = func(k string) string {
		if k == "PRODCAPTAIN_GH" {
			return stub
		}
		return getenv(k)
	}
	results, err := Default.Run(context.Background(), e, []string{"tool.gh"})
	if err != nil {
		t.Fatal(err)
	}
	if r := results[0]; r.Status != StatusOK || r.Summary != "gh version 2.107.0 (stub) at "+stub {
		t.Errorf("tool.gh: %+v; want ok at the PRODCAPTAIN_GH stub", r)
	}
}

// A tool whose --version prints nothing is not ok: it gets the tool's
// status for a failed probe, with its fix.
func TestToolCheckNoVersion(t *testing.T) {
	t.Parallel()
	e := testEnv(t, stubTools(t, map[string]string{"silent": ""}))
	r := tool{name: "silent", missing: StatusWarning, fix: "reinstall silent"}.check(context.Background(), e)
	if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Message, "printed no version") || r.Problems[0].Fix != "reinstall silent" {
		t.Errorf("no version: %+v; want a warning with the tool's fix", r)
	}
}

// A --version that outlives its timeout, leaving a child that holds its
// output open, returns soon after the timeout, as a failed probe.
func TestToolCheckTimeoutBounded(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	write(t, bin, map[string]string{"hang": "#!/bin/sh\n/bin/sleep 15 &\n/bin/sleep 15\n"})
	if err := os.Chmod(filepath.Join(bin, "hang"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The caller's deadline stands in for the ten-second timeout.
	const timeout = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	r := tool{name: "hang", missing: StatusProblem, fix: "f"}.check(ctx, testEnv(t, bin))
	if took, limit := time.Since(start), timeout+versionWaitDelay+3*time.Second; took > limit || r.Status != StatusProblem {
		t.Errorf("hung --version took %s and gave %+v; want a problem within %s", took, r, limit)
	}
}

// The profiles check reads every profile: one that fails validation, or
// whose worktree is gone, is a problem with a fix naming its file. With a
// worktree given, only that checkout's profile is read, and when none names
// it, the fix imports the OldFactory profile that does.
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
	// One diagnostic for each faulty profile, its fix naming its file.
	for _, file := range []string{"bad.json", "gone.json"} {
		n := 0
		for _, p := range r.Problems {
			if strings.Contains(p.Fix, file) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("problems %+v: %d fixes name %s; want 1", r.Problems, n, file)
		}
	}

	e.Worktree = good
	if r := checkProfiles(context.Background(), e); r.Status != StatusOK || r.Summary != "1 valid, each worktree present" {
		t.Errorf("the checkout's own profile: %+v; want ok", r)
	}

	e.Worktree = gitTree(t, nil, nil)
	if r := checkProfiles(context.Background(), e); r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Action != nil || !strings.HasSuffix(r.Problems[0].Fix, " for this checkout") {
		t.Errorf("a checkout no profile names: %+v; want the import fix as text", r)
	}
	oldfactory := filepath.Join(BFHome(e.Getenv("HOME")), "projects", "new.json")
	write(t, filepath.Dir(oldfactory), map[string]string{"new.json": profileDoc("new", e.Worktree)})
	if r := checkProfiles(context.Background(), e); r.Status != StatusProblem || len(r.Problems) != 1 || !slices.Equal(r.Problems[0].Action, []string{"profile", "import", oldfactory}) {
		t.Errorf("a checkout OldFactory's profile names: %+v; want the action that imports %s", r, oldfactory)
	}
}

// preflight.run on an edit run refuses a worktree with changes, naming the
// fix, and passes once it is clean. A read-only run doesn't check it.
func TestPreflightCleanWorktree(t *testing.T) {
	t.Parallel()
	root := gitTree(t, map[string]string{"a.txt": "a\n"}, map[string]string{"new.txt": "new\n"})
	pre := Default.Preflight(func() (Env, error) { return testEnv(t, ""), nil })
	in := steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1")}

	res, err := pre(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "worktree.clean") || !strings.Contains(res.Outcome.Next, "`prodcaptain recover run-1`") || res.Captures["problems"] != "1" {
		t.Fatalf("dirty, edit: %+v, %v; want blocked by worktree.clean with its fix", res, err)
	}
	// It names the checkout and each path, and the park offers Recover the
	// worktree (J3.1, J5.10).
	if want := root + " has 2 changed or untracked paths: a.txt (staged), new.txt (untracked)"; !strings.Contains(res.Outcome.Reason, want) {
		t.Errorf("reason %q; want it to name %q", res.Outcome.Reason, want)
	}
	if rep, ok := res.Output.(Report); !ok || !rep.Recover {
		t.Errorf("the park's data %#v; want a report with recover set", res.Output)
	}
	// Its fix is the operator's own, so the blocked run keeps the worktree.
	if owner, err := claim.Holder(filepath.Join(root, ".git")); err != nil || owner.RunID != "run-1" {
		t.Errorf("the blocked run's claim: %+v, %v; want run-1 to hold it", owner, err)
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

// The sandbox self-test is one entry of the shared registry: doctor runs it,
// and an edit run's preflight.run is refused, with the fix, when the seatbelt
// can't apply or a boundary doesn't hold. A read-only run doesn't need it.
func TestSandboxSelfTest(t *testing.T) {
	t.Parallel()
	if !slices.Contains(Default.IDs(false), SandboxCheck) {
		t.Fatalf("doctor's checks %v; want %s among them", Default.IDs(false), SandboxCheck)
	}
	root := gitTree(t, map[string]string{"a.txt": "a\n"}, nil)
	git(t, root, "add", "-A")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
	for _, c := range []struct {
		name    string
		bounds  []sandbox.Boundary
		err     error
		problem string
		fix     string
	}{
		{name: "nested", err: errors.New("/usr/bin/sandbox-exec can't apply a sandbox here: exit status 71: sandbox_apply: Operation not permitted"), problem: "can't run", fix: "can't nest"},
		{name: "a boundary let through", bounds: []sandbox.Boundary{{Name: "network", Held: true}, {Name: "writes to .git"}}, problem: "could not show it denies: writes to .git", fix: "prodcaptain doctor --json"},
		{name: "held", bounds: []sandbox.Boundary{{Name: "network", Held: true}}},
	} {
		e := testEnv(t, "")
		e.SandboxSelfTest = func(context.Context) ([]sandbox.Boundary, error) { return c.bounds, c.err }
		got := byID(Default.Doctor(context.Background(), e).Checks)[SandboxCheck]
		res, err := Default.Preflight(func() (Env, error) { return e, nil })(context.Background(),
			steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1")})
		if err != nil {
			t.Fatal(err)
		}
		if c.problem == "" {
			if got.Status != StatusOK || res.Outcome.Status != steps.StatusOK {
				t.Errorf("%s: doctor %+v, preflight %+v; want both ok", c.name, got, res.Outcome)
			}
			continue
		}
		if got.Status != StatusProblem || !strings.Contains(got.Summary, c.problem) || len(got.Problems) != 1 || !strings.Contains(got.Problems[0].Fix, c.fix) {
			t.Errorf("%s: doctor %+v; want a problem saying %q, with a fix naming %q", c.name, got, c.problem, c.fix)
		}
		if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, SandboxCheck+": ") || !strings.Contains(res.Outcome.Next, c.fix) {
			t.Errorf("%s: edit preflight %+v; want it refused by the self-test, with its fix", c.name, res.Outcome)
		}
		res, err = Default.Preflight(func() (Env, error) { return e, nil })(context.Background(),
			steps.Input{With: map[string]string{"class": ClassReadOnly}, WorkingDir: root, ProjectRoot: root})
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Errorf("%s: read-only preflight %+v, %v; want ok", c.name, res.Outcome, err)
		}
	}
}

// On this machine, the real self-test passes wherever the seatbelt applies.
func TestSandboxSelfTestReal(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	e := testEnv(t, "")
	e.SandboxSelfTest = nil
	if got := checkSandbox(context.Background(), e); got.Status != StatusOK {
		t.Errorf("the real self-test: %+v; want ok", got)
	}
}
