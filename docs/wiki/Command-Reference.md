<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Command Reference

[Home](Home.md) › Reference

Every command, grouped by what you want to do. Run them in the project's checkout unless noted. Add `--json` for output a script can read: see [Records and JSON Reference](Records-and-JSON-Reference.md).

There is no `--help`. `prodcaptain` alone prints the list of commands and exits with an error.

## Set up

| Command | Does |
| --- | --- |
| `prodcaptain version` | Prints the version |
| `prodcaptain doctor` | Checks the setup. See [Doctor Reference](Doctor-Reference.md) |
| `prodcaptain install-cli [claude\|codex] [--prune]` | Installs the tested agent tools. `--prune` removes versions no longer needed |
| `prodcaptain skills link [--from <checkout>]` | Makes the skills available in your own agent sessions |
| `prodcaptain extension install` | Installs the VS Code extension a release carries. **Release builds only** |
| `prodcaptain update [<tag>]` | Installs a verified release. **Release builds only** |

## Accounts

| Command | Does |
| --- | --- |
| `prodcaptain account status [<provider> [<n>]]` | Shows who is signed in |
| `prodcaptain account login <provider> <n>` | Runs the tool's own sign-in |
| `prodcaptain account add <provider> [--label <label>] [--billing subscription\|api]` | Adds an account. **Refused in this build** |
| `prodcaptain account remove <provider> <n>` | Removes account 2 or 3 from the list. Leaves its folder |
| `prodcaptain account order <provider> <n> [<n>...]` | Sets the order of use |

`<provider>` is `claude` or `codex`.

## Profiles and settings

| Command | Does |
| --- | --- |
| `prodcaptain profile import <file> [--network <id,...>]` | Converts a profile in the earlier profile format |
| `prodcaptain profile show [<id>]` | Shows the profile, with the roles and budgets that apply |
| `prodcaptain profile add-check <id> [<profile>] --command=<command> [--timeout=<seconds>] [--optional] [--network] [--skips=go-test-json] [--runtime] [--setup=<task,...>] [--artifacts=<path,...>] [--devices=<ios,android>] [--for=<run>]` | Adds a check. See [Project Checks](Project-Checks.md) |
| `prodcaptain profile add-task <id> [<profile>] --command=<command> [--timeout=<seconds>] [--runtime] [--service] [--ports=<port,...>]` | Adds a task, such as a database reset, that checks can run first |
| `prodcaptain profile runtime lima\|none [<profile>] [--network] [--cpus=<n>] [--memory=<GiB>] [--disk=<GiB>]` | Gives the project its own Linux VM with Docker Engine, or removes it |
| `prodcaptain profile devices ios [<profile>] --device-type=<id> --runtime=<id>` | Names the iOS Simulator for mobile checks |
| `prodcaptain profile devices android [<profile>] --avd=<name>` | Names the Android emulator for mobile checks |
| `prodcaptain profile devices ios\|android none [<profile>]` | Removes a test device |
| `prodcaptain profile set <key> [--profile=<id>] [--] <value>` | Sets a role field or budget for one project. An empty value removes it |
| `prodcaptain config get [<key>]` | Shows your settings, or one of them |
| `prodcaptain config set <key> [--] <value>` | Changes one. An empty value removes it |

## See what is going on

| Command | Does |
| --- | --- |
| `prodcaptain home [--readiness]` | The project, its progress and the workflows it can start |
| `prodcaptain contracts [--for=<run>]` | Contract documents and their approval state |
| `prodcaptain pick issues\|prs\|milestones` | The open ones on GitHub |
| `prodcaptain runs [--status <status>[,<status>...]]` | All runs, newest first |
| `prodcaptain status <run> [--follow] [--graph]` | One run, with its next action |

## Start a workflow

```sh
prodcaptain run <workflow> [<name>=<value>...] [--wait] [--foreground]
```

