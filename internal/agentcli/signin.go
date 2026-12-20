package agentcli

import (
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/accounts"
)

// The sign-in folder variables (E5). Account 1 leaves them unset, so the CLI
// uses its default folder; accounts 2 and 3 set them (ADR-008).
const (
	claudeConfigDirEnv = "CLAUDE_CONFIG_DIR"
	codexHomeEnv       = "CODEX_HOME"
)

// envValue is the value env gives name, the last one when it repeats, or ""
// when env doesn't set it.
func envValue(env []string, name string) string {
	value := ""
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, name+"="); ok {
			value = v
		}
	}
	return value
}

// signInFolder is the sign-in folder of a child CLI started with env: the
// folder variable names, else defaultName under the child's HOME, else under
// the user's home folder.
func signInFolder(env []string, variable, defaultName string) (string, error) {
	if dir := envValue(env, variable); dir != "" {
		return dir, nil
	}
	home := envValue(env, "HOME")
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(home, defaultName), nil
}

// claudeConfigDir is the Claude sign-in folder of a child started with env.
func claudeConfigDir(env []string) (string, error) {
	return signInFolder(env, claudeConfigDirEnv, ".claude")
}

// codexHome is the Codex sign-in folder of a child started with env.
func codexHome(env []string) (string, error) {
	return signInFolder(env, codexHomeEnv, ".codex")
}

// signInGuard is the machine-wide path guard for a child started with env.
// It knows the sign-in folders of both the child's environment (its HOME,
// sign-in folder variables and PRODCAPTAIN_HOME, else this process's) and this
// process's own, so a folder an account's variable replaces in the child,
// such as the operator's CODEX_HOME, stays guarded.
func signInGuard(env []string) *accounts.Guard {
	getenv := func(name string) string {
		if v := envValue(env, name); v != "" {
			return v
		}
		return os.Getenv(name)
	}
	return accounts.NewGuard(Home(getenv), getenv).Merge(accounts.NewGuard(Home(os.Getenv), os.Getenv))
}

// checkSignInStore refuses a store the readers walk, list or open files in,
// such as a sessions/ or projects/ folder, when a sign-in folder lies inside
// where it resolves: walking it could reach that folder (P5). A store linked
// to state outside every sign-in folder passes.
func checkSignInStore(env []string, dir string) error {
	if held, ok := signInGuard(env).ContainsSignIn(dir); ok {
		return &accounts.GuardError{Op: "read", Path: dir, Why: "it holds the sign-in folder " + held}
	}
	return nil
}

// checkSignInRead is the path guard for a read of path inside folder, the
// sign-in folder of provider that a child started with env uses (P5): only
// the reads E5 names pass, and none that a link leads into another sign-in
// folder.
func checkSignInRead(env []string, provider, folder, path string) error {
	return signInGuard(env).CheckReadIn(provider, folder, path)
}

// claudeSignInPath is rel inside the Claude sign-in folder of a child
// started with env, with that folder, once the path guard allows reading it.
func claudeSignInPath(env []string, rel ...string) (folder, path string, err error) {
	if folder, err = claudeConfigDir(env); err != nil {
		return "", "", err
	}
	path = filepath.Join(append([]string{folder}, rel...)...)
	return folder, path, checkSignInRead(env, accounts.Claude, folder, path)
}

// codexSignInPath is rel inside the Codex sign-in folder of a child started
// with env, with that folder, once the path guard allows reading it.
func codexSignInPath(env []string, rel ...string) (folder, path string, err error) {
	if folder, err = codexHome(env); err != nil {
		return "", "", err
	}
	path = filepath.Join(append([]string{folder}, rel...)...)
	return folder, path, checkSignInRead(env, accounts.Codex, folder, path)
}

// SignInFolderProbe is an optional extension of TurnDurabilityProbe for
// adapters whose session store lives in the sign-in folder the child's
// environment selects (E5). ForEnvironment returns the probe for a child
// started with env.
type SignInFolderProbe interface {
	ForEnvironment(env []string) TurnDurabilityProbe
}

// DurabilityProbeForEnvironment returns probe bound to a child started with
// env, or probe itself when its store doesn't depend on the environment.
func DurabilityProbeForEnvironment(probe TurnDurabilityProbe, env []string) TurnDurabilityProbe {
	if bound, ok := probe.(SignInFolderProbe); ok {
		return bound.ForEnvironment(env)
	}
	return probe
}
