package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/extension"
	"prodcaptain/internal/skills"
)

// A test binary is built without the release tag, so it carries no VSIX:
// extension install refuses in the envelope, with the checkout's install as
// the next action. A missing or extra subcommand is a usage error.
func TestExtensionInstallRefusesWithoutEmbeddedVSIX(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"PATH": "/usr/bin:/bin"}
	code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "extension", "install", "--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindExtensionRefused || d.Error.Next != extension.SourceBuild {
		t.Errorf("extension install on a source build: exit %d, %s; want %s with the checkout's install as next", code, stdout, KindExtensionRefused)
	}
	for _, args := range [][]string{{"extension"}, {"extension", "install", "extra"}, {"extension", "remove"}} {
		if code, _, stderr := invoke(t, "darwin", "arm64", vars, "", args...); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
			t.Errorf("%v: exit %d, %q; want %s", args, code, stderr, KindInvalidInput)
		}
	}
}

// With a VSIX, extension install runs the code command it finds on PATH on
// a file holding the VSIX.
func TestExtensionInstallRunsCodeFromPath(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	installed := filepath.Join(t.TempDir(), "installed.vsix")
	script := "#!/bin/sh\ncp \"$2\" '" + installed + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "code"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"PATH": bin + ":/usr/bin:/bin"}
	var stdout, stderr bytes.Buffer
	e := env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, extension: []byte("release vsix")}
	if code := run([]string{"extension", "install"}, &stdout, &stderr, e); code != 0 {
		t.Fatalf("extension install: exit %d, %s", code, stderr.String())
	}
	if got, err := os.ReadFile(installed); err != nil || string(got) != "release vsix" {
		t.Errorf("code installed %q (%v), want the embedded VSIX", got, err)
	}
	if !strings.Contains(stdout.String(), "Reload Window") {
		t.Errorf("stdout %q doesn't say to reload the window", stdout.String())
	}
}

// skills link links every shipped skill into ~/.claude/skills and
// $CODEX_HOME/skills through <home>/skills/current, leaves a foreign entry
// untouched and says so, and a second run links nothing new.
func TestSkillsLinkCommand(t *testing.T) {
	t.Parallel()
	home, bfHome, codexHome := t.TempDir(), t.TempDir(), t.TempDir()
	vars := map[string]string{"HOME": home, "PRODCAPTAIN_HOME": bfHome, "CODEX_HOME": codexHome, "PATH": "/usr/bin:/bin"}
	foreign := filepath.Join(home, ".claude", "skills", "code-review")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(bfHome, "skills", "current")
	for i, want := range []string{skills.Linked, skills.AlreadyLinked} {
		code, stdout, stderr := invoke(t, "darwin", "arm64", vars, "", "skills", "link", "--json")
		d := decode(t, stdout)
		if code != 0 || d.Error != nil {
			t.Fatalf("run %d: exit %d, %s %s", i+1, code, stdout, stderr)
		}
		var res skills.Result
		if err := json.Unmarshal(d.Result, &res); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, lk := range res.Links {
			got[lk.Path] = lk.Status
		}
		for _, p := range []string{filepath.Join(home, ".claude", "skills", "develop-gh"), filepath.Join(codexHome, "skills", "develop-gh"), filepath.Join(codexHome, "skills", "code-review")} {
			if got[p] != want {
				t.Errorf("run %d: %s is %q, want %q", i+1, p, got[p], want)
			}
		}
		if got[foreign] != skills.Foreign {
			t.Errorf("run %d: the foreign %s is %q, want %q", i+1, foreign, got[foreign], skills.Foreign)
		}
		if to, err := os.Readlink(filepath.Join(home, ".claude", "skills", "develop-gh")); err != nil || to != filepath.Join(current, "develop-gh") {
			t.Errorf("run %d: develop-gh -> %q (%v), want current/develop-gh", i+1, to, err)
		}
		if info, err := os.Lstat(foreign); err != nil || !info.IsDir() {
			t.Errorf("run %d: the foreign entry was changed (%v)", i+1, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "develop-gh", "SKILL.md")); err != nil {
		t.Errorf("develop-gh's SKILL.md is not readable through the link: %v", err)
	}
	_, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "skills", "link")
	if !strings.Contains(stdout, "left untouched: "+foreign) {
		t.Errorf("stdout doesn't report the foreign entry:\n%s", stdout)
	}
}

// --from links a checkout's skills, taken from the working directory when
// relative; a flag without its value, or another flag, is a usage error.
func TestSkillsLinkFrom(t *testing.T) {
	t.Parallel()
	home, bfHome, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, cwd, map[string]string{"checkout/skills/mine/SKILL.md": "mine"})
	vars := map[string]string{"HOME": home, "PRODCAPTAIN_HOME": bfHome, "PATH": "/usr/bin:/bin"}
	for _, args := range [][]string{{"skills", "link", "--from", "checkout", "--json"}, {"skills", "link", "--from=checkout", "--json"}} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, cwd, args...)
		d := decode(t, stdout)
		var res skills.Result
		if code != 0 || d.Error != nil || json.Unmarshal(d.Result, &res) != nil || res.Source != filepath.Join(cwd, "checkout", "skills") {
			t.Errorf("%v: exit %d, %s; want the checkout's skills linked", args, code, stdout)
		}
	}
	if to, err := os.Readlink(filepath.Join(home, ".codex", "skills", "mine")); err != nil || to != filepath.Join(bfHome, "skills", "current", "mine") {
		t.Errorf("~/.codex/skills/mine -> %q (%v), want current/mine", to, err)
	}
	for _, args := range [][]string{{"skills"}, {"skills", "link", "--from"}, {"skills", "link", "--from="}, {"skills", "link", "--force"}, {"skills", "link", "--from", "a", "--from", "b"}} {
		if code, _, stderr := invoke(t, "darwin", "arm64", vars, cwd, args...); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
			t.Errorf("%v: exit %d, %q; want %s", args, code, stderr, KindInvalidInput)
		}
	}
	code, stdout, _ := invoke(t, "darwin", "arm64", vars, cwd, "skills", "link", "--from", ".", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindSkillsLinkRefused {
		t.Errorf("--from a folder without skills: exit %d, %s; want %s", code, stdout, KindSkillsLinkRefused)
	}
}
