package agentcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// executableVars are the variables that name the program to run in place of
// each agent CLI, so a test can stand in a stub (architecture, Pinned CLI
// versions).
var executableVars = map[string]string{"claude": "PRODCAPTAIN_CLAUDE", "codex": "PRODCAPTAIN_CODEX"}

// OverrideVariable is the variable that names the program run in place of
// the agent CLI called name, or "" for another program.
func OverrideVariable(name string) string { return executableVars[name] }

// InstallFile is the record install-cli writes in each version folder it
// installs. A version folder without it is not an installed copy.
const InstallFile = "install.json"

// Where an agent CLI that runs came from, in the order Resolve tries them
// (architecture, Pinned CLI versions).
const (
	SourceOverride    = "override"    // PRODCAPTAIN_CLAUDE or PRODCAPTAIN_CODEX, for test stubs
	SourceProdCaptain = "prodcaptain" // ProdCaptain's own copy of the pinned version
	SourcePath        = "path"        // a PATH install that reports the pinned version
	// SourceOffPin is a PATH install of another version. It runs, with a
	// doctor warning, and a quota signal on it only stops the run.
	SourceOffPin = "path_off_pin"
)

// Resolution is the agent CLI a run launches: its path, the version it
// reports (or, for ProdCaptain's copy, the pin it was installed at), and where
// it came from.
type Resolution struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Source  string `json:"source"`
}

// Home is ProdCaptain's folder as getenv gives it: PRODCAPTAIN_HOME, else
// ~/.prodcaptain; "" with neither set.
func Home(getenv func(string) string) string {
	if h := getenv("PRODCAPTAIN_HOME"); h != "" {
		return h
	}
	if h := getenv("HOME"); h != "" {
		return filepath.Join(h, ".prodcaptain")
	}
	return ""
}

// CLIDir is the folder of ProdCaptain's copies of the agent CLIs.
func CLIDir(home string) string { return filepath.Join(home, "cli") }

// VersionDir is the folder of ProdCaptain's copy of a provider's version.
func VersionDir(home, provider, version string) string {
	return filepath.Join(CLIDir(home), provider, version)
}

// CopyEntrypoint is the executable inside a version folder of provider.
func CopyEntrypoint(provider string) string {
	if provider == "codex" {
		return filepath.Join("bin", "codex")
	}
	return provider
}

// InstalledCopy is the executable of ProdCaptain's copy of the pinned version of
// name, when install-cli installed it: its version folder holds install.json
// and the executable. "" otherwise.
func InstalledCopy(home, name string) string {
	pin, ok := Pins[name]
	if !ok || home == "" {
		return ""
	}
	dir := VersionDir(home, name, pin.Version)
	if info, err := os.Lstat(filepath.Join(dir, InstallFile)); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	path := filepath.Join(dir, CopyEntrypoint(name))
	if !isExecutable(path) {
		return ""
	}
	return path
}

// Executable is the program that runs the agent CLI called name, without
// asking any program its version: the one its override variable names, else
// ProdCaptain's installed copy of the pinned version, else name itself, found on
// PATH. A run launches the CLI its pins recorded (Resolve) and falls back to
// this only when they record none. The driver runs in the run folder and
// agents in the worktree, so an override is an absolute path.
func Executable(name string, getenv func(string) string) string {
	if v, ok := executableVars[name]; ok {
		if path := getenv(v); path != "" {
			return path
		}
	}
	if path := InstalledCopy(Home(getenv), name); path != "" {
		return path
	}
	return name
}

// ErrNotFound is an agent CLI with no override, no copy and nothing on PATH.
var ErrNotFound = errors.New("not found")

