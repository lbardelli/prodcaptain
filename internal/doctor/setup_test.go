package doctor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// signInStub writes into dir an agent CLI that prints its --version line and
// answers its sign-in status command with out and exit.
func signInStub(t *testing.T, dir, name, version, out string, exit int) {
	t.Helper()
	status := map[string]string{"claude": "auth status", "codex": "login status"}[name]
	script := "#!/bin/sh\ncase \"$*\" in *\"" + status + "\"*) printf '%s\\n' '" + out + "'; exit " + strconv.Itoa(exit) + ";; esac\necho '" + version + "'\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Every missing or off-pin CLI gets one fix action (P30, D3): ProdCaptain's
// install-cli for Claude Code and Codex, the official link for gh,
// xcode-select for git. An agent CLI found only off its pin is a warning that
// no pinned build was found, with the same install.
func TestMissingCLIOffersInstall(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	ids := []string{"tool.git", "tool.gh", "tool.claude", "tool.codex"}
	results, err := Default.Run(context.Background(), e, ids)
	if err != nil {
		t.Fatal(err)
	}
	if got := resultIDs(results); !slices.Equal(got, ids) {
		t.Fatalf("missing CLIs: results for %v; want one for each of %v", got, ids)
	}
	want := map[string]string{
		"tool.git":    "install git with xcode-select --install",
		"tool.gh":     "install gh as its official instructions say: https://github.com/cli/cli#installation",
		"tool.claude": "prodcaptain install-cli claude",
		"tool.codex":  "prodcaptain install-cli codex",
	}
	for _, r := range results {
		if r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Fix != want[r.ID] {
			t.Errorf("%s missing: %+v; want one problem whose fix is %q", r.ID, r, want[r.ID])
		}
	}

	// Off its pin, with no copy of ProdCaptain's: a warning, with the install.
	e = testEnv(t, stubTools(t, map[string]string{"claude": "2.1.300 (Claude Code)", "codex": "codex-cli 0.170.0"}))
	ids = []string{"tool.claude", "tool.codex"}
	results, err = Default.Run(context.Background(), e, ids)
	if err != nil {
		t.Fatal(err)
	}
	if got := resultIDs(results); !slices.Equal(got, ids) {
		t.Fatalf("off-pin CLIs: results for %v; want one for each of %v", got, ids)
	}
	for _, r := range results {
		name := strings.TrimPrefix(r.ID, "tool.")
		if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.HasPrefix(r.Summary, "no pinned build of "+name+" ") || r.Problems[0].Fix != "prodcaptain install-cli "+name {
			t.Errorf("%s off its pin: %+v; want a warning that no pinned build was found, fixed by install-cli", r.ID, r)
		}
	}
}

// resultIDs are the check IDs of results, in order.
func resultIDs(results []Result) []string {
	var ids []string
	for _, r := range results {
		ids = append(ids, r.ID)
	}
	return ids
}

// An off-pin CLI that PRODCAPTAIN_CLAUDE selects is warned about by name, even
// with ProdCaptain's pinned copy installed: the copy doesn't change what runs, so
// the fix unsets the override, after which the copy runs and the warning
// goes (R2-2).
func TestOverrideOffPinFix(t *testing.T) {
	t.Parallel()
	override := filepath.Join(stubTools(t, map[string]string{"claude": "2.1.300 (Claude Code)"}), "claude")
	e := testEnv(t, "")
	dir := agentcli.VersionDir(e.Home, "claude", PinnedClaudeVersion)
	write(t, dir, map[string]string{"claude": "#!/bin/sh\necho '" + PinnedClaudeVersion + " (Claude Code)'\n", agentcli.InstallFile: "{}\n"})
	if err := os.Chmod(filepath.Join(dir, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"HOME": e.Getenv("HOME"), "PRODCAPTAIN_CLAUDE": override}
	e.Getenv = func(k string) string { return vars[k] }
	r := byID(mustRun(t, e, "tool.claude"))["tool.claude"]
	if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Summary, "(selected by PRODCAPTAIN_CLAUDE="+override+")") ||
		strings.Contains(r.Summary, "no pinned build") || r.Problems[0].Fix != "unset PRODCAPTAIN_CLAUDE" {
		t.Errorf("an off-pin override with the pinned copy installed: %+v; want a warning naming the override, fixed by unsetting it", r)
	}
	delete(vars, "PRODCAPTAIN_CLAUDE") // the fix
	if r := byID(mustRun(t, e, "tool.claude"))["tool.claude"]; r.Status != StatusOK || !strings.Contains(r.Summary, filepath.Join(dir, "claude")) {
		t.Errorf("after unset PRODCAPTAIN_CLAUDE: %+v; want ok on ProdCaptain's copy", r)
	}
}

// mustRun runs the registry's checks ids on e.
func mustRun(t *testing.T, e Env, ids ...string) []Result {
	t.Helper()
	results, err := Default.Run(context.Background(), e, ids)
	if err != nil {
		t.Fatal(err)
	}
	return results
}

// On a machine where every check that can find something wrong does, each
// warning and problem doctor lists has one fix action (J1.2, P30): each
// check this machine breaks gives exactly the fix expected of it.
func TestEveryProblemHasFixAction(t *testing.T) {
	t.Parallel()
	bin := stubTools(t, map[string]string{"codex": "codex-cli 0.1.0"})
	signInStub(t, bin, "claude", "2.1.300 (Claude Code)", `{"loggedIn":false,"authMethod":"none"}`, 1)
	e := testEnv(t, bin)
	e.Environ = func() []string { return []string{"OPENAI_API_KEY=x"} }
	e.SandboxSelfTest = func(context.Context) ([]sandbox.Boundary, error) {
		return []sandbox.Boundary{{Name: "network", Held: false}}, nil
	}
	e.Content = fstest.MapFS{"skills/a/SKILL.md": {Data: []byte("---\nname: b\nversion: one\nrequires:\n  - { path: scripts/x.sh, optional: false }\n---\n")}}
	if err := os.MkdirAll(agentcli.VersionDir(e.Home, "claude", "0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	write(t, e.Home, map[string]string{
		"projects/p.json":   `{"version": 1, "id": "p", "worktree": "` + worktree + `", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]}}`,
		"projects/bad.json": `{"version": 1, "id": "bad"}`,
		"config.json":       `{"accounts": [{"provider": "codex", "n": 2, "dir": "` + filepath.Join(e.Home, "accounts", "codex", "2") + `", "billing": "subscription", "order": 2}]}`,
	})

	// The machine is broken in each of these ways, and each check gives
	// these fixes, in order. Each is written out, not taken from the code,
	// so a fix that grows a second action fails here.
	const (
		ghFix      = "install gh as its official instructions say: https://github.com/cli/cli#installation"
		rebuildFix = "rebuild prodcaptain from a clean checkout of its source: go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain"
	)
	want := map[string][]string{
		"tool.git":       {"install git with xcode-select --install"},
		"tool.gh":        {ghFix},
		"tool.claude":    {"prodcaptain install-cli claude"},
		"tool.codex":     {"prodcaptain install-cli codex"},
		UnusedCLIsCheck:  {"prodcaptain install-cli --prune"},
		GHAuthCheck:      {ghFix},
		GHProjectCheck:   {ghFix},
		APIKeysCheck:     {"unset OPENAI_API_KEY"},
		SkillsCheck:      {rebuildFix, rebuildFix, rebuildFix},
		"profiles":       {"correct the path the error names in " + filepath.Join(e.Home, "projects", "bad.json")},
		ProfileDocsCheck: {"restore docs/brief.md in " + worktree},
		SandboxCheck: {"checks can't run until every boundary holds: read the self-test's detail (prodcaptain doctor --json); a probe it calls inconclusive, such as the network probe with no network, needs running again where it can complete; " +
			"a boundary the sandbox let through is a ProdCaptain issue to report, with this macOS version and that detail (ADR-014)"},
		AccountsCheck: {"prodcaptain account remove codex 2"},
		SignInCheck:   {"prodcaptain account login claude 1", "prodcaptain install-cli codex"},
	}
	rep := Default.Doctor(context.Background(), e)
	got := byID(rep.Checks)
	for id, fixes := range want {
		c := got[id]
		var have []string
		for _, p := range c.Problems {
			have = append(have, p.Fix)
			if p.Message == "" {
				t.Errorf("%s: %+v; want a message with the fix", id, p)
			}
		}
		if (c.Status != StatusProblem && c.Status != StatusWarning) || !slices.Equal(have, fixes) {
			t.Errorf("%s: %s with fixes %q; want a warning or problem with exactly %q", id, c.Status, have, fixes)
		}
	}
	// A fix that is a command the extension runs carries it as its action,
	// the same command as its text; no other fix has one.
	wantActions := map[string][]string{"prodcaptain account login claude 1": {"account", "login", "claude", "1"}}
	for _, c := range rep.Checks {
		for _, p := range c.Problems {
			if want := wantActions[p.Fix]; !slices.Equal(p.Action, want) {
				t.Errorf("%s: the fix %q has the action %q, want %q", c.ID, p.Fix, p.Action, want)
			}
		}
	}
	// Any other check that finds something here still lists it with a fix.
	for _, c := range rep.Checks {
		if _, listed := want[c.ID]; listed || (c.Status != StatusProblem && c.Status != StatusWarning) {
			continue
		}
		if len(c.Problems) == 0 {
			t.Errorf("%s is a %s with nothing listed: %+v", c.ID, c.Status, c)
		}
		for _, p := range c.Problems {
			if p.Message == "" || strings.TrimSpace(p.Fix) == "" {
				t.Errorf("%s: %+v; want a message and its fix", c.ID, p)
			}
		}
	}
}

// The copies under cli/ that no pin and no unfinished run uses are listed,
// with install-cli --prune as their fix; the pinned copy is not.
func TestUnusedCLIsCheck(t *testing.T) {
	t.Parallel()
	e := testEnv(t, "")
	if r := checkUnusedCLIs(context.Background(), e); r.Status != StatusOK {
		t.Errorf("no cli/ folder: %+v; want ok", r)
	}
	old := agentcli.VersionDir(e.Home, "codex", "0.100.0")
	for _, d := range []string{old, agentcli.VersionDir(e.Home, "claude", PinnedClaudeVersion)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := checkUnusedCLIs(context.Background(), e)
	if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Summary, old) || strings.Contains(r.Summary, PinnedClaudeVersion) || r.Problems[0].Fix != PruneFix {
		t.Errorf("an old copy: %+v; want a warning naming %s only, fixed by %s", r, old, PruneFix)
	}

	// An unfinished run whose recorded CLI is in an old version folder keeps
	// that folder off the list (R3-1).
	used := agentcli.VersionDir(e.Home, "codex", "0.150.0")
	if err := os.MkdirAll(filepath.Join(used, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	pins := profile.NewPins(profile.Defaults(), []byte(`{"id": "demo"}`))
	pins.CLIs = map[string]profile.CLIPin{"codex": {Path: filepath.Join(used, "bin", "codex"), Version: "0.150.0", Source: agentcli.SourceProdCaptain}}
	runDir, run, err := runs.Create(runs.Spec{Home: e.Home, Workflow: "flow", Project: "demo", Worktree: t.TempDir(), Version: "test", Pins: pins,
		Content: fstest.MapFS{"workflows/flow-v1.0.yaml": {Data: []byte("name: flow\nsteps:\n  - id: s\n    command: \"true\"\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	if r := checkUnusedCLIs(context.Background(), e); r.Status != StatusWarning || !slices.Equal(r.Detail.([]string), []string{old}) {
		t.Errorf("with an unfinished run on %s: %+v; want only %s listed", used, r, old)
	}

	// Its pins missing, or not valid JSON: nothing says which copies it
	// uses, and it can't be resumed. The fix abandons it, which clears the
	// warning (R3-2).
	// The cases run in this order, which leaves no pins file for the folder
	// case below: a map's random order made "not valid JSON" write it back.
	pinsFile := filepath.Join(runDir, profile.PinsFile)
	for _, c := range []struct {
		name   string
		broken func() error
	}{
		{"not valid JSON", func() error { return os.WriteFile(pinsFile, []byte("{"), 0o600) }},
		{"missing", func() error { return os.Remove(pinsFile) }},
	} {
		if err := c.broken(); err != nil {
			t.Fatal(err)
		}
		r := checkUnusedCLIs(context.Background(), e)
		if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Summary, "run "+run.ID+": its pins "+pinsFile) || r.Problems[0].Fix != "prodcaptain abandon "+run.ID {
			t.Errorf("pins %s: %+v; want a warning naming the run and its pins, fixed by prodcaptain abandon %s", c.name, r, run.ID)
		}
	}
	// Pins that fail to read for another reason, here a folder in their
	// place, may be intact once read again: no abandon or stop, and the
	// warning names the error with the filesystem fix (R6-2).
	if err := os.Mkdir(pinsFile, 0o755); err != nil {
		t.Fatal(err)
	}
	if r := checkUnusedCLIs(context.Background(), e); r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Summary, pinsFile) ||
		strings.HasPrefix(r.Problems[0].Fix, "prodcaptain ") || !strings.HasSuffix(r.Problems[0].Fix, "readable, as the error names") {
		t.Errorf("pins a folder: %+v; want the filesystem fix, not abandon or stop", r)
	}
	if err := os.Remove(pinsFile); err != nil {
		t.Fatal(err)
	}

	// While its driver holds its lock the run is running, which abandon
	// refuses: the fix is to stop it (R4-1). Once the driver ends, as stop
	// makes it, the fix is abandon again. (The test holds the lock itself,
	// so it releases it rather than run stop, which would signal the holder.)
	if pid, err := runlock.Acquire(runDir); err != nil || pid != 0 {
		t.Fatalf("hold the run's lock: %d, %v", pid, err)
	}
	if r := checkUnusedCLIs(context.Background(), e); r.Status != StatusWarning || len(r.Problems) != 1 || r.Problems[0].Fix != "prodcaptain stop "+run.ID || !slices.Equal(r.Problems[0].Action, []string{"stop", run.ID}) ||
		!strings.Contains(r.Summary, "it is running: stop it, then abandon it") {
		t.Errorf("pins missing, run running: %+v; want a warning fixed by prodcaptain stop %s", r, run.ID)
	}
	if _, err := runs.Abandon(runDir); err == nil {
		t.Fatal("abandon of a running run succeeded; the test needs it refused")
	}
	runlock.Delete(runDir)
	if r := checkUnusedCLIs(context.Background(), e); r.Status != StatusWarning || len(r.Problems) != 1 || r.Problems[0].Fix != "prodcaptain abandon "+run.ID ||
		!slices.Equal(r.Problems[0].Action, []string{"abandon", run.ID}) {
		t.Errorf("pins missing, run no longer running: %+v; want prodcaptain abandon %s", r, run.ID)
	}
	if _, err := runs.Abandon(runDir); err != nil {
		t.Fatal(err)
	}
	if r := checkUnusedCLIs(context.Background(), e); r.Status != StatusWarning || !slices.Equal(r.Detail.([]string), []string{old, used}) || r.Problems[0].Fix != PruneFix {
		t.Errorf("after abandoning the run: %+v; want both old copies listed, fixed by %s", r, PruneFix)
	}
}

// Each account's sign-in is asked of its CLI: a subscription account must be
// signed in with its subscription, and one that isn't is a problem fixed by
// prodcaptain account login. A set API-billing variable is left to api_keys.
func TestSignInCheck(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	signInStub(t, bin, "claude", "2.1.332 (Claude Code)", `{"loggedIn":true,"authMethod":"claude.ai"}`, 0)
	signInStub(t, bin, "codex", "codex-cli 0.177.4", "Not logged in", 1)
	e := testEnv(t, bin)
	e.Environ = func() []string { return []string{"ANTHROPIC_API_KEY=x"} }
	r := checkSignIns(context.Background(), e)
	if r.Status != StatusProblem || len(r.Problems) != 1 || !strings.HasPrefix(r.Problems[0].Message, "codex 1: ") || r.Problems[0].Fix != "prodcaptain account login codex 1" ||
		r.Summary != "claude 1: signed in (subscription); codex 1: not signed in" {
		t.Errorf("codex signed out: %+v; want one problem for codex 1, fixed by its account login", r)
	}
	if k := checkAPIKeys(context.Background(), e); k.Status != StatusWarning || len(k.Problems) != 1 || !strings.Contains(k.Summary, "ANTHROPIC_API_KEY") || k.Problems[0].Fix != "unset ANTHROPIC_API_KEY" {
		t.Errorf("api_keys: %+v; want a warning naming ANTHROPIC_API_KEY, fixed by unsetting it", k)
	}
	// A name that isn't a shell identifier, which a launcher other than a
	// shell can set, is never pasted as shell syntax: the one fix names each
	// variable to remove (R6-1).
	odd := func() []string { return []string{"CLAUDE_CODE_USE_X; printf unexpected=1", "OPENAI_API_KEY=k"} }
	if k := checkAPIKeys(context.Background(), Env{Environ: odd}); k.Status != StatusWarning || len(k.Problems) != 1 ||
		k.Problems[0].Fix != `remove "CLAUDE_CODE_USE_X; printf unexpected", "OPENAI_API_KEY" from the environment that launches prodcaptain` {
		t.Errorf("api_keys with a name that isn't a shell identifier: %+v; want one fix naming both variables, with no unset", k)
	}

	// The status command runs on the CLI a run launches: the pinned build on
	// PATH, not an off-pin one before it (R1-1).
	off, pinned := t.TempDir(), t.TempDir()
	signInStub(t, off, "claude", "2.1.300 (Claude Code)", `{"loggedIn":false,"authMethod":"none"}`, 1)
	signInStub(t, pinned, "claude", PinnedClaudeVersion+" (Claude Code)", `{"loggedIn":true,"authMethod":"claude.ai"}`, 0)
	e = testEnv(t, off+":"+pinned)
	e.Environ = func() []string { return nil }
	if r := checkSignIns(context.Background(), e); r.Status != StatusOK || !strings.HasPrefix(r.Summary, "claude 1: signed in (subscription)") {
		t.Errorf("an off-pin claude before the pinned one: %+v; want claude 1 signed in, as the pinned one reports", r)
	}

	// A status command that gives no status document can't be fixed by
	// signing in: its fix is the pinned build.
	signInStub(t, pinned, "claude", PinnedClaudeVersion+" (Claude Code)", "unknown command: auth", 0)
	if r := checkSignIns(context.Background(), e); r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Fix != "prodcaptain install-cli claude" {
		t.Errorf("no status document: %+v; want one problem fixed by prodcaptain install-cli claude", r)
	}

	// Codex's status without a sign-in state, such as an unknown command, is
	// no sign-in to fix: its fix is the pinned build (R2-1).
	signInStub(t, pinned, "codex", "codex-cli "+PinnedCodexVersion, "error: unrecognized subcommand 'login'", 2)
	if r := checkSignIns(context.Background(), e); r.Status != StatusProblem || len(r.Problems) != 2 || r.Problems[1].Fix != "prodcaptain install-cli codex" {
		t.Errorf("codex without a sign-in state: %+v; want its problem fixed by prodcaptain install-cli codex", r)
	}

	// With an override selecting the CLI, no install changes what runs: the
	// problem names the override and its value, and the fix unsets it (R2-2).
	overridden := filepath.Join(pinned, "claude")
	vars := map[string]string{"PATH": off + ":" + pinned, "HOME": e.Getenv("HOME"), "PRODCAPTAIN_CLAUDE": overridden}
	e.Getenv = func(k string) string { return vars[k] }
	if r := checkSignIns(context.Background(), e); r.Status != StatusProblem || r.Problems[0].Fix != "unset PRODCAPTAIN_CLAUDE" ||
		!strings.HasPrefix(r.Problems[0].Message, "claude 1 (selected by PRODCAPTAIN_CLAUDE="+overridden+"): ") {
		t.Errorf("an override with no status document: %+v; want a problem naming PRODCAPTAIN_CLAUDE=%s, fixed by unsetting it", r, overridden)
	}

	// ProdCaptain's own copy, reporting its pin but with no status document:
	// install-cli takes it as installed while its install.json is there, so
	// the fix removes that record first, and install-cli then replaces the
	// copy (R4-2; TestInstallReplacesABrokenCopyAndCleansCrashedTempFolders
	// covers the replacement). The fix is run as displayed, in a shell, with a
	// home whose path has a space and a quote (R5-1): it removes exactly that
	// record, and the copy is then no longer the CLI a run launches.
	e = testEnv(t, t.TempDir())
	e.Environ = func() []string { return nil }
	parent := t.TempDir()
	decoy := filepath.Join(parent, "Factory")
	write(t, parent, map[string]string{"Factory": "keep\n"})
	e.Home = filepath.Join(parent, "Factory Data", "it's")
	homeVars := map[string]string{"HOME": e.Getenv("HOME"), "PATH": e.Getenv("PATH"), "PRODCAPTAIN_HOME": e.Home}
	e.Getenv = func(k string) string { return homeVars[k] }
	copyDir := agentcli.VersionDir(e.Home, "claude", PinnedClaudeVersion)
	if err := os.MkdirAll(copyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	signInStub(t, copyDir, "claude", PinnedClaudeVersion+" (Claude Code)", "unknown command: auth", 0)
	record := filepath.Join(copyDir, agentcli.InstallFile)
	write(t, copyDir, map[string]string{agentcli.InstallFile: "{}\n"})
	r = checkSignIns(context.Background(), e)
	if r.Status != StatusProblem || len(r.Problems) != 1 || !strings.HasSuffix(r.Problems[0].Fix, " && prodcaptain install-cli claude") ||
		!strings.HasPrefix(r.Problems[0].Message, "claude 1 (ProdCaptain's copy at "+filepath.Join(copyDir, "claude")+"): ") {
		t.Fatalf("ProdCaptain's copy with no status document: %+v; want a problem naming the copy, fixed by removing %s and reinstalling", r, record)
	}
	bin, called := t.TempDir(), filepath.Join(t.TempDir(), "called")
	if err := os.WriteFile(filepath.Join(bin, "prodcaptain"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > '"+called+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sh := exec.Command("/bin/sh", "-c", r.Problems[0].Fix)
	sh.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	if out, err := sh.CombinedOutput(); err != nil {
		t.Fatalf("the fix %q failed: %v: %s", r.Problems[0].Fix, err, out)
	}
	if _, err := os.Stat(record); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after the fix, %s: %v; want it removed", record, err)
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Errorf("the fix touched %s, a path before the space: %v", decoy, err)
	}
	if got, err := os.ReadFile(called); err != nil || string(got) != "install-cli claude\n" {
		t.Errorf("the fix ran prodcaptain with %q, %v; want install-cli claude", got, err)
	}
	if r := checkSignIns(context.Background(), e); r.Status != StatusOK || !strings.HasPrefix(r.Summary, "claude 1: not checked") {
		t.Errorf("after the fix: %+v; want the copy no longer used", r)
	}

	// An account whose CLI isn't installed is not asked; tool.<cli> reports it.
	e = testEnv(t, t.TempDir())
	e.Environ = func() []string { return []string{"PATH=/bin"} }
	if r := checkSignIns(context.Background(), e); r.Status != StatusOK || r.Summary != "claude 1: not checked; codex 1: not checked" {
		t.Errorf("no CLIs: %+v; want ok, neither account checked", r)
	}
	if k := checkAPIKeys(context.Background(), e); k.Status != StatusOK {
		t.Errorf("api_keys with none set: %+v; want ok", k)
	}
}

// The shipped skills each have their name, an X.Y.Z version and every file
// they require; a broken one is a problem per fault.
func TestSkillsCheck(t *testing.T) {
	t.Parallel()
	if r := checkSkills(context.Background(), Env{}); r.Status != StatusOK {
		t.Errorf("the shipped skills: %+v; want ok", r)
	}
	content := fstest.MapFS{
		"skills/good/SKILL.md":         {Data: []byte("---\nname: good\nversion: 1.0.0\nrequires:\n  - { path: ../other/x.sh, optional: false }\n  - { path: .claude/t.md, optional: true }\n---\n")},
		"skills/other/x.sh":            {Data: []byte("")},
		"skills/other/SKILL.md":        {Data: []byte("---\nname: wrong\nversion: \"1.0\"\nrequires:\n  - { path: scripts/gone.sh, optional: false }\n  - { path: ../../go.mod, optional: false }\n  - { path: /etc/hosts, optional: false }\n---\n")},
		"skills/empty/references/a.md": {Data: []byte("")},
		"skills/folder/SKILL.md":       {Data: []byte("---\nname: folder\nversion: 1.0.0\nrequires:\n  - { path: refs, optional: false }\n  - { path: \"\", optional: false }\n---\n")},
		"skills/folder/refs/a.md":      {Data: []byte("")},
		"skills/open/SKILL.md":         {Data: []byte("---\nname: open\nversion: 1.0.0\nrequires:\n  - { path: gone.sh, optional: false }\n")},
		"skills/dashes/SKILL.md":       {Data: []byte("---\nname: dashes\nversion: 1.0.0\nrequires:\n  - { path: gone.sh, optional: false }\n---x\n")},
	}
	r := checkSkills(context.Background(), Env{Content: content})
	var got []string
	for _, p := range r.Problems {
		got = append(got, p.Message)
		if p.Fix != rebuildSkillsFix {
			t.Errorf("%q: fix %q; want %q", p.Message, p.Fix, rebuildSkillsFix)
		}
	}
	want := []string{
		"skill dashes: its SKILL.md has no front matter between two --- lines",
		"skill empty: no SKILL.md",
		"skill folder: it requires refs, and skills/folder/refs is not shipped as a file",
		"skill folder: it requires an empty path",
		"skill open: its SKILL.md has no front matter between two --- lines",
		`skill other: its front matter names "wrong", not its folder's name "other"`,
		`skill other: its front matter's version is "1.0", not X.Y.Z`,
		"skill other: it requires scripts/gone.sh, and skills/other/scripts/gone.sh is not shipped as a file",
		"skill other: it requires ../../go.mod, which is outside the shipped skills",
		"skill other: it requires /etc/hosts, which is outside the shipped skills",
	}
	if r.Status != StatusProblem || len(got) != len(want) {
		t.Fatalf("broken skills: %+v; want %d problems", r, len(want))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d: %q; want %q", i, got[i], want[i])
		}
	}
}

// A valid profile's contract document missing from its worktree, or there as
// the wrong type (a folder for adr_dir, a file for any other role), is a
// warning naming it, with the profile to correct if the path is wrong; with a
// worktree given, only that checkout's profile is read. An adr_dir folder
// that doesn't exist is no ADR yet, and no warning (#191).
func TestProfileDocsCheck(t *testing.T) {
	t.Parallel()
	e := testEnv(t, "")
	worktree, other, swapped := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, worktree, map[string]string{"docs/brief.md": "# Brief\n"})
	write(t, swapped, map[string]string{"docs/brief.md/x": "", "docs/adr": "not a folder\n"})
	doc := func(id, wt string) string {
		return `{"version": 1, "id": "` + id + `", "worktree": "` + wt + `", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "adr_dir", "path": "docs/adr/"}]}}`
	}
	write(t, e.Home, map[string]string{"projects/p.json": doc("p", worktree), "projects/q.json": doc("q", other), "projects/s.json": doc("s", swapped)})
	r := checkProfileDocs(context.Background(), e)
	correct := func(id string) string {
		return "; if the path is wrong, correct it under context.docs in " + filepath.Join(e.Home, "projects", id+".json")
	}
	want := []Problem{
		{Message: "profile q: its brief document docs/brief.md is missing from " + other + correct("q"), Fix: "restore docs/brief.md in " + other},
		{Message: "profile s: its brief document docs/brief.md is not a file in " + swapped + correct("s"), Fix: "restore docs/brief.md in " + swapped},
		{Message: "profile s: its adr_dir document docs/adr/ is not a folder in " + swapped + correct("s"), Fix: "restore docs/adr/ in " + swapped},
	}
	if r.Status != StatusWarning || !reflect.DeepEqual(r.Problems, want) {
		t.Errorf("missing documents: %+v; want warnings %+v", r, want)
	}
	e.Worktree = other
	if r := checkProfileDocs(context.Background(), e); !reflect.DeepEqual(r.Problems, want[:1]) {
		t.Errorf("for %s only: %+v; want %+v", other, r, want[0])
	}
	// p's brief is there and it has no ADR yet: nothing to warn of.
	e.Worktree = worktree
	if r := checkProfileDocs(context.Background(), e); r.Status != StatusOK || len(r.Problems) != 0 {
		t.Errorf("for %s, with no ADR yet: %+v; want no problem", worktree, r)
	}
}