`--wait` returns when the run waits or ends. `--foreground` keeps it in your terminal, and Ctrl-C stops it.

| Workflow | Parameters |
| --- | --- |
| `project-inception` | `nothing_built_yet=confirmed`, `id` |
| `onboard-project` | `id` |
| `journey-builder` | none |
| `feature-intake` | one of `goal`, `goal-file`, `issue`; `path` = `auto`, `architecture`, `standard_design`, `direct`, `stop` |
| `plan-to-issues` | `plan`, `review`, `approved_manifest` |
| `develop-issue` | `issue` |
| `deliver-milestone` | `milestone` (number or full title), `auto_merge` = `true` or `false` |
| `review-pr` | `pr` |
| `doc-triage` | none |
| `audit-tests` | `reports`, `label` |
| `run-skill` | `skill`, `args` or `args-file`, `inputs`, `class` = `edit`, `read-only`, `interactive`; for read-only also `schema`, `answer` |
| `approve-contracts` | none, or one of `documents=<path>,…`, `for=<run>`, `pr=<n>` |
| `save-contracts` | `run=<run>` |

Any long value can come from a file: `<name>-file=<path>`.

## Act on a run

| Command | Does |
| --- | --- |
| `prodcaptain approve <run> --sha256 <sha256>` | Approves the contracts gate |
| `prodcaptain answer <run> [--] '<json>'` | Answers a question. See [Answer a Run's Questions](Answer-a-Runs-Questions.md) |
| `prodcaptain criteria <run> <n> confirmed\|not-met [--note=<text>]` | Records the outcome of a criterion the run couldn't confirm. See [Develop an Issue](Develop-an-Issue.md#criteria-the-run-couldnt-confirm) |
| `prodcaptain stop <run>` | Stops it. Can be resumed |
| `prodcaptain resume <run>` | Continues it |
| `prodcaptain resume <run> --attach` | Opens an agent conversation in this terminal |
| `prodcaptain resume <run> --fix-handoff` | Sends an invalid handoff back to the agent |
| `prodcaptain resume <run> --from <node>` | Repeats a read-only step |
| `prodcaptain resume <run> --role <role> [--provider <provider>] [--model <model>]` | Changes the agent from here on |
| `prodcaptain resume <run> --account <n>` | Changes the account from here on |
| `prodcaptain rerun <run>` | Starts a new run with the same input |
| `prodcaptain abandon <run>` | Closes it for good. **Can't be undone** |
| `prodcaptain delete <run>` | Removes its record. **Can't be undone** |

`approve`, `answer`, `resume` and `rerun` also take `--wait` and `--foreground`.

## Checks and audits

| Command | Does |
| --- | --- |
| `prodcaptain secret-scan` | Scans the checkout. Exit codes are in [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) |
| `prodcaptain secret-scan allow <path>:<line>` | Accepts one line as a false positive, in `.secret-scan-allow`. Commit that file |
| `prodcaptain secret-scan review <run> <path>:<line> threat\|false-positive` | Decides one finding a run stopped on. Then `prodcaptain resume <run>` scans again |
| `prodcaptain audit-tests time [--timeout <s>] <out.json> <id>=<command>...` | Writes a timing report |
| `prodcaptain audit-tests rank`, `merge`, `render`, `publish` | The steps of the audit, one by one |

## Commands you don't run

Agents, skills and the extension use these: `step complete`, `check`, `task`, `exec`, `device`, `handoff validate`, `plan check`, `guard greenfield`, `onboarding verify-approval`, `onboarding check-citations`, `watch`, `text-file`, `dismiss newer-release`, and everything under `internal`.

`acceptance` and `doctor --leak-check` are for maintaining ProdCaptain itself. They are described in the repository, not here.

## Related

[VS Code and the Command Line](VS-Code-and-the-Command-Line.md) · [Run Status and Error Reference](Run-Status-and-Error-Reference.md) · [Profile and Settings Reference](Profile-and-Settings-Reference.md)