// Resolve finds the agent CLI a run launches as name, in the pinned order
// (architecture, Pinned CLI versions): PRODCAPTAIN_CLAUDE or PRODCAPTAIN_CODEX;
// ProdCaptain's copy of the pinned version; the first name on PATH that reports
// the pinned version; else the first name on PATH, at whatever version it
// reports. getenv gives the override, the home and PATH.
func Resolve(ctx context.Context, name string, getenv func(string) string) (Resolution, error) {
	pin, pinned := Pins[name]
	if v, ok := executableVars[name]; ok {
		if path := getenv(v); path != "" {
			version, _ := ProbeVersion(ctx, name, path, nil)
			return Resolution{Path: path, Version: version, Source: SourceOverride}, nil
		}
	}
	if path := InstalledCopy(Home(getenv), name); path != "" {
		return Resolution{Path: path, Version: pin.Version, Source: SourceProdCaptain}, nil
	}
	var first *Resolution
	for _, dir := range filepath.SplitList(getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, name)
		if !isExecutable(path) {
			continue
		}
		version, err := ProbeVersion(ctx, name, path, nil)
		if err != nil {
			version = ""
		}
		if pinned && version == pin.Version {
			return Resolution{Path: path, Version: version, Source: SourcePath}, nil
		}
		if first == nil {
			first = &Resolution{Path: path, Version: version, Source: SourceOffPin}
		}
	}
	if first != nil {
		return *first, nil
	}
	return Resolution{}, fmt.Errorf("%s: %w on PATH, and ProdCaptain has no copy: run prodcaptain install-cli %s", name, ErrNotFound, name)
}

// UnrecordedError refuses to run the CLI of provider in a run whose pins
// record none: the run found none when it started, or was last resumed, and
// runs only the CLIs it recorded (ADR-015). A resume records one installed
// since.
func UnrecordedError(provider string) error {
	return fmt.Errorf("the run has no %s CLI recorded, and runs only the CLIs it recorded: install it with prodcaptain install-cli %s, then resume the run", provider, provider)
}

// probeTimeout bounds a --version probe.
const probeTimeout = 30 * time.Second

// versionToken is a version as a CLI prints it: X.Y.Z with any prerelease or
// build suffix, so 0.177.4-alpha.1 is not 0.177.4.
var versionToken = regexp.MustCompile(`\d+\.\d+\.\d+[0-9A-Za-z.+-]*`)

// ReportedVersion is the version in a --version line: "2.1.332" from
// "2.1.332 (Claude Code)", "0.177.4" from "codex-cli 0.177.4".
func ReportedVersion(out string) string { return versionToken.FindString(out) }

// ProbeVersion runs path, the agent CLI of provider, with --version and
// returns the version it reports. env is the probe's whole environment; nil is
// this process's. Either way the probe runs with the provider's
// update-disabling setting (NoUpdate).
func ProbeVersion(ctx context.Context, provider, path string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	noUpdateEnv, noUpdateArgs := NoUpdate(provider)
	cmd := exec.CommandContext(ctx, path, append(noUpdateArgs, "--version")...) // #nosec G204 -- an agent CLI ProdCaptain runs
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = slices.Concat(env, noUpdateEnv)
	// A child the CLI leaves running can hold its output open.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", path, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v := ReportedVersion(line); v != "" {
			return v, nil
		}
	}
	return "", fmt.Errorf("%s --version printed no version", path)
}

// NoUpdateEnv is Claude Code's update-disabling setting, which every agent
// child launches with (ADR-015).
var NoUpdateEnv = []string{"DISABLE_UPDATES=1"}

// CodexNoUpdateArgs are Codex's update-disabling setting, which every Codex
// child launches with (ADR-015).
var CodexNoUpdateArgs = []string{"-c", "check_for_update_on_startup=false"}

// NoUpdate is the update-disabling setting of provider's CLI, which every
// process ProdCaptain starts from it carries (ADR-015): the environment entries
// to add, and the arguments that go first, right after the executable. Both
// are nil for any other program.
func NoUpdate(provider string) (env, args []string) {
	switch provider {
	case "claude":
		return slices.Clone(NoUpdateEnv), nil
	case "codex":
		return nil, slices.Clone(CodexNoUpdateArgs)
	}
	return nil, nil
}

// CopyEnv is what a child that runs executable needs from ProdCaptain's copy:
// for a Codex copy, its bin/ and codex-path/ at the front of PATH, before
// path (architecture, Pinned CLI versions). Nil for anything else.
func CopyEnv(executable, path string) []string {
	if filepath.Base(executable) != "codex" || filepath.Base(filepath.Dir(executable)) != "bin" {
		return nil
	}
	dir := filepath.Dir(filepath.Dir(executable))
	if _, err := os.Lstat(filepath.Join(dir, InstallFile)); err != nil {
		return nil
	}
	front := filepath.Join(dir, "bin") + string(filepath.ListSeparator) + filepath.Join(dir, "codex-path")
	if path != "" {
		front += string(filepath.ListSeparator) + path
	}
	return []string{"PATH=" + front}
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}
