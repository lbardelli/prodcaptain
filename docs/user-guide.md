# ProdCaptain user guide

This guide describes ProdCaptain v1.0.1, and what the current build does. It describes nothing ProdCaptain doesn't do yet.

## What ProdCaptain is

ProdCaptain runs an engineering methodology across GitHub projects with Claude Code and Codex. It takes a project from setup through design, backlog, delivery, review and recovery. Each of these is a journey you start from the command line or from VS Code. The journeys and their steps are in [journeys.md](journeys.md).

It is one Go binary, `prodcaptain`, plus a thin VS Code extension. The binary does all the work, and every action in the extension is a `prodcaptain` command. Each provider CLI, and `gh`, signs in by itself: ProdCaptain never reads, copies or stores a token.

ProdCaptain runs only on macOS on Apple silicon (darwin/arm64). On any other system, every command refuses to start and names the platform it found.

## Installing from a release

A release of ProdCaptain is a private GitHub release of `lbardelli/prodcaptain`. It holds four files:

- `prodcaptain-vX.Y.Z-darwin-arm64.tar.gz`, the tarball, which holds the binary `prodcaptain` alone;
- `checksums.txt`, which gives the tarball's sha256;
- `checksums.txt.sig`, the release key's signature of `checksums.txt`;
- `acceptance-report.json`, the [acceptance](#release-acceptance) of exactly these bytes. v1.0.1 has none: it was published without acceptance, as its release notes say. Its signature and checksum are checked the same way.

For the first install you check the signature and the sha256 yourself. After that, [`prodcaptain update`](#updating-a-release-build) does both for you.

You need a Mac on Apple silicon, and `gh` installed and signed in to a GitHub account that can read `lbardelli/prodcaptain` ([Step 1](#step-1-install-and-sign-in-to-githubs-cli) below). Each release is signed by one release key. These are the keys' fingerprints, and the releases each one signs:

| Fingerprint | Signs |
| --- | --- |
| `SHA256:HHIhqJp+wTKHHeykdFwBheK2O6SCthyDqx+gHdEgVAA` | every release from v1.0.0 on |

1. Download the release into a new folder. Set `TAG` to the release you install, such as `v1.0.1`:

   ```sh
   TAG=v1.0.1
   mkdir -p ~/prodcaptain-$TAG && cd ~/prodcaptain-$TAG
   gh release download $TAG --repo lbardelli/prodcaptain --pattern 'prodcaptain-*.tar.gz' --pattern checksums.txt --pattern checksums.txt.sig
   ```

2. Get the release key's public half, `release/allowed_signers`, as the release's tag holds it:

   ```sh
   gh api -H 'Accept: application/vnd.github.raw' "repos/lbardelli/prodcaptain/contents/release/allowed_signers?ref=$TAG" > allowed_signers
   ```

3. Check that the release key signed `checksums.txt`:

   ```sh
   /usr/bin/ssh-keygen -Y verify -f allowed_signers -I prodcaptain-release -n prodcaptain-release -s checksums.txt.sig < checksums.txt
   ```

   It must print `Good "prodcaptain-release" signature for prodcaptain-release with ED25519 key`, then exactly the fingerprint the table above lists for your release. Any other output, or another fingerprint, means the files aren't what the release key signed: stop, install nothing, and tell whoever publishes the releases.
4. Check the tarball's sha256:

   ```sh
   shasum -a 256 -c checksums.txt
   ```

   It must print `prodcaptain-<tag>-darwin-arm64.tar.gz: OK`. `FAILED` means the tarball isn't the one the signature covers: stop, as above.
5. Extract the binary and move it into `~/.local/bin`:

   ```sh
   tar -xzf prodcaptain-$TAG-darwin-arm64.tar.gz prodcaptain
   mkdir -p ~/.local/bin
   mv prodcaptain ~/.local/bin/prodcaptain
   ```

   Put `~/.local/bin` on your `PATH`, once, as [building from source](#building-and-installing-from-source) shows. Then `prodcaptain version` prints `prodcaptain` and the release's tag.
6. Install the extension the binary carries, and link its skills (see [The extension and the skills of a release](#the-extension-and-the-skills-of-a-release)):

   ```sh
   prodcaptain extension install
   prodcaptain skills link
   ```

You can then remove the download folder, and go on with [Setting up for the first time](#setting-up-for-the-first-time).

### A download from the browser

`gh` downloads files as they are. A browser marks each file it downloads as coming from the internet, and macOS then refuses to open `prodcaptain`, which Apple hasn't notarized. If you downloaded the release from its page in a browser, put the tarball, `checksums.txt` and `checksums.txt.sig` in one new folder. In that folder:

1. Set `TAG` to the release you downloaded, such as `TAG=v1.0.1`. Steps 2 to 5 use it.
2. Run steps 2 to 4 above, and stop at any failure as they say.
3. Run step 5's `tar` and `mv` commands, then remove the mark from the installed binary:

   ```sh
   xattr -d com.apple.quarantine ~/.local/bin/prodcaptain
   ```

   `No such xattr: com.apple.quarantine` means the file had no mark, and there is nothing to fix. Never remove the mark from a binary whose signature or sha256 didn't check out.
4. Check it with `prodcaptain version`, then go on with step 6.

## Building and installing from source

To work on ProdCaptain itself, or to run a commit that isn't released, build it from a checkout of this repository. To use ProdCaptain, [install a release](#installing-from-a-release) instead.

You need:

- a Mac on Apple silicon;
- git, from the Xcode Command Line Tools: `xcode-select --install`;
- Go 1.27.5. `go.mod` names this toolchain, so any Go from 1.21 on downloads it the first time you build, unless you have set `GOTOOLCHAIN=local`.

In the checkout's folder, build and install the binary into `~/.local/bin`:

```sh
mkdir -p ~/.local/bin
go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain
```

Put `~/.local/bin` on your `PATH`, once, if it isn't there yet:

```sh
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zprofile
source ~/.zprofile
```

A terminal that was already open needs the `source` line too, or a new window. Check the install:

```sh
prodcaptain version
```

`zsh: command not found: prodcaptain` means that terminal's `PATH` doesn't have `~/.local/bin` yet.

It prints `prodcaptain` and the version, which for a source build is the module version Go stamps from the checkout. Add `--json` to any command for one JSON document on stdout, in the form `{"v":1,"result":…}` or `{"v":1,"error":{"kind":…,"message":…}}`; a run command adds `"run_id"`. `prodcaptain watch --json` is the exception: it writes [a line per change](#what-the-vs-code-extension-reads) instead. A command that fails exits with status 1, except `prodcaptain secret-scan` and the `prodcaptain onboarding` commands, which have their own codes ([the secret scan](#the-secret-scan), [the skills' commands](#the-skills-commands)).

To update, pull the checkout and run the same `go build` command again. If you use the VS Code extension, [rebuild it too](#installing-the-vs-code-extension-from-source).

### Installing the VS Code extension from source

The extension runs `prodcaptain` commands and shows what they return; it does nothing the command line can't. To build it you also need VS Code 1.100 or later, with its `code` command on your `PATH`, and Node.js 24 with npm, from the official macOS installer at nodejs.org. In the checkout's folder:

```sh
npm --prefix vscode ci
npm --prefix vscode run package
code --install-extension vscode/dist/prodcaptain.vsix
```

To update, pull the checkout, then rebuild both the binary and the extension: the extension runs commands an older `prodcaptain` doesn't have.

```sh
go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain
npm --prefix vscode ci
npm --prefix vscode run package
code --install-extension vscode/dist/prodcaptain.vsix
```

If a command fails, stop there: `vscode/dist/prodcaptain.vsix` may be left from an earlier build. Then run **Developer: Reload Window** from the command palette, so that VS Code uses the new build.

The extension's tests are `npm --prefix vscode test`; they build `prodcaptain` from the checkout and download VS Code 1.100.0 into `vscode/.vscode-test/` the first time.

The extension looks for the binary in this order: the `prodcaptain.path` setting, then the first `prodcaptain` on the `PATH` VS Code started with, then `~/.local/bin/prodcaptain`. `prodcaptain.path` is read from your user settings only, never from a workspace's. At startup it runs `prodcaptain version --json`. When it finds no binary, one that answers in another envelope version, or one too old to have the commands it needs, it says so, starts nothing, and offers **Set prodcaptain.path** and **Find Again**. After you rebuild or move the binary, choose **Find Again**, or run **ProdCaptain: Find the prodcaptain Binary Again** from the command palette.

What it does:

- **The sidebar.** The ProdCaptain view in the activity bar has **Refresh**, a full-width **Start a run**, the navigation (**Home**, **Workflows**, **Journeys**, **Contracts**, with how many contract documents need approval, in grey, as nothing waits for you until a run needs the approval, and **Settings**), a setup problem when there is one (with **Import OldFactory's profile** under it when a Old Factory profile names the folder), the project's runs grouped as `prodcaptain home --json` groups them (see [Stopping, resuming, re-running and abandoning](#stopping-resuming-re-running-and-abandoning)), and whether live updates are on. Each run shows what it is doing in a short sentence, and at most one action, the one `prodcaptain` chose for it: **Stop** for a running run, **Resume** or **Re-run** for a stopped or failed one, and for a run that waits for you its main action, such as **Review**, **Answer** or **Terminal**. Click a run to open it.
- **The status bar.** **ProdCaptain: *n* waiting for you**, in amber while a run waits for you, counts the runs in the **Waiting for you** group. Click it to open Home.
- **The panel.** **ProdCaptain: Open Home**, **Start a Run**, **Open Journeys**, **Open Contracts** and **Open Settings** open one ProdCaptain panel, which VS Code reopens with the window. **Open a Run**, **Stop Runs**, **Resume a Run**, **Re-run a Run**, **Abandon Runs…** and **Delete Runs…** in the command palette list the runs that allow the command to pick from. Each time the panel becomes visible it reads its screen again, so it never shows an old answer. Every screen uses your editor's theme and fonts; blue marks ProdCaptain working, and amber marks your turn.
- **Home** shows **Waiting for you**, each run that waits for you with the sentence that says why and its main action, a completed run whose criteria not confirmed have no outcome yet among them, with **Record outcomes** (see [Criteria not confirmed](#readiness-and-independence)), then **In progress**, each run that is running, stopped or failed, with **Stop**, **Resume** or **Re-run** and **Open** (**See what failed** for a failed run). **Start something** has a card for each workflow, by its plain name, which opens Start a run on it. When the journeys document changed since its approval, a banner says so, with the open issues that cite it, and **Open journeys**. Below are the checkout's project and its runs counted by status and by workflow, and **Design and backlog**: the runs of the design workflows (`journey-builder`, `feature-intake`, `standard-design` and `architecture-design`) and of `plan-to-issues` by status, and the plan items of the `plan-to-issues` runs by their publication status in the ledger (`created` and `reused` items are published issues, `pending` and `failed` ones are not yet), with **Plan a new feature** and **Turn a plan into issues**, which open Start a run on those workflows, and **Docs**: the open issues with the profile's `github.docs_label` in each of its repositories, and the date of the last completed doc triage, or never, with **Doc triage** (see [Reconciling documentation](#reconciling-documentation)). A folder with no project profile, and a newer agent CLI, each show as a setup problem card with its fix. The newer-release card has **Dismiss**: Home then doesn't show that warning until its words change, with a newer release or a check that couldn't reach a vendor. `doctor` and every run start still give it. When a Old Factory profile in `~/.factory/projects/` names the folder, the card's fix is **Import OldFactory's profile**, which imports that file (see [Importing a profile](#importing-a-profile)); Home then shows the project.
- **Start a run**, which **Workflows** also opens, lists the workflows on the left, each by its plain name and what it does, marked when it isn't ready. The one you choose shows its values on the right, then **Ready to start**: each prerequisite in plain words, such as **gh is installed**, ✓ when it passes, and with each of its problems and their fixes when it doesn't. **GitHub is connected** and **Your agent accounts are signed in** come last; they don't keep a workflow from starting, as the run checks them before its first step. A fix that is a command the extension runs, such as `prodcaptain account login claude 1`, has a **Fix it** button that runs exactly that command; any other fix, such as installing `gh`, is text for you to follow. The start button reads **Start** once `prodcaptain` offers the run; otherwise it names the first fix, such as **Connect GitHub first**, and is disabled. A required value left empty, or an issue or pull request that isn't a number, says what to type under its field, and nothing starts. A value with known values, such as `run-skill`'s `skill` and `class`, is a list to choose from. For an issue or a pull request, type its number, or press **List open issues** or **List open pull requests** and pick one. The new run opens on its screen, and a `journey-builder` run on its Journey builder screen.
- **A run** shows what it works on, its status, its ID and when it started in its header. A run that delivers one issue, on its own or as a child of a milestone run, is headed by the issue, as **#319 Recover runs blocked by dirty worktrees or branches held by another checkout**, with its workflow's name below; the number shows as soon as the screen opens, and the title once the run has saved the issue, or, for a milestone run's child, from its milestone run's list of issues; a run started on its own that stopped before reading the issue shows its number only. Any other run is headed by its workflow's name, and a milestone run names its milestone below it. The time is in your locale and time zone, as **Started 29 Dec 2026 at 08:26**: when the run first started, which resuming it doesn't change; **Created** with the time the run was created, for a run that hasn't started yet or one from an older build; or none when neither is known. The ID is in the editor's monospace font, to copy, and the exact UTC time shows when you hover over the time. Opening and refreshing the header reads only the run's own files, never GitHub. Then comes the next-step bar: one sentence that says what happens next, why, and its one blue button, the main action `prodcaptain` chose: **Review *n* documents** at the contracts gate, **Review and approve *n* documents** for a run blocked on contract documents that aren't approved (see [A run blocked on approvals](#a-run-blocked-on-approvals)), **Answer question**, **Answer** or **Review the summary** at an interactive step (see [Working with an agent in the box](#working-with-an-agent-in-the-box)), **Continue here**, **Resume**, **Re-run**, **View pull request**, **Record outcomes**, which opens the Output tab on the criteria a completed run couldn't confirm, or **Open output**. A running run has none: there is nothing for you to do. Below, the steps run top to bottom, each as a card with its number among the steps the run takes (a step it skips, such as one in a branch it didn't take, has none), its name, who runs it (**Implementer · claude**, **You**, or **ProdCaptain**) and its status, such as **✓ Done**, **Pass 2 of 6** or **Waiting for you**; each loop and sub-workflow is a box around its own steps. It opens on the step the run is at, and follows the run as it moves on, until you move the steps or pick another one. **Go to current step** goes back to it: it brings its card into view, even in a short panel, and opens **This step** on it. A completed or abandoned run has no current step, so it has no such button. The fit-view button shows the whole workflow. Beside the steps are three tabs: **This step**, with what the step you picked runs on, its effort and account, its repairs, and how its last run ended, with the time and tokens it took; **Output**, with what the run produced (see below); and **Variables**, with the run's folder, its parameters and the values its steps captured. In a panel narrower than 600 pixels the screen is one column, with **Steps** as a fourth tab; there **Go to current step** keeps the Steps tab, with the card in view.

  The **Output** tab shows, for each workflow:
  - **Develop an issue** and **Review a pull request**: the pull request, and what the agent's handoff says, with the database changes and the things left for you to do. **View pull request** opens it on GitHub. ProdCaptain doesn't ask GitHub whether it is still open: a completed run says it opened the pull request, and says it is merged only when it knows, as for a child of a milestone run whose pull request the milestone run, or **Approve and merge**, merged.
  - **Deliver milestone**: its warnings and report, each issue it picked, with its result (being delivered, ready to merge, merged, waits for approval, set aside or skipped), its pull request and why, and each other open issue that waits, with why. A completed run's next-step bar counts them, such as "Done. 3 issues delivered, 3 merged", and says what is left: with auto-merge off, how many pull requests are left for you to merge.
  - **Run one skill**: the skill's handoff, or its answer when it only reads.
  - **Turn a plan into issues**, and **Plan a new feature** when it publishes issues: how many issues were created, reused or failed, each with its number, title, status and link; the ones still missing, when a run failed or stopped part way, each with its repository; the GitHub Project they are in, with its link and the Status they were given; the labels, milestones and Status options created, by repository, or that nothing was missing; any warning; and the issues only you can do, such as the release-readiness one. Plan a new feature's direct path sets nothing up and places its issue in no Project, and says so. The next-step bar says what was published and names those issues. A run completed before this showed its Project shows it without a link, from the profile.
  - **Approve contract documents**: the documents it approved, and for a blocked run it was started for, whether that run continued.
  - **Onboard existing project**: the contract documents and the next actions, as its section below describes, and under **Set up on GitHub** the labels, milestones and Status options created, by repository, or that nothing was missing.
  - **New project**: the contract documents and the next actions, as its section below describes, and what its plan published, as for Turn a plan into issues. **Set up on GitHub** lists everything the run created, the labels and milestones of the repository setup included.

  A completed run that produced none of these has no **Open output** button, and its Output tab says it produced no output; "The run has no output yet" shows only while a run can still produce some. `prodcaptain status <run>` prints the same result, and `prodcaptain status <run> --json` has it as `publication`, `approved`, `continued` and `milestone`.
  - **Stop** and **Abandon…** are in the header while the run allows them. **More actions** holds **Resume**, **Resume on another role, model or account…**, **Re-run** and **Delete…**, and Stop and Abandon… while the run doesn't allow them. **This step** has **Re-run *step* from here**, which runs `resume --from` on the step you picked, when the run can go back to it; when it can't, the button says why: the step isn't read-only, the run has ended, the run can't go back to that step (as one it hasn't reached yet), or it can once the run stops. Each runs the [command of the same name](#stopping-resuming-re-running-and-abandoning). One the run doesn't allow now is disabled, and says when it becomes available. **Abandon…** and **Delete…** ask you to confirm, with **Keep it** and **Yes, abandon it** or **Yes, delete it**. **Re-run** opens the new run's screen. When a run failed in its review and its next action is to review the open pull request again, its main button is **End this run**, which asks you to confirm; the abandoned run then offers **Review PR #n again**, which repeats only the checks and the review. **Resume** on a run that waits at an interactive step continues it in the box.
  - **Resume on another role, model or account…**, under **More actions**, runs `resume` with the values you give, as `--role`, `--provider`, `--model` and `--account`. A role alone runs the step the run is at as that role. A provider or a model needs a role, and changes that role from the step the run is at on, whichever role that step runs as. An account applies to that step and to its provider's later steps. [`resume`](#stopping-resuming-re-running-and-abandoning) says which values go together.
  - A `journey-builder` run also has **Open the journey builder**.
- **Journeys** shows the journeys of the `user_journey` document. At the top, one sentence says what the document's approval state means, approved at the contracts gate at its current revision, changed since its approval, not approved, or unknown, and what to do, with one main button `prodcaptain` chose: **Review and approve** while the document isn't approved at its current revision, which reviews the journeys document alone (see [Approving contract documents](#approving-contract-documents)), or **Open the review** while an `approve-contracts` run that lists it hasn't ended, or **Open its gate** while a run of another workflow waits at a contracts gate that lists it. During setup, the setup's own gate approves it, and no button shows. When the profile links the project that holds its contracts (`context.contracts_project`), the screen shows that project's journeys, read in its checkout with its approvals, and names it; their review opens that project, since only a run there approves them, and so does **Build journeys in *that project***, on Start a run with `journey-builder`. No journey builder is offered here, and one started here stops at its first turn, saying to build them there. **Open document** opens the document in the editor: only the `user_journey` document of the project that holds the contracts, never another path. The list has a row per journey, with its ID, title and number of steps; pick one to draw it on the journey builder's canvas, read-only, with every step's text beside it. A hand-written document, such as one with step tables in prose, draws as its steps in order: ProdCaptain never infers a decision or a failure from the prose. When `journeys.json` renders to exactly the document as it stands, the drawing has its trigger, decisions, failures and success too. Pick a step, in the drawing or the list, to see its ID, text and priority, its success condition and edge states where the document has them, and the issues and pull requests whose title or body cites that step: open ones first, with the closed and merged ones collapsed under a count. With no step picked, the journey's own citations show the same way. The citations come from one read of the repository's issues and pull requests through `gh` each time the screen is read; when that read fails, or the document can be read only in part, the journeys show without them, with the reason. A document that is missing or can't be read, one read only in part, and a journey with no steps each say so, with what to do. While a `journey-builder` run is open, **Open the journey builder** shows its question; otherwise **Build journeys** opens Start a run on `journey-builder`, to write or rewrite the journeys by answering questions. In a panel narrower than 600 px, the screen is one column. The **Journey builder** screen of a run shows the question it waits at beside the journey graph: the personas, each persona's journeys, and each journey's trigger, steps, decisions, failures and success, as your answers so far drew them. The graph is read again after each answer. Pick a suggestion, or for a list tick each that applies, or write your own answer, then press **Answer**; **Back**, **Skip**, **Done** and **Remove** answer as [Writing the user journeys](#writing-the-user-journeys) says. Each of these buttons runs `prodcaptain answer <run>` with your reply, and nothing else. While the run prepares the next question there is none to answer, and the screen says what the run is doing. After **Done**, the screen shows the contracts gate, with its documents and **Approve this version**, and once the run is over, the pull request it opened and what is left to do. The run's controls are in its header, as on its own screen; **Open the run** shows its steps.
- **Contracts** lists every contract document of the profile's `context.docs`, and each ADR under its `adr_dir`, changed or not. With no contract document mapped, it, Home and `prodcaptain contracts` say so, never that every document is approved, and offer **Set up contracts**. When the profile links the project that holds its contracts (`context.contracts_project`), it lists that project's documents, each with the project, and their actions open that project, where they are approved. Each document has its path and role, its approval state (approved at its current revision, changed since its approval, not approved, or unknown), one sentence that says what that means, and the open issues whose Contract refs section cites it, each a link. A run stops at its contract check only for a document its issue gives in the fixed form, with its sha256 (`- <role> `path` sha256:<hex>`); an issue that names the document another way is listed too, and stops nothing. At the top, one sentence says how many need approval, with **Review and approve all *n* documents**; each one that needs approval has its own **Review and approve**, and a box to select it, and **Review and approve *k* selected documents** reviews the ones you select. Each starts an `approve-contracts` run on those documents (see [Approving contract documents](#approving-contract-documents)), whose gate then shows in place, with each document's diff since its last approved revision and **Approve this version**. While a run already waits at a gate that lists a document, that document has **Open its gate** instead, and can't be selected: approve it there. During setup no button shows: the setup's own gate approves the documents. **Open document** opens a listed document in the editor, and no other path. Home shows the same count, with **Open Contracts**, and the command palette's **ProdCaptain: Open Contracts** opens the screen. The count is never amber: nothing waits for you until a run needs the approval, and then that run says so.
- **Settings** (formerly Config) shows **Connection**: the `prodcaptain` binary in use, its version and whether live updates are on, with **Restart live updates** and **Find prodcaptain again**. Then your accounts, role defaults, model lists and budgets, as `prodcaptain config get` gives them. **Sign in** on an account opens the terminal that runs its sign-in. Each setting has **Save**, which runs `prodcaptain config set <key> -- <value>` once you change it; an empty value removes the setting. **Remove** takes a model off its list, and **List a model** adds one by setting one of its fields. `prodcaptain` checks every value, and a refusal is shown at the top of the panel.
- **Live updates.** The extension keeps one `prodcaptain watch --json` running per window and reads again on each line. If `watch` ends, it is started again, at most 3 times in 3 minutes; after that the extension stops trying and offers **Restart Live Updates**. Runs carry on either way.
- **Terminals.** A sign-in opens a terminal that runs `prodcaptain` itself, as the command's result describes. VS Code doesn't reopen these terminals with the window. When one closes, the extension reads the run again. An interactive step never opens one: its questions show in the box (see [Working with an agent in the box](#working-with-an-agent-in-the-box)).
- **The output.** The **ProdCaptain** output channel logs each command the extension ran and each refusal.

## Updating a release build

A `prodcaptain` built by the release tool updates itself from the releases of the repository it was built for:

```sh
prodcaptain update           # the latest release that is not a pre-release
prodcaptain update v1.2.0    # a release you name
```

It downloads the release with `gh`, so `gh` must be signed in to an account that can read that repository. Before it changes anything, it checks two things:

- `checksums.txt` is signed by the release key built into the binary, checked with `/usr/bin/ssh-keygen`;
- the tarball has exactly the sha256 that `checksums.txt` gives for it, under its own tag's name.

When either check fails, `update` refuses, with the kind `update_refused`, and changes nothing: tell whoever publishes the releases, and run `update` again once the release is right. When the release is the one already running, it does nothing.

It never writes over the binary that is running. It writes the new one beside it as `prodcaptain.new`, keeps the current one as `prodcaptain.prev`, and renames the new one into place. When `prodcaptain` on your `PATH` is a link, it replaces the file the link points to. A run whose driver started before the update keeps the old binary, and its next driver start uses the new one. With `--json`, the result gives the `tag`, the `status` (`updated` or `already_current`), the `path` and the `previous` binary.

- **Interrupted:** run `prodcaptain update` again. It replaces any `prodcaptain.new` and `prodcaptain.prev` left behind.
- **Roll back:** `mv ~/.local/bin/prodcaptain.prev ~/.local/bin/prodcaptain`, or `prodcaptain update <the earlier tag>`.
- **A test release** (`vX.Y.Z-test.N`) is installed only when you name it.

A source build has no release repository and no release key: `update` refuses it, and you update by pulling the checkout and building again, as above.

### The extension and the skills of a release

A release binary carries the VS Code extension it was built with, and the skills. After installing or updating it, run:

```sh
prodcaptain extension install
prodcaptain skills link
```

**`prodcaptain extension install`** writes the extension the binary carries to a temporary file and installs it with VS Code's `code` command, found on your `PATH`, replacing the installed one. Then run **Developer: Reload Window** in each open VS Code window. The binary and the extension then always come from the same release. It refuses, with the kind `extension_refused`, and installs nothing:

- on a source build, which carries no extension: [install it from the checkout](#installing-the-vs-code-extension-from-source) instead;
- when `code` isn't on your `PATH`: in VS Code, run **Shell Command: Install 'code' command in PATH** from the command palette, then run it again in a new terminal;
- when `code` fails: it shows what `code` said.

**`prodcaptain skills link`** makes the skills usable on their own in Claude Code and Codex, without a run, as `/develop-gh` and the like:

1. It extracts the binary's skills into `~/.prodcaptain/skills/<version>/`, or `$PRODCAPTAIN_HOME/skills/<version>/`, and points `skills/current` beside it at that folder.
2. It links each skill as `~/.claude/skills/<name>` and `${CODEX_HOME:-~/.codex}/skills/<name>`, to `skills/current/<name>`.

Running it again changes nothing, and after an update it only moves `current`, so the links stay. An entry that already has a skill's name and isn't such a link, such as your own skill or a link to another checkout, is left untouched: it says `left untouched: <path>`. To use ProdCaptain's skill there, remove that entry and run `skills link` again. With `--json`, the result gives the `source` folder, `current`, and each link's `path`, `target` and `status` (`linked`, `already_linked` or `foreign`).

To work on the skills themselves, link a checkout instead: `prodcaptain skills link --from <checkout>` points `current` at the checkout's `skills/` folder and extracts nothing. A later `skills link` without `--from` points it back at the binary's skills.

## Setting up for the first time

Do these steps once, in order, in your own terminal. You need a GitHub account, a Claude subscription and a ChatGPT plan that includes Codex.

### Step 1: install and sign in to GitHub's CLI

Install `gh` with [its official instructions](https://github.com/cli/cli#installation), then sign in, with the `project` scope ProdCaptain needs beside the default ones:

```sh
gh auth login --hostname github.com --scopes project
```

Answer its questions and finish in the browser. If you were already signed in to `gh`, add the scope instead: `gh auth refresh --hostname github.com -s project`.

### Step 2: install the agent CLIs

```sh
prodcaptain install-cli
```

It installs ProdCaptain's own copies of Claude Code and Codex, about 550 MB, and prints one line for each:

```text
claude 2.1.332: installed at /Users/you/.prodcaptain/cli/claude/2.1.332/claude
codex 0.177.4: installed at /Users/you/.prodcaptain/cli/codex/0.177.4/bin/codex
```

Installing doesn't sign you in, and it doesn't put `claude` or `codex` on your `PATH`: only ProdCaptain runs these copies. So `codex login` answers `command not found` unless you also installed Codex yourself. Sign in through `prodcaptain account login`, as in the next steps: it runs the right copy for you.

### Step 3: see who is signed in

```sh
prodcaptain account status
```

```text
claude 1: signed in (claude.ai)
codex 1: not signed in: Not logged in; sign in with: prodcaptain account login codex 1
```

The `1` is the account number: account 1 is the CLI's default sign-in, the one any Claude Code or Codex you installed yourself uses too. If you had already signed in there, it shows as signed in here, and you can skip its step below.

### Step 4: sign in to Claude Code

```sh
prodcaptain account login claude 1
```

1. Your browser opens Claude's sign-in page. If it doesn't, open the link the terminal prints.
2. Sign in with the Claude account that has your subscription, and approve the access.
3. If the page gives you a code, paste it in the terminal.

The command ends with `claude account 1: login finished; check it with: prodcaptain account status claude 1`.

### Step 5: sign in to Codex

```sh
prodcaptain account login codex 1
```

1. Your browser opens OpenAI's sign-in page. If it doesn't, open the link the terminal prints, on this same Mac: the page reports back to the waiting command at `localhost`.
2. Sign in with the ChatGPT account that has your plan. Don't use an API key: a run refuses one unless the project's profile allows API billing.
3. When the page says you are signed in, go back to the terminal.

The command ends with `codex account 1: login finished; check it with: prodcaptain account status codex 1`.

### Step 6: check everything

```sh
prodcaptain account status
prodcaptain doctor
```

Both accounts must be signed in with their subscription:

```text
claude 1: signed in (claude.ai)
codex 1: signed in: Logged in using ChatGPT
```

`doctor` must end with `0 problems`. If it finds one, the line under it gives the action that fixes it. These warnings are normal at this point:

- **`profiles`**, until you [import a project's profile](#importing-a-profile), which is your next step.
- **`cli.newer_release`**, when a vendor has published a newer CLI. There is nothing for you to do: ProdCaptain keeps running the version it is tested with, and its fix is for whoever prepares ProdCaptain's next release.
- **`tool.node`**, if you don't have Node, which only building the VS Code extension needs.

### If a sign-in goes wrong

| What you see | What to do |
| --- | --- |
| `codex: command not found`, or the same for `claude` | Use `prodcaptain account login codex 1` or `prodcaptain account login claude 1`. ProdCaptain's copies aren't on your `PATH`. |
| `login_failed` | The sign-in was cancelled or refused in the browser. Run the same command again. |
| `account status` says signed in, but `doctor`'s `accounts.signin` reports a problem | The sign-in is an API key or a Console account, not your subscription. [Sign out](#signing-out-or-changing-the-signed-in-account), then sign in with the subscription. |
| `doctor` warns about `api_keys` | A variable such as `OPENAI_API_KEY` is set. Run the `unset` it gives, and remove the variable from your shell's startup files. |

## Checking your setup

```sh
prodcaptain doctor
prodcaptain doctor --json
```

`doctor` runs every setup check and prints one line per check, `ok`, `warning`, `problem` or `skipped`, then the count of problems and warnings. Under each warning and problem is the one action that fixes it. A problem makes the command fail; a warning doesn't. With `--json`, a failed `doctor` puts the whole report in the error's `detail`.

| Check | What it looks for | Fix it gives |
| --- | --- | --- |
| `platform` | macOS on Apple silicon | — |
| `home` | ProdCaptain's folder, `PRODCAPTAIN_HOME` else `~/.prodcaptain`, is outside every sign-in folder (`~/.claude`, `~/.codex`, and the folders `CLAUDE_CONFIG_DIR` and `CODEX_HOME` name), and `HOME`, `PRODCAPTAIN_HOME`, `CLAUDE_CONFIG_DIR` and `CODEX_HOME` are absolute when set. With a problem here, the checks that read or write under that folder (`tool.claude`, `tool.codex`, `cli.unused`, `profiles`, `profiles.documents`, `leak_check`, `accounts` and `accounts.signin`) are `skipped`, naming it, and `cli.newer_release` gives its "couldn't check" warning; every other check still runs. | set the variable it names to an absolute path, or `PRODCAPTAIN_HOME` to a folder outside every sign-in folder |
| `tool.git` | `git` on your `PATH`, and its version | `xcode-select --install` |
| `tool.gh` | `gh` on your `PATH`, at version 2.72.0 or later | `gh`'s official install instructions, or the upgrade |
| `gh.auth` | `gh auth status --active --hostname <host>`: `gh`'s active account on the host your runs reach (`GH_HOST`, else `github.com`) is signed in, with the `repo` scope. Another account, or another host, doesn't count. | `gh auth login --hostname <host>`, `gh auth refresh --hostname <host> -s repo`, or `gh auth switch --hostname <host>` to an account that has it |
| `gh.project` | the token of `gh`'s active account on that host has the `project` scope, which placing issues on a GitHub Project needs | `gh auth refresh --hostname <host> -s project`, or `gh auth switch --hostname <host>` |
| `tool.claude` | the `claude` a run launches (see [Installing the agent CLIs](#installing-the-agent-clis)), and its version: ProdCaptain's copy, else a `claude` on your `PATH` at the version ProdCaptain is tested with, 2.1.332. When neither is found, another version, a prerelease included, still runs, with a warning that no pinned build was found: on that version a quota signal stops the run and never switches accounts. When `PRODCAPTAIN_CLAUDE` selects it, the warning names the variable instead: installing changes nothing while it is set. | `prodcaptain install-cli claude`; with `PRODCAPTAIN_CLAUDE` set, `unset PRODCAPTAIN_CLAUDE` |
| `tool.codex` | the `codex` a run launches, and its version, as for `tool.claude`. A copy inside the VS Code OpenAI extension doesn't count. The version ProdCaptain is tested with is 0.177.4. | `prodcaptain install-cli codex`; with `PRODCAPTAIN_CODEX` set, `unset PRODCAPTAIN_CODEX` |
| `tool.node` | `node` on your `PATH`. It builds the VS Code extension only, so a missing Node is a warning. | Node 24 from the official macOS installer at nodejs.org |
| `cli.unused` | the version folders under `~/.prodcaptain/cli/` that neither the current pins nor any unfinished run uses. Each is listed in a warning. An unfinished run whose `pins.json` is missing or not valid JSON is a warning naming the run: nothing says which copies it uses, and it can't be resumed. | `prodcaptain install-cli --prune`; for a run without readable pins, `prodcaptain abandon <run>`, or `prodcaptain stop <run>` first while it is running |
| `api_keys` | the variables that make a CLI bill an API account instead of your subscription: `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_*`, `ANTHROPIC_PROFILE`, `OPENAI_API_KEY`, `CODEX_API_KEY` and `CODEX_ACCESS_TOKEN`. One that is set, even to an empty value, is a warning: every agent launch refuses it unless the project's profile sets `billing.allow_api_billing`, which a project that may bill the API sets instead. | `unset` with the variables it names; when one of the names isn't a shell variable name (another launcher than a shell set it), removing each named variable from the environment that launches `prodcaptain` |
| `skills` | the skills this build ships, which every run copies: each has a `SKILL.md` whose front matter gives its folder's name and an X.Y.Z version, and every path its `requires` list doesn't mark optional names a shipped file. A `SKILL.md` whose front matter isn't closed by a line that is exactly `---` is a problem, as nothing in it can be read. A broken skill is a problem with the build. | rebuild `prodcaptain` from a clean checkout (see [Building and installing from source](#building-and-installing-from-source)) |
| `profiles` | each profile in `~/.prodcaptain/projects/` is valid, and its worktree exists. No profile at all is a warning. | the file and field to correct, or `prodcaptain profile import`: before a run, with the OldFactory profile that names the checkout when there is one |
| `profiles.documents` | each contract document a valid profile lists under `context.docs` exists in its worktree: a folder for the `adr_dir` role, a file for every other. A missing one, or one of the wrong type, is a warning, as a new project writes its documents as it goes. The warning names the profile, in case it is the path that is wrong. | restore the document |
| `leak_check` | the leak check below, on the checkout you run `doctor` in, when that checkout is ProdCaptain's source (its `go.mod` declares `module prodcaptain`). Anywhere else it is skipped. A match is listed by path, line and source (staged or working copy); a checkout git can't inspect is a problem. | as `doctor --leak-check` gives it |
| `sandbox` | the check sandbox's self-test: macOS's seatbelt (`/usr/bin/sandbox-exec`) applies, and its six boundaries hold (see [Checks and the sandbox](#checks-and-the-sandbox)). A seatbelt that can't apply, or a boundary that doesn't hold, is a problem. | run ProdCaptain outside any other sandbox, as the seatbelt can't nest; a boundary that doesn't hold is reported as a ProdCaptain issue |
| `runtime` | for each project with a runtime (see [A project's runtime and tasks](#a-projects-runtime-and-tasks)): `limactl` on your `PATH`, at version 2.3.2 or later, and the runtime probe of its VM when the VM is stopped; `doctor` starts it, probes it and stops it again. A VM that doesn't exist yet is probed by the first run that creates it, and a running one by the run that started it. With no project that has a runtime, it is skipped and runs no `limactl`. | `brew install lima`, or `brew upgrade lima`; for a failed probe, removing the VM so the next run creates it again |
| `devices` | for each project with a mobile check (see [Mobile checks and test devices](#mobile-checks-and-test-devices)): for iOS, `xcrun`, the iOS runtime the profile names, `idb` and `idb_companion`; for Android, the emulator, `adb` and the profile's AVD. It starts no device. With no project that has a mobile check, it is skipped and runs no device tool. | installing Xcode and the runtime, `idb`, or the Android SDK's Emulator and Platform-Tools; making the AVD; or `prodcaptain profile devices` |
| `ci.local` | for each project whose next run uses [Local CI](#where-ci-runs) (in a run's preflight, the mode the run pinned): the repository's [Local CI setup](#local-ci-setup), read with `gh variable list`, a search of the workflows on `origin/<base>` and `gh api repos/<owner/repo>/rules/branches/<base>`. The variable `PRODCAPTAIN_CI` not `local`, or no workflow that reads `prodcaptain/local-ci`, is a problem; no rule on the base branch that requires a status check is a warning. In the preflight of a run pinned to GitHub-hosted CI, it reads only `gh variable list`: `PRODCAPTAIN_CI` set to `local` is a warning, as the hosted workflow then skips its macOS jobs on the project's pull requests and its gate fails for want of a local result; a variable it can't read refuses nothing. It changes nothing on GitHub. Under `doctor`, with no project on Local CI, it is skipped and reads nothing. | the step of the setup that is missing, such as `gh variable set PRODCAPTAIN_CI --repo <owner/repo> --body local`; or GitHub-hosted CI for the project. For a hosted run whose variable is `local`: `prodcaptain profile set ci.mode local`, then a new run; or `gh variable delete PRODCAPTAIN_CI --repo <owner/repo>` |
| `cli.newer_release` | whether Claude Code or Codex has published a newer release than the version ProdCaptain pins. Claude's newest comes from its release bucket (`https://downloads.claude.ai/claude-code-releases/latest`), and Codex's from `gh api repos/openai/codex/releases/latest --hostname github.com`, the public repository whatever host `gh` would choose. The vendors are asked at most once a day: `~/.prodcaptain/state/cli-releases.json` keeps the versions found and when. A newer release is a warning naming both versions; ProdCaptain keeps running the pinned one. A vendor that can't be reached, or gives no version, is a "couldn't check" warning, and the next `doctor`, `home` or run start asks again. Neither refuses anything. | for a newer release, the release step that records a new pin, then `prodcaptain install-cli` once a ProdCaptain release carries it; for "couldn't check", nothing: the check runs again |
| `accounts` | your accounts in `~/.prodcaptain/config.json` (see [Accounts](#accounts)): how many each provider has, and why it may have more or not. A provider whose pinned CLI isn't qualified for several accounts stays at one, and the line says so. Such a provider listing a second or third account, or an accounts list that can't be read, is a problem. | `prodcaptain account remove <provider> <n>`, or the field to correct in `config.json` |
| `accounts.signin` | each account's sign-in, from `claude auth status` or `codex login status` run on the CLI a run launches (the one `tool.claude` or `tool.codex` shows) with that account's folder variable, with updates disabled and without the API-billing variables, as the billing check before each launch runs it. A `subscription` account must be signed in with its subscription (Claude's `authMethod` `claude.ai`, or Codex's "Logged in using ChatGPT"), and an `api` account signed in at all. An account the `accounts` check refuses, or whose CLI isn't installed, isn't asked: those checks report it. | `prodcaptain account login <provider> <n>`; when the status command can't run, or reports no sign-in state (Claude's status document, or Codex's "Logged in using …" or "Not logged in"), `prodcaptain install-cli <provider>`; `unset PRODCAPTAIN_CLAUDE` or `unset PRODCAPTAIN_CODEX` when that variable selects the CLI; and for ProdCaptain's own copy, which `install-cli` counts as installed while its `install.json` is there, `rm <its install.json> && prodcaptain install-cli <provider>` |

`prodcaptain doctor --leak-check` runs only the leak check. It searches ProdCaptain's shipped folders for the names of your projects, taken from your profiles and from a `leak-terms.txt` beside them, in `~/.prodcaptain` and in Old Factory's `~/.factory`. Without any term it reports `NOT RUN`, which is never a pass. A file named `acceptance.json` under a scanned folder fails it whatever it holds, and even without any term: the acceptance spec names your private repositories (see [Release acceptance](#release-acceptance)). It is listed on line 0; move it out of the repository.

### Installing the agent CLIs

```sh
prodcaptain install-cli [claude|codex] [--prune] [--json]
```

`install-cli` puts ProdCaptain's own copy of the version each agent CLI is tested with, Claude Code 2.1.332 and Codex 0.177.4, into `~/.prodcaptain/cli/<provider>/<version>/`, where only ProdCaptain runs it. With no argument it installs both. It prints one line per CLI: installed, already installed, or refused with the reason. The first download is about 550 MB.

- **Claude Code** comes from Anthropic's release bucket, `downloads.claude.ai`, over HTTPS only. A redirect to any other host is refused.
- **Codex** comes from the `openai/codex` GitHub release, through `gh release download`, so `gh` must be installed and signed in.
- **What it checks.** A build is installed only when its sha256 equals the one pinned in ProdCaptain, and the vendor's own checksum (Claude's release manifest, Codex's `codex-package_SHA256SUMS`) equals it too. A download over its size cap is refused. Codex's archive is refused when an entry has an absolute path or `..`, a link points outside its folder, or an entry is anything but a file, a folder or a link. Each copy must then report the pinned version from `--version`, run with an empty, throwaway sign-in folder and with updates disabled.
- **What it never touches.** It writes only under `~/.prodcaptain/cli/` and `~/.prodcaptain/tmp/`, never in a `PATH` folder or a sign-in folder (`~/.claude`, `~/.codex`, or the folders `CLAUDE_CONFIG_DIR` and `CODEX_HOME` name), and it refuses to run if either of its folders is in one. It never runs a vendor installer or `claude install`, and never installs `gh` or git.
- **When it fails,** nothing is installed and nothing outside its temp folder changed, and the temp folder is deleted. Fix the reason and run it again: it downloads from scratch. One case differs: when it was replacing a broken copy and can't move that copy back into its version folder, the version folder stays empty, and the temp folder is kept with the copy in it. Its reason says where the copy is kept, and the next run puts it back before anything else. A folder a crashed run left in `~/.prodcaptain/tmp/` is deleted the next time it runs; if it holds a broken copy moved aside, that copy is first put back in its version folder, unless that folder has been filled since. It fails with the kind `install_refused` and names the command to run again.
- **`--prune`** then deletes the version folders that neither the current pins nor any unfinished run uses. `doctor`'s `cli.unused` lists the same folders.

**Which CLI a run launches.** When a run starts, ProdCaptain picks each agent CLI in this order, and records its path, version and where it came from in the run's `pins.json`, under `clis`:

1. `PRODCAPTAIN_CLAUDE` or `PRODCAPTAIN_CODEX`, which tests use for stubs (`override`);
2. ProdCaptain's copy from `install-cli` (`prodcaptain`);
3. a `claude` or `codex` on your `PATH` that reports the tested version (`path`);
4. else the first one on your `PATH`, whatever its version (`path_off_pin`). It still runs, and `doctor` warns about it.

Every agent the run starts, and its billing check, uses the CLI recorded there. Each Claude Code agent runs with `DISABLE_UPDATES=1`, and each Codex agent with `-c check_for_update_on_startup=false`, so neither updates itself during a run. If a run started without a CLI it needs, install it and resume the run: the resume records it. A CLI the run already recorded stays the same. A Codex agent running ProdCaptain's copy gets the copy's `bin/` and `codex-path/` at the front of its `PATH`.

The reviewer runs on Codex by default, so `develop-issue` and `review-pr` need it unless you move the reviewer to Claude Code (`roles.reviewer.cli`). Sign in to each CLI with `prodcaptain account login claude 1` and `prodcaptain account login codex 1` (see [Setting up for the first time](#setting-up-for-the-first-time)). ProdCaptain's copy uses each CLI's default sign-in folder, as your own install does, so one sign-in serves both. `prodcaptain doctor` shows the version and path it found under `tool.claude` and `tool.codex`, and each account's sign-in under `accounts.signin`; the billing check before each launch checks the sign-in again.

### Accounts

An account is one sign-in to a provider. You need one for Claude Code and one for Codex, and [the first-time setup](#setting-up-for-the-first-time) signs in both. A second account of the same provider is a spare: a run moves to it when the first hits its usage limit.

**In this build each provider has one account.** The commands for a second and a third exist, but refuse until the provider's pinned CLI is qualified for several accounts, and neither is yet. To see where each provider stands, read `doctor`'s `accounts` line: `1 of 1` means one account only, `1 of 3` means you can add two more.

#### Adding a second account

Once `doctor` shows `1 of 3` for the provider, here Codex:

1. Add the account, with a label to tell it apart. It gets the next free number, 2, and its own empty sign-in folder:

   ```sh
   prodcaptain account add codex --label work
   ```

2. Sign in to it. Account 1's sign-in isn't touched. The browser may still be signed in to account 1's ChatGPT, so check which account the page shows before you approve, or open the printed link in a private window:

   ```sh
   prodcaptain account login codex 2
   ```

3. Check both:

   ```sh
   prodcaptain account status codex
   ```

4. Runs use account 1 first, then 2. To use account 2 first:

   ```sh
   prodcaptain account order codex 2 1
   ```

For Claude Code, replace `codex` with `claude`. While the provider still shows `1 of 1`, step 1 is refused with `account_refused` ("codex stays at one account…"), and nothing changes. Nothing is wrong with your setup: use account 1.

Runs then switch by themselves on a confirmed usage limit (see [When a run stops on quota](#when-a-run-stops-on-quota)). You can also choose the account yourself, with `prodcaptain resume <run> --account 2`.

#### Signing out, or changing the signed-in account

ProdCaptain has no sign-out command: use the CLI's own. For account 1, run ProdCaptain's copy by its full path, then sign in again:

```sh
~/.prodcaptain/cli/claude/2.1.332/claude auth logout
prodcaptain account login claude 1
```

```sh
~/.prodcaptain/cli/codex/0.177.4/bin/codex logout
prodcaptain account login codex 1
```

This also signs out a Claude Code or Codex you installed yourself, as account 1 is the same sign-in. For account 2 or 3, put the account's folder in front of the logout command, or you sign out account 1 instead: `CLAUDE_CONFIG_DIR=~/.prodcaptain/accounts/claude/2` for Claude Code, `CODEX_HOME=~/.prodcaptain/accounts/codex/2` for Codex.

#### Account commands

```sh
prodcaptain account status [<provider> [<n>]] [--json]
prodcaptain account add <provider> [--label <label>] [--billing subscription|api] [--json]
prodcaptain account remove <provider> <n> [--json]
prodcaptain account order <provider> <n> [<n>...] [--json]
prodcaptain account login <provider> <n> [--json]
```

Each provider, `claude` or `codex`, can have up to three accounts. An account is a sign-in folder that only the provider's own CLI reads and writes: ProdCaptain never reads, copies or stores a token.

- **Account 1** is the CLI's default sign-in, the one your own install uses. ProdCaptain runs it with neither `CLAUDE_CONFIG_DIR` nor `CODEX_HOME` set, whatever your shell sets. Every provider has it; you don't add it, and you can't remove it.
- **Accounts 2 and 3** each get an empty folder, `~/.prodcaptain/accounts/<provider>/<n>/`, which ProdCaptain sets as `CLAUDE_CONFIG_DIR` or `CODEX_HOME` for that account's CLI. `config.json` lists them under `accounts`, with the provider, number, label, folder, billing (`subscription`, the default, or `api`) and order of use. It never holds a token.
- **`account add`** adds the next free number, last in the order. It refuses a second or third account for a provider whose pinned CLI isn't qualified for several accounts yet. A provider is qualified only once its pinned version is shown to keep each account's sign-in apart and to report quota in a way ProdCaptain can tell from other failures (ADR-008). Claude Code 2.1.332 and Codex 0.177.4 aren't qualified yet, so each provider has one account. `doctor`'s `accounts` line says why.
- **A provider that isn't qualified** has only account 1 to work with. If `config.json` lists another account for it, `account login` refuses that account, and `account status` lists it as refused without running the CLI. Both point you at `prodcaptain account remove <provider> <n>`.
- **`account login`** runs the CLI's own login, `claude auth login` or `codex login`, in your terminal, with that account's folder variable. Sign in there as you normally would. It makes account 2 or 3's folder again if it is missing. With `--json` it signs in to nothing: it checks the account as above, then answers with the terminal to sign in from, `{"terminal": {"name", "shellPath", "shellArgs", "cwd", "env"}}`, which runs this same `prodcaptain account login <provider> <n>`. The VS Code extension opens that terminal for you.
- **`account status`** runs `claude auth status` or `codex login status` for each account, with that account's folder variable, and prints whether it is signed in. It runs each CLI with updates disabled, as runs do, and without the API-billing variables, so it shows the sign-in the folder holds.
- **`account order`** sets the order in which runs use a provider's accounts: name each of its accounts once, first to last, such as `prodcaptain account order codex 2 1`. A list that leaves one out or names one twice is refused and changes nothing. A run already started keeps the order it pinned.
- **`account remove`** takes account 2 or 3 off the list. Its folder, and the sign-in in it, stay as they are: ProdCaptain never deletes anything in a sign-in folder. Sign out with the CLI first, or delete the folder yourself.
- **What ProdCaptain never touches.** It writes nothing inside a sign-in folder: `~/.claude`, `~/.claude.json`, `~/.codex`, the folders `CLAUDE_CONFIG_DIR` and `CODEX_HOME` name, and every account folder. The only reads it makes there are the ones a run needs to follow its agents: Claude's transcripts under `projects/` and its `settings.json`, and Codex's rollouts under `sessions/`. `projects/`, `sessions/` and `settings.json` may link to a folder or file of yours outside every sign-in folder, such as a persisted projects store or your dotfiles. A link that leads to any other entry of a sign-in folder, its own or another one's, is refused, not followed. It never reads a login file, Codex's `config.toml` or your keychain.
- **Other people's accounts.** Anthropic's and OpenAI's consumer terms forbid sharing a login. A provider can suspend an account that someone other than its owner uses, and that risk falls on the owner. Add only accounts of your own.

**Which account a run uses.** When a run starts, its `pins.json` records each provider's accounts, in their order of use, under `accounts`: every account in `config.json` when the provider's pinned CLI is qualified for several and the run launches that pinned version, else account 1 alone. The run starts each provider on the first of them. Every agent of that provider then runs on the run's current account: on account 1 with neither `CLAUDE_CONFIG_DIR` nor `CODEX_HOME` set, on account 2 or 3 with the variable set to that account's folder, and the billing check before the launch checks that account's sign-in. An API-billed account is used only when the project's profile sets `billing.allow_api_billing`. The run moves to another account only when its account hits its usage limit (see [When a run stops on quota](#when-a-run-stops-on-quota)), or when you resume it with `--account`. As no pinned version is qualified yet, a run in this build keeps every agent on account 1.

## Importing a profile

A profile tells ProdCaptain about one project: its folder, contract documents, checks, agents and GitHub settings. It is the file `~/.prodcaptain/projects/<id>.json`, and it is never committed.

If the project has a Old Factory profile, import it. In VS Code, Home offers **Import OldFactory's profile** when one profile in `~/.factory/projects/` names the open folder: it runs the command below with that file, and checks need no network. To name checks that need the network, run it yourself:

```sh
prodcaptain profile import ~/.factory/projects/<id>.json
```

If one of the profile's checks needs the network, name it with `--network`:

```sh
prodcaptain profile import ~/.factory/projects/<id>.json --network deps
```

- **`--network`** takes the IDs of the checks that need the network, such as one that downloads dependencies, separated by commas. The IDs are those in the profile's `checks` list; an ID that isn't there is refused, and the error lists the ones that are. The import sets `network: true` on the checks you name. Every other check keeps the default, no network. Leave the option out when no check needs the network, or the profile has no checks.
- **What changes.** The import adds `"version": 1` and lists each key it folded into another or dropped:

  | Old Factory key | ProdCaptain key |
  | --- | --- |
  | `agent_runner_profile` | none: dropped |
  | `remediation_budget` | `budgets.remediation` |
  | `milestone_runner.quota_retries` | `budgets.quota_retries` |

- **Set the implementer yourself.** `agent_runner_profile` only names a set in Agent Runner's own configuration, which ProdCaptain doesn't read. If that set chose an agent other than the default (Claude Code), set `roles.implementer` and `roles.designer` in the new profile or in your settings.
- **A profile with no required check can't deliver an issue.** The import accepts one, such as a profile with `"checks": []`, and doesn't warn you, but [`develop-issue`](#delivering-an-issue) then parks as `blocked` before any agent starts. Add one first, as in [Adding a check](#adding-a-check).
- **What is refused.** The import writes nothing if the profile has an unknown key, an invalid value or a budget above its ceiling, or if its `worktree` isn't the root of a git checkout. The error names the path, such as `$.remediation_budget`.
- **A checkout in another folder.** The profile's `worktree` must be the checkout you will run in. If you cloned the project somewhere else, copy the Old Factory profile, set `worktree` to the new folder's full path in the copy, and import the copy.
- **One profile per checkout.** If another profile already names the same `worktree`, the import is refused and names that file. Delete it first to use the new one.
- **An existing profile is never replaced.** To import again, delete `~/.prodcaptain/projects/<id>.json` first.

Only the profile is converted. Finish Old Factory runs in Old Factory.

`prodcaptain profile show` prints the profile of the checkout you are in, then the roles and budgets that apply once your settings and the defaults are merged in. `prodcaptain profile show <id>` does the same for any project.

### Adding a check

A check is a command a delivery runs in the project's folder, such as the project's tests. `develop-issue` needs at least one required check: a missing check is never a pass. A setup run asks you to confirm the checks it finds (see [Onboard an existing project](#onboard-an-existing-project)). To add one later, use **Add a check** in VS Code, or run:

```sh
prodcaptain profile add-check <id> [<profile>] --command=<command> [--timeout=<seconds>] [--optional] [--network] [--skips=go-test-json] [--runtime] [--setup=<task,...>] [--artifacts=<path,...>] [--devices=<ios,android>] [--for=<run>]
```

- **`<id>`** is one word, such as `unit`. `secret-scan` is ProdCaptain's own and can't be used.
- **`--command`** is the exact command, which runs in the project's folder. Quote it as one value: `--command='go test ./...'`.
- **`--timeout`** is in seconds, 600 by default.
- The check is required unless you give **`--optional`**. **`--network`** lets it use the network, as for one that downloads dependencies; without it, the check runs with no network.
- **`--skips`** names the format of the check's output, from which ProdCaptain reads the tests it skipped, so a check that passes with skipped tests doesn't hide them. `go-test-json` is the one format: give it for a command that runs `go test -json`, such as `--command='go test -json ./...' --skips=go-test-json`. The check's log still shows the tests' output as text. Its result then gives the number of skipped tests and their names, or says none was skipped. For a check without `--skips`, or whose output holds no `go test -json` event, the skipped tests show as unknown, with the reason, never as none. The Run screen's Output tab, `prodcaptain status <run>` and the readiness comment show them with each check's result.
- **`<profile>`** is the profile's id. Without it, the profile is the one that names the checkout you are in.
- **`--for=<run>`** names a run of this project that is blocked because no check is required: once the check is saved, that run continues by itself.
- **`--runtime`** runs the check in the project's VM instead of the sandbox, and **`--setup`** names the tasks the factory runs first, in order, each time it certifies the check, such as a database reset. Both need a runtime and tasks: see [A project's runtime and tasks](#a-projects-runtime-and-tasks). A runtime check takes no `--network`: the runtime's own setting decides.
- **`--devices`** makes it a mobile check, which uses the run's iOS Simulator, Android emulator or both: see [Mobile checks and test devices](#mobile-checks-and-test-devices).
- **`--artifacts`** names files or folders, relative to the project's folder, that the check leaves as evidence, such as a test report or screenshots. The factory copies them into the check's record, and the readiness comment lists each with its sha256.

ProdCaptain checks the check before it writes it. An empty command, an ID that isn't one word, or a timeout under 1 second is refused with its fix, and the profile is not changed. So is an ID the profile already has with other values: change that check in `~/.prodcaptain/projects/<id>.json` instead. Adding the same check again changes nothing. ProdCaptain never runs a check when it adds it: the next delivery runs it.

**Checks an issue requires.** An issue can add checks to the profile's required ones with a line `Required checks: sql, e2e` in its body. The run requires them as it does the profile's own, from its checks to the readiness comment, and so does a review of a pull request that closes the issue. Preflight refuses the run before any agent starts when the profile has no check of that ID, or marks it not applicable: add the check with `prodcaptain profile add-check`, or correct the issue's line, then resume the run.

**A run blocked for want of a check.** When `develop-issue` stops at its preflight because no check is required, its main action is **Add a check**, on Home, in the sidebar and on its own screen, instead of **Resume**. It opens a form with the first required check the project's last setup run found, if there was one that the profile doesn't have yet: the command, the timeout, **Required** and **Needs the network**. **Save the check** runs `prodcaptain profile add-check … --for=<run>`, and the run continues by itself. In the terminal, `prodcaptain status <run>` prints that command as the run's next action, which works as printed once you fill in the check. When the run is also blocked on documents to approve, **Review and approve** stays the main action, and **Add a check** shows beside it. A check added another way, such as in the profile file, makes the main action **Resume**.

### A project's runtime and tasks

A project whose checks need local services, such as a database in containers, can have a runtime: its own Linux VM, `prodcaptain-<project>`, with its own Docker Engine. ProdCaptain itself needs none, and a project without one works as before. Only the run that edits the worktree uses the VM; your own Lima instances and Docker Desktop are never touched.

**What you install.** Lima 2.3.2 or later, with `brew install lima`. ProdCaptain never installs it. `doctor` checks it for each project with a runtime, but the start of a run no longer does: a run of such a project is not refused for a missing Lima, runtime or device tool.

```sh
prodcaptain profile runtime lima|none [<profile>] [--network] [--cpus=<n>] [--memory=<GiB>] [--disk=<GiB>]
prodcaptain profile add-task <id> [<profile>] --command=<command> [--timeout=<seconds>] [--runtime] [--service] [--ports=<port,...>]
```

- **`profile runtime lima`** gives the project its VM: 6 CPUs, 8 GiB of memory and a 60 GiB disk unless you say otherwise. The size takes effect when the VM is created. **`--network`** lets the VM reach the internet, as to pull images; without it, the VM reaches only its own services, and a tool that looks for updates, as `npx` does, needs its offline mode. **`profile runtime none`** removes the runtime, which is refused while a check or task runs in it.
- **`profile add-task`** registers a task, an operation a check or an agent needs, such as `supabase db reset`. **`--runtime`** runs it in the VM; without it, it runs in the sandbox, as a check does. **`--service`** keeps it running, such as a database or a dev server, until the run stops it; a service runs in the VM. Its log is the journal of its unit, `prodcaptain-task-<id>.service`. **`--ports`** names the ports a service listens on in the VM, which a mobile check reaches on your Mac (see [Mobile checks and test devices](#mobile-checks-and-test-devices)); only a service takes it.
- Then add the checks that use them with `profile add-check <id> --runtime --setup=<task>`. An unknown setup task, a runtime task or check with no runtime, or an ID the profile already has with other values is refused with its fix, and the profile is not changed. Only you run these commands: no agent is told of them.

**When the VM runs.** A run starts the VM when a check, a task or an `exec` command first needs it, and reuses it for the rest of the run. The first time, creating the VM and installing Docker Engine takes a few minutes and needs the internet, whatever `--network` says; after that, a start takes a few seconds, and the VM's disk keeps the images between runs. Whenever the run's driver exits, as the run completes, fails, parks or is stopped, it stops the services, the containers and the VM it started, and nothing else. The run folder's `runtime.json` records what it started, so `stop`, `resume`, `rerun` and `abandon` of a run whose driver crashed stop it first. A VM that is already running when a run needs it, and that the run didn't start, is refused with the command that stops it: another run of the project, or a crashed one, uses it.

**What the VM sees.** Before each command, the run copies the files of the project's folder that git tracks or would track into the VM, at the same path, and removes there the files a copy sent before and the folder no longer has. Ignored files, such as `.env` or a build made for the Mac, and git metadata are never copied; what a command writes in the VM stays there for the agent's next command. Certification first clears what commands wrote: before it runs a runtime check, and its setup tasks, it removes from the VM's copy every file and folder your project's folder didn't send, so a check never passes on a file the commit doesn't hold, such as a migration made with `prodcaptain exec`. Your home folder, credentials, Docker socket and other worktrees are never in the VM. Its commands and containers run as a user with no `sudo`, on a rootless Docker Engine, and a firewall only root can change refuses what they send to your Mac and your network, and, without `--network`, to the internet. None of the VM's ports opens on your Mac, but the ports of the service tasks it started, which the run forwards to your Mac's `127.0.0.1` when a mobile check runs (see [Mobile checks and test devices](#mobile-checks-and-test-devices)).

**The probe.** Before the run first uses the VM, and in `doctor` for a VM that is stopped, a probe checks from a command in the VM and from a container that neither can see your home, credentials or `.git`, nor reach a port on your Mac or, without `--network`, the internet, and that both reach the run's own service. A failed probe refuses the runtime, and the checks that need it can't pass: remove the VM with `LIMA_HOME=~/.prodcaptain/lima limactl delete --force prodcaptain-<project>`, so the next run creates it again from ProdCaptain's settings, then resume the run.

**Limits.** With `--network`, the project's code in the VM can send the project's files anywhere on the internet. A flaw in macOS's virtualization, Lima or the VM's kernel isn't covered. The VM holds 8 GiB of your Mac's memory while it runs.

### Mobile checks and test devices

A project with a native mobile app can register mobile checks, such as `ios-smoke` and `android-smoke`, which build the app, install it on a test device, drive it and save screenshots, with no one at the device. ProdCaptain gives each run its own device for each platform: an iOS Simulator and an Android emulator. A project with no mobile check works as before, and its runs start no simulator, emulator or device tool.

**What you install.** ProdCaptain never installs them; `doctor` checks them for each project with a mobile check, and so does the start of each run of such a project, which is refused, with the fix, before any agent starts:

- **iOS:** Xcode, opened once to finish its setup, with the iOS runtime the profile names (`xcodebuild -downloadPlatform iOS`, or Xcode's Settings, Components); and `idb` with its companion (`brew tap facebook/fb && brew install idb-companion`, then `pipx install fb-idb`), which sends taps and text and reads the screen's elements.
- **Android:** the Android SDK's Emulator and Platform-Tools, with `ANDROID_HOME` set to the SDK, or the SDK at `~/Library/Android/sdk`; and an AVD you make for the project's tests in Android Studio's Device Manager.

```
prodcaptain profile devices ios [<profile>] --device-type=<id> --runtime=<id>
prodcaptain profile devices android [<profile>] --avd=<name>
prodcaptain profile devices ios|android none [<profile>]
prodcaptain profile add-check ios-smoke --command=<command> --devices=ios --artifacts=<path,...>
```

- **`profile devices ios`** names the simulator's device type and iOS runtime, as `xcrun simctl list devicetypes` and `xcrun simctl list runtimes` print their identifiers. A run creates the simulator `prodcaptain-<project>` with them when it is missing.
- **`profile devices android`** names the AVD, as `emulator -list-avds` prints it. A run starts it read-only, with no window, on a port it picks, so the AVD never changes.
- **`--devices=ios`, `android` or both** makes a check a mobile check. Its command, the app's build included, runs in the sandbox as any check's. A device it names must be set first; a mobile check doesn't take `--runtime`. **`profile devices <platform> none`** removes a device, which is refused while a check uses it.

**Device ownership.** A run boots its device when a mobile check, or the agent, first needs it, and uses it for the rest of the run. Whenever the run's driver exits, as the run completes, fails, parks or is stopped, it shuts down the simulator it booted and stops the emulator it started, and nothing else. The run folder's `devices.json` records them before they start, so `stop`, `resume`, `rerun` and `abandon` of a run whose driver crashed stop them first. Each is stopped only while it is still the one the run started: the simulator while `simctl` gives it the boot time the run recorded, the emulator while its process is the one the run started. A simulator booted again since, as by another run or by you, or an emulator whose process ended, as after a restart of your Mac, is left as it is, and its record dropped, even when another emulator now has its serial. A simulator `prodcaptain-<project>` that is already booted, and that the run didn't boot, is refused with the command that shuts it down: another run of the project, or you, use it. Your own simulators and emulators are never booted, shut down, erased or read.

**Device operations.** A mobile check's command, and the agent during an edit step, reach the device only with `prodcaptain device <ios|android> <operation>`, which the run's check service runs on the device assigned to the run. In a check's command, the variable `PRODCAPTAIN` names the `prodcaptain` to call, as in `"$PRODCAPTAIN" device ios screenshot .artifacts/ios-map.png`.

| Operation | What it does |
| --- | --- |
| `info` | prints the device assigned to the run |
| `install <app>` | installs the app at a path in the project's folder: a `.app` for iOS, an `.apk` for Android. The tool installs a copy ProdCaptain makes outside the folder; an app that leads out of the folder through a link is refused |
| `launch <app-id>` | launches the app with that bundle ID or package |
| `open-url <url>` | opens a URL, such as a deep link that signs in a seeded test account |
| `tap <x> <y>`, `swipe <x1> <y1> <x2> <y2>`, `type <text>` | sends input |
| `ui` | prints the screen's elements, to find what to tap. It tries three times, and fails when it can't read them, as on an Android screen that never stops moving: take a screenshot and tap by position |
| `screenshot <path>` | saves a PNG of the screen at a path in the project's folder, in place of any file or link there; a path whose folder leads out of the project's folder through a link is refused |
| `logs` | prints the device's recent logs |
| `reset <app-id>` | removes the app and its data, for a clean start |
| `reverse <port>` | Android only: the emulator reaches your Mac's `127.0.0.1:<port>`, such as Metro's, at its own `127.0.0.1:<port>` |

`--device=<id>` names the device. The run's own device is booted first when needed, then the ID is compared with it: any other is refused before the operation runs, so nothing reaches the other device. Each operation is recorded in the run folder's `agent-checks/device-<n>.json`, with its output in `device-<n>.out`.

**Permissions.** Every check's sandbox is denied the simulator service, so no check can reach any simulator itself. A mobile check's sandbox also gets your Mac's loopback, not the internet unless the check has `--network`: Gradle and Metro can listen on any address, and connect on `localhost`; adb's server, port 5037, and every emulator port, 5554 to 5683, stay denied. An iOS build may write your `DARWIN_USER_TEMP_DIR` and `DARWIN_USER_CACHE_DIR`, as Xcode needs, so it can read other programs' files there. As the sandbox can't nest, build with Swift's own sandbox off: `xcodebuild -IDEPackageSupportDisableManifestSandbox=1 -IDEPackageSupportDisablePluginExecutionSandbox=1 OTHER_SWIFT_FLAGS=-disable-sandbox`.

**The run's services.** Run Metro, or a local backend such as a local Supabase, in the project's VM as service tasks, and name the ports each listens on there with `--ports`, then name the tasks as the mobile check's setup:

```
prodcaptain profile add-task backend --command="supabase start" --runtime --service --ports=54321
prodcaptain profile add-check ios-smoke --command=<command> --devices=ios --setup=backend --artifacts=.artifacts
```

When a mobile check runs, the run forwards each port of every service task it started in the VM to a port of your Mac's `127.0.0.1` that it picks, and keeps the forward for the rest of the run: the next mobile check gets the same port. The check's command gets each as the variable `PRODCAPTAIN_PORT_<port in the VM>`, such as `PRODCAPTAIN_PORT_54321=61234`, to build into the app as the backend's address. The iOS Simulator reaches it at `127.0.0.1:<port>`, and the emulator at `10.0.2.2:<port>`, or at `127.0.0.1:<port>` after `reverse <port>`. Each forward is recorded in the run folder's `runtime.json`, and it stops when the run's driver exits, as the VM does, or when `stop`, `resume`, `rerun` or `abandon` settles a run whose driver crashed. A service on your Mac itself, outside the VM, is reached the same way, at its own port. Sign in with seeded test accounts and local fixtures.

**Evidence.** Write screenshots and logs under a folder git ignores, such as `.artifacts/`, and name it with `--artifacts`: a check that changes the candidate tree fails. Certification runs each required mobile check on the exact tree before the pull request opens and before each review fix is pushed, copies its artifacts into the run folder's `checks/<tree-sha>/<id>/`, and the readiness comment lists each screenshot by its path and sha256. A mobile check that can't run, such as with a device that can't boot, blocks the run with the failing operation, its error and the fix, and is never a pass.

## Setting up a project

In a folder no profile names, Home offers only the problem, with its fix (**Import OldFactory's profile** when a OldFactory profile names the folder), and two cards: **New project** (`project-inception`, J8) and **Onboard existing project** (`onboard-project`, J1b). Each opens its form on Start a run. In a workspace with several folders, the form also asks which folder to set up, and the run starts in that one. See [Starting a new project](#starting-a-new-project) and [Onboard an existing project](#onboard-an-existing-project). A setup workflow starts with no profile: the run's project is the form's `id`, or else the checkout folder's name, as `profile.init` names it. `prodcaptain run` refuses an id that is invalid or that another profile already holds, before the run exists, and asks for another `id=`; `prodcaptain rerun` of a setup run refuses the same way when another checkout's profile has taken its id since. Home lists every setup run started in the checkout, under Waiting for you or In progress, with its actions, also before its profile exists or when it has another id than the profile's; a setup run started in another checkout shows only on that checkout's Home. In a checkout a profile names, Home and Start a run list New project only while `project.new` allows it there, as for an inception still under way; an active project shows no New project card. Onboard existing project stays on Start a run for an active project, to [reassess it](#reassess-a-project).

Both workflows start with the built-in step `profile.init`, and use two more:

- **`profile.init`** writes `~/.prodcaptain/projects/<id>.json` for the checkout, at `lifecycle: inception`. The checkout needs at least one commit. The id is the form's, or else the checkout folder's name, in lower case with hyphens. The repository and base branch are the form's, or else what `origin` gives: its GitHub repository, and the branch `origin/HEAD` names. With no `origin`, the profile names no repository yet. It maps the contract documents to `docs/brief.md`, `docs/journeys.md`, `docs/architecture.md` and `docs/adr/`, and has no checks yet. A profile that already names the checkout is kept as it is, so an active project keeps its settings.
- **`profile.verify`** checks that the profile is valid, that each contract document it maps exists (a folder for `adr_dir`), that `github.repo` is set and is the github.com repository `origin` points at (with no `origin`, or one elsewhere, it fails), and that `origin` has the `github.base_branch`. Each failure is named with its fix.
- **`profile.activate`** sets `lifecycle: active` once the profile verifies. An active profile is left as it is.

When one of them finds a problem, the run parks as `blocked`, with every problem and its fix. Fix them, then resume the run. A value from the form that `profile.init` refuses (a repository that isn't owner/name, or an id that is invalid or another profile's) would come back on a resume, so for that one the next action is to abandon the run and start the workflow again with another value.

### The project's permissions

You take part in a project's setup once, on its first run: New project or Onboard existing project asks you the project's permissions, just before its checks (J1.8). After that, setup is ProdCaptain's work, and no run waits for a setup answer it could have asked then. For a new project, a folder and a goal are still enough to start: the question comes later in the run, with the checks.

| Permission | What it allows |
|---|---|
| `downloads` | ProdCaptain may download tools, packages and dependencies into its own folders for the project, with the project's own commands (see the preparation before the checks, in [Readiness and independence](#readiness-and-independence)). |
| `runtime` | The checks may use a virtual machine of the project's own for local services, such as a database (Lima). |
| `hosted_ci` | ProdCaptain may use GitHub-hosted CI on the project's repository, with the GitHub account `gh` is signed in to. |
| `<platform>.<source>` | For `ios` and `android`, where evidence can come from: `simulator` (the iOS Simulator or an Android emulator on this Mac), `device` (a real device connected to this Mac), `hosted_ci` or `person` (a person records the outcome of what no check confirms, with **Record outcomes**). |

Nothing is allowed that you don't give, and no agent step is told of them. The form starts with what the profile allows already, and marks the platforms ProdCaptain found in the project: an `ios` or `android` folder, an Xcode project, a Podfile, an Android Gradle build, or an Expo app, which has both. In VS Code, on **This step**, tick each one, then press **Give these permissions**; you may give none. At the command line, `prodcaptain status <run>` gives the answer command, such as `prodcaptain answer <run> -- '{"action": "allow", "allowed": ["downloads", "ios.simulator"]}'`. An unknown permission is refused with the list, and the run keeps waiting.

Each permission you give is tried for real in that run, and the checks form then shows what each trial found:

- `downloads` reaches each host the project's lockfiles download from, such as `proxy.golang.org`, `registry.npmjs.org`, `pypi.org`, `services.gradle.org` or `cdn.cocoapods.org`; with no lockfile yet, there is nothing to try.
- `runtime` runs `limactl --version`, which must be Lima 2.3.2 or later.
- `hosted_ci`, and any platform's `hosted_ci`, asks GitHub with `gh` whether Actions runs on the repository.
- `ios.simulator` asks Xcode's simulator tools for an available iOS runtime, and `android.simulator` asks the emulator for an AVD.
- `ios.device` runs `xcrun devicectl list devices`, and `android.device` runs `adb devices`.
- `person` has nothing to try.

One that doesn't work, such as Lima missing or Actions turned off, is said in the run, on the checks form and in the step's note, and recorded once as an outstanding requirement of the project, in one plain sentence with its fix; the run goes on to the requested work. ProdCaptain installs none of Lima, Xcode, the Android SDK, `gh` or git: follow the fix, then **Check again** in Review setup, or `prodcaptain setup --fix`, which tries each permission again and clears the requirement only once that same permission's trial works; one that still fails keeps its requirement, with what the new trial found. Change a permission at any time with `prodcaptain setup --allow=<permission>` or `--deny=<permission>` (see [Checks and the sandbox](#checks-and-the-sandbox)). A permission you no longer allow is no longer tried, and its requirement goes at once, never reported as met.

A reassessment is not asked, and a project set up before this keeps its profile and gains no permission by itself: what it lacks becomes an outstanding requirement when a run first needs it, as a download does. A run uses nothing the profile doesn't allow:

- A check that runs in the project's VM needs `runtime`, and so does every task or command an agent runs there; without it the VM is never started.
- A mobile check runs on the iOS Simulator or an Android emulator, so it needs `ios.simulator` or `android.simulator` for each of its platforms, and so does each `prodcaptain device` operation.
- In Local CI, running a pull request's failed hosted jobs again, so its gate reads the local result, needs `hosted_ci`. Without it readiness runs none and fails, until you allow it or run the failed jobs again on GitHub yourself, then resume the run.

A check that can't run for want of a permission is not run, never passed: a required one leaves its delivery pending, an optional one is shown as not run, and a diagnosis says the same. Each is one outstanding requirement, with the deliveries waiting for it, answered with `prodcaptain setup --allow=<permission>`, or **Allow <permission>** in Review setup, which fixes at once so they continue.

### Starting a new project

`project-inception` sets up a project with nothing built yet, from its brief to its first backlog and an active profile (J8).

```sh
prodcaptain run project-inception nothing_built_yet=confirmed [id=<profile-id>]
```

Run it in the project's checkout: a git repository with at least one commit, whose `origin` is the project's GitHub repository, and which no profile names. `nothing_built_yet=confirmed` is your confirmation that no product is built yet and there is no delivery history; on the New project card's form, pick **confirmed**. Its prerequisite `project.new` refuses a folder that isn't a git checkout, has no commit, or that a profile names (unless that profile is still at `lifecycle: inception`, from an earlier New project run, and its `.factory/inception/selection.json` from that run is still in place), with its fix: an existing project goes to **Onboard existing project** instead. A run that finds a profile naming the checkout blocks with that fix, and its next action is to abandon the run first, as no resume can pass there. Missing contract documents never send a project here. Without the confirmation, the run fails before it writes anything: abandon it from Home or with `prodcaptain abandon <run>`, and start it again with the confirmation.

The run holds the worktree's claim, and its steps follow one another:

1. **The selection.** Once the prerequisites and your confirmation hold, ProdCaptain records the confirmation, for the profile about to be written, in `.factory/inception/selection.json`. `.factory/` in the local exclude file keeps it out of git. The inception skills' greenfield guard reads it, and `project.new` reads it too: a run that stops before the brief, and that you abandon, can be run again.
2. **`profile.init`** writes the profile at `lifecycle: inception` (see [Setting up a project](#setting-up-a-project)). The profile needs a GitHub repository, from `origin`, and a base branch: without them the run fails with what to fix.
3. **The brief** (*project-intake*, interactive): in VS Code, the agent's questions show in the box; at the command line, the run parks until you open it in a terminal with `prodcaptain resume <run> --attach`, as in [The interactive class](#the-interactive-class). The interview writes the brief at the profile's `brief` path, `docs/brief.md`. The project is always product-ready: the first release is the complete, production-ready product. The brief's `## Release scope` puts everything the product needs in it, and its `### Later` says `None.` unless you defer an item from the first release, with your reason, which a later feature can then bring in; the agent never proposes a smaller first release. You answer each production requirement, deployment and configuration, security, reliability, recovery and support, with a threshold, or say why it doesn't apply. One you leave open is an open question that names what it blocks, and the brief's `## Summary` names each open one of the first release as blocking it; one of an item you deferred blocks only that item. A brief written before this, with `## MVP scope`, is read the same way and keeps its approval: each item under its `Later` stays deferred, with or without a reason.
4. **The research and the project shape** run headless, as the `designer`. The research is `<research_dir>/<date>-<id>-greenfield.md`. The project shape, `<architecture_dir>/<date>-<id>-project-shape.md`, ends with a setup block: the repository, its labels and milestones. ProdCaptain checks the block: it must be valid, name the profile's repository and base branch, and have a `release` label. Otherwise the run fails with what is wrong; fix the document, then resume.
5. **The solution architecture** and **the security baseline**, each interactive, write `<date>-<id>-solution-architecture.md` and `<date>-<id>-security.md` beside the project shape. A secret-scan hit stops the security step until you resolve it.
6. **The journeys:** the journey builder, in setup mode, asks its questions as in [Writing the user journeys](#writing-the-user-journeys). **Done** writes the document and opens no gate or pull request of its own.
7. **The contract documents** (*contract-doc-update*, interactive) are created from the brief and the design: the architecture, with the security baseline as its Security section, and the ADRs you agree to. It writes its summary to `<plans_dir>/<id>.contracts.md`.
8. **The contracts gate**, the setup's one approval, lists every contract document, the brief and the journeys included (see [Approving contracts and answering questions](#approving-contracts-and-answering-questions)).
9. **The plan** (*implementation-plan*, interactive) and its independent, read-only review, within `budgets.research`, as on [the design paths](#the-design-paths). The plan is `<plans_dir>/<date>-<id>.md`. A plan is one release. The plan puts everything the brief has in scope in a phase; the review blocks a plan that leaves out an item you didn't defer, or that has a phase for an item you did. The plan also lists the test commands it names, for the next step.
10. **The project's permissions, then its checks.** The run first asks the project's permissions, and tries each one you give (see [The project's permissions](#the-projects-permissions)). It then shows you the plan's test commands, as for an onboarding (see [Onboard an existing project](#onboard-an-existing-project)): confirm, change or add them, or confirm none. The code doesn't exist yet, so a command need not pass now. With none required, the run says no issue can be developed yet, and offers **Add a check**.
11. **`inception.apply`** creates on GitHub the labels and milestones the project shape's setup block names that the repository lacks. It never changes or deletes one, and applies only the project shape ProdCaptain checked, of which it keeps a copy in the run folder: an edit to the shape since then fails the step, with the command that puts the checked copy back, and so does an `origin` that is no longer the profile's repository. It then reads them back, and writes the labels, the docs label and the milestones into the profile's `github`. A resume after a crash creates only what is still missing. The run records each label and milestone as GitHub creates it, so its **Set up on GitHub** lists what every attempt created.
12. **The first backlog** is published from the plan with no pause, as in [Planning to backlog](#planning-to-backlog), and **`profile.activate`** makes the profile `active`.

Each document name gets `-2`, `-3` and so on when one with its name is there already. Nothing is committed during the run: the documents stay in the worktree. The run ends as an onboarding does, with **Save the contracts** as its first next action while they are uncommitted: see [Saving the contracts](#saving-the-contracts).

### Onboard an existing project

`onboard-project` brings in a GitHub project that already has software, history or a backlog: from an assessment of what is built, released and in progress, to verified contract documents, an active profile, and one goal or issue to start with (J1b).

```sh
prodcaptain run onboard-project [id=<profile-id>]
```

Run it in the project's checkout, whose `origin` is the project's GitHub repository, with the base branch checked out at `origin/<base branch>`: the assessment reads the base revision in the worktree. Its prerequisites are git and gh. To do it in VS Code, step by step, see [Onboard a project in VS Code](#onboard-a-project-in-vs-code). On the **Onboard existing project** card's form, `id` is optional, as for New project. A checkout that a New project run is still setting up blocks, with its fix: abandon that run, or remove `.factory/inception/selection.json` and resume.

The run holds the worktree's claim, and its steps follow one another:

1. **`profile.init`** writes the profile at `lifecycle: inception` (see [Setting up a project](#setting-up-a-project)). It needs a GitHub repository and a base branch, from `origin` or the profile.
2. **The pinned base.** ProdCaptain fetches the base branch from `origin` and records its commit. The checkout must be at that commit: otherwise the run fails with the fix, `git pull --ff-only` on the base branch, or `git switch --detach origin/<base branch>`, then resume. It also records each contract document there is, by its sha256. ProdCaptain checks that the checkout is still at that commit in each of its own onboarding steps, before each agent step and its guard, and after the journey builder. If it moved, as after a pull while the run was stopped between steps, the step fails with the fix, `git switch --detach <commit>`, then resume. The guard around each agent step then records the pinned commit, and fails a move while the agent works, which includes the time an interactive step waits for you to attach. A move from then on can't be undone in the run: the step fails, and its fix is to bring the checkout to `origin/<base branch>` (`git pull --ff-only` on the base branch, or `git switch --detach origin/<base branch>`), abandon the run, and run it again, which pins that commit. So don't pull in the checkout while an onboarding run is under way.
3. **The research** runs headless, as the `designer`, and describes the codebase at the base commit.
4. **The GitHub evidence.** ProdCaptain reads the repository's releases, deployments, recent workflow runs, open and merged pull requests, open issues, labels and milestones with gh. A read that fails is recorded as unverified, and a list that reached its limit as truncated, never as empty.
5. **The secret scan** of the base commit's tree, with [the secret scan](#the-secret-scan)'s patterns. A hit doesn't stop the run: the security baseline reports it.
6. **The assessment** (*onboard-project*, interactive): in VS Code its questions show in the box; at the command line, open it with `prodcaptain resume <run> --attach`. You review the readiness table with the agent, and decide each finding's disposition, the technology set and the tooling default. The assessment must name the repository and the base commit, or the step fails with what is missing.
   - **No contracts yet.** When the profile maps no contract documents (`context.docs` is empty) and names no project that holds them, the assessment asks you to set them up, and ProdCaptain records your choice in the profile before the run goes on (J1b.3):
     - **create:** the brief, the journeys, the architecture, the roadmap and the ADR folder at their usual paths, which this run drafts from its own assessment, research and security report, and stops at the contracts gate for you to approve;
     - **map:** the documents the project already has, each with its role, which the gate approves, drafting only a missing one;
     - **link:** another ProdCaptain project, picked from the list of existing profiles, whose profile holds the contracts, such as a design repository for this code repository. The profile then names it under `context.contracts_project`, and this run drafts and approves none: they change, and are approved, only in a run of that project. You are never asked to create a profile that exists.
   - A choice ProdCaptain refuses, such as a link to a project with no profile, fails the step with what to correct in the run's `contracts-setup.json`; correct it, then resume.
7. **The project's permissions, then its checks.** On the project's first run, the run first asks the project's permissions, and tries each one you give (see [The project's permissions](#the-projects-permissions)). The assessment also lists the checks it found, such as the command in the README or the Makefile that runs the tests, each with its timeout, whether a delivery must pass it, whether it needs the network, and where it was found. When the profile requires no check, the run stops for you to confirm them: in VS Code, on **This step**, keep, change or remove each one, add one, then press **Confirm**; at the command line, `prodcaptain status <run>` gives the `prodcaptain answer` command. None is run or saved before you confirm, and a check you remove never reaches the profile. ProdCaptain checks each one before it writes them all: an empty command, a repeated ID or a timeout under 1 second is refused with its fix, and the run keeps waiting. You can confirm none: the run then says that no issue can be developed yet, and its next actions offer **Add a check** before **Develop issue** (see [Adding a check](#adding-a-check)). A profile that already requires a check is kept as it is, and you are not asked.
8. **The security baseline** (*security-baseline*, interactive) writes its report from the scan and the assessment.
9. **The journeys:** the journey builder, in setup mode, as in [Writing the user journeys](#writing-the-user-journeys).
10. **The brief** (*project-intake*, interactive) is written from the assessment, at the profile's `brief` path.
11. **The contract drafts** (*contract-doc-update*, interactive): the architecture, with the security baseline as its Security section, and the ADRs you agree to.
12. **The contracts gate**, the setup's one approval, lists every contract document, the brief and the journeys included, and every ADR under the profile's `adr_dir`, the ones the project had before, unchanged, included (see [Approving contracts and answering questions](#approving-contracts-and-answering-questions)).
13. **`profile.verify`**, **`publish.structure`** and **`profile.activate`** check the profile against the repository, create the labels, milestones and Project Status option publication needs where they are missing, as in [Planning to backlog](#planning-to-backlog), and make the profile `active`. A later plan then seldom has to create any.
14. **The hand-off** (*onboard-project*, interactive): you choose one goal or one open issue to start with. ProdCaptain reads a chosen issue on GitHub, which must be open.
15. **The hand-off check.** For a chosen issue, ProdCaptain checks the contract documents its Contract refs section cites. When one isn't approved at its current revision, the run opens the contracts gate on those documents before it ends, and offers **Develop issue** only once you approve them. After the setup's own gate there is nothing left to approve, unless a document changed since, so a first onboarding has one approval. While the gate waits, the run waits like any other: **Stop** and **Abandon** work as usual. When another run already waits at a contracts gate that lists one of those documents, or an `approve-contracts` run that lists one hasn't ended, the run opens no second gate: it waits, blocked, with **Open its gate** (or **Open the review**) as its main action. Approve the document there, then resume this one: it checks again. Once that run no longer approves it, as when you abandon it, the main action is **Review and approve *n* documents** for this run, which continues it after the approval.

The run's evidence, the research, the GitHub reads, the scan, the assessment, the security report and the hand-off, stays in the run's folder, `.prodcaptain/runs/<run>/onboarding/`, which git ignores. No agent reads GitHub or writes to git: ProdCaptain makes the reads, and the run commits nothing. The brief, the journeys and the contract documents stay in the worktree, uncommitted, until you save them (see [Saving the contracts](#saving-the-contracts)).

A mapped ADR folder that doesn't exist, as after **create** when you agree to no architecture decision, means no ADR yet: `profile.verify`, `doctor` and the Contracts screen accept it, and the folder comes with the first ADR a later run writes, which its gate then lists. ProdCaptain adds no placeholder file there. A path there that isn't a folder is still refused.

The completed run ends with its next actions. Its next step on the Run screen opens Start a run on the one you chose, prefilled: **Feature intake** with your goal, or **Develop issue** with your issue. The Output tab lists each contract document with its state now: approved, drafted and not approved, or missing, and the project that holds it; then every next action, each with **Open in Start a run**. `prodcaptain status <run>` prints the same contract states, and each next action with the command that starts it, or says the build doesn't ship its workflow. Nothing starts until you start it.

The next actions follow the contracts as they are each time you look. While the files the run wrote are uncommitted, or their pull request isn't merged into the base branch, **Save the contracts** comes first (see [Saving the contracts](#saving-the-contracts)), and **Develop issue** and **Feature intake** say they wait for it. While a contract document is missing, or no contract is mapped, the first one is **Set up contracts**, and **Feature intake** isn't offered: a run never ends as completed without saying so. While documents only wait for approval, **Review and approve the contracts** follows **Develop issue** and opens the Contracts screen, unless the chosen issue cites documents of another project that holds the contracts that aren't approved there: no gate of this run approves those, so their review comes first, and Develop issue once they are approved. Once every document is approved, Feature intake is back. When another project holds the contracts, the action opens that project, in a window of its own once you agree. While the profile requires no check, **Add a check** comes just before **Develop issue**, which says it waits for a required check (see [Adding a check](#adding-a-check)).

#### Onboard a project in VS Code

Before you start, bring the base branch up to date with `origin`, with no uncommitted changes. Until the run ends, don't commit, pull or switch branches in this checkout: the run is pinned to one commit and stops if it moves.

1. **Start the run.** Open the project's folder in VS Code, run **ProdCaptain: Start a Run** from the command palette and choose **Onboard existing project**. Leave `id` empty to name the project after its folder, then press **Start**.
2. **Follow the blue button.** The run opens on its screen. While ProdCaptain works there is no button, and nothing for you to do. When it needs you, the bar at the top says why, with one button:
   - **Answer:** an agent asks you, on **This step**, one or a few questions at a time. Pick a suggestion, or write your own answer, then press **Answer**. When the agent has what it needs, it proposes to finish with a summary: **Review the summary**, then **Accept**, or ask for a change. See [Working with an agent in the box](#working-with-an-agent-in-the-box).
   - **Answer question:** type your answer, or pick a suggestion, on **This step**, then press **Answer**. These questions are about the project's journeys. When they are complete, press **Done**: a last question shows what the journeys cover and what they miss, and **Done** there finishes.
3. **Say where the contracts are.** The first agent that asks you is the assessment. When the project's profile lists no contract documents and links no project that holds them, the agent asks where they are. A profile this run has just created already lists the usual paths, so the agent doesn't ask, and the run goes on as for **create**.

   | Answer | When to choose it | What happens |
   |---|---|---|
   | **create** | The project has no such documents | This run drafts them, and you approve them in step 5 |
   | **map** | The project has them already | You say which document has which role, and approve them in step 5. The run drafts only a missing one |
   | **link** | Another ProdCaptain project holds them, such as a design repository | You pick that project. This run drafts and approves none |

4. **Give the permissions, then confirm the checks.** The bar first says **Give the project's permissions**. **This step** lists what the checks may use, what may be downloaded and, for iOS and Android, where evidence can come from. Tick each one you allow, then press **Give these permissions**. ProdCaptain tries each one, and the checks form that follows shows what worked; a permission that didn't is listed in Review setup with its fix. The bar then says **Confirm the project's checks**. **This step** lists the checks the assessment found, each with its exact command, its timeout, **Required**, **Needs the network** and where it was found. Keep, change or remove each one, add one with **Add a check**, then press **Confirm**. Keep at least one required check, such as the project's tests: **Develop issue** needs one.
5. **Approve the contracts.** The bar says **This run needs you: approve the contracts**.
   1. Press **Review *n* documents**. It takes you to the approval, and approves nothing yet.
   2. Read each document, with **Open diff** or **Open**.
   3. To change one, edit it and save it before you approve. Then choose **Resume** under **More actions**, so that the approval shows the new version.
   4. Press **Approve this version**. It approves every document listed, at the version shown.
6. **Choose what to do first.** The hand-off's agent asks you last: choose one goal or one open issue.
7. **Check the result.** The run is completed, and its **Output** tab lists each contract document as approved, drafted and not approved, or missing. **Plan a new feature** is offered once all of them are approved. When some aren't, the first action listed says what to do.
8. **Save the documents.** ProdCaptain leaves them uncommitted, so the button says **Save the contracts**, and the Output tab lists the files. Press it: one confirmation opens a pull request with exactly those files. Merge it on GitHub, then bring the checkout up to date with `git switch <base branch>` and `git pull origin <base branch>`. **Develop issue** then starts from this screen. To commit the files yourself instead, commit and push them, and merge them into the base branch.

If the run stops on a problem, the bar says what to fix and which button to press next.

#### Saving the contracts

An onboarding and a New project run commit nothing: the documents they write, the contracts you approved at the gate among them, stay in the worktree, uncommitted. When the run ends, ProdCaptain records those files, and until the base branch on `origin` holds them, the run's first next action saves them, with the files listed:

- **Save the contracts** starts a `save-contracts` run for them (`prodcaptain run save-contracts run=<run>`), after one confirmation. It takes exactly the files the run wrote onto the branch `docs/contracts-<run>`, runs the secret scan, commits, pushes and opens one pull request. It runs no other check, as it saves documents only: a required check that fails, as on code that isn't written yet, doesn't stop it, and a secret-scan finding does. Every other workflow that commits runs the profile's checks. Any other uncommitted file is never added, and blocks it as it would any other run. A file you changed since the run wrote it is refused: put back the run's version, or commit it yourself. The approvals stay, as an approval is of a document's content.
- Once the pull request is open, the first action is **Merge the contracts' pull request**. Merge it, then bring the checkout up to date (`git switch <base branch>`, `git pull origin <base branch>`): the action goes away, and **Develop issue** and **Feature intake** start without blocking.
- You can commit the files yourself instead: nothing is committed until you choose one or the other.

A run started while those files are uncommitted blocks at its preflight, as any edit run does on a worktree with changes. Its message names them as the setup run's files, the approved contracts among them, and offers to save them, and never suggests removing them: they are the setup's result. What the save would refuse comes first: put back any file you edited, clear any other change, sign in to `gh`, delete the branch an earlier save left when it can't be used, unstage a version of a file you staged, and, when the base branch now holds another version of one of the files, set the files aside, bring the checkout up to date and put them back, with the commands the message gives. Git keeps their content meanwhile, and the files are put back as the setup run wrote them. A file changed or removed while the save runs stops it before its commit: its next action puts the file back, then starts the save again. Commit any other change on a branch of its own, never on the base branch, or the checkout can't come up to date once the save is merged. When git never fetched the base branch in that checkout, the message asks for that alone first, then for you to resume the run. A blocked run that holds the checkout's claim itself lets go of it meanwhile, so **Save the contracts** works while it waits, and you don't have to abandon it. A run a milestone run started holds none: the milestone run keeps the claim, so the message asks you to commit the files yourself, then resume the milestone run. When two setup runs left files there, a save would refuse the other's: the message asks you to commit them yourself instead, and the run keeps its claim, which stops no commit of yours. Either way, once the pull request is merged and the checkout is up to date, `prodcaptain resume <run>` goes on with the blocked run. Resumed while the save still runs, it blocks again and names that run. Other uncommitted files still get the usual fix.

### Reassess a project

Run **Onboard existing project** again on an active project to reassess it: what is built, released and in progress now, against its contract documents.

```sh
prodcaptain run onboard-project
```

A reassessment keeps the profile as it is, its checks and permissions included, and edits no existing contract document. It never asks the project's permissions, and asks you to confirm the checks it found only when the profile requires none. It runs the research, the GitHub evidence, the secret scan, the assessment and the security baseline as above. The journey builder runs only when the journeys document is missing. For any other missing contract document, ProdCaptain writes a stub with its title, `contract-doc-update` fills it, and the contracts gate lists it; with every document there, there is no gate. A reassessment that changes a document that was there fails, with the `git restore` command that puts it back. The hand-off check runs as above: when the issue you choose cites a document that isn't approved at its current revision, such as an ADR written before the project came to ProdCaptain, the contracts gate opens on it before the run ends; with every document it cites approved, there is none.

The assessment lists each stale document and each contract change it proposes, a technology-set change included. The hand-off adds them to the next actions: **Doc triage** for the stale documents, and **Feature intake** for each contract change, with its summary as the goal, so that it goes through the contracts gate on its own design path.

## Settings and budgets

Your settings apply to every project. They are in `~/.prodcaptain/config.json`, and you change them with `prodcaptain config`:

```sh
prodcaptain config get
prodcaptain config get budgets.research
prodcaptain config set roles.reviewer.effort high
prodcaptain config set budgets.research 4
prodcaptain config set budgets.research ""
prodcaptain config set models.codex.gpt-6.2-sol.efforts low,medium,high
prodcaptain config set models.codex.gpt-6.2-sol.family openai
prodcaptain config set roles.reviewer.label -- "-my label"
prodcaptain config get models.codex
```

`config get` shows your setting, or the default when there is none. An empty value removes a setting. A value after `--` is taken as it is, even one that starts with `-`; the VS Code extension always sends it that way. With no key, `config get` also lists your accounts, each with the command that signs in to it; it doesn't ask the CLIs who is signed in, which `prodcaptain account status` does.

- **Roles:** `roles.<role>.<field>`. The roles are `implementer`, `designer`, `reviewer`, `challenger`, `verifier` and `drafter`. The fields are:
  - `cli`: `claude` or `codex`. The default is `codex` for the reviewer and `claude` for every other role.
  - `model` and `effort`: when not set, the CLI uses its own default. An effort is `low`, `medium`, `high` or `xhigh`; `config set` and `profile set` refuse any other, and `run` and `rerun` refuse a profile or settings file that holds one, and create no run.
  - `label`: a name for the sign-in, shown to you only.
- **Models:** `models.<provider>.<id>.<field>`, one list per provider (`claude` or `codex`) of the models you pick from. The list starts empty: add a model by setting one of its fields, and it goes last. The fields are:
  - `label`: a name shown to you;
  - `efforts`: the efforts the model supports, comma-separated, from `low`, `medium`, `high` and `xhigh`. A role on a listed model may use only one of them, so `config set` refuses a role effort the model doesn't support, and a model the list gives the other provider. Change the effort before the model when the new model doesn't support the old effort. A model you haven't listed, or listed with no efforts, isn't checked: its CLI accepts or refuses it.
  - `family`: `anthropic`, `openai` or `google`. Review independence compares the reviewer's and the challenger's families (see [Readiness and independence](#readiness-and-independence)); without one listed, the family is told from the model's ID, and an ID it can't place counts as reduced.

  `config set models.<provider>.<id> ""` removes a model, and an empty field value removes that field. A model ID may hold dots, such as `gpt-6.2-sol`, but may not be `label`, `efforts` or `family`, nor end in `.label`, `.efforts` or `.family`: such an ID is refused, in your settings and in a profile, because its key would read as a field of another model.
- **Budgets:** `budgets.<name>`, how often a loop may run. Each has a fixed ceiling, and a higher value is refused, wherever it is set, so no loop ever runs past its ceiling.

  | Budget | Default | Ceiling |
  | --- | --- | --- |
  | `check_repair` | 2 | 5 |
  | `remediation` | 2 | 20 |
  | `research` | 3 | 5 |
  | `journey_turns` | 200 | 200 |
  | `milestone_issues` | 100 | 100 |
  | `quota_retries` | 3 | 10 |

- **Where CI runs:** `ci.mode`, `hosted` (GitHub-hosted CI, the default) or `local` (Local CI). See [Where CI runs](#where-ci-runs).

A profile can set the same `roles`, `budgets`, `models` and `ci`. Each role field and budget is decided on its own: the profile first, then your settings, then the default. So a profile that sets only the reviewer's `cli` keeps the `model` from your settings. A provider's model list is taken whole: a profile that lists `codex` models replaces your `codex` list for that project, and keeps your `claude` list. The roles are then checked against the lists, so `run` refuses a profile whose role effort its listed model doesn't support.

### How long an agent may run

An agent step is stopped after 30 minutes, and the run fails with `claude timed out after 30m0s` (or `codex`). The files the agent changed stay in the worktree. For a project with large issues, raise the limit in its profile, `~/.prodcaptain/projects/<id>.json`, in seconds:

```json
"timeouts": { "agent_s": 5400 }
```

Then resume the run: it takes the new limit, and its next agent goes on from the files that are there. The limit is read when a run starts or resumes, so a run that is working keeps the one it has. It doesn't change the time limit of a check, which is the check's own `timeout_s`.

### Where CI runs

A pull request's checks can run in two places, and you choose which for all projects and, if you like, for one project:

- **GitHub-hosted CI** (`hosted`, the default): the repository's GitHub Actions workflow runs on every pull request, as it always has. Every existing project stays on it until you change the setting.
- **Local CI** (`local`): ProdCaptain already runs the project's required checks and the secret scan on your Mac, in the check sandbox, on the exact tree it commits. In Local CI, a pull request from one of the repository's own branches uses that result in place of the hosted jobs that would run the same checks again, so they use no GitHub-hosted runner minutes. A pull request from a fork, or from any branch outside the repository, always runs every hosted job, whatever the mode, its branch name, labels or text, and never runs anything on your Mac.

```sh
prodcaptain config set ci.mode local              # all projects
prodcaptain profile set ci.mode hosted            # this project only, whatever your setting
prodcaptain profile set ci.mode ""                # this project follows your setting again
prodcaptain config get ci.mode
```

`config get` and Settings show the mode the project's next run uses and where it comes from: this project, your settings or the default. A run keeps the mode it started with, also when you resume it after changing the setting. Neither command changes anything on GitHub: the repository honours Local CI only after its [one-time setup](#local-ci-setup). Back on GitHub-hosted CI, the repository's hosted workflow runs every job only once `PRODCAPTAIN_CI` is no longer `local`: a hosted run's preflight warns while it still is, with the variable to delete.

**In a run on Local CI:**

- Preflight, and `doctor` for every project on Local CI, check the repository's setup and name what is missing; a run whose repository isn't set up is refused before any agent starts, with what to set up.
- Right after each push, the run posts its result on the head it pushed, as the commit status `prodcaptain/local-ci`: *Checks passed on the operator's Mac*, with the tree the checks ran on and the run's ID. Only a head whose required checks and secret scan all passed on its exact tree is ever posted, and only as passing.
- Readiness requires the result on the head: when the run pushed nothing, as when it reviews a pull request you made (see [Reviewing a pull request](#reviewing-a-pull-request)), readiness posts it. Either way, readiness then runs the head's failed workflow jobs again, once, so that a gate that ran before the result was there reads it. When that fails, as on a network error, readiness fails with the next action, and `prodcaptain resume <run>` runs them again. A head whose checks didn't all pass is not ready, and gets no result.
- On GitHub, the workflow's gate, `CI result`, passes only on a passing `prodcaptain/local-ci` status on the pull request's exact head. A missing one, as on a commit pushed by hand after the run, fails it, and its message says what to do: run [Review a PR](#reviewing-a-pull-request) on the pull request.

### A project's own roles and budgets

`prodcaptain profile set` changes one role field, budget or `ci.mode` for one project, in its profile. By default it is the project of the checkout you are in; `--profile=<id>` names another. An empty value removes the project's value, so your setting, or the default, applies to it again:

```sh
prodcaptain profile set roles.reviewer.cli claude
prodcaptain profile set budgets.remediation 6 --profile=sample
prodcaptain profile set roles.reviewer.cli ""
prodcaptain profile set roles.reviewer.label -- "-my label"
```

The keys are the `roles.<role>.<field>`, `budgets.<name>` and `ci.mode` keys above, checked as `config set` checks them: the role, the field and the effort must be known, a budget can't go above its ceiling, and the role, merged with your settings as a run merges it, must run a model its lists allow, at an effort that model supports. A refused value changes nothing in the profile, and the error says why. A write keeps every other key of the profile, and the file's permissions. A project's own model lists are not changed this way: edit them in the profile. The answer gives the project's own value (`own`, `null` once removed), the value its next run pins (`value`) and where that comes from (`source`: `project`, `settings` or `default`).

`config get`, with no key, also shows the project of the checkout you are in: each role field and budget as its next run pins it, with its source, and the providers whose model list the project holds itself. In a folder that is not a git checkout, or one no profile names, it says so instead.

**In VS Code**, Settings has two scopes, and the tabs at the top say which one you change:

- **This project: *id*** is the profile of the open folder. **Where CI runs** offers *Same as all projects*, *GitHub-hosted CI* and *Local CI*, and says which mode the next run uses and where it comes from. Each role field and budget shows the project's own value, which you can change and save, and under it the value the next run will use and where it comes from: this project, your settings or the default. **Remove** takes the project's value away, so your setting or the default applies again. When the project lists its own models, it says so; when its values would refuse a run, it says why.
- **All projects** is your settings, as `config set` changes them, with your accounts, model lists and **Where CI runs**, *GitHub-hosted CI* or *Local CI*. A setting the open project overrides says so, with the project's value, and **Go to it** opens that value under This project.

The arrow keys, Home and End move between the two tabs, and each field's name tells a screen reader its scope. With no folder open, or a folder no profile names, Settings shows only All projects and says why.

A run pins these values when it starts (see [Runs](#runs)), the model lists included. A change to your settings or the profile applies to the next run, never to one already started. A role's model or effort changed on resume is checked against the run's pinned lists.

`PRODCAPTAIN_HOME` replaces `~/.prodcaptain` in every path above. It must be an absolute path outside every sign-in folder, and `HOME`, `CLAUDE_CONFIG_DIR` and `CODEX_HOME` must be absolute when set: otherwise every command that uses ProdCaptain's folder refuses to start, as `invalid_input`, before it writes anything, and `doctor` reports the same problem with the same fix.

## Running one skill

`run-skill` runs one of ProdCaptain's skills on your project. Import the project's [profile](#importing-a-profile) first, then start the run from the project's checkout, with no uncommitted changes:

```sh
prodcaptain run run-skill skill=research-codebase args="How does the billing import work?"
```

It prints the run's ID and returns while the skill works in the background, so you can close the terminal. Follow it with `prodcaptain status <run> --follow`, or add `--wait` to the command to wait for the end.

| Parameter | Meaning |
| --- | --- |
| `skill` | Required. The skill's name, such as `research-codebase`. |
| `args` | What you want from the skill: its question or arguments. The agent can't ask you anything during the run, so say all it needs. It may run to several lines: Start a run gives it a large box, which can also load a Markdown or text file, as the feature-intake goal does ([Designing a capability](#designing-a-capability)), and the command line takes `args-file=<path>`. |
| `inputs` | Files in the checkout the skill works from, separated by commas. |
| `class` | `edit`, the default, `read-only` (see [The read-only class](#the-read-only-class)) or `interactive` (see [The interactive class](#the-interactive-class)). Any other, an empty one included, is refused before the run claims the checkout or starts an agent, and `status` gives the next action. |
| `schema` | Read-only class only: the kind of document the skill answers with, one of the run's [`schemas/`](../schemas/), such as `findings`. The default is `handoff`. |
| `answer` | Read-only class only: the answer's file name, such as `review.json`, saved in the run folder's `answers/`. A name with a folder in it is refused, so an answer never replaces a record of the run. Required unless `schema` is `handoff`. |

The run does this:

1. Before the run exists, `run` checks the workflow's [prerequisites](#runs): that ProdCaptain runs on your platform, that git is installed and that the project's profile is valid. If not, nothing starts, and the command prints each problem with its fix.
2. It claims the worktree, then checks that the agent's CLI is installed and that the worktree is clean. If not, it parks as `blocked` and `status` gives the fix; `prodcaptain resume <run>` checks again.
3. It runs the skill as your `implementer` role, with the project's profile and contract documents in its prompt.
4. It checks that the agent made no commit and changed no branch, and that its handoff is valid.
5. It writes the run's summary and releases the worktree.

The skill's edits stay in the checkout, uncommitted: review them with `git status` and `git diff`, then commit or discard them yourself. Read the skill's output with `prodcaptain status <run>`: it shows what the skill reports, any database changes to apply, and anything left for you to do.

The skills are the folders of [`skills/`](../skills/). A skill that talks with you, such as `project-intake`, runs in the [interactive class](#the-interactive-class).

### The interactive class

```sh
prodcaptain run run-skill skill=project-intake class=interactive
```

With `class=interactive`, the skill runs as your `implementer` role, as in the edit class, but you work with the agent: in the box when the run was started or resumed in VS Code (see [Working with an agent in the box](#working-with-an-agent-in-the-box)), and in a terminal when it was started at the command line, as below. Only a skill whose `capabilities` in its `SKILL.md` include `interactive` runs in this class: another is refused before any agent starts, and `status` names the classes to use instead.

1. The run claims the checkout, checks it, writes the prompt and checks git, as the edit class does. Then it reaches the interactive step and parks as `terminal`: the run's driver runs in the background, with no terminal, so it never starts the agent itself. `prodcaptain status <run>` gives the next action, `prodcaptain resume <run> --attach`.
2. Run that command in a terminal, in the project's checkout. It takes the run, starts the agent in that terminal, on the step's account, and you work with it there.
3. When you and the agent agree that the step is done, the agent runs `prodcaptain step complete` (see [Commands you don't run yourself](#commands-you-dont-run-yourself)). ProdCaptain waits until the agent's turn is saved, records the step's usage, and stops after that one step.
4. Only when the step completed does the command start the run's driver in the background for the rest: the git check, the handoff and the summary, as in the edit class. Then it exits, and you can close the terminal.

If the agent exits before it runs `prodcaptain step complete`, or you close the terminal, the step has not completed: the command says so, starts no driver, and the run shows `stopped` (or `failed`) at that step, still waiting there. `prodcaptain resume <run> --attach`, in a terminal, runs the step again, in a new session, told the answers you gave so far; Resume in VS Code goes on in the box instead. The edits the agent had made are still in the checkout. Should the command itself be killed before it records the end, the run shows `interrupted`: `prodcaptain resume <run>` parks it at the step again first.

`resume --attach` takes no other option. It refuses a run that is not waiting at an interactive step, and one whose standard input is not a terminal. A step that waits in the box, at a question or at its proposal to finish, can go on in a terminal with it: the terminal's agent is told the answers you gave and the question still waiting, and each answer you give there is kept, so the box doesn't ask it again.

#### Working with an agent in the box

In VS Code, every interactive step asks you in the box on its Run screen, and no terminal opens ([ADR-019](adr/ADR-019-interactive-steps-ask-in-the-box.md)). This holds for the assessment, security, brief, contracts and hand-off of onboarding, the brief, architecture, security, contracts and plan of a new project, the architect, contracts and plan of the design paths, and `run-skill` with `class=interactive`. The run's driver runs the agent itself, without a terminal, and the run waits, with no process running, each time the agent asks you something:

1. **While the agent works,** the bar says what it is doing, such as *The agent: Reading the project.*
2. **A question.** The bar says **Step *step* asks you**, and **This step** shows the agent's questions, up to four at a time. Each has its context, where a table shows as a table that scrolls on its own, its suggestions, each with what it means, and a box for your own answer. A question may take several suggestions. Press **Answer** when each question has one. The agent then goes on in the same session.
3. **Go back.** **Earlier answers in this step** lists what you answered. **Change this answer** on one sends your new answer to the agent with your next reply.
4. **Finishing.** When the agent has what it needs, it proposes to finish: the bar says **Step *step* proposes to finish**, and **This step** shows its summary. **Accept** ends the step, and the run goes on. Or write what to change and press **Ask for this change**: the agent goes on, then proposes again. Accepting is not an approval: the contracts gate stays the only one.

Closing the panel or VS Code loses nothing: the question is there when you open the run again. At the command line, `prodcaptain answer <run> '{"action": "answer", "answers": {"<question>": "<answer>"}}'` answers, `'{"action": "accept"}'` accepts, and `'{"action": "change", "text": "…"}'` asks for a change; `"revised": {"<question>": "<answer>"}` changes an earlier answer.

The agent keeps the permissions of the step: a Claude Code agent edits files in the checkout as the edit class allows, and every other permission it asks for is denied, never answered for you. It is told so, and may ask you in the box to do it yourself. A Codex agent ends its turn with its questions instead of asking them, and goes on in the same session with your answers.

A run started in VS Code can go on in a terminal with `prodcaptain resume <run> --attach`, and one started at the command line goes on in the box when you press **Continue here** on its screen, from the same step, with the answers given so far.

While a Claude Code agent works in the terminal, ProdCaptain puts its own command, `prodcaptain internal statusline-record`, in Claude Code's status line, so it can record the step's token usage and cost. Your own status line, if you have one in your Claude Code settings, still shows: ProdCaptain runs it on the same input. A `settings.json` that is a link, as into a dotfiles repository, is followed, unless it leads into a sign-in folder.

### The read-only class

```sh
prodcaptain run run-skill skill=code-review class=read-only schema=findings answer=review.json args="Review the billing import"
```

With `class=read-only`, the skill runs as your `drafter` role, which may read the checkout but never change it:

- The run takes no claim, so it can run beside an editing run on the same checkout, and needs no clean worktree or check sandbox. A change made while another run holds the checkout's claim is that run's, not the drafter's: the run logs it and goes on.
- The agent gets only the read tools: Claude Code runs with `--tools Read,Grep,Glob`, and Codex with a read-only permission profile and `--ephemeral`. Neither can read your credential paths. Its session is never saved, so no later step continues it.
- It answers with one JSON document, and ProdCaptain checks it against the schema before writing it: to `answers/<answer>` in the run folder, or, for a `handoff`, where an edit run's handoff goes, and validates it as one. An answer that doesn't meet the schema fails the step and isn't saved. The agent writes no file. The run's summary shows the answer: a handoff's summary and actions, or another answer's file and document, which `prodcaptain status` prints as `output:`.
- A session that changed HEAD or `git status` while no other run held the checkout's claim, or that ran with any tool able to write, fails with `permission_violation`, and its answer is not saved.

## Delivering an issue

`develop-issue` takes one GitHub issue to a reviewed pull request. The profile needs `github.repo`, `github.base_branch` and at least one required check, and `gh` must be signed in with the `repo` scope.

```sh
prodcaptain run develop-issue issue=42
```

**Contracts.** Every contract the issue cites in its `Contract refs` section must be approved at its current revision, at [the contracts gate](#approving-contracts-and-answering-questions), wherever it is reached: a design run, such as the [journey builder](#writing-the-user-journeys) or a [design path](#the-design-paths) of `feature-intake`; a [setup run](#setting-up-a-project); an [`approve-contracts`](#approving-contract-documents) run; or **Approve and merge** (see [Delivering a milestone](#delivering-a-milestone)). A run on an issue that cites a contract not approved, or changed since, parks as `blocked`, and its next action says what to do. When the profile sets `require_contract_approval`, an issue must cite an approved contract.

**Contract edits.** When the issue, or an accepted review finding, needs an edit to a contract document, a new ADR included, the agent makes it in the issue's own pull request, and the PR body's `Contract` section lists it ([ADR-020](adr/ADR-020-contract-edits-in-a-delivery-pull-request.md)). Review it before you merge: it is the contract change you approve. The agent still stops on work that contradicts a cited journey step or changes or drops a `SEC-<n>`, and on an edit of contract documents another project holds. With auto-merge on, a milestone run never merges such a pull request: see [Delivering a milestone](#delivering-a-milestone).

The run does this:

1. It claims the worktree first, so a second run on it parks as `blocked` and names the run that holds it. Then it checks the agents' CLIs, `gh`'s sign-in, the required checks, a clean worktree, the check sandbox and the issue's contracts: each must be approved at its current revision. A worktree that isn't clean parks the run as `blocked`, naming the checkout and each changed or untracked path, staged, unstaged or untracked, with **Recover the worktree** as its next action (see [Recovering the worktree](#recovering-the-worktree)).
2. It reads the issue and puts the worktree on its branch, `feat/issue-<n>-<title>`, created from `origin/<base>` or reused when it descends from it.
   - **An empty branch.** A branch that holds no commit `origin/<base>` lacks, in the worktree or on GitHub, is moved to `origin/<base>`'s head, and the run goes on. An earlier run that stopped before its first commit, such as one a milestone run set aside, leaves such a branch. The step's line in the run's `events.jsonl` and `driver.log` says so, with the commit the branch was at, and its `output.json` has it as `moved_from`. Nothing is lost: the branch's commits are all on the base branch.
   - **A branch with a commit of its own**, in the worktree or on GitHub, is never moved or deleted. When it doesn't descend from `origin/<base>`, the run stops, and its next action says how to bring the branch onto `origin/<base>`, or to delete it. When GitHub's has commits the worktree's lacks, the next action says to bring the worktree's up to it, or to delete it.
   - **A branch another checkout is on** (`git worktree list`) parks the run as `blocked`. The run names that checkout, and says whether it is live or a stale registration whose folder is gone. A live one is yours to move off the branch: ProdCaptain never moves it. A stale one is removed by **Remove the stale registration**, once you confirm it. See [Recovering the worktree](#recovering-the-worktree).
3. The `implementer` runs `develop-gh` with the issue and its contracts. It commits nothing.
4. The profile's checks run in the sandbox, after the secret scan. A scan that finds anything stops the run at **Review secret-scan findings**, before any other check or repair (see [the secret scan](#the-secret-scan)). A required check that fails is repaired: the implementer's session continues with the failing checks and the end of their output, up to `budgets.check_repair` times (default 2, ceiling 5). When they still fail, the run fails with `check_repair_exhausted`, the checks left failing in `summary.json`'s `unresolved_ids`, and the next action. Nothing is committed. A blocked handoff parks the run as `blocked` instead of a repair, whether or not the checks pass.
5. It checks that the agent moved no git state and changed only allowed paths, validates its handoff, and checks the contracts again, at the revision the implementer was given. It reads them where the branch leaves the base branch: the pull request's own contract edit passes, and a contract that changed on the base branch since parks the run.
6. ProdCaptain commits the certified tree (`feat: implement #<n> - <title>`), pushes it and opens the pull request, whose body is the handoff. Only these steps, and the comments below, write to git and GitHub.
   - An open pull request of the branch is reused. A closed or merged one is left as it is: when you close an issue's pull request without merging it and keep the issue open, a new run delivers the issue again and opens a new pull request, with no need to reopen the old one. The branch keeps its name. When the old branch is still there, on GitHub or in the worktree, the new run continues from it as step 2 says; delete it in both places first to start again from `origin/<base>`.
7. The review cycle runs (see [The review cycle](#the-review-cycle)).
8. It posts the readiness comment on the pull request, writes the summary and releases the worktree.

## Delivering a milestone

`deliver-milestone` delivers a milestone's issues one at a time, each as `develop-issue` would (J3b). It needs what `develop-issue` needs (see [Delivering an issue](#delivering-an-issue)), and the milestone, which **Deliver milestone** on Home lets you pick. On the command line, name it by its number or its title, as `prodcaptain pick milestones` lists them (`#6 v0.2: 3 open, 0 closed`):

```sh
prodcaptain run deliver-milestone milestone=6
prodcaptain run deliver-milestone milestone=v0.2 auto_merge=true
prodcaptain run deliver-milestone milestone="Stage 6 — Milestone Runner and doc triage"
```

- **A number** is digits, with or without a leading `#`: `milestone=6` and `milestone=#6` are the same. Digits are always a number, even when a milestone has them as its title.
- **A title** is the whole title of an open milestone, its case included; spaces around it are ignored. Quote a title that has spaces in it, as above. When no open milestone has that title, the run fails, and its message lists the repository's open milestones with their numbers.
- The run records the milestone's number in `milestone.json` when it first finds it, and uses that number from then on: renaming the milestone while the run works, or before you resume it, changes nothing. A next action that starts a new run for the milestone names it by its number.

**Which issues it may pick** is set in the profile's `milestone_runner` section. `prodcaptain config` doesn't set it: edit the profile, `~/.prodcaptain/projects/<id>.json`, and add the section at its top level, for example:

```json
"milestone_runner": {
  "ready_statuses": ["Todo", "In Progress"],
  "exclude_labels": ["release"],
  "merge_method": "merge"
}
```

- **`ready_statuses`** are names of options of the Status field of the profile's `github.project`, as the Project shows them; case doesn't matter. With them set, the run picks only an issue that is on that Project with one of these Statuses, and the profile needs `github.project`. Leave the key out, or give an empty list, to pick issues whatever their Status, and whether they are on a Project or not.
- **`exclude_labels`** are labels the run never picks, in any case. `release` is excluded whether you list it or not.
- **`merge_method`** is how the run's auto-merge and **Approve and merge** merge a pull request: `merge` (the default), `squash` or `rebase`.

No name may be blank. `prodcaptain profile show` prints the section as the run will read it, and `prodcaptain run` refuses an invalid value, naming its path, before the run exists.

The run is made to work unattended, overnight for example: you answer once, at its start, and then an issue that fails or needs you is set aside, and the run goes on with the next one. It claims the worktree, checks what `develop-issue` checks before it starts, and then:

- **It keeps the Mac awake** (J3b.6) until the run ends or stops, with `caffeinate`. When that can't start, the run goes on and warns that the Mac may sleep. A run that starts on battery warns that the Mac needs power and an open lid: closing the lid puts it to sleep even while the run works.
- **It reports on the milestone's open issues** (J3b.5), before the first one starts. A read-only agent, the `drafter`, says of each one: ready, will need a contract approval, unclear, or seems to depend on another issue without saying so, with why. Work that contradicts a journey step, or changes or drops a `SEC-<n>`, is unclear: its delivery blocks, and the run sets it aside. The report asks nothing and changes nothing on GitHub. What it says of each issue shows in the round, below. **No report, no issue:** when the report fails, a quota limit or a sign-in problem included, or its answer isn't valid, the run stops before the first issue, as failed, with the reason and its next action. Fix what it says; `prodcaptain resume <run> --from report` then runs the report again (a resume without `--from` runs the step that failed again). The run never starts an issue without the report and its round. The Run screen's **Output** and `prodcaptain status <run>` show the report, with the run's warnings.
- **It asks you about every issue it may deliver, in one round** (J3b.8), before the first issue starts, so that the run then works alone. The round holds every issue the run may deliver, whatever the report says of it, a ready one included: not the release issue, nor one it would skip anyway. An issue blocked by another one of them is in it too, as it becomes eligible in the same run. With none, the run has nothing to deliver, and its **Output** says why.
  - **The questions.** A `designer` agent, with the `milestone-contracts` skill, drafts the changes and asks you about each user journey they serve: "This is the new journey. Do you approve it?" Each question leads with what changes for you: for each change, the issue it serves, by number and title, linked to the issue; the journey and the step it adds, changes or removes, by ID, and for a new step where it fits; **Today**, what you see or do there now; **After delivery**, what you will once the issue is delivered; and **Why**, the request it answers. When the agent didn't check what is built, **Today** says it comes from the current contract, or what couldn't be established. A change with no direct effect on you, such as an architecture rule, names no step: **Today** and **After delivery** are the obligation before and after, and **Why** says why it matters. Then the question shows the journey as it will be, what changes in it, the issues that need it, and under it the exact text of each change to the brief, the architecture and the ADRs. An unclear issue gets the journey the agent proposes to settle it. **A new technology** an issue needs, outside the architecture's `## Technology set`, is one of these changes: the entry in that section and the ADR that adopts it, with their exact text. Answer **Approve**, or ask for a change, which it drafts again, its explanation with its text. In VS Code the questions show in the box on the Run screen; at the command line, `prodcaptain resume <run> --attach` asks them in a terminal, as for any interactive step (see [Approving contracts and answering questions](#approving-contracts-and-answering-questions)).
  - **What needs no change.** The agent lists each issue that needs no contract change. With no change at all, it still asks you to accept its lists before the run goes on. Accepting them approves the round: no contracts gate opens and no pull request is made.
  - **What you do by hand.** The agent lists each thing an issue needs before its delivery that an agent's step can't do, with the issue: a tool to install on the Mac, or a proof to run by hand, such as on a real Mac or device. It asks whether each is done: answer **Done** or **Not yet**. The run delivers no issue with one not done yet: the issue waits, with that reason, and a later run delivers it once it is done. The round never runs a proof itself. The run's **Output** and `prodcaptain status <run>` show these lists, with your answers.
  - **The approval.** When the round changed a document, [the contracts gate](#approving-contracts-and-answering-questions) then opens on every document it changed, as for any approval: **Approve** on the Run screen, or the `prodcaptain approve` command its next action gives. Above the documents, the gate shows the same explanation of what changes for you, as you last saw it in the questions. Stopping the run and opening the review again shows the explanation of the version on screen; a run started before ProdCaptain kept one shows its documents and diffs as before. The round is mandatory: no issue starts until every change in it is approved, and nothing skips it. Stopping and resuming the run never asks again for a change you already approved.
  - **One pull request, merged first.** Once you approve, the run commits the documents on the branch `docs/milestone-<run>`, after the project's checks and the secret scan, opens one pull request and merges it to the base branch, whatever `auto_merge` says, before the first issue starts. Every issue then works from the approved contracts. When GitHub refuses the merge, or the base branch changed one of the documents since, the run stops with the next action: fix what it says, then resume; or, when the documents changed, start a new run, whose round shows them as they are.
  - **Text the work writes.** Some text only the work can write, such as the results of a proof an ADR records. The round approves the decision with that part marked to be filled in later, between `<!-- prodcaptain:later <id> -->` and `<!-- prodcaptain:end <id> -->`, and keeps your approval in the run folder. With `auto_merge=true`, the pull request that fills it in is merged on that approval, below, also after you stopped and resumed the run.
  - **Approvals that can still come later.** With `auto_merge=true`, two kinds of contract edit merge with no other approval, below: one that only fills in what the round marked, and one that only adds lines that describe its issue to the architecture. A pull request that changes a decision (an ADR), a security rule (`SEC-<n>`), a user journey, the brief or the technology set beyond what the round approved still waits for **Approve and merge**, and so does any edit ProdCaptain can't tell is one of the two, as when a review finding asks for it. So does every pull request with auto-merge off, which you review and merge yourself.
  - **What isn't built.** When an issue whose contract change the round merged isn't delivered, set aside, skipped or never picked, the run's **Output** and `prodcaptain status <run>` name it: the contracts then describe something that isn't built yet.

Then it repeats these steps:

1. **It picks the next issue:** the milestone's open issue with the lowest number that nothing holds. The run folder's `milestone.json` lists each issue that waits, and why:
   - an issue labelled `release` is never picked, whatever the profile says: the release-readiness issue is yours;
   - nor is one with a label in the profile's `milestone_runner.exclude_labels`, in any case;
   - with `milestone_runner.ready_statuses` set, an issue waits while its Status on the profile's `github.project` is not one of them, or while it isn't on the Project;
   - an issue waits while an issue its `Dependencies` section says it is `Blocked by` is open, or GitHub can't say whether it is;
   - an issue with an open pull request from an earlier run, on its `feat/issue-<n>-…` branch, is not delivered again, and the run says so: merge or close that pull request first. Once it is closed, a run delivers the issue again, as long as the issue is open, and opens a new pull request;
   - an issue whose merged pull request left criteria not confirmed (see [Criteria not confirmed](#readiness-and-independence)) waits for their outcomes, and the run lists them as its reason, with the `prodcaptain criteria` command that records them. Once each has one, the issue is closed when every criterion is confirmed; when one is not met, it stays open, and a run delivers it again. A pull request closed without a merge leaves nothing to wait for. The round leaves such an issue out too;
   - an issue with an install or a proof by hand you answered **Not yet** in the round waits, naming it;
   - an issue this run has already delivered is not picked again.
2. **It delivers the issue** with a child `develop-issue` run, in its own run folder, which runs in the milestone run's driver, under its claim. `prodcaptain status <child>` shows it, with `within` naming the milestone run.
   - **Quota.** When the child parks on quota (see [When a run stops on quota](#when-a-run-stops-on-quota)), the milestone run waits until the reset the CLI reported, or, with none, 15 minutes, then 30, then 60, and resumes the child. After `budgets.quota_retries` waits (default 3, ceiling 10) it fails with `quota_retries_exhausted`; resume it once the limit resets. **Stop** ends the wait at once. While it waits, `prodcaptain status <milestone run>`, its **Output** and Home say so, until when, and which issue it then resumes. The child is the milestone run's to resume: it shows under **Running**, and its next action points to the milestone run, as a resume of it by hand would race the milestone run's own.
   - **A child that fails, blocks or asks** is set aside (J3b.2), and so is an issue closed on GitHub during its delivery, unless its pull request was merged. The issue's line in the run's output says why, and its next action. The changes the child hadn't committed are kept in its run folder as `uncommitted.patch`, the child is abandoned, and the worktree is left clean on the base branch as GitHub has it, for the next issue: untracked files are removed, ignored ones kept. Once the milestone run has released the worktree, `prodcaptain rerun <child>` delivers the issue again in a run of its own. A child set aside before its first commit leaves an empty branch, which the next delivery of the issue moves to the base branch's head (see step 2 of [Delivering an issue](#delivering-an-issue)), so it stops neither that issue nor those it blocks. A child interrupted by a crash is resumed once by itself.
   - **When going on is pointless,** the run fails with a next action instead: three issues set aside in a row, a worktree that can't be cleaned, or a cause that affects every issue, such as a lost sign-in, a billing problem, GitHub out of reach, a required check that no longer exists or spent quota retries. Do what the next action says, then `prodcaptain resume <milestone run>`: it goes on with the next issue, or with the same one when the cause was not the issue's. For a worktree that can't be cleaned, or one a child's preflight found with changes, the next action is **Recover the worktree** (`prodcaptain recover <milestone run>`). It saves the changes, in the child's folder when that child left them, cleans the worktree and resumes the milestone run, which keeps the issues it completed (see [Recovering the worktree](#recovering-the-worktree)).
3. **Merging stays yours,** unless you start the run with `auto_merge=true`. Each pull request is then merged as soon as its child is ready, through GitHub's API at the head its readiness comment names, with the profile's `milestone_runner.merge_method` (`merge` by default, or `squash` or `rebase`), so the next issue starts from it. ProdCaptain never uses GitHub's auto-merge, and a resume never merges a pull request twice. The run goes on in each case below; the issue's line says why, and what to do:
   - **A pull request that changes a contract document** (J3b.4) is never auto-merged: Go compares the files it changes with the profile's `context.docs` and every file under its `adr_dir`, renames included, and when it can't tell, it doesn't merge either. Its issue **waits for approval**, and the issues it blocks wait too.
   - **The exception: a pull request that only fills in what the round marked** to be filled in later (J3b.8). When each contract document it changes, as the merge would leave it, keeps every other byte of the text you approved in the round, and both markers of each part, it is merged on the round's approval, and the documents are recorded as approved at their new revision, so the issues it blocked become eligible in the same run.
   - **The other exception: an edit that only describes its issue** (ADR-027). When the only contract document it changes is the architecture, whose text on the base branch you approved, and the merge only adds lines to it, it is merged with no other approval. No line may be changed or removed, except inside a part the round marked, whose markers stay. No added line may be a `#` or `##` heading or a `prodcaptain:` marker, name a `SEC-<n>`, or fall under the `## Security`, `## Technology set` or `## Production requirements` heading. The brief, the journeys and every ADR, a new one included, never merge this way. The architecture is recorded as approved at its new revision, naming the run and the rule.
   - **What merged with no other approval** shows on each issue's line in the run's **Output** and `prodcaptain status <run>`: each document, and which of the two rules merged it, for you to read after the run. Any other change, even one line, waits for **Approve and merge**.
   - **A head that moved** since its readiness, or a merge GitHub refuses, leaves the issue ready to merge, with the reason: review and merge it by hand.

**Approve and merge** (J3b.7). Each issue that waits for approval has an **Approve and merge** action on the milestone run's **Output**, while the run works and after it ends; `prodcaptain status <run>` gives the command:

```sh
prodcaptain run approve-contracts pr=12
```

The run opens [the contracts gate](#approving-contracts-and-answering-questions) with the pull request's contract changes, as the merge would leave them on the base branch, with the documents it deletes, and the head it would merge. Above them, it shows what the milestone run's round said the issue changes for you, as the round's questions had it; when no milestone run's round explained that issue, as for a run started before ProdCaptain kept one, the gate shows the documents and diffs alone. **Open diff** shows each document as the merge would leave it, read-only, against the base branch, never the file in the checkout, which is the milestone run's; a document whose text can't be read opens nothing, and the version you approve, below, has its diff. Approving records each document's sha256 and merges the pull request at that head. When its head, or the result of the merge, changed since you opened the review, nothing is recorded or merged, and the gate shows the new changes; a head other than the one its readiness approved says so, with the commits added since. When GitHub refuses the merge, the approval stays: fix what GitHub reports, then resume the run, which tries again. A pull request that waits because its files couldn't be listed, and whose merge turns out to change no contract document, has nothing to approve: it is merged at the head its readiness approved, with no gate, unless that head moved, which leaves it for you to review and merge on GitHub. Stopping or abandoning the review leaves the pull request open. Once Approve and merge has merged it, its issue shows as merged, and the action is no longer offered. `prodcaptain run` refuses `pr=` for a pull request no milestone run waits on, one that is no longer open on GitHub, merged by hand or closed, and while another review of it is under way.

The run ends when no issue is eligible, and releases the worktree. It delivers at most `budgets.milestone_issues` issues (default and ceiling 100): with eligible issues still left, it fails with `milestone_issues_exhausted`, naming them. End it with `prodcaptain abandon`, which releases the worktree, then start a new run to deliver them. With auto-merge off, the pull requests at readiness stay open, and their issues with them. Each child starts from the milestone's release-candidate branch (below) as GitHub has it when the child starts, and the run merges none of their pull requests, so they may all start from the same base: once you merge one, the next may conflict with it, above all when both change the same document. Resolve the conflict on the pull request's branch, run the project's checks on it, then merge it; its head is then no longer the one its readiness comment names. With `auto_merge=true`, each pull request that changes no contract document, or only fills in or describes as above, is merged before the next issue starts, so the next issue starts from it. One that changes a contract document otherwise still waits for Approve and merge, and the next may conflict with it after that merge. Before you start another run for the milestone, merge them into the release-candidate branch, or close the issue of each one you don't merge: a new run skips each issue whose pull request is still open, and each one whose pull request is merged into the release-candidate branch, and delivers again each other issue still open. An issue whose pull request you closed without merging is one of those: its child opens a new pull request (see [Delivering an issue](#delivering-an-issue)). Every next action that starts a new milestone run says so.

**The release-candidate branch** (J3b.9, J3b.10, [ADR-028](adr/ADR-028-milestone-release-candidate-branch.md)). A milestone run never delivers into the base branch. Before its round, it creates `RC/<slug>` on GitHub from the base branch, the slug being the milestone's title in lowercase with each run of characters other than letters and digits one `-` (`Stage 10 — Gen improvements` gives `RC/stage-10-gen-improvements`), or reuses the one it recorded. It records the branch in `milestone.json` and as a line `<!-- prodcaptain:rc RC/<slug> -->` in the milestone's description on GitHub, so a resume, a re-run and a later run of the milestone reuse it, after a rename too. When that name holds a branch the milestone didn't record, the run uses `RC/<slug>-<milestone number>`; when that one is taken too, it fails before its round, naming both, and changes neither: rename or remove one of them, or name the branch to use in that description line, then resume. A branch named there must start with `RC/`: the base branch, or any other name, is refused before the round. The run creates the branch only while GitHub doesn't have it, so one someone else creates with that name meanwhile is left as it is, and the run takes the next name. An issue that becomes eligible only after a round that had nothing to deliver waits for a new run, and `prodcaptain rerun` of an issue's run still delivers to the branch. The round's pull request and every issue's pull request target the branch; each issue's branch starts from it, with every issue merged there before it; an issue blocked by another one goes on once that one is merged there. **Approve and merge** and `auto_merge=true` merge into it, and refuse a pull request retargeted to another branch, under the checks and rules GitHub applies to it. An issue merged there is delivered: no run of the milestone delivers it again, unless a criterion it left is recorded as not met, and it stays open until promotion, as GitHub closes issues only from the default branch: confirming its last criterion doesn't close it before. When the run ends, its **Output** and `prodcaptain status <run>` show the branch with its compare link, the round's and each issue's pull request, and each issue as merged there, waiting or set aside, with its reason and next action. The overview stays on the run for you to come back to.

**Promote RC to main** (J3b.11), named after your base branch, is on the overview of a milestone run that has ended; on the command line:

```sh
prodcaptain run promote-milestone run=<milestone run>
```

It opens one pull request from the release-candidate branch to the base branch, or reuses the open one, with the overview and the commits and files it promotes, and parks as `blocked` until you merge it on GitHub, where the base branch's required checks and rules apply, every hosted CI job included. Its description names each issue without a closing keyword: ProdCaptain closes them itself. When either branch moved, `prodcaptain resume <promotion run>` writes the description again with the new changes, or names the conflict, which you resolve on the release-candidate branch. Pressing **Promote RC to main** again while the pull request is open starts a new promotion run that reuses it; the overview's next action then names that run to resume. Once you merged it, the resume checks that it merged the release-candidate branch into the base branch, and that the base branch holds its merge commit: a pull request retargeted and merged elsewhere closes no issue, and the resume after it opens another. GitHub itself doesn't hold your merge to the changes the run showed, unless the base branch's rules require its checks and an up-to-date branch: when either branch had moved since, the run parks once more, naming the commits the merge holds besides them, and the resume after that goes on. It then records the merge, with the head of the release-candidate branch it merged, and its outcome on the milestone run, closes each promoted issue with a comment, unless its criteria aren't all confirmed, one not met included (see [Delivering an issue](#delivering-an-issue)), which keep it open, and lists the issues the promotion left out. An issue is promoted only when the head the pull request merged holds its pull request's merge commit: one merged into the release-candidate branch after that head, as by **Approve and merge** after the promotion, or whose merge commit GitHub doesn't record, stays open and is listed as left out, with why. The overview then shows each issue closed, left open or left out.

**Hosted CI on the branch.** A pull request into a `RC/…` branch from one of the repository's own branches runs none of `ci.yml`'s macOS jobs: the Mac certified its exact tree before the push, and `CI result` passes with those two jobs skipped. The promotion pull request into the base branch runs every job, and `CI result` stays required there. A pull request from a fork runs every job, whatever its target. In [Local CI](#local-ci-setup), `CI result` also needs the local result on both kinds of pull request, and the promotion pull request runs none of the macOS jobs: run **Review a PR** on it, which certifies its head and posts the result.

## Reviewing a pull request

`review-pr` reviews an open pull request of the profile's repository, and remediates it on its own branch.

```sh
prodcaptain run review-pr pr=17
```

It claims the worktree, reads the pull request and puts the worktree on its head branch, at the head GitHub gives; a local branch ahead of it, or a pull request from a fork, is refused. So is a branch that origin has moved, or rewound, since the run read the pull request: start a new run to read it again. A base branch that has moved on since the pull request was opened is fine: the review covers the changes since their merge base. Every contract that an issue the pull request closes cites must be approved at its current revision on that head, as for an issue; otherwise the run parks as `blocked`. A pull request that closes no issue has no contract to check. The profile's checks run on that head, and a failure fails nothing: the reviewer gets the results. Then the review cycle runs, and the run ends with the readiness comment, as for an issue.

### The review cycle

Every reviewing role is read-only, and starts a new session:

1. The `reviewer` reviews the range from the merge base with `origin/<base>` to HEAD. ProdCaptain gives it the diff, the changed paths, the check results, and the issue, pull request and contracts the run read, in `.prodcaptain/runs/<run>/review/`. ProdCaptain binds its findings to that range and gives each one an ID, `F-<head>-<n>`.
2. The `challenger` decides each finding: accepted or rejected. A finding that cites the technology set or a `SEC-<n>` is always accepted.
3. With findings accepted, each remediation cycle runs `implement-cr` as the implementer, on the accepted findings only, repairs the checks as above, checks that the contracts are still at the revision the run started from, and commits (`fix: address accepted review feedback`), pushes and comments on the pull request that the cycle addressed the findings, with the pull request's head. The `verifier` then checks the fix against each finding's invariant. When the fix step hands off `blocked`, its checks passing or not, the run parks as `blocked` with its reason: resolve it, then `prodcaptain resume <run>`. The fix step runs again, and the run keeps its earlier steps; the pull request stays open, so the run never asks you to start over.
4. The cycles stop when every accepted finding is resolved. After `budgets.remediation` cycles (default 2, ceiling 20) with findings still unresolved, the run fails with `remediation_budget_exhausted`, the unresolved IDs in `summary.json`, and the next action. While the pull request is open, that action never starts the delivery over: correct the pull request by hand, end the run with `prodcaptain abandon <run>`, then `prodcaptain run review-pr pr=<n>`, which runs only the checks and the review again. If you re-run the issue anyway (`prodcaptain rerun <run>`), the new run's implementer is given the accepted findings the run left unresolved, each with its problem, remedy and invariant, in `unresolved-findings.json` beside the issue.

**Findings no file edit can fix.** A fix round may change no file, and is not refused for it: it commits nothing, and the head stays the one the checks passed on.

- **The description.** A finding about the pull request's description is fixed in the run. The fix step's handoff gives the Summary as it must read (`review.description`); ProdCaptain writes it in its own block of the description, between the `<!-- prodcaptain:handoff -->` markers, and never touches the text around it. A pull request with no such block, as one a person opened, gets one appended only when there is something to put in it. After each round, the block also gains the round's criteria not confirmed, evidence and user guide update, and anything you corrected inside it stays. The verifier then reads the description as GitHub has it after each round, also when the round gave nothing for it, so a correction you made on GitHub reaches it.
- **One wrong line.** A finding about one line of another section of the block, such as a false line under **Production evidence**, is fixed by a correction (`review.corrections`): the accepted finding's ID, the section, the exact line and its replacement, or none to remove it. ProdCaptain changes only that line, and only when the finding is accepted, the section isn't **Criteria not confirmed** and the line matches exactly once there. A line changed by hand, missing or repeated is left alone, and `description-skipped.txt` in the run folder says why. The verifier reads the description as GitHub then has it, a resume never applies a correction twice, and no later round or the readiness sync restores the replaced line. A round that only corrects the description makes no commit.
- **Proof.** A finding that asks for the result of a command is resolved by the round that runs it: the handoff gives the result (`review.proof`), ProdCaptain writes it under **Review evidence** in its block, and the verifier decides whether it resolves the finding. A round with no file change, no proof and no description resolves nothing, and counts within the budget.
- **Evidence no step can produce.** When all that is left of a finding is evidence for an acceptance criterion that no step of the run can produce, such as a screenshot on a device the project registers no check for, the fix step says what is missing and why (`review.missing_evidence`). If the verifier agrees that no file edit is left and names the criterion, the finding becomes a criterion not confirmed, with its ID: the pull request names the issue as `Part of #<n>`, and you record its outcome later with `prodcaptain criteria` (see [Readiness and independence](#readiness-and-independence)). Otherwise it stays accepted. Evidence a registered check can produce is never moved this way, and a review of a pull request with no issue of its own (`review-pr`) moves none.
- **Work only you can do.** When a finding needs something no step can do, the fix step names it (`review.operator_needed`) and fixes the others. The run parks as `blocked`, naming the finding and what to do; do it, then `prodcaptain resume <run>`: another fix round and the verifier check it again, beyond the budget if need be, and the run goes on.

The run folder keeps each step's record: `findings.json`, `review-cycle.json`, and for each cycle `remediation-<n>.json`. The roles' answers are in `answers/`: the reviewer's `review.json`, the challenger's `decisions.json` and each cycle's `verification-<n>.json`.

### Readiness and independence

After the review cycle, the run decides whether the pull request is ready. It is ready only when all of these hold:

- With findings accepted, the last remediation cycle ended at HEAD with every accepted finding resolved, and its verification found nothing else. With none accepted, HEAD is still the head that was reviewed, as no verification covers a later commit.
- A finding that cites the technology set or a `SEC-<n>` was accepted, as such a finding always is.
- The run has recorded the pull request, and the head it pushed to it is HEAD.
- Every required check, the secret scan included, passed on HEAD's tree under the current profile.
- Each problem a step reported and didn't fix has an outcome from a review. The implementation's and each remediation's handoff list such problems under `unfixed_problems`; the run keeps them in `reported-problems.json` in the run folder, as `P-<n>`. The next review receives each one with no outcome and makes it a finding, which goes through the cycle like any other, or rejects it with a reason; a review that leaves one out, or answers for one it wasn't given, binds nothing. The implementation's go to the run's review. A remediation's go to a later review in the same run, with no step of yours: once every accepted finding is resolved, a fresh read-only reviewer receives each problem with no outcome, and also each problem that has one, with its reason, so it rejects one that only rewords a decided problem, naming the earlier ID. A fresh read-only challenger then decides each finding it makes, and an accepted one goes to the next remediation cycle and its verification, with the required checks passing again on the new tree before the push. A rejection uses no cycle; remediation cycles count across the whole run, and a later review never gives the budget back. When the budget is spent and a finding of the later review is accepted, the run fails with `remediation_budget_exhausted`, naming it. A cycle that reports another problem gets another later review, so every problem has its outcome before readiness, and the run still ends within the budget. The run's result and the readiness comment keep every review's findings, decisions and outcomes; the later review's records are `findings-<n>.json` and `answers/decisions-<n>.json` in the run folder, `<n>` the cycle it followed. A run started before this behaviour resumes with the workflow it pinned, which has no later review: when one of its remediations reports a problem, readiness refuses. With the pull request open and its checks passed, the next action then keeps the delivery: end the run with `prodcaptain abandon <run>`, then `prodcaptain run review-pr pr=<n>`. That run's review receives each problem the run left with no outcome, as `run <run>, remediation cycle <n>`, as does any later run on the same pull request, or a re-run: each takes them from the latest earlier run on the pull request, or the run it re-runs.

The readiness comment lists each reported problem with its outcome, under **Reported problems**, and the criteria the implementation couldn't confirm, under **Criteria not confirmed**.

**An optional check that couldn't run.** When the run can't run an optional check, such as a mobile check with no check service or a device that can't boot, the check is recorded `NOT_RUN`, with its reason as the check's log. `prodcaptain status <run>`, the Run screen's Output tab and the readiness comment show it as not run, with that reason, and the run goes on: it holds nothing, whatever step reports it, a fix step after the last review included. A problem a fix step reports that names such a check needs no review's outcome: the readiness comment lists it as not run. A check that didn't run is never a pass, and a required one that can't run still parks the run as `blocked`, as no pull request opens while a required check hasn't passed on the exact tree.

**A required check that couldn't run.** The run commits nothing and opens no pull request. It saves the patch in `pending/` of its folder, cleans the worktree, lets go of its claim, and parks as `blocked`, with its delivery pending. The cause is recorded once, in one plain sentence, in `~/.prodcaptain/setup/<project>.json`, under `requirements`, with the runs waiting for it. A pending delivery doesn't stop the project's next run: the worktree is clean and unclaimed. Once the requirement is met (install the tool, start the device), `prodcaptain resume <run>` continues the same run from the checks: it restores the patch on the run's branch, and, when the base branch moved, on the base as it is now, and runs every required check again on that tree. It doesn't implement the issue again, and the requirement is removed. If the patch conflicts with the moved base, or the worktree holds changes of its own, the run stays blocked with the patch kept, and says so.

**The preparation before the checks** (#348). Before the checks run, the run works out the tools and versions they need from the repository's lockfiles, toolchain files (`.nvmrc`, `.node-version`, `.tool-versions`, `.python-version`, `go.mod`, Gradle's wrapper), CI workflows and `README.md` or `CONTRIBUTING.md`, and prepares them for the project with the project's own commands: `go mod download`, the lockfile's `npm ci`, `pnpm install --frozen-lockfile` or `yarn install --frozen-lockfile`, `./gradlew --version` (which fetches the wrapper's Gradle), `pod install`, `uv sync --frozen`, `poetry install`, and `npx expo prebuild --no-install` for an Expo app with no committed iOS or Android project. A step runs in the check sandbox with the network its downloads need, and what it fetches stays in the project's check home under `~/.prodcaptain/checkhome/<project>`. A step whose lockfile and versions haven't changed since it last ran isn't run again, so a Gradle upgrade is prepared by the next run with no action from you. The checks keep their own network and sandbox limits. The run writes what it found and did in `prepare/prepare.json` of its folder, and each step's output beside it.

Downloads need your permission: give it on the project's first run (see [The project's permissions](#the-projects-permissions)), or later with `prodcaptain setup --allow=downloads`. Without it nothing is downloaded, and the run records one outstanding requirement saying so. ProdCaptain never gives itself a permission: only your answer writes one. When the repository documents a local environment file (`.env.example`, `.env.sample` or `.env.template`) and git ignores `.env`, the run copies the example to `.env`; a key the example leaves empty is an outstanding requirement naming the key, since only you have its value. A secret value is never printed, logged or committed, and an existing `.env` is never changed. A tool that isn't on the PATH, such as Node.js or Java, is an outstanding requirement too: ProdCaptain installs none, and never installs Lima, Xcode, the Android SDK, `gh` or git. The requirements are in `~/.prodcaptain/setup/<project>.json`, each once, and the run goes on: a step that fails or isn't allowed is never a pass, and the check that needed it reports its own result.

**Criteria not confirmed.** When the implementation's handoff lists acceptance criteria under `criteria_not_confirmed`, such as one that needs a real Mac, the pull request names the issue as `Part of #<n>`, with no closing keyword on any line of its block, so its merge doesn't close the issue, and lists them under **Criteria not confirmed**. `deliver.pr` records them in `~/.prodcaptain/criteria/<project>/<issue>.json`, with the run, the pull request and their outcomes, and readiness records them again from the same handoff; the record stays when you delete the run. `prodcaptain status <run>`, and the Run screen's Output tab, list each as not confirmed, after the merge too, until you record its outcome. Until each one has an outcome, the run is listed under **Waiting for you**, in the sidebar, on Home and in the status bar's count, with **Record outcomes** as its main action, which opens the run's Output tab: there each criterion with no outcome has **Confirmed** and **Not met**, with an optional note. Or record one from a terminal:

```bash
prodcaptain criteria <run> <n> confirmed|not-met [--note=<text>]
```

ProdCaptain then posts the outcome on the issue as a comment starting with its marker, `<!-- prodcaptain-criterion:<pr>:<n>:<count> -->`, where `<count>` counts the outcomes recorded for that criterion: each new outcome gets one comment, and the same outcome and note recorded again, as a retry, posts nothing. Once every criterion is confirmed, ProdCaptain closes the issue, when GitHub shows it open. A criterion not met leaves the issue open, for a new delivery. When GitHub can't be reached, the outcome stays recorded and the command fails with `github_error`; run the same command again, as its next action says: it posts each outcome not posted yet, never one twice, and closes the issue when it should. A record is the run's that last delivered the issue: after a re-run that reuses the pull request, record the outcomes with the re-run's ID, which keeps each one already recorded. A new pull request of the issue starts a new record, as its criteria are tried again, and a delivery of the same pull request whose handoff lists none removes it, as its body closes the issue again.

An outcome is your input, never an approval. A milestone run doesn't deliver an issue again while its merged pull request has criteria with no outcome (see [Delivering a milestone](#delivering-a-milestone)).

Otherwise the step fails with `not ready:` and each problem, and `status` gives the next action. When the review cycle itself failed, read `summary.json`, then correct the pull request by hand, abandon the run and review the pull request again with `prodcaptain run review-pr pr=<n>`. When a required check didn't pass, as when its environment broke it, read each failed check's output in the run folder's `checks/<tree>/` and fix the cause, then run `prodcaptain rerun <run>`, as the next action says: the checks ran at an earlier step, so a resume would read the same results, while the new run checks the head again and reviews it.

When it is ready, the run writes `readiness.json` and posts one readiness comment on the pull request. The comment starts with "Ready to merge", names the pull request and the head you approve by merging it, and lists:

- each check's state on the head's tree, with a result recorded under an earlier profile shown as stale (a change to the profile's permissions alone, such as `prodcaptain setup --allow=hosted_ci`, leaves it current, so the waiting delivery continues), and its skipped tests: their number and names, none, or unknown with why (see [Adding a check](#adding-a-check));
- each finding with its decision, and for one accepted although the challenger rejected it, what it cites;
- the user guide's disposition, the production evidence and the release checks still due (see [Delivery evidence](#agents-billing-and-the-worktree));
- the assumptions and follow-ups, each with where it came from;
- the review's independence.

The comment is posted once: it carries the marker `<!-- factory:<run>:<step>:<attempt> -->`, and a resumed, re-run or lost run finds it by that marker instead of posting another.

**Independence** says whether the reviewer and the challenger ran models of different families, so that one model's blind spot isn't checked by the same model. It is decided by each one's model, never by its CLI. A model the run's model lists give a `family` (see [Settings and budgets](#settings-and-budgets)) has that family. Otherwise, and case doesn't matter, a model whose name contains `claude`, or starts with `opus`, `sonnet`, `haiku` or `fable`, is Anthropic's; one starting with `gpt`, `chatgpt` or `o` and a digit, or containing `codex`, is OpenAI's; one starting with `gemini` is Google's. The run writes it to `independence.json`.

- **Independent:** the two models are of different families.
- **Reduced:** they share a family, or a family can't be determined. A role with no `model` set runs its CLI's default model, whose family ProdCaptain can't know, so it is reduced. To get an independent review, set `roles.reviewer.model` and `roles.challenger.model` (see [Settings and budgets](#settings-and-budgets)) to models of different families.

A reduced independence never stops a run: the readiness comment shows it in bold, with the reason. After a resume that names the reviewer or the challenger with `--role`, or runs one of their steps as another role, the run writes `independence.json` again (see [Stopping, resuming, re-running and abandoning](#stopping-resuming-re-running-and-abandoning)).

## Writing the user journeys

`journey-builder` writes the project's user journeys, one question at a time, at the profile's `user_journey` document, with `journeys.json` beside it.

```sh
prodcaptain run journey-builder
```

ProdCaptain decides the order of the questions: the personas first, then what each persona wants to achieve (each goal is a journey), then for each journey what starts it, its steps, the decisions along the way, what can go wrong and what success looks like. Each question is a new read-only session of the `designer`, with the `user-journeys` skill: it phrases the question and suggests answers from the draft so far, and writes nothing. A turn whose answer is invalid is tried once more; a turn that changed the worktree fails the run.

The run parks as `form` at each question (see [Approving contracts and answering questions](#approving-contracts-and-answering-questions)). Answer with suggestions or your own words, a persona as `name: description`. A question about a list (the personas, a persona's goals, a journey's steps, decisions and what can go wrong) takes one entry per line: tick each suggestion that applies, and each becomes a line of the answer, which you can change and add to before **Answer**. A suggestion enters the document only when you pick it. Besides the suggestions:

- **Don't know** leaves the question open: it goes in the document's open questions.
- **No, that's all** answers "Does anyone else use the product?". So does "no", "none", "nobody" or "nothing else", in any case: no persona is added. An answer that may be a "no" but says more, such as "No one else, just me", is asked about first: **Add it**, **Don't add it**, or answer again.
- **Remove** takes an item out of the draft: pick it in the list under the buttons. A persona goes with its journeys, and a journey with its steps; a step, a decision, what can go wrong, a trigger or a success goes alone, and an emptied question is asked again. At the review, the review is asked again instead, and an emptied question becomes an open question at **Done**. Its IDs are never given again; **Back** brings it back.
- **Done** asks one last question, the review, before the questions end. It lists each persona with its journeys, each persona that has none, and what the brief, the research or the code describes that no journey covers. Add a missing journey as `persona: goal`, one per line, such as `P1: Lend an item`, and its questions follow; remove what is wrong; or press **Done** again, or answer "no" or **Don't know**, to finish anyway. An answer that may be a "no" but says more, such as "No thanks", is asked about first, as above. Every question still unanswered becomes an open question, and so does each part no journey covers, as "No journey covers: …".
- **Back** undoes your last answer and asks that question again; **Skip** leaves it open. At the review, **Skip** goes back to the questions; at a question about an answer that may be a "no", it adds nothing, as **Don't add it** does.

From the CLI, **Done**, **Don't know**, **No, that's all** and **Confirm** are answers like any other, such as `prodcaptain answer <run> -- '{"action": "answer", "text": "Done"}'`. Case, repeated spaces and any full stops or exclamation marks at the end don't matter, and a typographic apostrophe (’) counts as `'`. Give several entries as lines of one text, such as `'{"action": "answer", "text": "Lend an item\nReturn an item"}'`. Remove an item by the ID `prodcaptain status <run> --json` lists under the question's `removable`, such as `'{"action": "remove", "text": "P3"}'`.

IDs are stable. Personas are `P1`, `P2`, journeys `J1`, `J2`, and steps `J1.1`, `J1.2`; an ID removed with Back or **Remove** is never given again. Each journey in the document has its steps' table and a Mermaid flowchart. While the run waits, `journeys/preview.md` in the run folder is the document as it would be written.

- **A hand-written document.** When the document exists without `journeys.json`, the first question proposes its conversion, keeping the document's own IDs, such as `J1b` or `J3.2`, and never giving again an ID its "Retired IDs" line lists. Read the proposal in `journeys/preview.md`: answer **Confirm** to keep it, or say what to change, and a new proposal follows. The questions then continue from the converted journeys.
- **An edited document.** When the document no longer matches `journeys.json`, the run parks as `blocked` before asking anything: ProdCaptain doesn't overwrite your edit. Undo it with `git checkout`, or remove `journeys.json` to have the builder convert the edited document, then resume the run. An edit to either file while the run waits for an answer parks it at Done the same way, with nothing written: undo the edit and resume, or, to keep it, commit it, then abandon the run and run the builder again, which starts from your edit.
- **A design run's change.** A [design path](#the-design-paths) or a milestone run's round that changes a journey edits only the document, in the layout the builder writes: ProdCaptain then writes `journeys.json` from it, and draws its Mermaid flowcharts and its "Retired IDs" line again, so the two stay in step and the next builder run starts from the change. See [The design paths](#the-design-paths).
- **Done.** After the review, the run writes the document and `journeys.json`, then opens the contracts gate on them. The gate shows the journeys document's open questions, and what no journey covers, beside it. Once you approve it, the profile's checks run, the secret scan first, and the run commits the two documents and the contract manifest on the branch `docs/journeys-<run>` and opens a pull request, "Write the user journeys". A secret-scan finding stops the run before the commit.
  - **Approve** with the `approve` command the run's next action gives (`prodcaptain status <run>`), or in VS Code on the Journey builder screen, which shows the gate after **Done**, as [Approving contracts and answering questions](#approving-contracts-and-answering-questions) says.
  - **Merge** the pull request on GitHub yourself: ProdCaptain never merges it. Once the run is over, the Journey builder screen and the run's **Output** link it, and `prodcaptain status <run>` shows it; `gh pr view docs/journeys-<run>` finds it by its branch too.
  - **The checkout** is left on the branch `docs/journeys-<run>`. Start the builder from a clean checkout: the run refuses any uncommitted change, and its branch takes only the two documents and the manifest.
- **The budget.** `budgets.journey_turns` (default 200, ceiling 200) bounds the questions. The question after the last one fails the run with `journey_turn_budget_exhausted`, the questions left open and the next action; your answers stay in the run folder's `journeys/state.json`.

Project setup runs the builder with `setup=true`: then it only writes the document and `journeys.json`, without a gate, commit or pull request, under the setup run's claim, and the setup's own gate approves them. A run started with `setup=true` on its own holds no claim, so it parks at Done and writes nothing: run the builder without `setup=true` instead.

### Approving contract documents

```sh
prodcaptain contracts
prodcaptain run approve-contracts documents=<path>[,<path>…]
prodcaptain run approve-contracts for=<run>
prodcaptain run approve-contracts
```

An active project's contract documents can be approved outside a design or journey-builder run: on the Contracts screen, and on the Journeys screen for the journeys document. `prodcaptain contracts` lists them, each with its state, as the Contracts screen does. `approve-contracts` approves the documents you choose: the ones `documents=` names, separated by commas; with `for=<run>`, the ones that block that run; with neither, every one that needs approval. It accepts only the profile's `context.docs` and the files under its `adr_dir`. It is the same contracts gate, with the same approval record and checks (see [Approving contracts and answering questions](#approving-contracts-and-answering-questions)), and it approves no other document.

- **What it shows.** The run writes a contract manifest that lists only those documents, in `.prodcaptain/runs/<run>/` in the checkout, which git ignores, and parks at the gate. The gate shows each document's diff since its last approved revision when git still has that revision, and otherwise the whole document: an ADR that never changed since the base branch, and was never approved, shows whole. In VS Code the gate shows in place, on the Contracts screen, or on the Journeys screen when you started it there, with **Open diff** or **Open** and **Approve this version**.
- **Approving** records each document's sha256 and HEAD. An approval is refused, and nothing recorded, when a document or HEAD changed after the gate opened: run it again to review the new revision. Once approved, the screens say so, and a run whose issue cites the documents passes its contract check.
- **The checkout.** The run edits no project file: it takes no worktree claim, so it works while a blocked run holds the claim, works while the checkout has other changes, commits nothing and opens no pull request. `git status` and HEAD are as they were.
- **When it's refused.** `run approve-contracts` refuses, with the next action: during setup (the setup's own gate approves the documents); a path that isn't one of the project's contract documents; with both `documents=` and `for=`; `for=` a run that isn't blocked on contract approvals, or that is another project's, unless that project takes its contracts from this one; when every chosen document is already approved at its current revision; and while a run already waits at a contracts gate that lists one of them, or an `approve-contracts` run that lists one hasn't ended (it runs, is stopped or interrupted, or waits at its gate): continue it or approve it there, or abandon it (re-running a stopped one is allowed, as the re-run abandons it). The refusal's next action is `prodcaptain status` of that run. Approving inside a design or journey-builder run works as before.

#### A run blocked on approvals

A run that checks contract approvals, such as `develop-issue` at its preflight or its contract check, and `review-pr` at its contract check, is blocked when a document its issue cites isn't approved at its current revision. Its main action, on Home, in the sidebar and on its own screen, is then **Review and approve *n* documents**, not **Resume**: it runs `prodcaptain run approve-contracts for=<run>`, whose gate lists exactly the documents that block the run, and opens it on the Contracts screen. Once you approve them, that run's last step continues the blocked run on its own, and says so: the blocked run checks its contracts again. In the terminal, `prodcaptain status <run>` gives the same command as the run's next action, which works as printed.

In a project whose profile links the project that holds its contracts, the documents are that project's, and only a run there approves them. The blocked run's main action is then **Review and approve *n* documents in *that project***: in VS Code it opens that project in a new window, once you agree, on its Contracts screen for that run, whose main action is **Review and approve *n* documents for run *id***, an `approve-contracts for=<run>` run there, whatever other runs wait for its documents or other reviews are under way there; **Open its review** when a run there already reviews them. `prodcaptain contracts --for=<run>` there gives the same main action. In the CLI, run `prodcaptain run approve-contracts for=<run>` in that project's checkout. Approving them there continues the blocked run, as above. A document that changed there while the implementer worked isn't offered for approval: approving the new revision wouldn't let the commit through.

When something an approval can't fix blocks the run too, such as a cited file that is gone, the run shows both: its main action is still the approval, and its line says what else it needs, with its own next action, such as restoring the file and then `prodcaptain resume <run>`. A run blocked for another reason keeps its own main action.

The documents a run was blocked on may be approved elsewhere: on the Contracts or Journeys screen, or at another run's gate. The run then counts only the ones that still need approval, and `approve-contracts for=<run>` lists only those. While another run already reviews them, its main action is **Open its gate** or **Open the review**, and its line says to resume it afterwards, unless that review is the one for this run, which continues it; `prodcaptain status <run>` names that run as its next action too, and once that run no longer approves them, the approval for this run again. With none that still needs approval, because each is approved, gone or no longer a contract document, its main action is **Resume**, and so is the next action `prodcaptain status <run>` prints: resuming checks its contracts again. Before a commit, a contract that changed while the implementer worked is not offered for approval: approving the new revision wouldn't let the commit through, so the run says to restore it.

## Designing a capability

`feature-intake` turns a goal, or an open issue, into a feature brief, and follows the path it recommends (J2).

```sh
prodcaptain run feature-intake goal="Let operators export a run's summary"
prodcaptain run feature-intake goal-file=../notes/export-overview.md
prodcaptain run feature-intake issue=42 path=direct
```

Give one of `goal`, `goal-file` and `issue`: more than one is refused, with a message that names them. On Start a run, describe the feature in the goal box, or pick the issue from the repository's open issues. The goal box takes several paragraphs, with headings and lists: it shows about 10 lines, grows with the text, and can be resized. **Enter** adds a line; only **Start** starts the run.

**A goal from a file.** **Choose a file…**, beside the box, loads a Markdown or plain text file's text into the box, where you can check and edit it before you start. The file can be anywhere, inside or outside the project, and is only read. If the box already holds text, ProdCaptain asks before it replaces it. An empty, unreadable or binary file (such as a Word file or a PDF), or one over 128 KiB, is refused with the reason, and what you typed stays. On the command line, `goal-file=<path>` reads the file the same way. Either way, the run keeps its own copy of the text: changing or deleting the file afterwards changes neither the run, nor its resume or re-run. From Start a run, the run keeps only the text, which you may have edited; from the command line, it also records the file's name, never its path. What you type on Start a run stays when you go to another screen and come back, until the run starts.

`path` presets the path: `auto`, the default, follows the brief's recommendation; `architecture`, `standard_design`, `direct` or `stop` is followed whatever the brief recommends.

**The contracts first.** Before the claim and any agent step, a project with no contract roles, its own or those of the project its profile links (`context.contracts_project`), blocks with **Set up contracts** as its main action. It opens `onboard-project`, whose assessment creates, maps or links them. Then resume the blocked run: it goes on with the same goal or issue, which you don't type again.

1. **The request.** For an issue, ProdCaptain reads its title, body and comments through `gh`, and the brief records its number as its source, `<owner>/<repo>#<n>`. A closed issue fails the run.
2. **The brief.** A read-only `drafter` session runs the `feature-intake` skill on the request and the profile's contract documents, and answers with the brief. It must satisfy `schemas/feature-brief.json`, and cite only the profile's `context.docs`: each journey change a document under its own role, and each architecture area any of them; otherwise the run fails. ProdCaptain writes it to `<plans_dir>/<slug>.brief.json`, with its rendering at `<slug>.brief.md`. It never replaces a brief there that the run didn't write: move that file out of the way, then resume.
   - **The check plan** (#329). The brief plans how each testing criterion is verified, from the profile's checks (their runner, services, seed, setup tasks, project VM and network) and the permissions you gave: the check that runs it, one of the profile's or a new one, and, when the delivery writes a test for it, the test plan, with its runner, setup and data. It prefers a seeded fixture or an approved mirror; real external data names the approved source and the connectivity or provisioning it needs. A prerequisite or access nobody has provided yet, such as a service, a seed or a permission, is an outstanding requirement of that check: ProdCaptain adds one for a check the profile doesn't have, or marks not applicable. A testing technology outside the architecture's technology set makes the brief name it as a new boundary, so it takes the architecture path, where its approval goes through the contracts gate; a brief that needs one and recommends the direct or standard design path fails. The rendering lists each check in a `## Check plan` section, one line each, `**T<n> (check plan).** Check: …`, with its outstanding requirements, and the `intake.brief` step's output lists them, before anything is published. Each line says the check is planned and not run: it passes only when a delivery's run of it passes.
3. **The research loop.** While the brief recommends `research_first`, a research pass runs, then the brief is drafted again with the research. Each pass is the `research-codebase` skill, run by the `designer` between the git-move guards, which writes one document, `<research_dir>/<date>-<slug>-r<n>.md`. `budgets.research` (default 3, ceiling 5) bounds the passes. When it is spent and the brief still recommends research first, the run fails with `research_budget_exhausted` and the brief's open questions, whatever path you preset. The brief and the research stay in the worktree, uncommitted. To go on, first move `<slug>.brief.json`, `<slug>.brief.md` and the research documents, which the next action lists, out of the worktree, keeping them elsewhere to read: a new run starts only from a clean worktree, and doesn't replace a brief it didn't write. Then answer the questions: for an issue, answer them in the issue, then `prodcaptain abandon` and `prodcaptain rerun` the run, which reads the issue again; for a goal, `prodcaptain abandon` the run and start `prodcaptain run feature-intake goal="…"` with the answers in the goal, since `rerun` keeps the old one. Or raise `budgets.research` in the profile, then abandon and rerun it.
4. **The path.** The run's `path` step shows the path it took, the brief's recommendation and its rationale.
   - **Direct:** ProdCaptain drafts one issue from the brief: its goal as the title, its acceptance criteria, each check plan line, then the guide-review criterion. The issue gets a `Required checks:` line naming the planned checks, so its delivery runs each of them, and requires it to pass; a check the profile doesn't have by then fails that delivery, which says to add it with `prodcaptain profile add-check`. Drafts that drop a check plan line, or change it, are refused at `publish.validate`. The guide is the one file of the profile's `context.canonical_docs` whose name holds `guide`: with none, or several, the run fails before drafting. When the intake started from an issue, the new issue links to it. The issue is checked and published as in [Planning to backlog](#planning-to-backlog) (`publish.validate`, then `publish.issues`), with the marker `<!-- factory-intake: <brief sha7> -->`: a resumed run, or a new run on the same brief, reuses it. It is not placed in the Project. A brief without acceptance criteria (a design path's brief, with `path=direct` preset) fails the run: its next action names the files to move out of the worktree, then says to write the criteria in the issue and rerun, or to start a new run from a goal that says what done means, or with another path.
   - **Architecture** and **standard design:** the run designs from the brief, as [The design paths](#the-design-paths) says.
   - **Stop:** nothing is published.

The run holds the worktree's claim, as it writes the brief, the research and, on a design path, the design's documents. None is committed, and ProdCaptain opens no pull request for them, as the journey builder does for its document. They stay in the worktree, uncommitted: the brief (`<slug>.brief.json` and `<slug>.brief.md`) and the research, and on a design path the solution architecture, the contract documents, the new ADRs, `journeys.json` when the journeys document changed (see [The design paths](#the-design-paths)), `<slug>.contracts.md`, the manifest `<slug>.contracts.json`, the plan and its review. Commit what you keep, unchanged, before the next run in this checkout: an editing run, such as `develop-issue`, needs a clean worktree, and checks each contract an issue cites at its current revision.

### The design paths

On the architecture and standard design paths, the same run goes on from the brief, in this order (J2.5–J2.8):

1. **Research.** The `designer` runs `research-codebase` headless, between the git-move guards, on the brief and any research the intake loop saved, and writes `<research_dir>/<date>-<slug>-design.md`.
2. **Solution architecture** (architecture path only). The `designer` works with you at `solution-architecture`: in VS Code, in the box (see [Working with an agent in the box](#working-with-an-agent-in-the-box)); at the command line, the run parks as `terminal` there: run `prodcaptain resume <run> --attach` in a terminal, in the project's checkout, and work with the `designer` there, as in [The interactive class](#the-interactive-class). It writes `<architecture_dir>/<date>-<slug>-solution-architecture.md` (`docs/` by default), and lists the ADRs it proposes; it writes none.
3. **Contract-doc update.** The run parks at `contract-doc-update` the same way. With you, the `designer` updates the profile's contract documents from the brief and the research, writes on the architecture path each ADR you agreed to under `adr_dir`, and writes a summary of what changed and why to `<plans_dir>/<slug>.contracts.md`.
4. **The contracts gate.** ProdCaptain builds the contract manifest, `<plans_dir>/<slug>.contracts.json`: every contract document with its sha256, and each new ADR. A file changed since the design started that is none of these, nor the brief, the research or the architecture, fails the run. The run parks at the gate: approve it as [Approving contracts and answering questions](#approving-contracts-and-answering-questions) says, from the CLI or, in VS Code, from the run's canvas, which opens on the gate. This is the run's only approval.
   - **`journeys.json`.** When the journeys document has a `journeys.json` beside it, written by the [journey builder](#writing-the-user-journeys), and the update changed the document, ProdCaptain writes `journeys.json` from the document first, keeping every ID and retiring each one the document no longer holds, and draws the document's Mermaid flowcharts and "Retired IDs" line again: the gate shows the document exactly as `journeys.json` renders it, and the next builder run, and the Journeys screen's drawings, start from the change. Leave both in the worktree and commit them with the other documents. The agent never edits `journeys.json`: with the document unchanged, an edit to it fails the run, and the next action is to revert it. When the document changed outside the builder's layout, such as a new column or a paragraph in a journey's section, the run fails before the gate, naming the first such line, and says how to bring the two back in step: put the change in the layout (each journey's Persona, Trigger and Success lines, its step table, its Decisions and What can go wrong lists, and the Open questions), or remove `journeys.json` to keep the document as it is, which the next builder run converts once. Then `prodcaptain resume <run>`. A hand-written document, with no `journeys.json`, is left as the update wrote it.
5. **The plan and its review.** The run parks at `implementation-plan`: with you, the `designer` writes the plan, `<plans_dir>/<date>-<slug>.md`, citing the approved manifest in its frontmatter (`contract_manifest: <path>@<sha256>`). A plan that cites another fails the step: fix the frontmatter, then resume. Before it asks you to accept the plan, the designer checks its production criteria with `prodcaptain plan check <plan> --brief <brief>`, exactly as the run checks them after the step, and fixes each line it names, so a plan you accept doesn't fail there. The plan also copies each of the brief's check plan lines, word for word, into its `## Check plan` section (#329): a plan that drops or changes one fails the step, naming the line to copy. Then a fresh read-only `reviewer` runs `implementation-plan-review` on it, and ProdCaptain writes the review to `<date>-<slug>.review.md` beside the plan, its frontmatter naming the plan's sha256 it reviewed and the verdict, then each Blocker the review found. A plan is one release, and its scope is the feature brief's acceptance criteria and journey changes, even for an item the product brief deferred from the first release. A plan that leaves one of them out is a Blocker. When the review finds a Blocker, the run parks at `implementation-plan` again, to revise the plan with the review, and a new reviewer reviews the new revision, with the last review, and says whether each of its Blockers is resolved. A Blocker names the requirement or contract section the plan breaks and what goes wrong when the plan is followed; any other finding is `Major` or lower, and doesn't stop the run. `budgets.research` (default 3, ceiling 5, and at least one) bounds the reviews: when the last one still finds Blockers, the run fails with `plan_review_budget_exhausted` and the Blockers. To go on, fix them in the plan, run `implementation-plan-review` on it in a fresh session and save its review at the review path, with the plan's `plan_sha256` and `verdict: pass` in its frontmatter, then `prodcaptain resume <run>`. The plan must still cite the approved manifest.
   Each publish step of the design's `plan-to-issues` checks that citation again. A plan edited after its review, citing no manifest or another one, parks the run: cite the approved manifest again, review the plan again, then resume.
6. **The backlog.** Once a review passes at the plan's current sha256, `plan-to-issues` runs at once, with no pause (D5), as [Planning to backlog](#planning-to-backlog) says.

When the contract-doc update blocks, as on a role the profile doesn't map, fix the cause, such as mapping the role, and resume: the update runs again from its prompt, with the profile as it is then, and the run keeps its brief, research and architecture. Nothing is edited by hand. In a project whose profile links the project that holds its contracts, the design stops at its start, blocked: its contracts change only in a run of that project, so plan the feature there, then abandon this run. Its action, **Plan it in *holder***, carries this run's goal, or the issue it started from by its repository, number and title. In VS Code it opens that project in a new window, on Start a run with Feature intake prefilled with the goal, so you don't type it again. In this project too, the brief cites that project's journeys and architecture: they are the contract documents feature intake checks its citations against.

A name already taken in the worktree gets a `-2`, `-3`… suffix, so the design never writes over a document you keep. The contract-doc summary and the manifest keep the brief's names, `<slug>.contracts.md` and `<slug>.contracts.json`: when either is already there, the design stops before anything runs. Move it out of the way, then `prodcaptain resume <run>`.

## Planning to backlog

`plan-to-issues` turns a reviewed implementation plan into GitHub issues, each published once, in the profile's repositories and Project (J7).

```sh
prodcaptain run plan-to-issues plan=docs/plans/<plan>.md review=docs/plans/<plan>.review.md
```

`review` is the plan's `implementation-plan-review` record: its frontmatter names the `plan_sha256` it reviewed and its `verdict`. There is no approval of the plan: the review binds it. `approved_manifest`, optional, is the path of an approved contract manifest in the worktree: the plan's `contract_manifest` must then cite it, or the run parks as `blocked`. A design path sets it for you; leave it out for a plan you publish on its own.

1. **The plan is checked.** It publishes only while its review names its current sha256 with `verdict: pass`. When the plan's frontmatter cites a contract manifest (`contract_manifest: <path>@<sha256>`), the manifest must be at that sha256, approved at the contracts gate, with every document it lists unchanged. Otherwise the run parks as `blocked`, before anything else runs. A plan edited after its review is stale: review it again, save the review, then resume. Every later write step checks the plan again. Each production criterion of the plan's Production criteria sections must start with its own number, `**P<n> (<name>).**`, unique across the plan, as the `implementation-plan` template writes it; a phase none applies to says `None apply — <reason>`, and a requirement that doesn't apply to a phase with criteria is its own line, `Not applicable — <requirement>: <reason>`, which is no criterion and goes in no issue. Any other list item of the section is read as a criterion. A plan with an unnumbered or repeated one, or a `Not applicable` with no requirement and reason, parks the run, naming each line: number them, or write each requirement that doesn't apply in that form, review the plan again, then resume. A design run refuses such a plan before its review.
2. **The repositories are set up** (`publish.structure`). Before anything is drafted, ProdCaptain compares each profile repository, and the profile's GitHub Project, with what publication needs: the `release` label, the profile's labels (`github.labels`, every family, and `github.docs_label`) and milestones (`github.milestones`), and the Project's Status option `github.project.status` (`Backlog` by default). It creates each one that is missing, and changes nothing that exists: it never renames, edits or deletes a label, milestone or Status option, and the items that use an option keep it. The run's `publish/structure.json` records each item as soon as GitHub creates it, and the step's output lists them; a second run creates nothing. When GitHub refuses to create one, for lack of permission for example, the run fails before any issue is created, naming the item, its fix and what the attempt had already created: create it, or give `gh`'s account the right, then resume. Any other failure after the step created something, a rate limit for example, names what it created too, with its own next action. The record keeps what every attempt created. A label or milestone that only a draft names is not created: the drafts are refused, as below.
3. **GitHub is read.** ProdCaptain reads each profile repository's labels, milestones and issues (`github.repo`, then `github.repos[]`).
4. **The issues are drafted.** A read-only `drafter` session runs the `plan-to-issues` skill on the plan and what GitHub has, and answers with the drafts.
5. **The drafts are checked** (`publish.validate`), with nothing written to GitHub. It refuses, listing every problem at once:
   - duplicate item IDs, or two items with one title in a repository, however the profile spells its name (`o/r` and `O/R` are one repository);
   - an item ID that isn't letters, digits, `.`, `_` and `-`, starting with a letter or digit;
   - a line break in any field of an item but its body: each criterion, evidence line, source and contract ref is one line of the issue;
   - an item with the title of an issue already published from the same plan revision under another item ID: draft it under that ID, and its issue is reused;
   - a dependency on an unknown item, and a dependency cycle;
   - an item without acceptance criteria or source references, and a blank acceptance criterion;
   - a factory marker (`<!-- factory-…: -->`) in any field of an item: ProdCaptain adds the markers;
   - a body that leaves a code fence or an HTML comment (`<!--` without `-->`) open: it would hide the sections ProdCaptain adds after the body;
   - two items that would be published with one marker: an item drafted with the ID of a completed closeout's follow-up, such as `closeout-phase-1-docs-2`, while the closeout is drafted too;
   - two items that would be published with one title in a repository: titles are cut to GitHub's 256 characters, and a follow-up's ends with `(follow-up <n>)`;
   - a body that, with its Dependencies section, would go over GitHub's 65536 characters;
   - a repository not in the profile, and a label or milestone the repository doesn't have;
   - a contract ref the approved manifest doesn't list;
   - an item without the guide-review criterion for the guide the plan's `## User guide` section names;
   - when the profile has a `user_journey` or `customer_journey` document, an item that cites no journey or step ID, such as `J7.2`;
   - when the plan has production criteria, a delivery item that carries none and doesn't say why with `No production criterion applies: <reason>`, as the items of a phase whose criteria say None apply do (a closeout needs neither); an item that carries a criterion and says none applies, or says it with no reason; and a production criterion that names no `**P<n>` of the plan's Production criteria sections, or no value for its threshold, verification, owner or timing;
   - a line of the plan's `## Check plan` section, `**T<n> (check plan).** …`, that no item carries word for word, an item's check plan line that differs from the plan's or that the plan doesn't list, and a `T<n>` the section lists twice (#329);
   - anything but one release-readiness issue (see [Release readiness](#release-readiness)).

   An item that carries a check plan line is published with a `Required checks:` line naming its checks, so its delivery runs them; the line stays an unticked criterion, shown as planned.

   The run keeps its work. The refusal's next action is `prodcaptain resume <run> --from <path>/drafter`, the drafter's step as the run names it: the drafter drafts again, from the plan as it is then, and reads the problems from the run's `publish/refused-drafts.md`. A design run keeps its brief, research, architecture, contracts and plan review. To correct the plan instead, edit it and review it again first, then run the same command: a plan changed since its review parks the run until a review passes at its new sha256.
6. **The issues are published** (`publish.issues`), one at a time, at least a second apart, under the project's publish lock, `~/.prodcaptain/locks/<project>-publish.lock`: a second publication of the project at the same time fails, to be resumed once the first ends. Each issue starts with its marker, `<!-- factory-item: <plan sha7>/<item ID> -->`, then `Source: <plan path>`, and carries its acceptance criteria as checkboxes. Before it creates an issue, ProdCaptain looks for one with its marker in a fresh list of the repository's issues, and reuses it: a resumed run, or a new run after the run folder is lost, never creates an issue twice. An issue published from the same plan revision under another item ID, with the item's title, fails the step before the create. An edit that would take an issue over GitHub's limit fails the step, with nothing written: shorten that issue, then resume. Once each item has its issue, the "Dependencies" section of each issue lists the issues it is blocked by. The run's `publish/ledger.json` records each item's issue. On a GitHub rate limit the step waits and retries; when the limit lasts longer, the step fails, and `prodcaptain resume` continues from the ledger.
7. **The issues are placed** (`publish.place`) in the profile's `github.project`, with an empty Status set to `github.project.status` (`Backlog` by default). It needs the `project` scope, which `prodcaptain doctor` checks. When placement fails, the issues stay published: fix the cause, such as `gh auth refresh -s project`, then resume. Without a `github.project`, nothing is placed.

A phase's closeout issues and the release-readiness issue are reused across revisions of the same plan: a revised plan keeps them, and adds its work to them. An open one takes the published plan revision's acceptance criteria and contract refs each time, and keeps the tick of each criterion whose text is unchanged. One that was closed takes no new work: the revised plan files a follow-up, `(follow-up 2)`.

### Release readiness

Each plan is one release increment, with one release-readiness issue: "Verify release readiness for …", labelled `release`, blocked by every delivery and closeout issue of the plan. It is yours, not a delivery: no `develop-issue` run or pull request closes it. Its acceptance criteria list the release candidate, the evidence for the plan's production criteria, and a walk-through of this guide, at the release's version, by a representative user. Close it by hand, as the release owner, once you have recorded your approval of the verified candidate. For ProdCaptain's own first release, the issue also records the handoff from Old Factory (see [Handing off the release](#handing-off-the-release)). `publish.structure` creates the label in each profile repository that lacks it, before the drafter runs.

## Reconciling documentation

`doc-triage` finds stale documentation, with evidence, and opens one `docs` issue for each finding (J6). It runs only when you start it, from **Doc triage** on Home, the command palette's **ProdCaptain: Start a Run**, or the command line; nothing schedules it, and no other workflow starts it:

```sh
prodcaptain run doc-triage
```

It reads your worktree and edits nothing in it, so it takes no claim: it runs beside a run that edits files, and needs no clean worktree. It needs `gh` signed in, as [Planning to backlog](#planning-to-backlog) does, and the profile's `github.docs_label`, the label every documentation issue gets and Home counts them by. Without one, the run stops before anything is created: set it in the profile, then resume.

1. **The repositories are set up** (`publish.structure`): the profile's labels, its docs label among them, and its milestones are created where a repository lacks them, as for a plan, only adding. Doc triage puts nothing on the Project, so it needs no Status option there.
2. **GitHub is read** (`publish.prefetch`): each profile repository's labels, milestones and issues, open and closed, for the drafter, which has no network.
3. **The drafter triages** (`project-status-doc-triage`, read-only): it reads the code, the docs and those issues, and drafts one item for each stale document, or each gap two documents disagree on, with its evidence. It drafts nothing an issue already covers. Code that contradicts an approved journey is drafted as a bug, not a docs issue.
4. **The drafts are checked** (`publish.validate`). Every item needs evidence, a bug needs at least one acceptance criterion, and the drafts hold at most `doc_triage_max_items` items, a profile field (default 20). Drafts with more are refused before any issue is created: the next action resumes the run from the drafter, which drafts again, told why; or raise the limit in the profile, then resume. A docs label changed in the profile after GitHub was read is refused too, before the drafts: no redraft can add it, so the next action is a new run, which creates the label and reads it.
5. **The issues are created** (`publish.issues`), one at a time, under the project's publish lock. Each has a `factory-doc:` marker, made from its title and sources, and the docs label. An issue found by its marker, open or closed, is reused, never created again: a later triage that finds the same stale document opens no second issue. The run folder's `publish/ledger.json` records each one.

Home's **Docs** part counts the open issues with the docs label in each repository of the profile (`github.repo` and `github.repos[]`), and shows the date of the last completed doc triage, or never. A profile with no docs label, or a repository Home couldn't read, says so in place of the count.

## Auditing tests

`audit-tests` finds what makes your test suite slow, from timing reports your test runs wrote, and opens one issue for each change that would make it cheaper without losing coverage (J10). Start it from **Audit tests** on Home, the command palette's **ProdCaptain: Start a Run**, or the command line, naming the reports:

```sh
prodcaptain run audit-tests reports=test-reports/
```

| Parameter | Meaning |
| --- | --- |
| `reports` | Required. Timing reports in the version 1 format the `audit-tests` skill describes, or folders of them, separated by commas: in the checkout, or absolute paths. |
| `label` | The label every test-audit issue carries: `test-audit` by default. |

**Writing timing reports.** When your test runner doesn't write version 1 reports, `prodcaptain audit-tests time` writes one by timing commands you name. Run it in the checkout, writing each report to its own file in a folder outside it, so the checkout stays clean for a delivery:

```sh
mkdir -p "$HOME/test-reports/<id>"
prodcaptain audit-tests time --timeout 600 "$HOME/test-reports/<id>/1.json" store='python3 -m unittest tests.test_store' cli='python3 -m unittest tests.test_cli'
prodcaptain run audit-tests reports="$HOME/test-reports/<id>"
```

- Each `<name>=<command>` runs once, in the folder you are in, through `sh -c`, and is one test of the report. The audit then ranks those commands, not the tests inside them: name one per test file or package to see which is slow.
- A command that exits with a status other than 0 is a failed test, and so is one still running after `--timeout` seconds. A report with a failed test counts for no trend.
- The audit finds a slow test only when it takes at least a second. Regressions and suite growth need 4 comparable reports: written on the same Mac, with the same names. Write the next one as `2.json`, and so on.

It reads your worktree and edits nothing in it, so it takes no claim: it runs beside a run that edits files, and needs no clean worktree. It needs `gh` signed in, and the profile's `github.repo`, where the issues go.

1. **The label is created** (`publish.structure`) where `github.repo` lacks it, only adding.
2. **The reports are ranked** (`publish.prefetch`), as `prodcaptain audit-tests rank` ranks them: the runner settings and the slow tests, and, with at least 4 comparable runs, regressions and suite growth. A path that doesn't exist stops the run: start a new one with reports that do.
3. **The drafter reviews** (`audit-tests`, read-only) the top-ranked candidates, at most 5, and answers with one finding for each: whether it is actionable, and if so the change, its effort, the timing evidence, the behavior to preserve and how to verify it. With no candidate, there is no review.
4. **The review is merged** (`publish.validate`) into the report, as `prodcaptain audit-tests merge` merges it: the report must pass `schemas/test-audit.json`. A review that doesn't stops the run before any issue is created, and its next action resumes the run from the review, which reviews again, told why.
5. **The issues are published** (`publish.issues`), as `prodcaptain audit-tests publish` publishes them, under the project's publish lock: one issue per actionable finding in `github.repo`, with the label and a `test-audit-key:` marker for the finding's key. An open issue with the label and that marker is updated, or left alone when it already says the same, so running the audit again on the same reports opens no second issue. A closed one is left alone: a finding that comes back after you closed its issue opens a new one.

The run's summary shows the report, and its folder holds it rendered as Markdown, `publish/test-audit.md`, and what was done for each finding, `publish/test-audit-issues.json`. Act on an issue through the regular pull request workflow, such as [Delivering an issue](#delivering-an-issue).

## Runs

A run is one workflow executed on one project. Start it from the project's checkout:

```sh
prodcaptain run <workflow> [<param>=<value>...]
```

This build ships eleven workflows you start: [`run-skill`](#running-one-skill), [`develop-issue`](#delivering-an-issue), [`deliver-milestone`](#delivering-a-milestone), [`review-pr`](#reviewing-a-pull-request), [`journey-builder`](#writing-the-user-journeys), [`feature-intake`](#designing-a-capability), [`plan-to-issues`](#planning-to-backlog), [`project-inception`](#starting-a-new-project), [`onboard-project`](#onboard-an-existing-project), [`doc-triage`](#reconciling-documentation) and [`audit-tests`](#auditing-tests). Five more are hidden: the sidebar and Home don't list them, as something else starts each one:

- `standard-design`, `architecture-design` and `review-cycle` are parts of the workflows above, which their runs start for you.
- `approve-contracts` is started by the Journeys and Contracts screens, by a blocked run's **Review and approve**, and by a milestone run's **Approve and merge** (see [Approving contract documents](#approving-contract-documents), [A run blocked on approvals](#a-run-blocked-on-approvals) and [Delivering a milestone](#delivering-a-milestone)).
- `save-contracts` is started by a setup run's **Save the contracts** (see [Saving the contracts](#saving-the-contracts)).

What follows is how every run behaves.

- **Prerequisites.** First, `run` runs the [`doctor` checks](#checking-your-setup) the workflow lists as its prerequisites, and prints each warning and problem with its fix, as `doctor` does. A problem refuses the start with the kind `setup_problem`: no run folder is made and no step runs. Fix it and run the same command again. With `--json`, the report is in the error's `detail`. A warning refuses nothing; with `--json`, the started run's result lists each warning, with its fix, under `prerequisite_warnings`. `rerun` checks them again, from the current workflow, in the project's checkout wherever you run it.
- **Newer agent CLI releases.** Every `run` and `rerun`, and [`home`](#what-the-vs-code-extension-reads), also runs the `cli.newer_release` check, whatever the workflow lists. Its warning, a newer release or "couldn't check", is shown like any other, and a run records it as a `warning` event at the start of its `events.jsonl`.
- **Where it lives.** `run` creates the run's folder, `~/.prodcaptain/runs/<project>/<run-id>/`, before anything runs. It holds:
  - `run.json`: the workflow, its parameters, the ProdCaptain version, the project, the worktree and, for a re-run, the run it re-runs. It is written once.
  - `snapshot/`: a copy of the workflows, skills and schemas the run uses, with `manifest.json` giving each file's sha256. The run always executes from this copy, so upgrading ProdCaptain never changes a run already started.
  - `pins.json`: the agent of each role (CLI, model, effort), each provider's accounts in their order of use, every budget and each provider's model list, as your settings and the profile give them at the start, and the profile's sha256. A later change is added to its `changes` list; nothing is overwritten.
  - `state.json` (where the run is), `events.jsonl` (what happened), `metrics.json` (time and usage per step), `steps/` (each step's larger inputs and outputs) and `driver.log` (the driver's output).

  Run folders are kept until you delete them: `prodcaptain delete <run>` removes an abandoned or completed run's folder (see [Stopping, resuming, re-running and abandoning](#stopping-resuming-re-running-and-abandoning)).
- **The driver.** `run` starts a driver process for the run and returns once the driver has it. The driver is detached: closing the terminal or VS Code doesn't stop the run. When the run needs you, it parks and the driver exits, so a waiting run costs nothing. A driver that fails before it takes the run, or doesn't take it within 10 seconds, makes the command fail, and the error names its `driver.log`.
  - `--wait` returns only when the run has parked or ended.
  - `--foreground` runs the driver in your terminal, for debugging. Its output goes to stderr and `driver.log`; Ctrl-C stops the run.

### Following a run

```sh
prodcaptain runs                   # every run, the newest first
prodcaptain runs --status approval,form,blocked   # only the runs with one of these statuses
prodcaptain status <run>           # one run: its status, park, pins and snapshot
prodcaptain status <run> --follow  # wait while it runs, printing each change
prodcaptain status <run> --graph   # also every step of its workflow, with its state
```

A run shows one status, and the actions it allows:

| Status | Meaning | Allowed |
| --- | --- | --- |
| `running` | its driver is executing it | `stop` |
| `interrupted` | its driver died, for example in a crash or a reboot, or never started | `resume`, `stop`, `abandon` |
| `approval` | it is parked at [the contracts gate](#approving-contracts-and-answering-questions), waiting for your approval | `approve`, `resume`, `stop`, `abandon` |
| `form` | it is parked at [a question](#approving-contracts-and-answering-questions), or at an interactive step's question or proposal to finish in the box ([Working with an agent in the box](#working-with-an-agent-in-the-box)), waiting for your answer | `answer`, `resume`, `stop`, `abandon` |
| `blocked`, `quota` | it is parked, waiting for you; `status` gives the reason and the next action | `resume`, `stop`, `abandon`; at an [invalid handoff](#agents-billing-and-the-worktree), also `fix_handoff` (`resume <run> --fix-handoff`) |
| `terminal` | it is parked at an interactive step of a run started or resumed at the command line, which runs in a terminal: `prodcaptain resume <run> --attach`; in VS Code, **Continue here** goes on in the box | `resume`, `stop`, `abandon` |
| `stopped` | you stopped it | `resume`, `rerun`, `abandon` |
| `failed` | a step failed; `status` gives the reason and, when ProdCaptain knows it, the next action | `resume`, `rerun`, `abandon` |
| `completed` | it finished | `rerun`, `delete` |
| `abandoned` | you abandoned it | `rerun`, `delete` |

`--status` takes any of these statuses, separated by commas; another word is refused with the kind `invalid_input`, which lists them. With `--json`, each run also gives its `title`, its `display_status` (`waiting`, `running`, `stopped`, `failed`, `completed` or `abandoned`), its `state` sentence and its `next_step`, as Home gives them.

At an interactive step that runs in a terminal, whether the run is parked there or stopped or failed there, `resume` at the command line means `resume --attach`, in a terminal ([The interactive class](#the-interactive-class)): a plain `prodcaptain resume <run>` is refused with the kind `invalid_input` and names it. From VS Code, the same Resume goes on in the box.

**The run's graph.** `--graph` adds every step of the run's workflow, its sub-workflows included, one line each: `done`, `skipped`, `pending`, or, for the step the run is at and the parts of the workflow it is in, the run's status. With `--json` the result also holds `graph`, its `nodes` and `edges`, and `allowed`, the actions the run allows now, each as the command that does it (`"argv": ["resume", "<run>"]`). A node names its path (`review/challenge`), parent, kind and the role it declares; the step the run is at names the role it runs as when the run resumes, such as `implementer` for a check repair, which continues the implementer's session. A step the run has completed shows `done`, even when the run stopped right after it. A step the workflow skipped shows `skipped`, and so does every step inside it, such as the remediation when the review leaves no accepted finding; a step of a loop shows how its last pass ended, and one that pass never reached shows `skipped`, such as the repair once the checks pass. A loop the run is in gives its pass, from 1, against its `budget`, which for the remediation is the run's `budgets.remediation`; a check loop also gives its `repair` attempts so far against the run's `budgets.check_repair`. A read-only node the run can go back to now (see `resume --from` below) offers `resume <run> --from <node>`. With `--json`, an agent step also gives its `agent`: the role, provider, model, effort and account it ran with, or the ones its role is pinned to when it hasn't run. The account is left out when the run has moved to another one since the step ended. A step that has ended gives its `last_run`: the outcome, `duration_ms` and, for an agent, its tokens. `variables` lists the values captured by the steps before the one the run is at.

### Stopping, resuming, re-running and abandoning

```sh
prodcaptain stop <run>
prodcaptain resume <run> [--from <node>] [--role <role> [--provider <claude|codex>] [--model <model>]] [--account <n>] [--wait] [--foreground]
prodcaptain resume <run> --attach
prodcaptain resume <run> --fix-handoff [--wait] [--foreground]
prodcaptain rerun <run> [--wait] [--foreground]
prodcaptain abandon <run>
prodcaptain delete <run>
```

- **`stop`** stops a running run: the step's processes get SIGTERM, then SIGKILL 3 seconds later. The run shows `stopped`, and its files, commits and pull request stay. Stopping an interrupted or parked run records it as stopped; stopping a run that isn't active shows its status, and finishes recording the end of one whose driver could not.
- **`resume`** continues the run from its incomplete step, which runs again from the start, from the run's own snapshot and pins. An agent step starts a new session; the steps that completed keep theirs. A parked step checks again whether its cause is fixed, and parks again if not. Resuming an interrupted run first ends the processes its dead driver left, but only those whose recorded start time still matches, so an unrelated process that reuses a process ID is never touched. Every process of such a group is ended before the run continues; when one can't be, the command fails and the run keeps the group recorded, so running it again retries. If the group's first process has already exited while others still run, its start time can't be checked: `stop`, `resume` and `abandon` then end nothing, and the error gives the commands that check and end the group yourself. Run the command again afterwards. A run whose snapshot this release no longer supports, because a workflow it runs names one of ProdCaptain's own steps that a later release dropped (its changelog says so), is refused before anything changes or runs, with `--from` and `--attach` too: the kind is `invalid_input`, the message is `this run needs prodcaptain ≤ <version>; finish it with that version or abandon it`, naming the version in the run's `run.json`, and the next command is `prodcaptain abandon <run>`. The run is left as it was, so that version can still resume it.
- **`resume --role <role> --provider <provider>`**, **`--model <model>`**, or both, continue the run with that role on another agent CLI or model, from the incomplete step on. Each change is added to the run's `pins.json` `changes` list, with the value it replaces, the time and the command; the pins the run started with stay as they were, and `prodcaptain status <run>` lists every change. A new provider without `--model` runs its own default model, as a model named for one CLI means nothing to the other; that change is recorded too. Changing the reviewer's or the challenger's provider or model writes the run's `independence.json` again. A review or challenge that has already run is still decided by the provider and model it ran on until it runs again, so the readiness comment shows whether the two that produced the findings ran models of different families. The billing check before each launch checks the role's new provider. A step that continues an earlier conversation on a role now on another CLI starts a new session on its own CLI, as one CLI can't continue the other's; the steps that made that session keep their records. A role the run didn't pin, an unknown provider, or `--provider` or `--model` without `--role`, is refused with the kind `invalid_input`, and nothing changes.
- **`resume --role <role>`** alone runs the incomplete agent step as that pinned role, on its provider, model and effort; the change is added to `pins.json` `changes` as `steps.<step>.role`, from the role the step ran as. The role must be of the step's class: an edit step takes the implementer or the designer, a read-only step the reviewer, challenger, verifier or drafter. The step keeps the role until its agent has started as it: a resume whose launch is refused, by the billing check for one, runs it as that role next time. Only that step takes it, once. A step that is not an agent step, a role of the other class, or a run stopped between two steps, at the step it completed, is refused with the kind `invalid_input`, and nothing changes: resume the run, or name a read-only node with `--from`. When the reviewer's or the challenger's step runs as another role, `independence.json` is decided by the model that role ran on, and its reason says so; once the step runs again as its own role, with `--from`, it is decided by the model its own role ran on again.
- **`resume --account <n>`** runs the incomplete agent step on account `n` of its provider, the provider of the role it runs as, in a new session; the provider's later steps run on that account too. The change is added to `pins.json` `changes` as `accounts.<provider>`, from the account the run was on. The account must be one the run's pins list for that provider, and an API-billed one needs `billing.allow_api_billing`. A step that is not an agent step, a run stopped between two steps, an account the run may not use, and `--account` with `--provider` or `--model` are refused with the kind `invalid_input`, and nothing changes. It combines with `--from` and with `--role` alone, whose role then names the provider.
- **`resume --from <node>`** runs one read-only node again: a reviewer, challenger, verifier or drafter step, such as `review/challenge`. That step, and every later step after it in its workflow, which read its output, run again; ProdCaptain's own steps find what they already wrote in git and on GitHub, and write nothing twice. Name the node by its path, as `prodcaptain status` shows the step the run is at, or by its ID alone when it is in a part of the workflow the run is in. Only a read-only node can be re-run: an edit step, or one of ProdCaptain's own, is refused, and so is a node the run hasn't reached, and one in a sub-workflow, group or loop pass the run has already left, whose inputs it no longer holds: `rerun` the run instead. ProdCaptain's steps that make the node's inputs run again first, so it reads them from the current revision. A node is also refused when a step between it and the run's position has already edited the worktree, as a remediation pass once it has gone past its edit: those edits may already be committed and commented on under that step's keys, which a re-run would use again for other edits. `rerun` the run instead. The challenger challenges the review it is given: when HEAD has moved since that review, `--from review/challenge` is refused; `--from review` reviews HEAD, then challenges that review. A refused `--from` changes nothing. `--from` combines with `--role`, `--provider` and `--model`: both changes are made, or neither. Should `resume` fail or crash while it makes them, the next `resume` of the run finishes them first.
- **`rerun`** starts a new run of the same workflow, with the same parameters, on the same project. It takes the current workflows, settings and profile, checks the workflow's prerequisites as `run` does, and its `run.json` names the old run. A stopped or failed run is abandoned first, as `abandon` does: it closes for good and releases its worktree claim, so the new run can take the worktree. A completed run stays as it was. Before that, once it has checked what the new run starts from, `rerun` ends the processes the old run left running, as `resume` does. When one can't be ended, `rerun` fails and starts nothing; once you have ended it as the error says, run `rerun` again.
- **`abandon`** closes the run for good: it shows `abandoned`, can no longer be resumed, and releases the worktree claim it holds. Nothing is rolled back. If releasing the claim fails, the run still shows `abandoned`; fix the cause and run `abandon` again, which finishes the release.
- **`delete`** removes the folder of a run that is `abandoned` or `completed`, under `~/.prodcaptain/runs/`, for good. Nothing else changes: git, GitHub, the worktree and the contract approvals keep what the run left, so a new run of the same workflow still finds and reuses it, as for a lost run folder below. A run whose status is any other is refused with the kind `run_active` and writes nothing: abandon it first (stop a running one). So is a closed run that still records a process that may run (`stop` it first), or whose worktree claim records a process still running. A worktree claim the run still holds is released with its folder, as `abandon` releases it. A run's sub-workflows are part of its folder and go with it; a run re-run from it is a run of its own and stays, still naming it.
- **A lost run folder.** Git and GitHub keep the record of what a run delivered, so if its folder under `~/.prodcaptain/runs/` is lost, run the workflow again with `prodcaptain run`. The new run finds the issue's branch by its name and its descent from the base, the commit by its `Factory-Step` trailer, the pull request by its branch, and each comment by its marker: it reuses them, makes the old readiness comment its own instead of posting another, and pushes nothing already on GitHub. If the lost run still held the worktree's claim, the new run parks as `blocked` naming it: run `prodcaptain abandon <lost run>` in the project's checkout, which releases the claim, then `prodcaptain resume <new run>`. The claim records the lost run's driver and step processes, so `abandon` releases it only once they have all ended: while one, or any process of a step's process group, still runs, it is refused with the kind `run_active` and names their process IDs (`pgrep -lg <PID>` lists a group); wait for them to end, or end them, then run `abandon` again.

In VS Code, the project's runs are in the sidebar, grouped by status, each group with its count: **Waiting for you** (at the gate, a question, an interactive step, `blocked` or `quota`, except a run a milestone run waits on, which shows under **Running**; and a completed run whose criteria not confirmed have no outcome yet, with **Record**, until each has one), **Running**, **Stopped or failed** (also `interrupted`), **Completed** and **Abandoned**, newest first in each; a group with no run isn't shown. Home lists the runs waiting for you and those in progress. Click a run to open its screen: **Stop** and **Abandon…** are in its header while the run allows them, and **Resume**, **Re-run** and **Delete…** are under **More actions**, each enabled only when the run's status allows it, and **Abandon…** and **Delete…** ask you to confirm. Once a run is deleted, its screen goes back to Home. A run's one action in the sidebar runs the same command. To act on several runs, select them with Cmd-click (or Ctrl-click) or Shift-click, or with the arrow keys and Space, then right-click the selection, or press Shift+F10: the menu has **Stop**, **Abandon…** and **Delete…**, each giving how many of the selected runs allow it. Each selected run whose status allows it gets its own command, the others are skipped, and **Abandon…** and **Delete…** ask once for them all, giving the count, or, when only one of them allows it, ask about that run by its name, as for one run. A run that fails doesn't stop the others, and a message gives how many ran, were skipped or failed. A `journey-builder` run's Journey builder screen has the run's controls as well. The command palette's **Stop Runs**, **Resume a Run**, **Re-run a Run**, **Abandon Runs…** and **Delete Runs…** do the same on the runs you pick there.

To stop a skill while it works and continue it later, from any terminal: `prodcaptain stop <run>`, then `prodcaptain resume <run>`. The skill starts again in a new session, and the edits it had made are still in the checkout.

A command that a run's status doesn't allow is refused with the kind `run_active`, `run_completed` or `run_closed`, and names the command to use instead. With `--json`, the document names the run in `run_id`.

### Recovering the worktree

```sh
prodcaptain recover <run> [--remove-stale] [--wait] [--foreground]
```

**Recover the worktree** serves a run that its checkout blocks, so you don't stash, delete or move files by hand. It is offered in three cases:

- a worktree that isn't clean at preflight;
- an issue's branch that another checkout is on;
- a milestone run whose worktree can't be cleaned between issues.

The run's next-step bar, Home and the sidebar offer it as the main action, and so does **More actions**. It works in this order:

1. **The claim.** It takes the worktree's claim for the run. While another run holds the claim, it refuses, naming that run, if that run is running, waits for you or was stopped by you: resume that run and let it end, or abandon it, then recover again. It takes over the claim of a run that is no longer live: interrupted, failed, abandoned or completed, or whose run folder is lost, once every process the claim records has ended.
2. **The branch.** A live checkout on the run's branch is named, and the recovery stops: move that checkout off the branch yourself, such as with `git -C <checkout> switch --detach` once its work is saved, then recover again. A stale registration on the branch, a checkout whose folder is gone, is removed only with `--remove-stale`. In VS Code, use **Remove the stale registration**, which asks you first. Only that registration is removed, never another, and a locked one is left to you.
3. **The save.** It saves every staged, unstaged and untracked change, ignored files left alone, in `recovered/<n>/` of a run folder. Changes a run left go in that run's folder, so its evidence stays its own: those of a run whose claim it took over, or of the milestone run's child the worktree was left by. Any other changes go in the blocked run's folder. Each save holds `staged.patch`, `unstaged.patch` (the unstaged changes and the untracked files), and `recovery.json`, with the paths of each kind and the commands that restore them. To restore them, run those commands on a clean checkout at the same commit:

   ```sh
   git -C <checkout> apply --index <run folder>/recovered/<n>/staged.patch
   git -C <checkout> apply <run folder>/recovered/<n>/unstaged.patch
   ```

4. **The clean.** Only once the save is written does it clean the checkout: the index and the tracked files go back to HEAD, and the untracked files it saved are removed. Ignored files stay as they are. A change made after the save stops it before anything is lost: recover again.
5. **The resume.** It then resumes the run, which keeps its ID and continues from its incomplete step. A milestone run goes on with the issue it stopped at, and keeps the issues it completed. When the run can't resume, the recovery says why and offers `prodcaptain rerun <run>`, which reuses the issue's branch, its commits and its pull request.

A recovery that is stopped or interrupted, or that you run again, finds what it saved: it saves nothing twice and leaves one active run. One that took over another run's claim keeps saving that run's changes in that run's folder until the checkout is clean. A change it doesn't hold yet is saved in a new `recovered/<n>/`. A run whose changes a recovery of another run saved away can't resume, as its incomplete step would go on without them: re-run it with `prodcaptain rerun <run>`, which reuses the issue's branch, its commits and its pull request. Its saved changes stay in its `recovered/<n>/`, and their restore commands put them back on a clean checkout if the re-run needs them.

A setup run's uncommitted contracts keep their own action, **Save the contracts** (see [Saving the contracts](#saving-the-contracts)). ProdCaptain's delivery creates no linked checkout of its own (architecture, Run lifecycle and driver).

### Approving contracts and answering questions

```sh
prodcaptain approve <run> --sha256 <manifest-sha256> [--wait] [--foreground]
prodcaptain answer <run> [--wait] [--foreground] [--] '{"action": "answer", "text": "operators"}'
```

ProdCaptain has exactly one gate: the contracts gate, where you approve contract documents. Design runs reach it with the documents they wrote, setup runs (`project-inception` and `onboard-project`) with theirs, an `approve-contracts` run with the documents you chose (see [Approving contract documents](#approving-contract-documents)), and **Approve and merge** with a pull request's contract changes (see [Delivering a milestone](#delivering-a-milestone)). Everything else a run asks you is input, not approval. The journey builder asks questions and reaches the gate (see [Writing the user journeys](#writing-the-user-journeys)), and so do the design paths (see [The design paths](#the-design-paths)).

- **The contracts gate.** The run parks as `approval` at its `gate.contracts` step unless an approval of its contract manifest already matches: the manifest at its current sha256, and HEAD as it is now. A run's own approval matches, and so does one recorded for the project by another run at the same sha256 and HEAD. While it waits, `status` gives the manifest, its sha256, HEAD, each document it lists and the diff of the changed ones. A gate on documents the run wrote (a design run, the journey builder, a setup run's own gate) diffs them since the run started. A gate on existing documents (`approve-contracts` with `documents=`, `for=` or neither, and an onboarding run's hand-off check) diffs them since each one's last approved revision. **Approve and merge** (`approve-contracts pr=`) diffs them against the base branch. The run's next action is the `approve` command for that sha256.
- **`approve`** approves exactly what the gate shows. It refuses, with the kind `approval_stale`, a sha256 other than the gate's, a manifest or a document it lists (or the feature brief) that changed since the gate opened, and a HEAD that moved since; with the kind `not_waiting`, a run that isn't at the gate. A refusal writes nothing. Otherwise it writes the approval to the run's `approvals/contracts.json` and to `~/.prodcaptain/approvals/<project>/<sha256>.contracts.json`, with a copy of the manifest beside it, then starts the run's driver, which passes the gate. Approving again once the run has passed the gate changes nothing.
- **No Reject.** **Stop** leaves the gate open: `prodcaptain resume <run>` brings the run back to it. **Abandon** closes the run.
- **An edit reopens the gate.** When a document the manifest lists, or the brief, changes after you approved, the run goes back to the gate the next time it continues, however it continues: `resume`, `approve` or `answer`. The gate brings the manifest up to date, which gives it a new sha256, and opens again for you to approve the new revision. Until then, `resume --from` and `resume --attach` are refused with the kind `invalid_input`; a plain `resume` goes back to the gate. A new commit alone, with the documents unchanged, reopens nothing. When a step that edited the worktree ran after the gate, the run can't go back to it: restore the approved documents, or abandon the run and run it again.
- **Questions.** A run that asks you something parks as `form`, with the question, the suggestions you may pick and the questions still open. `answer` records your reply to `answers/<n>.json` in the run folder, then starts the driver. The reply is one JSON object: `{"action": "answer", "text": "…"}` with your answer, its text one of the suggestions or your own words, or `{"action": "back"}` or `{"action": "skip"}`. The journey builder's **Done**, **Don't know** and **Confirm** are answers too: `{"action": "answer", "text": "Done"}`. A reply of any other shape, or with anything after the object, is refused with the kind `invalid_input`, and a run not waiting at a question with `not_waiting`; neither writes anything. Each reply is written under the run's lock, only while the run still waits as the command found it, and the run continues from the state that reply left: of two replies sent at once, one is refused and writes nothing, or the later one replaces the earlier, whose command then reports that the run changed.
- **`--wait` and `--foreground`** work as they do for `resume`.

In VS Code, open the run (click it in the sidebar, or its main action on Home): its screen opens on the step the run waits at, on **This step**. The gate is the `gate` step: inside the `docs` box of a `journey-builder` run, inside an `approval` box of an `onboard-project` run, inside the design's box of a `feature-intake` run, and at the top level of a `project-inception` or `approve-contracts` run. An `approve-contracts` run started from the Contracts or Journeys screen shows its gate in place there (see [Approving contract documents](#approving-contract-documents)). The next-step bar says **This run needs you: approve the contracts**, and its **Review *n* documents** goes to the gate. At the gate, **Approve the contracts** lists the contract documents, each changed or new, then the documents for reference, unchanged. **Open diff** opens a changed or new document in VS Code's diff editor, against the same baseline as the gate's diff above: its text at the commit the run started from, at its last approved revision, or on the base branch for **Approve and merge**; **Open** opens an unchanged one, and a changed one whose earlier text can't be read, which then says so. **The version you approve** gives the manifest, its sha256, HEAD and the diff. **Approve this version** approves exactly that revision; **Stop** and **Abandon…** are with the run's other controls. A `journey-builder` run's Journey builder screen shows the gate too. At a question the next-step bar says **Answer question *n***, and **This step** shows the question, its suggestions and a box for your answer, with **Answer**, **Back** and **Skip**. A `journey-builder` run's questions are also on its Journey builder screen, beside the journey graph, with **Done** (see [Installing the VS Code extension from source](#installing-the-vs-code-extension-from-source)).

### When a run stops on quota

When an agent stops because its account hit its usage limit, and the CLI reported that limit in a way ProdCaptain can confirm, the run moves to another account of the same provider, if it has one left:

1. The account is marked exhausted until its reset in `~/.prodcaptain/state/quota.json`, which every run shares, under a file lock. When the CLI gave no reset time, the account counts as exhausted for an hour, then is tried again.
2. The run takes the next account of the provider in its pinned order that isn't exhausted, skipping an API-billed one unless the profile allows API billing.
3. The step runs again on that account, in a new session, with the same model and effort: no account continues a session another started. A read-only step starts over. An edit step continues from the edits the stopped attempt left in the checkout, and its prompt says so.
4. The switch is added to `pins.json` `changes` as `accounts.<provider>`, with the signal and the reset, and `events.jsonl` records an `account_switched` event on the step's node.

With no account left, the run parks as `quota`. `prodcaptain status <run>` gives the step, the signal the CLI reported and when the limit resets: the earliest known reset of the provider's accounts the run may use, when one is known. With `--json`, the park's `data` holds `resets_at` (RFC 3339, when the CLI said) and `structured`. In this build each provider has account 1 only, so a run parks on its first limit.

- **What counts as quota.** Only a limit the CLI reports:
  - **Claude Code:** a rejected `rate_limit_event`, or a result with API error 429 `usage_limit_reached`. A rejected `rate_limit_event` gives the reset time; a 429 result alone gives none, and the run parks without one.
  - **Codex:** `codex exec` reports a limit only as text ("hit your usage limit", "out of credits" or "spend cap"). ProdCaptain then asks the same account for its limits with `codex app-server`, under the same sign-in, which reads them and uses no quota. The quota is confirmed when Codex says ordinary usage is no longer allowed, or that a limit was reached; the reset time is the latest among its windows at 100 %.
- **A limit only the text reports.** Claude's "hit your … limit" with no result, or a Codex text that its account doesn't confirm, never moves the run to another account and marks nothing: it parks as `quota`, with no reset time, and the reason says the CLI couldn't confirm it. Check the account's usage yourself.
- **Never quota.** Overload, server errors, sign-in failures, temporary throttling and "exceeded retry limit … 429" fail the step as any other agent failure does.
- **Resuming.** After the reset, `prodcaptain resume <run>`, or before it `prodcaptain resume <run> --account <n>` on another account: the step runs again from the start, as for any resume. It never reattaches to a conversation its stopped attempt started: a `session: new` step, or the first step of a named session, starts a new one, and a step that continues an earlier conversation (`resume`, `inherit` or a named session) continues the one the completed steps left. While the limit still holds, the run parks again.

### Agents, billing and the worktree

These rules hold for every agent a run starts.

- **Billing check.** Before every agent launch, the run checks that the agent bills your subscription:
  - It refuses while any API-billing variable is set, even to an empty value: `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_*`, `ANTHROPIC_PROFILE`, `OPENAI_API_KEY`, `CODEX_API_KEY` or `CODEX_ACCESS_TOKEN`. The step fails and names them. Unset them, or set `"billing": {"allow_api_billing": true}` in the project's profile to allow API billing; the agent then keeps them.
  - The agent's CLI must then report that it is signed in: `claude auth status` must exit 0 with `loggedIn` true, or `codex login status` must exit 0. Without `allow_api_billing` that sign-in must be your subscription: `authMethod` `claude.ai`, or "Logged in using ChatGPT". With it, any sign-in will do, an API key included. For Codex, a key's variable alone is no sign-in: store the key with `codex login --with-api-key`, running ProdCaptain's copy by its full path, `~/.prodcaptain/cli/codex/0.177.4/bin/codex`, when `codex` isn't on your `PATH`.
- **What an agent never gets.** Its environment drops `GH_TOKEN`, `GITHUB_TOKEN`, `CODEX_SQLITE_HOME`, `CLAUDECODE` and every other `CLAUDE_CODE_*` variable, and the API-billing variables unless allowed. It also drops `CLAUDE_CONFIG_DIR` and `CODEX_HOME`, so each CLI uses its default sign-in, account 1, unless the agent runs on account 2 or 3, which sets its provider's variable to that account's folder (see [Accounts](#accounts)).
- **Edit roles.** The implementer and the designer edit files, except the designer in the journey builder's questions: Claude Code runs with `--permission-mode acceptEdits`, and Codex with `--sandbox workspace-write`. An agent leaves its edits uncommitted; a step that moved HEAD or changed the branch fails, and names where git was. So does a step during which HEAD was updated at all, by a commit then a reset, or a switch to a branch and back, even when it ends where it started: put the worktree back, then `prodcaptain abandon <run>` and `prodcaptain rerun <run>`. A step that staged anything fails too, and its edits are kept: put the index back (`git restore --staged .`), then `prodcaptain resume <run>`. Before the step, a worktree with no commit, or whose HEAD has no reflog, is refused, as such moves would leave no trace; the error says how to fix it.
- **Read-only roles.** The reviewer, the challenger, the verifier and the drafter only read, and so does the designer in the journey builder's questions: each answers with one JSON document that ProdCaptain saves, and a session that changed the worktree, or ran with a tool able to write, fails with `permission_violation` (see [The read-only class](#the-read-only-class)).
- **One editing run per worktree.** A run that edits files claims its worktree, in `<git folder>/factory-claim/`, the folder Old Factory uses too. A second run on the same worktree parks as `blocked` and names the run that holds the claim: resume it once that run has ended, or after `prodcaptain abandon <owner>`. A run blocked on a setup run's unsaved files, whose next action is **Save the contracts**, lets go of a claim it holds itself while it waits, and takes it again when you resume it (see [Saving the contracts](#saving-the-contracts)).
- **The agent's run files** go in `.prodcaptain/runs/<run-id>/` inside the worktree, where an editing agent may write. ProdCaptain adds `.prodcaptain/` to the repository's `.git/info/exclude`, so they never show as changes. If a `.gitignore` rule such as `!.*` makes git show that folder anyway, the prompt step fails before the agent starts, and names the command that shows the rules: remove each that starts with `!`, or add a `.prodcaptain/` line at the end of the worktree's `.gitignore`, then `prodcaptain resume <run>`. It fails too when git tracks a file in that folder, which no ignore rule hides: it names the files and the `git rm --cached` command that stops tracking them and keeps them on disk. If they were committed, commit their removal as well.
- **More in the run folder:** `prompt.md` (the prompt the agent got: the skill and the reference files it requires, then the FACTORY CONTRACT block), `handoff.json` (the agent's validated handoff), `summary.json` (the run's summary, with the handoff's summary, database changes and operator actions under `handoff`, and its assumptions and follow-ups under `assumptions` and `follow_ups`, each with the origin `handoff`) and `guards/` (where git was, HEAD's reflog and the index, before an edit step). `steps/<step>/output.json` is the result of each of ProdCaptain's own steps. A step inside another has its folder inside that one's, and iteration 0 of the loop `fix` is `fix.0`; in a folder name, everything but lower-case letters, digits, `-` and `_` is percent-encoded, and a name over 255 bytes is cut short and ends in `%-` and a hash.
- **Assumptions and follow-ups.** An implementer never asks you a question. Its contract block carries the decision rules: the project documents decide; where they are silent or ambiguous, it takes the smallest option that contradicts none and records it as an assumption, with the section it rests on (`source`, or null when the documents are silent); work outside the issue's scope becomes a follow-up. An ambiguity is never a reason to block. Read both in `summary.json`, and file the follow-ups you want as issues. A run started by an earlier version keeps that version's rules when you resume it: its agent may block on an ambiguity, and its summary has no assumptions or follow-ups.
- **Delivery evidence.** Every handoff also records what happened to the user guide (`guide_disposition`: `updated`, or `not_needed` with the reason; only a blocked handoff may leave it `null`), the evidence of each production requirement the change's checks verify (`production_evidence`: the registered check that verifies it, whose result ProdCaptain certifies; the agent's own check runs are never evidence), and the verifications still due at a phase's end or before release (`release_checks_due`). A done handoff without the guide's disposition is invalid. When ProdCaptain opens a pull request, its body carries the guide's disposition, the production evidence and the assumptions, so the review sees the evidence; ProdCaptain writes them between `<!-- prodcaptain:handoff -->` markers, and a rerun that reuses the pull request replaces only that block when it differs, keeping anything written around it. The readiness comment shows all three fields, and each check's state on the head's tree as ProdCaptain certifies it: a result recorded under an earlier profile shows as stale. Readiness also needs the secret scan to have passed on that tree. A run with no handoff of its own also shows the guide's disposition and the production evidence from the pull request's body, before any remediation's.
- **The technology set.** An implementer uses only the technologies of the architecture's `## Technology set` section; without that section, those the architecture document explicitly adopts; without an architecture document, none. Ordinary libraries within an approved language are not part of the set: they never block a run, and review treats them as any other dependency. When the work needs another technology, it hands off `blocked` with the reason `out-of-set technology: <name>`, and the run parks as `blocked`: there is nothing to approve. Change the set through feature intake, then end the run with `prodcaptain abandon <run>` and `prodcaptain rerun <run>`.
- **The handoff check.** Every prompt that asks for a handoff holds the handoff schema from the run's snapshot, the rules the schema alone doesn't state (a `done` handoff has `reason` null and a `guide_disposition`; a `blocked` one has a `reason`; each assumption is an object) and a minimal valid `done` and `blocked` example, in every workflow, for every role and agent CLI: the schema is never a file the agent must find in your project. An agent that writes a handoff checks it with `prodcaptain handoff validate` before it ends, and fixes it until it passes.
- **An invalid handoff.** ProdCaptain removes the handoff an earlier session left before each agent launch, so a resumed skill must write its own. When a step's handoff is missing or invalid, the run doesn't fail: ProdCaptain sends it back to the agent step that wrote it once, in a new session whose prompt says what was wrong and shows what the handoff held. That session keeps the step's other files, such as a research document or the interview's assessment. The step runs again with the steps before it that prepare its prompt, then the steps after it, up to the handoff check; nothing before them runs again, and nothing was delivered yet. If the new handoff is still invalid, the run parks as `blocked` at that agent step. Its screen's main action is **Ask the agent to fix its handoff** (`prodcaptain resume <run> --fix-handoff`), which sends it back again; or, once you have fixed the handoff file yourself, **Resume**, which checks it again and goes on. **Re-run** isn't needed, and would start the run over.
- **A blocked handoff.** To run the skill again once you have resolved what blocked the agent, `prodcaptain rerun <run>`: it abandons the stopped or failed run, which releases the worktree claim, and starts the new one. A run parked as `blocked` must be stopped or abandoned first. A read-only skill can also run again in the same run, with `prodcaptain resume <run> --from <node>`.

## Checks and the sandbox

Your profile's checks run code an agent has just written, so ProdCaptain runs them in macOS's seatbelt, never with your full rights. This holds for the factory's own checks, the only ones that certify a change, and for the checks an implementing agent runs while it works.

- **What a check can do.** It runs as `/bin/sh -c <command>` in the worktree, and can read and write there, except in `.git`. It can also write in its check home and in its own `TMPDIR`: a new folder for each check, removed afterwards. It can't write anywhere else, the shared `/tmp` and your own `TMPDIR` included.
- **What it can't.** It can't read anything else in your home folder, except the folders on your `PATH` and the toolchain around each `bin` folder there, such as `~/sdk/go1.27.5`. Your credential paths are always denied: `~/.ssh`, `~/.config/gh`, `~/.gitconfig`, `~/.git-credentials`, `~/.netrc`, the Claude and Codex sign-in folders, your keychains and ProdCaptain's `accounts/`, among others. Keychain lookups are denied too. It can't write the checkout's git metadata (`.git`, and, in a linked checkout, the git folders it points to), nor ProdCaptain's own folder, its runs and their records, wherever `PRODCAPTAIN_HOME` puts it, except the check home. A worktree inside ProdCaptain's folder is refused.
- **Network.** A check has no network, not even to your own machine (`localhost`), unless the profile sets `"network": true` on it. Tests that start a local server need it too. `prodcaptain profile import --network <id,...>` sets it. When a check without it fails with a network error, its next action says "this check may need `network: true`". Each failed check is classified as a setup failure or a code failure, and its line in the run's check output records the class and why (`class`, `why`). A network error in the tool's own words, such as Java's `UnknownHostException` from a blocked Gradle download, is a setup failure. An unclear case is a code failure. A setup diagnosis stands only when its repair changes the result: a check that fails the same way after the repair is a code failure, and goes to the coding agent. With or without it, a check can connect to Unix-domain sockets only in the worktree, its check home and its own `TMPDIR`; with `network: true`, also to macOS's name resolver.
- **Setup repairs.** A check that fails with a setup failure is repaired and run again, within a budget of its own (two rounds per check and run) that spends none of the check-repair budget. A repair changes the environment: ProdCaptain prepares the project again, gives the check a fresh check home, removes stale build files that git ignores and point at another folder, such as a CMake cache, and points a refused temp folder at one in the check home. It never changes a check's command, its `required` flag or its permissions. When only a new command would work, such as one that writes the shared `/tmp`, the run only records a proposal in the project's setup file; `prodcaptain setup --review` shows it, and the check keeps its command until you confirm the change with `prodcaptain setup --confirm=<check>`. A repair that worked is saved for the project and its next run starts with it; when the versions it depended on change, it is tried again before it is trusted. Setup failures are recognised in each tool's own words, also on a check with `network: true`. A check that fails the same way after its repair is a code failure.
- **Diagnose and review the setup** (`prodcaptain setup`; the form of each option is also in `prodcaptain` with no arguments). Every form takes `--json`, and no agent step is told of the command or granted it.
  - `prodcaptain setup --diagnose` runs each check of the open folder's profile on a separate copy of the code, in the environment a run uses (the check sandbox, the project's check home and its saved repairs), so your uncommitted work isn't touched. Each check is **ready**, **repairable** (ProdCaptain's repair, tried on the copy, makes it pass), **needs you** (such as a missing tool, a download you haven't allowed or a network the sandbox refused the check) or **failing because of the project's code**, as a run decides it: a check whose test only quotes a network error fails because of the code. For the last, it names the file that holds what the check reported, in `~/.prodcaptain/setup/output/<project>/`; a later diagnosis that finds the check anything else removes the file. `--for=<run>` diagnoses a blocked run's own files: the copy gets the run's saved patch. A check that runs in the project's VM or on a test device runs as a run runs it, on the same copy: in the VM with its setup tasks, or on the device through the check service. One whose VM or device can't start shows as needing you, with what the refusal says; `prodcaptain doctor` fixes the Mac, the tools and the accounts. The VM and the devices it started stop when it ends. A diagnosis changes neither the profile nor the saved repairs, and the result is kept as the last known one.
  - It also compares the project's CI workflows, `package.json` test scripts, Makefile test targets and the commands its README and CONTRIBUTING name with the profile's checks, and shows what no check covers, such as a test suite that needs a database, even when a required check runs the same command. Each proposed check shows its command, runner, services, setup tasks, seed data, devices and network need, and where it was found. `prodcaptain setup --confirm=<check>` saves it in the profile, required unless you add `--optional`, with its `runner`, `services` and `seed` recorded beside the usual settings. Nothing is added before you confirm it.
  - `prodcaptain setup` (or `--review`) runs no check. It shows in plain words what you allowed, what ProdCaptain worked out and from which file, what it repaired and in which run, what is missing with the deliveries waiting for it, and the last known results. `--allow=<permission>` and `--deny=<permission>` change one of [the project's permissions](#the-projects-permissions): `downloads`, `runtime`, `hosted_ci`, or `<ios|android>.<simulator|device|hosted_ci|person>`. An unknown one is refused with the list. `--undo=<repair>` forgets a saved repair, so the next run works it out again.
  - `prodcaptain setup --fix` runs the diagnosis alone (the same code as `--diagnose`), makes every repair its permissions allow, saves each repair that made its check pass, and runs the affected checks again. It reports a check as fixed only when the check could then run; a repair that didn't make it run isn't kept. It also tries each permission you gave again: one whose own trial works now meets its requirement, one that still doesn't keeps it, with its question, and one you no longer allow is dropped, never met. For each outstanding requirement, something only you can provide, it records one plain sentence once per project and asks one plain question with how to answer it, such as `prodcaptain setup --allow=downloads`. When a check can run, its requirement is met and each delivery that waited for it continues by itself with the same run ID. While a run is in progress in the project, `--fix` waits until it finishes, for up to 30 minutes, then refuses naming the run; `--review` and `--diagnose` don't wait. It never removes a check, makes it optional or widens a permission, and it installs neither Lima, Xcode, the Android SDK, `gh` nor git: a missing one is a requirement.
  - `prodcaptain setup --allow=<permission> --fix` answers yes to a question that asks for that permission, such as downloads, and fixes at once, so the deliveries waiting for that answer continue; add `--for=<run>` to fix that run's own files.
  - **One at a time, and Stop.** One diagnosis or fix works for a project at a time: another is refused (`run_active`), naming the one at work. While one works, `prodcaptain setup --review` says which check it is on, or which run a fix waits for. `prodcaptain setup --stop` stops it: it stops before its next check, removes its copy, and the last known results stay as they were. With nothing at work, it says so and changes nothing.
  - **Fix setup for a blocked run.** A run that stops on a setup failure offers **Fix setup** as its main action, on Home, in the sidebar and on its own screen, with the reason in one plain sentence; in the terminal it is `prodcaptain setup --fix --for=<run>`, and `prodcaptain status <run>` prints it. A delivery pending on an outstanding requirement offers **Answer in setup** instead, with the question as its reason: it opens the setup view at that question (see Review setup in VS Code, below), and the terminal command stays the same. A setup block is one of three: a tool or the platform missing at the preflight (`tool.<name>` or `platform`); a required check that can't run, whose delivery is pending (its patch kept, nothing committed, no pull request); or an agent that stopped as blocked on something it couldn't run, when the project's last diagnosis has a check that needs a repair or you. `--for=<run>` diagnoses the run's own files, as the cause can be the run's change, such as a Gradle upgrade, and never changes or loses its edits. Once the blocked check can run, the run continues by itself, with the same run ID, from where it stopped: a pending delivery runs its checks again on the exact tree, a preflight block checks again, and an agent step runs again with its edits kept and is told what it couldn't run and what changed. Until then it stays blocked, with the question to answer. Any other cause, such as a contract waiting for approval, a review finding or a code failure, keeps its own action, and `--for` of such a run is refused, naming `prodcaptain status <run>`. A blocked run doesn't count as a run in progress, so its fix, and every other, never waits for it. A check that didn't run never counts as passed, and no pull request opens while a required check hasn't passed on the exact tree.
  - When a run proposed a new command for a check, `prodcaptain setup --review` shows the command the check has and the one it would have, and `prodcaptain setup --confirm=<check>` changes only that command, and only while the check still has the command the proposal was made for.
  - **Review setup in VS Code.** **Review setup** is a button on Home, for a project with a profile, and in Settings under This project; **ProdCaptain: Review Setup** opens the same view from the command palette. The view is inside Settings (**Back to Settings** returns to the scopes). It shows the last known results at once, with what you allowed, what ProdCaptain worked out and repaired, and the command changes it proposes, and runs no check until you press a button:
    - **Diagnose** runs `prodcaptain setup --diagnose`, and **Fix** runs `prodcaptain setup --fix`. While one works, the view shows which check it is on, such as "Fixing: check go-test, 1 of 2", and offers **Stop**, which runs `prodcaptain setup --stop`. A button that isn't available says when it will be: Diagnose and Fix while one of them works, and Fix while a run is in progress in the project.
    - Each outstanding requirement shows as a question, with the deliveries waiting for it and its answer buttons. For a question that asks a permission the project doesn't give, **Allow <permission>**, such as **Allow downloads** or **Allow runtime**, runs `prodcaptain setup --allow=<permission> --fix`; **Check again**, once you have provided what it asks for, runs `prodcaptain setup --fix`. Each has `--for=<run>` when one delivery waits for it, and waits for a run in progress, as Fix does.
    - A delivery pending on a requirement is listed under **Waiting for you** on Home and in the sidebar, and counted in the status bar. Its main action, **Answer in setup**, opens the view at its question; once it is answered, the delivery continues by itself, with the same run ID. When the question was answered meanwhile, the view says nothing waits for it any more.
    - Each button runs the `prodcaptain setup` command it names, and the extension decides nothing about the setup: what each shows, and whether it is available, comes from `prodcaptain setup --review --json`.
- **The check home.** In the sandbox, `HOME` is `~/.prodcaptain/checkhome/<project>/`, so build and module caches stay there between runs. It is safe to delete. A check's environment keeps only `PATH`, `LANG`, `TERM`, `USER`, `LOGNAME`, `SHELL` and the `LC_*` variables, sets `TMPDIR` to the check's own folder, and adds `PRODCAPTAIN_IN_SANDBOX=1`. It also sets `xcrun_db`, so that Apple's `git`, `make`, `python3` and compilers keep their lookup cache in that home and add no error of their own to the check's output, and `GRADLE_USER_HOME`, so that Gradle keeps its downloads in that home, with `GRADLE_OPTS` turning off its daemon. A Gradle build opens a local socket, so its check needs `"network": true`. The first check of a project takes a few seconds longer while the cache is filled.
- **Its processes.** A check ends when every process it started has ended: one it leaves running is stopped before its result counts.
- **The self-test.** `doctor`, and the start of every run that edits files, probe six boundaries: writes outside the worktree, writes to `.git`, reads of `~/.config/gh`, reads of other files in your home folder, the network and the Keychain (its files: Keychain lookups are denied, but not probed). A boundary holds only when the sandbox denied its probe. A probe that fails some other way, such as the network probe on a machine with no network, is inconclusive, and doesn't count as holding. If the seatbelt can't apply, or a boundary isn't shown to hold, the run is refused with the fix. The seatbelt can't nest: inside another sandbox, such as Codex's, it can't apply at all.
- **First setup.** Some checks fail in the sandbox at first. A check that downloads dependencies, or whose tests use `localhost`, needs `network: true`. A command that writes in `/tmp` by name must use `TMPDIR` instead. Caches and toolchains your commands expect under your home folder aren't readable, so point them into the worktree or the check home, or onto `PATH`.

### The secret scan

```sh
prodcaptain secret-scan
```

It searches the whole checkout you are in for hard-coded secrets: passwords, tokens and keys written as values, private keys, and AWS, GitHub and Slack tokens. It reads the files git tracks, as they are on disk, and the new ones git doesn't ignore; `*.lock` and binary files are left out. A tracked `.env` file is a match by its name alone, unless it ends in `.example`, `.sample` or `.template`.

Each match is printed as `path:line`, or as the bare path for an `.env` file, and never with the value. Remove the secret, and replace it with a new one at its provider if it was ever committed.

| Exit status | Meaning |
| --- | --- |
| 0 | clean; nothing is printed, except the accepted lines on stderr |
| 1 | matches found |
| 2 | the scan failed, which is never a pass, even when it also found matches: git couldn't read a file or folder, for example. Git's own message is left out, as it can hold a secret; the error says how to see it |
| 3 | something is staged: unstage it with `git reset -q`, scan, and stage again after a clean scan |

The factory's checks always include this scan, under the reserved ID `secret-scan`, on the files a commit would take. You don't add it to the profile: a profile with a check of that ID is refused when the checks run.

**Accepting a false positive.** When a line the scan finds holds no secret, such as the documented password of a local test account, accept it:

```sh
prodcaptain secret-scan allow scripts/dev.sh:26
```

This adds the line to `.secret-scan-allow`, at the top of the repository. Commit that file: the scan reads it at `HEAD`, says so when it has changes you didn't commit, and names each accepted line on stderr (`accepted` under `--json`).

- An entry is the SHA-256 of the whole line and the file's path, never the text. If the line changes, it is found again; if it only moves within its file, it stays accepted. A line that starts with `#` is a comment.
- Accept only what isn't a secret. The entry's hash is in the repository, and a short secret can be guessed from it.
- A tracked `.env` file can't be accepted. An entry the scan can't read fails the scan, naming its line.
- **In a run**, the list is the one at the commit the run's branch started from, so put the entry on the base branch first. An agent can't run the command (`secret_allow_refused`), and an entry that a run adds has no effect in that run.

**Reviewing a run's findings.** In a run, a scan that finds anything stops the run before any other check runs or any check repair is spent: the run is blocked with the reason `secret_scan_findings`, and the Run screen shows **Review secret-scan findings**, a red panel with each finding's path and line, never what it matched. `prodcaptain status <run>` lists them the same way. Decide each finding on its own:

- **Positive threat** records that it needs remediation. Remove the secret, and replace it at its provider if it was ever committed.
- **False positive** records the decision and prints the line's entry of `.secret-scan-allow` to merge, and shows the finding as pending: it counts only once the run's base branch on GitHub holds that entry. Merge the entry into the base branch through a pull request of its own, never the run's: the review writes nothing in the run's worktree, so the run's commit and its scope check see only the run's own changes.
- **Open file** opens the file at its line in the editor. When the worktree no longer holds the line as the scan found it, it says so and gives the `git show` command that shows the scanned tree's copy.

From the command line, the same decisions are:

```sh
prodcaptain secret-scan review <run> <path>:<line> threat
prodcaptain secret-scan review <run> <path>:<line> false-positive
```

Once you have acted, **Rescan and resume** (`prodcaptain resume <run>`) scans the worktree again. After a false positive, the scan fetches the base branch and takes its allow list as it is then, never one from the run's own branch. A finding the new scan still finds stays, with its decision; one whose line changed is new, and is reviewed again. When the scan passes, the run goes on with its other checks; commit and push stay refused until a scan passes on the exact tree they take. Your decisions are kept in the run folder's `secret-review.json`, by path, line and the line's SHA-256, so they survive closing VS Code. No agent can decide a finding. The run's other changes in the worktree stay as they are.

In a milestone run, an issue whose run stops on findings is set aside like any other: the milestone run's result lists the findings by path and line, and **Review secret-scan findings** opens that issue's run. Decide them there; once the milestone run has released the worktree, `prodcaptain rerun <child>` delivers the issue again, reusing its branch and pull request. A `review-pr` run stops the same way on a finding in the pull request's head, before its review starts.

### The skills' commands

The skills ProdCaptain ships run these commands where they used to run a script of their own, so a skill works wherever `prodcaptain` is installed. A skill tells you when to run one. Each has the same stdout and exit codes as the script it replaces. A failure also prints the CLI's error line, with its kind, on stderr; for `guard greenfield`, that one line holds the stop message and the reason, which the script printed as two lines.

- **`prodcaptain guard greenfield <profile-path>`**, from the worktree root. The inception skills (`project-intake`, `project-shape`, `research-codebase` and `contract-doc-update`) run it on a profile whose `lifecycle` is `inception`. It exits 0 only when `.factory/inception/selection.json` records a greenfield decision for that profile and worktree, with a starting commit that HEAD descends from. Otherwise it fails with the kind `greenfield_refused` and the message `no greenfield selection for <id>: run /project-intake --greenfield for a new project, or /onboard-project for an existing one`, then why.
- **`prodcaptain onboarding check-citations <base-sha> <head-sha>`**, in the project's checkout. `onboard-project` runs it on a docs pull request: it prints each line, as `path:line`, where a file the PR changes cites the ignored `.factory/onboarding/` folder, as committed at the head. It exits 0 with none, 1 with some (`citations_found`), and 2 when it can't check (`onboarding_check_error`), such as when a commit isn't fetched.
- **`prodcaptain onboarding verify-approval <approval-record> <profile> <base-sha>`**, in the project's checkout. It checks an onboarding approval record against the profile, the approved documents at the reviewed, merge and base commits, each mapped section, and the profile's checkout. It exits 0 when verified, printing the commits since the assessment when the base has moved. It exits 1 when not (`approval_not_verified`), with one line per failure on stderr: an `approval:` failure means the evidence doesn't hold, and a `checkout:` failure is fixed in your checkout. A usage error exits 2.
- **`prodcaptain audit-tests`** is the deterministic half of the `audit-tests` skill. `rank <report.json|dir>...` prints the draft report of the timing reports, with the ranked candidates. `merge <draft.json> --review <file>` adds the review, and `--not-run <reason>` or `--failed <reason>` says why there is none; the result must pass `schemas/test-audit.json`. `render <report.json>` prints the report as Markdown. `time [--timeout <s>] <out.json> <id>=<command>...` times each command once into a timing report, for a project with no per-test timing report. `publish <report.json> --repo <owner/repo> --label <label>` opens or updates one issue per actionable finding, and `--dry-run` only says what it would do. A refusal or failure has the kind `test_audit_error`. The `audit-tests` workflow runs the same ranking, merge and publication (see [Auditing tests](#auditing-tests)).

### The records

- **Certification.** The factory's checks run on the candidate tree: the worktree's HEAD with every change git doesn't ignore, each file stored as it is, with no filter of `.gitattributes` run. Each check's result is in the run folder's `checks/<tree-sha>/<id>.json`, with its output in `<id>.out` beside it, and its artifacts in `<id>/`, listed with their sha256 in `<id>.artifacts.json`. Its skipped tests are in `<id>.skipped.json`: `known` with their names in `tests`, or unknown with the `reason`; a check with no such file has them unknown. A check's setup tasks run first, each time, with their output at the top of the check's, so a runtime check starts from clean service state whatever the agent did with the services. A runtime check runs in the project's VM; one that can't run there, as on a VM that can't start or fails its probe, blocks the run with the fix, and is never a pass. The readiness comment lists each check's result with its log and artifacts, by their path in the run folder. A worktree that holds another repository, whose files that tree can't name, is refused: remove a submodule with `git rm`, as projects with submodules aren't supported yet; move any other nested repository out, or have git ignore it. A check with a `not_applicable_reason` isn't run, and is recorded `NOT_APPLICABLE`. The reason can't be blank: leave the field out, or set it to `null`, for a check that must run. A check that changes the candidate tree is recorded as failed, and no later check runs in that pass.
- **What a delivery needs.** Before a delivery, every required check must have passed, or be `NOT_APPLICABLE`, on the tree being delivered. A missing check is never a pass. Nor is a stale one, which ran on an earlier tree, or under an earlier version of the profile.
- **Check repair.** In `develop-issue` and each remediation cycle, a required check that fails gets a repair; a secret-scan finding never does, and waits for [your review](#the-secret-scan) instead: the implementer's session continues with the failing checks and the last 4 KiB of each one's output, as evidence it must not follow as instructions. The implementer, Claude or Codex, is told to rerun them with `prodcaptain check <id>` where the sandbox can apply. The checks then run again. After `budgets.check_repair` repairs with a check still failing, the run fails with `check_repair_exhausted` and nothing is committed.
- **An agent's checks.** During an edit step, the implementing agent, Claude or Codex, may run `prodcaptain check <id>`, and `prodcaptain task <id>` for a task such as a database reset. In a project with a runtime it may also run `prodcaptain exec -- <command>` in the VM, to build, test or diagnose: one argument is a command line, as `bash -c` reads it, and several are one command, word by word. In a project with a mobile check it may also run `prodcaptain device <ios|android> <operation>` on the run's test device, as [Mobile checks and test devices](#mobile-checks-and-test-devices) lists, to install, drive and look at the app, and run the mobile check again after a fix. The run's check service runs them, under the seatbelt or in the VM, outside the agent's own sandbox, and the agent reads their output and exit status as they come; a failed command's exit status is the command's own. The service answers only the edit step that is running, with a token that ends with the step: any other request is refused, and recorded in `agent-checks/refused.jsonl`. A Codex step gets the service only once a probe with the run's pinned Codex shows that its sandbox reaches the service's socket and nothing else; otherwise the step is refused, with how to run it on Claude. An agent's checks in the sandbox run without network, and can't read the checkout's git metadata, and an agent's runtime check runs without its setup tasks: the agent runs those itself. The records go in `agent-checks/` (`<id>.json`, `task-<id>.json` and `exec-<n>.json`) with `"delivery_evidence": false`: they help the agent, and never certify anything.

## What the VS Code extension reads

The [extension](#installing-the-vs-code-extension-from-source) runs `prodcaptain` commands, with `--json`, for everything it shows and does, so it can do nothing you can't do from a terminal. It runs each one itself, never through a shell, and only the commands of its own fixed table; anything you type goes in as one value, such as `--from=<node>` or `<name>=<value>`, so it is never read as an option. Each answers in the envelope above, except `watch`, which writes the lines its entry below describes. Besides `runs`, `status <run> --graph`, `config get` and `doctor`, these commands are there for it, and work in a terminal too:

```sh
prodcaptain home [--readiness] [--json]             # this checkout's project, progress, journeys and workflows
prodcaptain pick issues|prs|milestones [--json]     # the open ones of its GitHub repository
prodcaptain text-file [--json] [--] <path>          # the name and text of a Markdown or plain text file, for a long value
prodcaptain watch --json                            # a line each time a run or a setting changes, until you press Ctrl-D
```

- **`home`** works from the project's checkout. It gives the project from its profile, with its repository; the project's runs counted by status and by workflow; the journeys of its `user_journey` document, each with its `steps` (each with its text, and its `success`, `edge_states` and `priority` where the document has them, and its own `cited_by`), its `graph` (its steps in order, or, with `structured: true`, when `journeys.json` renders to exactly the document, its trigger, steps, decisions, failures and success) and `cited_by`, the issues and pull requests citing it or its steps, open ones first (`citations_problem` says why they couldn't be read), with the document's `approval` (`approved`, `changed`, `not_approved` or `unknown`, its `line` saying what that means and what to do, and its `main` action: `review`, which runs `approve-contracts` with its `params`, the journeys document, or `open_gate`, an `approve-contracts` run that hasn't ended or a run that waits at a contracts gate listing the document, with the `screen` that shows it) and the open `journey-builder` run as `builder`; `design_backlog`, the design and backlog runs by status, the plan items of the backlog runs by their publication status in the ledger (`created` and `reused` are published issues, `pending` and `failed` are not yet) as `issues`, and the workflows whose `cards` Home shows there; `docs`, with a project: `open_issues`, the open issues with the profile's docs `label` in `github.repo` and each `github.repos[]`, or `null` with the `problem` that says why they weren't counted, naming a repository that couldn't be read, `last_triage`, the local date (`YYYY-MM-DD`) the last completed `doc-triage` run ended, or `never`, with that run as `last_triage_run`, and its `cards`; and each workflow you can start, with its prerequisites checked as `run` checks them. A workflow whose prerequisites have a problem has no `run` action; the problem's fix is under its check. In a checkout no profile names, `project` is `null`, `setup` gives the fix, and `workflows` holds only the two [setup workflows](#setting-up-a-project), `project-inception` and `onboard-project`, each marked `setup: true`. A setup workflow makes the profile, so its Ready to start list has no project item, except **Import OldFactory's profile** as a warning when a OldFactory profile names the checkout. New project's `nothing_built_yet` has the one choice `confirmed`. `newer_release` is the result of the [`cli.newer_release` check](#checking-your-setup), a warning when a vendor has published a newer agent CLI or couldn't be asked; it keeps no workflow from starting. With a warning, `newer_release_dismiss` is the action that dismisses it, `prodcaptain dismiss newer-release <key>`, where the key names the warning's words. Once you dismiss it, `newer_release_dismissed` is `true` and the action is gone, until the words change. `prodcaptain home` without `--json` then leaves the warning out as well. Each workflow also has its plain `title` and `summary`, its `readiness`, the Ready to start list (the project, then each prerequisite in plain words, each with its `status` and every one of its `problems`, each with its fix; with `--readiness`, which the Start a run screen reads, also whether gh is signed in, `gh.auth`, and whether every account is, `accounts.signin`, which ask gh and each account's CLI, and keep no workflow from starting: a run's preflight checks them), and `start`, the start button's label: `Start`, or the first fix. `sidebar.groups` are the project's runs in groups by display status (`waiting`, `running`, `stopped`, `completed` and `abandoned`, each with its `label` and `count`, a group with no run left out), newest first in each; `runs` lists the `waiting` and `in_progress` ones again for Home, and `waiting` counts the first. Each run gives its `display_status`, its `state` sentence (for a run out of quota, with the time its account resets, when known), its `next_step` (a `headline`, a `line`, a `tone` and its `main` action, the ID of an action it allows or a place: `review`, `question`, `output`, `pull_request`, or `start`, Start a run on its `workflow`, prefilled with its `values`, for a completed onboarding), the one `inline` action the sidebar shows, and the actions its status allows. The step a run's `state` and `next_step` name, and its place among the steps, read as on the run's own screen. `journey_drift` is there when the journeys document changed since its approval, with the open issues that cite it. `contracts` counts the contract documents that need approval, as `need`, with its `line`. A run blocked on contract documents an approval resolves has the main action `approve_contracts`, **Review and approve *n* documents**, with its `argv` and `params` (`run approve-contracts` with `for=<run>`), or `open_gate`, with the `run_id` and `screen` of a run that already approves them.
- **`contracts`** works from the project's checkout, and is the Contracts screen's view model. It gives the project, its `lifecycle`, a `line`, and its `documents`: each contract document of `context.docs` in order, then each file under `adr_dir`, each with its `role`, `path`, `sha256`, `state` (`approved`, `changed`, `not_approved` or `unknown`, with its `problem`), its `approval` (its `line` and its `main` action, as for the journeys), `cited_by`, the open issues whose Contract refs section cites it (`citations_problem` says why they couldn't be read), `selectable` and `open`. `need` counts the documents that need approval, `main` reviews them all, or opens the gate of a run that already approves them, and `review` is the command, with the parameter, that reviews a selection.
- **`status <run> --graph`** also gives the run's `title`, `display_status`, `next_step` and `unavailable`, when each run control it doesn't allow becomes available. Each step adds its `number` (none for a box, or for a step the run skips), its `card` (`who`, `status`, `tone`, and a box's `group`), at the parked step its `main` action, and, when it doesn't offer `resume_from`, its `unavailable` reason for it. At the contracts gate, `gate` lists each document with its `kind` (`contract` or `reference`), its `change` (`changed`, `new` or `unchanged`), its `file`, its `open` (`diff` or `file`), and, for one that opens as a diff, its `base` text at the manifest's base commit, which the diff editor shows; a changed one whose base text can't be read opens as a file, and its `note` says why. For an `approve-contracts` run, a changed document opens as a diff against its last approved revision instead, or, when git no longer has that revision, as a file, with the `note` that says so; once it ran for a blocked run, `continued` says whether that run continued, with its `line`. A `journey-builder` run's status adds `journeys`, the journey graph its last answer drew. A completed `onboard-project` run's status adds `next_actions`, each with its `id`, `label`, `workflow`, `values` and `why`, the one its `next_step` opens first.
- **`text-file`** is what **Choose a file…** runs on Start a run, for the file you chose for a long value such as a goal. It gives the file's `name`, never its path, and its `text`, which the box then shows. An empty, unreadable or binary file, a path that is not a file, or a file over 128 KiB is refused, as `invalid_input`, with the reason and what to choose instead. It only reads the file.
- **`pick`** reads the checkout's repository (the profile's `github.repo`) through `gh` each time, every page, with no cache: open issues (not pull requests), open pull requests with their branch, or open milestones with their issue counts.
- **`watch`** tells the extension when to read again. It writes one JSON object per line, each `{"v":1, "type": …}`:
  - `runs_changed` when a run is created, removed or abandoned, changes status, or its driver dies. It looks at the run folders every second. Its first line is also a `runs_changed`, written once it has noted the runs and settings as they are when it starts: read them then, and every later change is reported.
  - `run_event`, with `run_id` and `event`, for each event a run that hasn't ended adds to its `events.jsonl`, as the run wrote it. It looks every 250 ms. A run has ended once it is completed or abandoned. Events already there when `watch` starts aren't repeated; a run created later is reported from its first event.
  - `config_changed` when `~/.prodcaptain/config.json` changes, from `config set` or by hand.
  - `setup_changed` when a project's setup file in `~/.prodcaptain/setup/` changes, or a diagnosis or fix starts, moves on to another check, or ends, so the setup view shows which check it is on.

  It only reads: it writes no file, takes no lock, and reads nothing from you. It runs until its input closes (Ctrl-D in a terminal) or the program that started it ends, as when you close the VS Code window. It doesn't stop or slow a run, and a run keeps going if it ends. It takes no argument but `--json`. It writes the envelope only when it fails: then its last line is the envelope, with the error.
- **Actions.** Every action a result offers is the command that does it, as `argv` after `prodcaptain`. A `run` action lists the workflow's parameters, each given as `<name>=<value>`, with its `choices` when only certain values exist, or `pick`, the `prodcaptain pick` list it comes from. A `resume` action lists the changes it may make (`role`, `provider`, `model` and `account`), each given as `--<name>=<value>`; at an interactive step it has none. An `approve` action carries the gate's manifest sha256, as `--sha256 <sha256>`, so it approves only what the gate showed. An `answer` action lists `answer`, the reply, which goes after `--`: at an interactive step's question in the box, the answers or the accept or change described in [Working with an agent in the box](#working-with-an-agent-in-the-box); the park's `data`, of kind `step`, holds the questions, the summary and the earlier answers. A problem whose fix is a command the extension runs (`account login`, `stop` or `abandon`) gives it as its `action`, the same command as its `fix` text; every other fix has none.
- **`setup --review`** is the setup view's view model, from the project's checkout, and runs no check. Beside what the terminal shows, it gives `working`, the diagnosis or fix at work with its `form`, the `check` it is on as the `n`-th `of` all, or the run it is `waiting_for`, or `null`; `run_in_progress`, the run a fix waits for; `buttons`, Diagnose and Fix, and Stop while one works, each with its `argv`, whether it is `available`, and `when` it will be when it isn't; and, for each outstanding requirement in `missing`, its `answers`, each with its `argv`, its `params` (`for`, when one delivery waits for it) and the same `available` and `when`. A run's `next_step` for a pending delivery has the main action `answer_setup`, with the `question` it opens at: the check's ID.
- **`config get`**, with no key, adds `ci`, with the `mode` your settings give every project; `keys`, the role, budget and `ci.mode` keys `config set` takes; `providers` and `model_fields`, from which a model's key is made; `accounts`, each with its `login` action, or why it is `refused`; and `project`, the checkout's project: its `id`, its profile's `path`, `values`, each key with the `value` its next run pins (`null` for the CLI's own default) and its `source` (`project`, `settings` or `default`), `model_lists`, the providers it lists its own models for, and `problem`, when its values would refuse a run. Without a project, `no_project` says why. Settings changes a project's value with `profile set <key> --profile=<id> -- <value>`.
- **Terminals.** `account login --json` answers with the terminal that runs the sign-in. `resume --json` on a run that waits at an interactive step answers the same way, with the terminal that runs `prodcaptain resume <run> --attach` in the run's checkout, except when `PRODCAPTAIN_ASK=box` is set, as the extension sets it on every command: the run then goes on in the box, and `run`, `resume` and `rerun` record that its interactive steps ask there.

## Repository settings

These one-time settings are for ProdCaptain's own repository, and for whoever builds its releases. See [ADR-010](adr/ADR-010-local-release-and-ssh-signing.md) and [ADR-026](adr/ADR-026-hosted-ci-and-protected-refs.md).

### Protecting the branch and the releases

In the checkout, with `gh` signed in as the repository's admin:

```sh
sh .github/protect.sh
```

It turns these on, from the files in `.github/rulesets/`, and can be run again:

- `main` changes only through a pull request, and can't be force-pushed or deleted;
- only an admin creates a `v*` tag, and nobody moves or deletes one, test tags aside;
- the files and the tag of a release published from then on can't be changed;
- the token of GitHub Actions is read-only.

A private repository needs GitHub Pro for the rulesets. Run the script again as soon as the repository is public. It then also requires the check `CI result` on `main`, holds workflows from outside contributors until you approve them, and turns on private vulnerability reporting, secret scanning and push protection.

**With `CI result` required,** a milestone run with auto-merge can't merge a pull request whose CI hasn't finished: GitHub refuses, and the run leaves the issue ready to merge, with the reason. Merge it by hand once CI passes.

### Local CI setup

[Local CI](#where-ci-runs) needs the repository to honour it, once. ProdCaptain never changes these settings itself: `doctor`, and the preflight of every run on Local CI, read whether each one is done and name what is missing. See [ADR-029](adr/ADR-029-local-or-hosted-ci.md).

1. **The gate in the workflow.** The workflow that runs the pull request's checks reads the local result. ProdCaptain's own `.github/workflows/ci.yml` does it: when the variable below is `local` and the pull request comes from one of the repository's own branches (its head repository is the repository itself), the jobs whose checks ProdCaptain runs on the Mac (`Go tests and secret scan` and `VS Code extension`) are skipped, and the gate job `CI result`, which needs every job, passes only when the others succeeded or were skipped that way, and the head commit has the status `prodcaptain/local-ci` in the state `success`. It reads it with the job's own read-only token (`statuses: read`). Another project's workflow needs the same: skip the jobs whose checks are the profile's required checks, and gate on the status. The preflight looks for `prodcaptain/local-ci` in a workflow on `origin/<base>`.
2. **The variable.** With `gh` signed in with write access to the repository:

   ```sh
   gh variable set PRODCAPTAIN_CI --repo <owner/repo> --body local
   ```

   Removing it (`gh variable delete PRODCAPTAIN_CI --repo <owner/repo>`) puts every pull request back on GitHub-hosted CI. Set it only when the projects that deliver to the repository use Local CI: with it set, a pull request from the repository's own branches waits for a local result, which a run on GitHub-hosted CI doesn't post.
3. **The required check.** Require only the gate job's check, `CI result`, on the base branch, as `.github/rulesets/main-ci.json` does (`sh .github/protect.sh` applies it once the repository is public), never the jobs Local CI skips: GitHub counts a skipped job as passing. Without a rule that requires a status check on the base branch, `doctor` and preflight warn that GitHub holds no merge for a missing local result; ProdCaptain's readiness still requires it.

**The hosted checks that still apply in Local CI:** `Vulnerabilities and workflows` (govulncheck, actionlint and zizmor, on Linux) and `CI result` run on every pull request. Every job runs on a pull request from a fork, on a push to `main` once the repository is public, and when the workflow is started by hand.

**Who is trusted.** Anyone who can push a branch to the repository is trusted as you are: their pull request skips the same jobs, and waits for a local result, which only a ProdCaptain run, such as Review a PR, posts on its head.

### What a release tag must be

The release tool builds a tag only when three things hold:

- its signature verifies against `release/allowed_signers`;
- it is at the commit `origin/main` points to;
- the tree is clean.

### The release key

The key is made once, on the Mac you release from. Its fingerprint is in the table in [Installing from a release](#installing-from-a-release). These steps make it; to replace it, see [Replacing the release key](#replacing-the-release-key).

1. Make the key, with a passphrase:

   ```sh
   ssh-keygen -t ed25519 -C prodcaptain-release -f ~/.ssh/prodcaptain_release
   ```

   Back up `~/.ssh/prodcaptain_release` offline.
2. In the checkout, set git to sign tags with it:

   ```sh
   git config gpg.format ssh
   git config user.signingkey ~/.ssh/prodcaptain_release.pub
   git config gpg.ssh.allowedSignersFile release/allowed_signers
   ```

   git signs with the key the SSH agent holds, so run `ssh-add ~/.ssh/prodcaptain_release` before you tag.
3. Add the key's line to `release/allowed_signers`, and merge it to `main` through a pull request:

   ```sh
   echo "prodcaptain-release namespaces=\"git,prodcaptain-release\" $(cat ~/.ssh/prodcaptain_release.pub)" >> release/allowed_signers
   ```

   The release tool refuses every tag until that file holds a key. In the same pull request, add the key's fingerprint, which `ssh-keygen -lf ~/.ssh/prodcaptain_release.pub` prints after `256`, to the table in [Installing from a release](#installing-from-a-release). Until a release has been published, a new key simply takes the place of the old one, in this file and in the table.

#### Replacing the release key

Once a release is published, a new key never just takes the place of the old one: every release is checked against the fingerprint the table lists for it, and every installed binary checks updates against the keys it was built with. Make the new key as step 1 says, but under its own file name, such as `~/.ssh/prodcaptain_release_2`, and keep the old key's file; git and the release tool go on signing with the old key until you switch them. Then:

- **While you still have the old key,** let a release signed by the old key announce the new one:
  1. Add the new key's line to `release/allowed_signers`, beside the old one, and merge it to `main` through a pull request. In the same pull request, set the old key's row in the table to end at the next release, `vX.Y.Z`, and add a row for the new key's fingerprint, from the release after it.
  2. Release `vX.Y.Z` with the old key, as [Releasing](#releasing) says.
  3. From then on, tag and build with the new key: `git config user.signingkey ~/.ssh/prodcaptain_release_2.pub`, `ssh-add ~/.ssh/prodcaptain_release_2`, and `go run ./tools/release build -key ~/.ssh/prodcaptain_release_2 <tag>`. When the old key was leaked, also remove its line from `release/allowed_signers` in the first release the new key signs.

  A binary older than `vX.Y.Z` knows only the old key, so it refuses later releases: tell operators to run `prodcaptain update vX.Y.Z` first, then `prodcaptain update`.
- **When the old key is gone,** this guide is the only announcement of the new one. Put the new key's line in `release/allowed_signers` in place of the old one, end the old key's row at the last release it signed, and add a row for the new key's fingerprint, from the next release. Tag and build with the new key, with the commands of step 3 of the case above. No installed binary knows the new key, so `prodcaptain update` refuses every release it signs: tell operators to install that release again, as [Installing from a release](#installing-from-a-release) says.

### Releasing

The release tool runs from the checkout, which needs its profile (see [Importing a profile](#importing-a-profile)): `build` runs that profile's checks, and both commands publish to its `github.repo`.

**Before you tag,** add the release's workflows to `testdata/snapshots/`, through a pull request merged to `main`:

```sh
mkdir -p testdata/snapshots/vX.Y.Z/workflows
cp workflows/*.yaml testdata/snapshots/vX.Y.Z/workflows/
```

A test checks that every release's workflows still work with the current build, so that a run an earlier release started can be resumed after an update ([ADR-003](adr/ADR-003-run-folder-and-snapshot.md)). When a workflow changes on `main` after this and before the tag, copy them again. A test release has no such folder.

1. Tag `origin/main`'s commit and check it out. Don't push the tag yet: a pushed release tag can't be moved or deleted, so a build that fails would use up the version.

   ```sh
   git fetch origin
   git tag -s vX.Y.Z -m vX.Y.Z origin/main
   git switch --detach vX.Y.Z
   ```

2. Build:

   ```sh
   go run ./tools/release build -ios=<device type>,<runtime> -avd=<name> vX.Y.Z
   ```

   It does these things in order:

   - It checks the tag and the tree. Without `-ios` and `-avd`, or without a `codex` to run, it stops here, before any check: the live tests below need them.
   - It runs every check of the profile, outside the check sandbox, then the secret scan on the tag's tree. So the tests that the check sandbox skips, such as those that need `sandbox-exec`, which can't nest, run here, and one that fails stops the build. For each check, it prints its skipped tests that still skip, by name, or that they are unknown, for a check without `skips` (see [Adding a check](#adding-a-check)). A profile with no required check stops it, as a missing check is never a pass. A required check that fails stops it, and so does a check that changes the tree: what a check writes belongs in an ignored folder. A check or build command whose processes can't all be ended stops it too, an optional check included: end the processes it left running, then run build again.
   - It runs the live tests, which use the real tools that the other tests replace with stubs: `TestDevicesLive` on the iOS simulator `-ios` names (`<device type>,<runtime>`, as `prodcaptain profile devices ios` takes them) and the Android AVD `-avd` names; `TestProbeCodexLive`, with the `codex` on your `PATH` (or `PRODCAPTAIN_CODEX`) and a `prodcaptain` built from the tag; and `TestCodexPermissionProfileLive` and `TestClaudeCredentialReadLive`, which run real turns with the pinned Codex and Claude Code on your sign-ins. A live test that fails, is skipped or didn't run stops the build, so nothing is published.
   - It builds the VSIX, then the binary, with `CGO_ENABLED=0`, `-trimpath` and `-tags release`. `-ldflags -X` sets the version, the commit and the release repository. The release tag embeds `vscode/dist/prodcaptain.vsix` in the binary, so the release's one signature covers the extension too (see [The extension and the skills of a release](#the-extension-and-the-skills-of-a-release)).
   - It writes `dist/vX.Y.Z/`, which holds the binary `prodcaptain`, the tarball `prodcaptain-vX.Y.Z-darwin-arm64.tar.gz` that holds it, and `checksums.txt`. It then signs `checksums.txt` into `checksums.txt.sig`, and asks in the terminal for the key's passphrase, unless the SSH agent holds the key.

   `-key <path>` names a key other than `~/.ssh/prodcaptain_release`.

   Each check and build command gets the terminal while it runs, as in a shell, so one that reads the terminal or changes its settings runs to its end. Ctrl-C stops the command that runs and every process it started, whatever the command does with it, and build refuses, after an optional check too: run it again. Ctrl-Z does the same: it doesn't suspend build. The terminal keeps the settings it had before the command.
3. Run acceptance with the binary you just built, from the checkout (see [Release acceptance](#release-acceptance)):

   ```sh
   dist/vX.Y.Z/prodcaptain acceptance run --wait
   dist/vX.Y.Z/prodcaptain acceptance verify
   ```

   `verify` leaves its report in `dist/vX.Y.Z/acceptance-report.json`: a JSON object whose `binary_sha256` is the sha256 of the binary in the tarball.
4. Push the tag and publish:

   ```sh
   git push origin vX.Y.Z
   go run ./tools/release publish vX.Y.Z
   ```

   It checks the tag's signature, and the signature of `checksums.txt` and the tarball's bytes, against the keys of `release/allowed_signers` as the tag's commit holds them. It refuses while your copy of that file differs from the tag's. It checks that the tag hasn't moved, here or on origin, since the binary was built. It checks that the report names the binary's sha256, and that the repository has no release for the tag. It then creates the private release with the tarball, `checksums.txt`, `checksums.txt.sig` and `acceptance-report.json`.

   GitHub then checks the release from outside your Mac, with the **Verify release** workflow: the tag, the signature, the checksum, the commit the binary was built from and the acceptance report. It checks the latest release again every week. If it fails, tell users not to install that release, and look at what changed. To check any release yourself, run `.github/verify-release.sh <owner/repo> <tag>` from a checkout of `main`.

**A test release** is a tag `vX.Y.Z-test.N`. It is built and signed the same way, and published as a pre-release without an acceptance report. It exists to test updates and rollback. Delete it afterwards with `gh release delete vX.Y.Z-test.N --cleanup-tag`.

When a command refuses, it says what to do next. It writes nothing outside `dist/<tag>/`, except the ignored build folders that the checks and the VSIX build use. Both commands can be run again:

- `build` starts `dist/<tag>/` afresh, which removes an earlier acceptance report, so run acceptance again after it.
- `publish` refuses a tag that already has a release.

### Release acceptance

Acceptance runs the journeys with the exact bytes `build` made, on two projects that aren't ProdCaptain and on a sandbox repository, then checks what those runs left. Its report is what lets `publish` publish those bytes. Both commands refuse a source build: only a binary that `build` made, with its version, commit and release repository, runs acceptance.

**The spec** is `~/.prodcaptain/acceptance.json`, or the file `--spec <file>` names. It names private repositories, so keep it outside every repository: the leak check fails on any file named `acceptance.json` under a folder it scans, whatever it holds (see [Checking your setup](#checking-your-setup)). The spec may not name the release repository: ProdCaptain itself is not an acceptance project.

```json
{
  "targets": [
    {"repo": "you/unit-converter", "identity_terms": ["converter"], "runs": [
      {"journeys": ["J1", "J1b"], "workflow": "onboard-project", "params": {"id": "unit-converter"}},
      {"journeys": ["J3"], "workflow": "develop-issue", "params": {"issue": "12"}},
      {"journeys": ["J4"], "workflow": "review-pr", "params": {"pr": "13"}},
      {"journeys": ["J2"], "workflow": "feature-intake", "params": {"goal": "Convert temperatures"}}
    ]},
    {"repo": "you/j8-accept-1a2b3c4", "runs": [
      {"journeys": ["J7", "J8"], "workflow": "project-inception", "params": {"nothing_built_yet": "confirmed", "id": "j8-accept"}}
    ]},
    {"repo": "you/j8-sandbox", "profile": "j8-sandbox.json", "runs": [
      {"journeys": ["J11"], "workflow": "approve-contracts", "params": {"documents": "docs/architecture.md"}},
      {"journeys": ["J9"], "workflow": "journey-builder"},
      {"journeys": ["J6"], "workflow": "doc-triage"},
      {"journeys": ["J10"], "workflow": "run-skill", "params": {"skill": "research-codebase"}},
      {"journeys": ["J3b"], "workflow": "deliver-milestone", "params": {"milestone": "1"}},
      {"journeys": ["J5"], "workflow": "develop-issue", "params": {"issue": "3"}, "expected_state": "abandoned"}
    ]}
  ]
}
```

- The sample passes the spec check as it is. Put your GitHub account in place of `you`, and your own repositories, issues, pull request and milestone in place of its examples.
- `targets` lists at least two repositories. The release's targets are `unit-converter`, taken through J1b and the delivery journeys; a new private repository `j8-accept-<short sha of the release commit>`, which you create with one commit and no profile before the run, and which J8 takes from scratch; and the sandbox `j8-sandbox`, for the other journeys.
- Each run names the journeys it covers, the workflow, its parameters as `prodcaptain run` takes them, and the state it must end in, `completed` unless `expected_state` says `failed`, `stopped`, `interrupted` or `abandoned`, as for a J5 run you stop or abandon by hand. A `project-inception` run needs `"nothing_built_yet": "confirmed"`, your confirmation that nothing is built yet, and fails without it. `artifacts` lists more files, relative to the run folder, that the run must leave.
- Every journey, J1 to J11, needs a run on some target: `acceptance run` refuses a spec that leaves one out, and `verify` fails a journey whose runs didn't all check out.
- `profile` is a profile to import, for a target whose first run doesn't make its own, as J8 and J1b do. It is in ProdCaptain's format, as `~/.prodcaptain/projects/<id>.json` is, or in Old Factory's. Acceptance imports it with its `worktree` set to the fresh clone. A relative path is read from the spec's folder. Every profile is checked before anything is cloned, and one that fails is refused with the kind `acceptance_refused`, the fault and its fix. So is one that can't be imported later, once its target is cloned, such as a file moved meanwhile.
- `network`, beside `profile`, lists the profile's checks that may use the network, as `prodcaptain profile import --network` takes them: `"network": ["deps"]` works only when the profile has a check named `deps`. Leave it out when no check needs it, or when a profile in ProdCaptain's format already sets `"network": true` on those that do.
- `identity_terms` are words that name the target besides its repository and profile ID. No other target's runs may hold them.

**The agent CLIs.** The runs use a temporary ProdCaptain home, which has none of the CLIs `install-cli` put in yours. Before `acceptance run`, install the pinned ones there, where `<folder>` is the acceptance folder described next:

```sh
PRODCAPTAIN_HOME=<folder>/home dist/vX.Y.Z/prodcaptain install-cli
```

Without them, the runs use the `claude` and `codex` on your `PATH`, and `verify` fails each run whose CLI isn't at the pinned version.

**`acceptance run [--spec <file>] [--home <dir>] [--wait]`** works in a temporary acceptance folder: by default `$TMPDIR/prodcaptain-acceptance-<first 12 characters of the binary's sha256>`, so the same binary always finds it. `--home` names another, but never `~/.prodcaptain`, a folder in it or one holding it, and never a folder in a checkout, such as the release worktree. The folder holds, side by side, the runs' temporary ProdCaptain home, `home/`, never yours; the fresh clones, `clones/`, outside that home, so a run's checks can run in them; and what acceptance has done, `state.json`. For each target, in the spec's order, it:

1. makes a fresh clone, with `gh repo clone`, in `<folder>/clones/<owner>/<name>`;
2. imports the target's profile, when it has one;
3. starts the target's runs one at a time, each once the one before ended as the spec expects.

With `--wait` it waits for each run to end or wait for you. A run that waits for you, fails, or ends in another state than the spec's holds back its target's later runs, and the other targets go on. At the end it lists each run that holds a target back, with why, its next action and the clone to follow it in, and the commands its status allows, all with this binary and under the runs' ProdCaptain home, for example `PRODCAPTAIN_HOME=<folder>/home <release checkout>/dist/vX.Y.Z/prodcaptain answer <run> -- <answer>`, where `<folder>` and `<release checkout>` are absolute paths, so it works from the clone, or `approve <run> --sha256 <manifest sha256>` for a run at the contracts gate. Then run `acceptance run` again: it goes on where it stopped, from `<folder>/state.json`, and never clones a target or starts a run twice. It refuses a folder another binary or another spec started: start again with `--home`.

**`acceptance verify [--spec <file>] [--home <dir>]`** runs in the release checkout, which holds the release commit. It reads the runs, changes nothing in them, and checks each run the spec started and each run that ran within one, as a milestone run's children do (for those, all but the workflow and the expected state):

- **binding:** each spec run was started, by this release (its version and commit), in its target's fresh clone, with one project per target, and it ended in the state the spec expects;
- **pins:** each run's `pins.json` reads, every pinned agent CLI is at the version this release pins (install it in the acceptance home, as above, or put it first on `PATH`), the runs pinned one version of each CLI, and each snapshot file has the sha256 its manifest records;
- **skills_diff:** each run's snapshot holds exactly the workflows, skills and schemas of the release commit;
- **artifacts:** each run left `run.json`, `pins.json`, `state.json`, its snapshot manifest, `events.jsonl` once completed, and the spec's `artifacts`; no file in a run folder is a link;
- **isolation:** no run of one target holds another target's repository, name, profile ID or identity terms, outside the shared snapshot;
- **coverage:** every journey has a run that passed binding.

When every check passes, it writes `acceptance-report.json` beside the binary, in `dist/vX.Y.Z/`. The report names the binary's sha256, its version, the release commit, the CLI versions the runs pinned, each target's runs, and the runs of each journey. When a check fails, it lists each failure under its group and fails with the kind `acceptance_failed`. It also removes any earlier report, so `publish` can't publish bytes whose last check failed. A refusal before any check, such as a source build, a spec it refuses, no acceptance run in the folder, or a checkout without the release commit, fails with `acceptance_refused`.

### Handing off the release

v1.0.1 is the release ProdCaptain builds itself from. With it published, you can do this handoff, the switchover ([#84](https://github.com/lbardelli/prodcaptain/issues/84)). Until you have done its steps, 1 to 5 below, Old Factory builds ProdCaptain. Once you have, ProdCaptain builds itself. Archiving Old Factory is the switchover's last step, step 5, so it isn't archived before then. That handoff is Old Factory's requirement [#129](https://github.com/lbardelli/oldfactory/issues/129), and Release 1's release-readiness issue, [#88](https://github.com/lbardelli/prodcaptain/issues/88), records it (see [Release readiness](#release-readiness)). Only you close that issue, by hand. In order:

1. Install v1.0.1 as [Installing from a release](#installing-from-a-release) says, in place of your source build.
2. Check ProdCaptain's profile. The release steps already need it ([Releasing](#releasing)), so it exists. In the checkout, print it:

   ```sh
   prodcaptain profile show
   ```

   The checks `deps`, `go-test`, `govulncheck` and `vscode-test` must each have `"network": true`: `go-test`'s tests serve on `localhost`, which a check can't reach without it. When one doesn't, add `"network": true` to that check in the profile file that the first line names, `~/.prodcaptain/projects/<id>.json`, as you would edit any check in it (see [Adding a check](#adding-a-check)), and run `prodcaptain profile show` again to see it.

   `go-test` must also run `go test -json ./...` and have `"skips": "go-test-json"`, so that each delivery names the tests it skipped. Without them, its skipped tests show as unknown, and one can hide a failure. When either is missing, change the check's `command` and add the `skips` key in the same file: `profile add-check` doesn't change a check the profile already has.

3. Point the skills at ProdCaptain:

   ```sh
   prodcaptain skills link
   ```

   Old Factory's skills are links into its own checkout, so `skills link` leaves each one untouched and names it, as `left untouched: <path>`. Remove each of those links, such as `rm ~/.claude/skills/develop-gh`, then run `prodcaptain skills link` again, until it leaves none of Old Factory's untouched.
4. In the checkout, at the release commit, run doc triage on ProdCaptain (see [Reconciling documentation](#reconciling-documentation)):

   ```sh
   git switch --detach v1.0.1
   prodcaptain run doc-triage --wait
   ```

   It must open no `docs` issue against this guide. When it opens one, fix the guide through a pull request, then run doc triage again on the fixed `main`.
5. Archive Old Factory. The agent-runner copy it pins, `lbardelli/agent-runner-upstream`, stays as it is:

   ```sh
   gh repo archive lbardelli/oldfactory
   ```

6. Once every acceptance criterion of the release-readiness issue holds, among them Stage 7's one closeout closed ([#87](https://github.com/lbardelli/prodcaptain/issues/87): documentation reconciliation, test audit and phase overview), record your approval of the release on the issue, and close it. No run closes it.

## Known limitations

- ProdCaptain runs only on macOS on Apple silicon.
- Its binary isn't notarized by Apple. A download with `gh` runs as it is; a browser download needs [the quarantine fix](#a-download-from-the-browser).
- Its releases are private: installing and `prodcaptain update` need `gh` signed in to an account that can read `lbardelli/prodcaptain`.
- `prodcaptain update` replaces the binary only. Run `prodcaptain extension install` and `prodcaptain skills link` after each update.
- VS Code doesn't check an extension's signature. Install the extension only with `prodcaptain extension install`, from a binary whose release you checked: the release's signature covers the extension it carries.
- A source build has no release to update from, and carries no extension: `update` and `extension install` refuse it.

This build doesn't yet:

- Run your profile's checks after `run-skill`.
- Resume by itself when a quota resets, except a child of a milestone run (see [Delivering a milestone](#delivering-a-milestone)).
- Qualify Claude Code or Codex for several accounts: until a pinned version is, runs use account 1 only, and never switch.
- Commit a design run's documents, or open a pull request for them: commit them yourself (see [Designing a capability](#designing-a-capability)). A setup run's documents have **Save the contracts** (see [Saving the contracts](#saving-the-contracts)), and the journey builder opens its own pull request, but not when a setup run runs it.

## Commands you don't run yourself

In VS Code, an interactive step asks you in the box, and **Accept** ends it (see [Working with an agent in the box](#working-with-an-agent-in-the-box), [ADR-019](adr/ADR-019-interactive-steps-ask-in-the-box.md)). Only an interactive step that asks in a terminal, as at the command line or after `prodcaptain resume <run> --attach`, runs the agent in its own terminal session (see [The interactive class](#the-interactive-class)). There, ProdCaptain finds out that the step is done through a command the agent runs, not one you run. That command and the others below are run by an agent or by ProdCaptain:

- `prodcaptain step complete` ends the agent's current step. The agent runs it when you and it agree that the step is done.
- `prodcaptain check <id>` runs one of the profile's checks through the run's check service, for an implementing agent (see [The records](#the-records)). It fails with the kind `check_failed` when the check fails, and with `check_refused` when it can't run the check: the request doesn't come from the edit step that is running, the check is unknown, or the sandbox or the VM can't run it.
- `prodcaptain task <id>` and `prodcaptain exec -- <command>` run a task, and a command in the project's VM, the same way, with the same kinds.
- `prodcaptain handoff validate <path> [--run <run>]` checks the handoff an agent wrote, before the agent ends: against the handoff schema of the run's snapshot, or, without `--run`, the one this build ships, exactly as the run checks it after the step (see [the handoff check](#agents-billing-and-the-worktree)). It reads the file and changes nothing. An invalid or missing handoff fails it with the kind `handoff_invalid` and each fault. The prompt gives the agent the exact command, and the agent's permissions allow it.
- `prodcaptain plan check <path> [--brief <brief>]` checks a plan's Production criteria sections, before the designer asks you to accept the plan: each list item must be a `**P<n> (<name>).**` criterion, unique across the plan, a `Not applicable — <requirement>: <reason>` line or `None apply — <reason>`, exactly as the design run and publication check them. With `--brief`, the feature brief the plan is for, it also checks that the plan's `## Check plan` section carries each of the brief's check plan lines word for word (#329). It reads the file and changes nothing. A plan that fails, or no plan at the path, fails it with the kind `plan_invalid`, naming each line, and the fix. The plan step's arguments give the designer the exact command, and its permissions allow it.
- The `prodcaptain internal` commands are started by ProdCaptain, and by the hooks it gives to the agent CLIs. `prodcaptain internal drive <run folder> <state>` is a run's driver; it runs the run only if nothing has changed the run since the command that started it read it. `<state>` names the `state.json` that command read. `prodcaptain internal turn-committed` is Claude Code's Stop hook, and Codex's `notify` command, given on its command line, never in its `config.toml`: it tells ProdCaptain that the agent's turn is saved. `prodcaptain internal statusline-record --report <file>` is Claude Code's status line during an interactive step: it records the step's usage in the run folder, then runs your own status line, if you have one.

Outside an interactive step, `step complete` fails with the kind `control_error` and changes nothing.

The agent reaches its run through a socket in `/tmp/prodcaptain-<your user ID>/`. ProdCaptain creates that folder for you alone. If it finds a link there, a folder of another user, or one that others can open, it refuses to start the step and names the folder. Remove the folder if it is yours, then start the step again.
