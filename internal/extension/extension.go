// Package extension is prodcaptain extension install (ADR-010; architecture,
// Release, signing and acceptance: VSIX). VS Code doesn't verify the
// signature of a VSIX installed from a file, so a release binary carries its
// VSIX, embedded under the release build tag, and the one signature on the
// release covers both. Install writes it to a temporary file and hands that
// file to VS Code's code command.
package extension

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// SourceBuild is the next action for a binary that carries no VSIX: a build
// without the release tag installs the extension from its checkout.
const SourceBuild = "install the extension from the checkout: npm --prefix vscode ci, npm --prefix vscode run package, then code --install-extension vscode/dist/prodcaptain.vsix, as docs/user-guide.md says under Installing the VS Code extension from source"

// NoCode is the next action when VS Code's code command can't be found.
const NoCode = "in VS Code, run Shell Command: Install 'code' command in PATH from the command palette, then run prodcaptain extension install again in a new terminal"

// Refusal is an install that installed nothing, with the action that
// resolves it.
type Refusal struct {
	Message string
	Next    string
}

func (r *Refusal) Error() string { return r.Message }

// Install installs vsix with the code command at code, an empty path meaning
// that none was found. It writes vsix to a file of its own in tmpDir, the
// system's temporary folder when empty, and removes the file afterwards.
// --force lets a release's extension replace an installed one of the same
// version number.
func Install(ctx context.Context, vsix []byte, code, tmpDir string) error {
	if len(vsix) == 0 {
		return &Refusal{Message: "this prodcaptain is a source build: it carries no extension", Next: SourceBuild}
	}
	if code == "" {
		return &Refusal{Message: "VS Code's code command is not on PATH", Next: NoCode}
	}
	f, err := os.CreateTemp(tmpDir, "prodcaptain-*.vsix")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(vsix); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, code, "--install-extension", f.Name(), "--force") // #nosec G204 -- VS Code's code command, with fixed arguments.
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &Refusal{
			Message: fmt.Sprintf("%s --install-extension failed: %v: %s", code, err, strings.TrimSpace(string(out))),
			Next:    "fix what code reports, then run prodcaptain extension install again",
		}
	}
	return nil
}
