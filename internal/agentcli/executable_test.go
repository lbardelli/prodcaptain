package agentcli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stubCLI writes an executable called name into dir that reports version.
func stubCLI(t *testing.T, dir, name, version string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '"+version+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// installCopy makes ProdCaptain's copy of the pinned name under home, as
// install-cli leaves it: the version folder with its executable and
// install.json.
func installCopy(t *testing.T, home, name string) string {
	t.Helper()
	dir := VersionDir(home, name, Pins[name].Version)
	path := stubCLI(t, filepath.Join(dir, filepath.Dir(CopyEntrypoint(name))), filepath.Base(CopyEntrypoint(name)), Pins[name].Version)
	if err := os.WriteFile(filepath.Join(dir, InstallFile), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestResolveOrder: the CLI a run launches is, in order, the override,
// ProdCaptain's copy, a PATH install at the pinned version, then any other.
func TestResolveOrder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "prodcaptain")
	offPin := stubCLI(t, filepath.Join(root, "first"), "claude", "2.1.300 (Claude Code)")
	onPin := stubCLI(t, filepath.Join(root, "second"), "claude", PinnedClaudeVersion+" (Claude Code)")
	override := stubCLI(t, filepath.Join(root, "stub"), "claude", "9.9.9 (stub)")
	installCopy(t, home, "claude")

	for _, tc := range []struct {
		name     string
		vars     map[string]string
		copy     bool
		want     Resolution
		launches string
	}{
		{"the override first", map[string]string{"PRODCAPTAIN_CLAUDE": override, "PATH": filepath.Dir(onPin)}, true,
			Resolution{Path: override, Version: "9.9.9", Source: SourceOverride}, override},
		{"ProdCaptain's copy before another version on PATH", map[string]string{"PATH": filepath.Dir(offPin)}, true,
			Resolution{Path: filepath.Join(VersionDir(home, "claude", PinnedClaudeVersion), "claude"), Version: PinnedClaudeVersion, Source: SourceProdCaptain},
			filepath.Join(VersionDir(home, "claude", PinnedClaudeVersion), "claude")},
		{"the pinned version on PATH before another earlier on PATH", map[string]string{"PATH": filepath.Dir(offPin) + ":" + filepath.Dir(onPin)}, false,
			Resolution{Path: onPin, Version: PinnedClaudeVersion, Source: SourcePath}, "claude"},
		{"another version, off the pin", map[string]string{"PATH": filepath.Dir(offPin)}, false,
			Resolution{Path: offPin, Version: "2.1.300", Source: SourceOffPin}, "claude"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := home
			if !tc.copy {
				h = filepath.Join(t.TempDir(), "empty")
			}
			tc.vars["PRODCAPTAIN_HOME"] = h
			getenv := func(k string) string { return tc.vars[k] }
			got, err := Resolve(context.Background(), "claude", getenv)
			if err != nil || got != tc.want {
				t.Fatalf("Resolve = %+v, %v; want %+v", got, err, tc.want)
			}
			if got := Executable("claude", getenv); got != tc.launches {
				t.Errorf("Executable = %s, want %s", got, tc.launches)
			}
		})
	}

	t.Run("nothing at all", func(t *testing.T) {
		t.Parallel()
		_, err := Resolve(context.Background(), "codex", func(k string) string {
			return map[string]string{"PATH": filepath.Join(root, "none"), "PRODCAPTAIN_HOME": home}[k]
		})
		if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "prodcaptain install-cli codex") {
			t.Errorf("Resolve = %v, want not found, naming install-cli", err)
		}
	})
}

// A version folder without install.json is no installed copy: install-cli
// failed or never finished there.
func TestInstalledCopyNeedsItsRecord(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	stubCLI(t, VersionDir(home, "claude", PinnedClaudeVersion), "claude", PinnedClaudeVersion)
	if got := InstalledCopy(home, "claude"); got != "" {
		t.Errorf("InstalledCopy = %q without install.json, want none", got)
	}
}

// A Codex child running ProdCaptain's copy gets the copy's bin/ and
// codex-path/ at the front of PATH; any other executable gets nothing.
func TestCopyEnv(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	codex := installCopy(t, home, "codex")
	dir := VersionDir(home, "codex", PinnedCodexVersion)
	want := []string{"PATH=" + filepath.Join(dir, "bin") + ":" + filepath.Join(dir, "codex-path") + ":/usr/bin"}
	if got := CopyEnv(codex, "/usr/bin"); !slices.Equal(got, want) {
		t.Errorf("CopyEnv(copy) = %v, want %v", got, want)
	}
	other := stubCLI(t, filepath.Join(t.TempDir(), "bin"), "codex", "codex-cli 0.1")
	for _, path := range []string{other, installCopy(t, home, "claude"), "codex"} {
		if got := CopyEnv(path, "/usr/bin"); got != nil {
			t.Errorf("CopyEnv(%s) = %v, want nil", path, got)
		}
	}
}

// A version probe runs with the provider's update-disabling setting:
// DISABLE_UPDATES=1 for Claude, -c check_for_update_on_startup=false first
// for Codex.
func TestProbeVersionDisablesUpdates(t *testing.T) {
	t.Parallel()
	for provider, want := range map[string]string{
		"claude": "DISABLE_UPDATES=1 --version\n",
		"codex":  "DISABLE_UPDATES= -c check_for_update_on_startup=false --version\n",
	} {
		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		path := filepath.Join(dir, provider)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"DISABLE_UPDATES=$DISABLE_UPDATES $*\" >> '"+log+"'\necho 1.2.3\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if v, err := ProbeVersion(context.Background(), provider, path, []string{"PATH=/usr/bin:/bin"}); err != nil || v != "1.2.3" {
			t.Fatalf("%s: ProbeVersion = %q, %v", provider, v, err)
		}
		if got, _ := os.ReadFile(log); string(got) != want {
			t.Errorf("%s probe ran as %q, want %q", provider, got, want)
		}
	}
}
