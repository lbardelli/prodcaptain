<img src="images/get-started.png" alt="Get started. Install it, sign in, and make a first run that changes nothing." width="880">

# VS Code and the Command Line

[Home](Home.md) › Get started

The two are equal. The extension runs `prodcaptain` commands and shows their results, so you can start a run in one and continue it in the other.

**Use VS Code** when a workflow asks you questions or shows documents to approve. Diffs, suggestions and the journey graph are easier to read there.

**Use the command line** for scripts, for long unattended runs, or when you already know the command.

## The screens

| Screen | What you do there |
| --- | --- |
| **Sidebar** | See runs grouped by status, and act on one or several |
| **Home** | See what waits for you, what is in progress, and start something |
| **Start a run** (also **Workflows**) | Choose a workflow, fill in its values, check **Ready to start** |
| **Run** | Follow one run, answer it, approve, stop or resume it |
| **Journeys** | Read each journey as a drawing, and approve the journeys document |
| **Contracts** | See every contract document with its approval state, and approve |
| **Settings** | Accounts, roles, model lists and budgets |

The status bar shows **ProdCaptain: *n* waiting for you**. Amber always means it is your turn. Blue means ProdCaptain is working.

Each run screen has a bar at the top with one sentence and at most one blue button. That button is the next action. If there is no button, nothing is needed from you.

## Common actions in both

| Action | VS Code | Command line |
| --- | --- | --- |
| Start a workflow | **Start a run** | `prodcaptain run <workflow> <name>=<value>` |
| See all runs | Sidebar | `prodcaptain runs` |
| See one run | Click it | `prodcaptain status <run>` |
| Follow a run live | Open its screen | `prodcaptain status <run> --follow` |
| Approve contract documents | **Approve this version** | `prodcaptain approve <run> --sha256 <sha256>` |
| Answer a question | **Answer** | `prodcaptain answer <run> '<json>'` |
| Stop, resume, abandon | Buttons on the run | `prodcaptain stop`, `resume`, `abandon <run>` |
| Change a setting | **Settings**, then **Save** | `prodcaptain config set <key> <value>` |

`prodcaptain status <run>` always prints the exact next command, so you rarely need to remember one.

> [!NOTE]
> There is no `--help` option in this build. Running `prodcaptain` with no command prints the list, and [Command Reference](Command-Reference.md) explains it.

## One difference: working with an agent

Some steps are conversations. In VS Code the agent's questions appear on the run's screen. At the command line, the run waits until you open the conversation in a terminal with `prodcaptain resume <run> --attach`. You can move between the two. See [Answer a Run's Questions](Answer-a-Runs-Questions.md).

## If the extension can't find ProdCaptain

It looks at the `prodcaptain.path` setting, then your `PATH`, then `~/.local/bin/prodcaptain`. After building or moving the binary, run **ProdCaptain: Find the prodcaptain Binary Again** from the command palette.

## Next

[Your First Run](Your-First-Run.md).
