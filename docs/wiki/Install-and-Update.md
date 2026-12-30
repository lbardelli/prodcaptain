<img src="images/get-started.png" alt="Get started. Install it, sign in, and make a first run that changes nothing." width="880">

# Install and Update

[Home](Home.md) › Get started

> [!TIP]
> Most people should install a **release**: it is signed, tested, and needs no build tools. Build from source only to work on ProdCaptain itself or to try a change that isn't released.

## Before you start

| You need | Why |
| --- | --- |
| A Mac with Apple silicon | Every command refuses to start on another system |
| git: `xcode-select --install` | ProdCaptain reads and writes your repositories with it |
| GitHub's `gh`, signed in to an account that can read `lbardelli/prodcaptain` (any account) | It downloads the release, and `prodcaptain update` uses it. See [Sign In to GitHub and the Agents](Sign-In-to-GitHub-and-the-Agents.md) |
| VS Code 1.100 or later, with its `code` command on your `PATH` | Only for the VS Code extension |

You also need a Claude subscription and a ChatGPT plan that includes Codex. The same page covers them.

## Install a release

Do these steps in one terminal window. Steps 2 to 4 prove that the program is the one the maintainer signed. [Verify a Release](Verify-a-Release.md) explains why that matters.

1. Download the release into a new folder:

   ```sh
   TAG=v1.0.2-beta.1
   mkdir -p ~/prodcaptain-$TAG && cd ~/prodcaptain-$TAG
   gh release download $TAG --repo lbardelli/prodcaptain --pattern 'prodcaptain-*.tar.gz' --pattern checksums.txt --pattern checksums.txt.sig
   ```

2. Get the public half of the release key:

   ```sh
   gh api -H 'Accept: application/vnd.github.raw' "repos/lbardelli/prodcaptain/contents/release/allowed_signers?ref=$TAG" > allowed_signers
   ```

3. Check the signature:

   ```sh
   /usr/bin/ssh-keygen -Y verify -f allowed_signers -I prodcaptain-release -n prodcaptain-release -s checksums.txt.sig < checksums.txt
   ```

   It must print `Good "prodcaptain-release" signature`, then a fingerprint. **Compare that fingerprint** with the one listed for your release in the [user guide](../user-guide.md#installing-from-a-release).

4. Check the download:

   ```sh
   shasum -a 256 -c checksums.txt
   ```

   It must end in `OK`.

> [!CAUTION]
> If step 3 or 4 gives any other result, stop. Install nothing, and tell the maintainer.

5. Put the program in place, and `~/.local/bin` on your `PATH` if it isn't there yet:

   ```sh
   tar -xzf prodcaptain-$TAG-darwin-arm64.tar.gz prodcaptain
   mkdir -p ~/.local/bin
   mv prodcaptain ~/.local/bin/prodcaptain
   echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zprofile
   source ~/.zprofile
   prodcaptain version
   ```

   The last line prints the release's tag. `command not found: prodcaptain` in another window means it hasn't read the new `PATH`: open a new one.

6. Install the VS Code extension that the program carries:

   ```sh
   prodcaptain extension install
   ```

   Then run **Developer: Reload Window** in VS Code.

**Downloaded with a browser instead?** macOS then refuses to open the program, because Apple hasn't notarized it. Do steps 2 to 5 all the same, and once the signature and the checksum are right, remove the mark the browser left: `xattr -d com.apple.quarantine ~/.local/bin/prodcaptain`. Never do that to a program that failed a check.

## Update a release

```sh
prodcaptain update
prodcaptain extension install
prodcaptain skills link
```

- `update` finds the latest release, checks its signature and checksum, and replaces the program only. `prodcaptain update v1.2.0` installs the release you name. While ProdCaptain is in beta, name the beta, such as `prodcaptain update v1.0.2-beta.2`: without a name, `update` looks only for full releases.
- `extension install` brings VS Code to the same version. Reload the window afterwards.
- `skills link` is needed only if you use [the skills without a run](#use-the-skills-without-a-run).

The previous program stays beside the new one as `prodcaptain.prev`. To go back, see [Verify a Release](Verify-a-Release.md#later-updates).

A run already started keeps the workflows and skills it began with, so updating is safe while runs are waiting.

## Install from source

You also need Go 1.27.5, or any Go from 1.21 on, which downloads 1.27.5 by itself unless `GOTOOLCHAIN=local` is set. The extension needs Node.js 24 with npm.

1. In a checkout of the repository, build the program. Put `~/.local/bin` on your `PATH` as in step 5 above:

   ```sh
   mkdir -p ~/.local/bin
   go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain
   ```

2. Build and install the extension:

   ```sh
   npm --prefix vscode ci
   npm --prefix vscode run package
   code --install-extension vscode/dist/prodcaptain.vsix
   ```

   If a command fails, stop there. `prodcaptain.vsix` may be left over from an earlier build.

3. In VS Code, run **Developer: Reload Window**.

To update, pull the checkout and repeat all three steps. A new extension can call commands an old program doesn't have.

A source build refuses `prodcaptain update` (`update_refused`) and `prodcaptain extension install` (`extension_refused`), because it has no release to update from and carries no extension. To move to a release, install it as above: it replaces the source build.

## Use the skills without a run

`prodcaptain skills link` makes ProdCaptain's skills available as commands such as `/code-review` in your own Claude Code and Codex sessions. This is optional. It never replaces a skill of yours with the same name: it reports `left untouched` and moves on.

> [!NOTE]
> A skill used this way runs with your own agent's permissions. ProdCaptain's checks, sandbox and approval gate apply only inside a run.

## Next

[Sign In to GitHub and the Agents](Sign-In-to-GitHub-and-the-Agents.md).
