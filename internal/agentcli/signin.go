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

// checkSignInRead is the path guard for a read of path inside folder, the
// sign-in folder of provider (P5): only the reads E5 names pass.
func checkSignInRead(provider, folder, path string) error {
	return accounts.CheckRead(provider, folder, path)
}

// claudeSignInPath is rel inside the Claude sign-in folder of a child
// started with env, with that folder, once the path guard allows reading it.
func claudeSignInPath(env []string, rel ...string) (folder, path string, err error) {
	if folder, err = claudeConfigDir(env); err != nil {
		return "", "", err
	}
	path = filepath.Join(append([]string{folder}, rel...)...)
	return folder, path, checkSignInRead(accounts.Claude, folder, path)
}

// codexSignInPath is rel inside the Codex sign-in folder of a child started
// with env, with that folder, once the path guard allows reading it.
func codexSignInPath(env []string, rel ...string) (folder, path string, err error) {
	if folder, err = codexHome(env); err != nil {
		return "", "", err
	}
	path = filepath.Join(append([]string{folder}, rel...)...)
	return folder, path, checkSignInRead(accounts.Codex, folder, path)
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
