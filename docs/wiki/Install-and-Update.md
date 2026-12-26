# Install and Update

[Home](Home.md) › Get started

> [!IMPORTANT]
> **Only the source build works today.** ProdCaptain has no published release. Installing a signed release and `prodcaptain update` are described below because the commands exist, but there is nothing for them to install until v1.0.0.

## Before you start

| You need | Why |
| --- | --- |
| A Mac with Apple silicon | Every command refuses to start on another system |
| git: `xcode-select --install` | ProdCaptain reads and writes your repositories with it |
| Go 1.27.5, or any Go from 1.21 on | Builds the binary. An older Go downloads 1.27.5 by itself, unless `GOTOOLCHAIN=local` is set |
| Access to the `lbardelli/ProdCaptain` repository | It is private |
| VS Code 1.100 or later, and Node.js 24 with npm | Only for the VS Code extension |

You also need a Claude subscription and a ChatGPT plan that includes Codex. [Sign In to GitHub and the Agents](Sign-In-to-GitHub-and-the-Agents.md) covers them.

## Install from source

1. In a checkout of the repository, build the binary:

   ```sh
   mkdir -p ~/.local/bin
   go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain
   ```

2. Put `~/.local/bin` on your `PATH`, once:

   ```sh
   echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zprofile
   source ~/.zprofile
   ```

3. Check it:

   ```sh
   prodcaptain version
   ```

   `command not found: prodcaptain` means this terminal hasn't read the new `PATH`. Run the `source` line, or open a new window.

4. For VS Code, build and install the extension. The `code` command must be on your `PATH`:

   ```sh
   npm --prefix vscode ci
   npm --prefix vscode run package
   code --install-extension vscode/dist/prodcaptain.vsix
   ```

   If a command fails, stop there. `prodcaptain.vsix` may be left over from an earlier build.

5. In VS Code, run **Developer: Reload Window** from the command palette.

## Update a source build

Pull the checkout, then repeat steps 1, 4 and 5. Rebuild both the binary and the extension: a new extension can call commands an old binary doesn't have.

A run already started keeps the workflows and skills it began with, so updating is safe while runs are waiting.

## Install or update a release

**Not available yet.** From v1.0.0, a release will be a private GitHub release with a signed checksum file.

- **First install:** you download it, verify the signature and checksum yourself, then move the binary into place. [Verify a Release](Verify-a-Release.md) explains the checks.
- **Later:** `prodcaptain update` verifies and installs the latest release. `prodcaptain update v1.2.0` installs the one you name. The previous binary stays beside it as `prodcaptain.prev`.
- **After each install or update:** run `prodcaptain extension install` and `prodcaptain skills link`, then reload VS Code. `update` replaces the binary only.

A source build refuses `prodcaptain update` (`update_refused`) and `prodcaptain extension install` (`extension_refused`), because it has no release to update from and carries no extension.

## Use the skills without a run

`prodcaptain skills link` makes ProdCaptain's skills available as commands such as `/code-review` in your own Claude Code and Codex sessions. This is optional. It never replaces a skill of yours with the same name: it reports `left untouched` and moves on.

> [!NOTE]
> A skill used this way runs with your own agent's permissions. ProdCaptain's checks, sandbox and approval gate apply only inside a run.

## Next

[Sign In to GitHub and the Agents](Sign-In-to-GitHub-and-the-Agents.md).
