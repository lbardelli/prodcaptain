package doctor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/factory/sandbox"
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
	results, err := Default.Run(context.Background(), e, []string{"tool.git", "tool.gh", "tool.claude", "tool.codex"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"tool.git":    "install git with xcode-select --install",
		"tool.gh":     ghInstallFix,
		"tool.claude": "prodcaptain install-cli claude",
		"tool.codex":  "prodcaptain install-cli codex",
	}
	for _, r := range results {
		if r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Fix != want[r.ID] {
			t.Errorf("%s missing: %+v; want one problem whose fix is %q", r.ID, r, want[r.ID])
		}
	}
	if !strings.Contains(ghInstallFix, "https://github.com/cli/cli#installation") {
		t.Errorf("gh's fix %q; want its official instructions", ghInstallFix)
	}

	// Off its pin, with no copy of ProdCaptain's: a warning, with the install.
	e = testEnv(t, stubTools(t, map[string]string{"claude": "2.1.300 (Claude Code)", "codex": "codex-cli 0.170.0"}))
	results, err = Default.Run(context.Background(), e, []string{"tool.claude", "tool.codex"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		name := strings.TrimPrefix(r.ID, "tool.")
		if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.HasPrefix(r.Summary, "no pinned build of "+name+" ") || r.Problems[0].Fix != "prodcaptain install-cli "+name {
			t.Errorf("%s off its pin: %+v; want a warning that no pinned build was found, fixed by install-cli", r.ID, r)
		}
	}
}

// On a machine where every check that can find something wrong does, each
// warning and problem doctor lists has one fix action (J1.2, P30).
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

	rep := Default.Doctor(context.Background(), e)
	found := map[string]bool{}
	for _, c := range rep.Checks {
		if c.Status != StatusProblem && c.Status != StatusWarning {
			continue
		}
		if len(c.Problems) == 0 {
			t.Errorf("%s is a %s with nothing listed: %+v", c.ID, c.Status, c)
		}
		for _, p := range c.Problems {
			if p.Message == "" || strings.TrimSpace(p.Fix) == "" || strings.Contains(p.Fix, "\n") {
				t.Errorf("%s: %+v; want a message and one fix action", c.ID, p)
			}
		}
		found[c.ID] = true
	}
	// The machine is broken in each of these ways, so the test covers them.
	for _, id := range []string{"tool.git", "tool.gh", "tool.claude", "tool.codex", UnusedCLIsCheck, GHAuthCheck, GHProjectCheck, APIKeysCheck,
		SkillsCheck, "profiles", ProfileDocsCheck, SandboxCheck, AccountsCheck, SignInCheck} {
		if !found[id] {
			t.Errorf("%s found nothing wrong on this machine; want it to: %+v", id, byID(rep.Checks)[id])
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
	if k := checkAPIKeys(context.Background(), e); k.Status != StatusWarning || len(k.Problems) != 1 || !strings.Contains(k.Summary, "ANTHROPIC_API_KEY") || !strings.Contains(k.Problems[0].Fix, "unset ANTHROPIC_API_KEY") {
		t.Errorf("api_keys: %+v; want a warning naming ANTHROPIC_API_KEY, fixed by unsetting it", k)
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
		"skill empty: no SKILL.md",
		`skill other: its front matter names "wrong", not its folder's name "other"`,
		`skill other: its front matter's version is "1.0", not X.Y.Z`,
		"skill other: it requires scripts/gone.sh, and skills/other/scripts/gone.sh is not shipped",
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

// A valid profile's contract document missing from its worktree is a
// warning naming it, with the profile to correct; with a worktree given,
// only that checkout's profile is read.
func TestProfileDocsCheck(t *testing.T) {
	t.Parallel()
	e := testEnv(t, "")
	worktree, other := t.TempDir(), t.TempDir()
	write(t, worktree, map[string]string{"docs/brief.md": "# Brief\n"})
	doc := func(id, wt string) string {
		return `{"version": 1, "id": "` + id + `", "worktree": "` + wt + `", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "adr_dir", "path": "docs/adr/"}]}}`
	}
	write(t, e.Home, map[string]string{"projects/p.json": doc("p", worktree), "projects/q.json": doc("q", other)})
	r := checkProfileDocs(context.Background(), e)
	var msgs []string
	for _, p := range r.Problems {
		msgs = append(msgs, p.Message)
	}
	want := []string{
		"profile p: its adr_dir document docs/adr/ is missing from " + worktree,
		"profile q: its brief document docs/brief.md is missing from " + other,
		"profile q: its adr_dir document docs/adr/ is missing from " + other,
	}
	if r.Status != StatusWarning || !slices.Equal(msgs, want) || !strings.Contains(r.Problems[0].Fix, filepath.Join(e.Home, "projects", "p.json")) {
		t.Errorf("missing documents: %+v; want warnings %q", r, want)
	}
	e.Worktree = worktree
	if r := checkProfileDocs(context.Background(), e); len(r.Problems) != 1 || r.Problems[0].Message != want[0] {
		t.Errorf("for %s only: %+v; want %q", worktree, r, want[0])
	}
}
