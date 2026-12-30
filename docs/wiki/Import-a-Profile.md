<img src="images/get-started.png" alt="Get started. Install it, sign in, and make a first run that changes nothing." width="880">

# Import a Profile

[Home](Home.md) › Get started

A profile tells ProdCaptain about one project. New projects and onboarded projects get theirs from the setup workflow. Import one only if the project already has a profile in the earlier profile format, under `~/.factory/projects/`.

## Do it

In VS Code, open the project. When an earlier profile names that folder, Home offers **Import the earlier profile**.

At the command line:

```sh
prodcaptain profile import ~/.factory/projects/<id>.json
```

If a check needs the network, for example to download dependencies, name it:

```sh
prodcaptain profile import ~/.factory/projects/<id>.json --network deps
```

Checks run without a network unless you say so here. Separate several IDs with commas.

## Then check three things

1. **Required checks.** `prodcaptain profile show` lists them. With none, no issue can be delivered. The import doesn't warn you. Add one as in [Project Checks](Project-Checks.md).
2. **The implementer.** The old `agent_runner_profile` setting is dropped. If it chose an agent other than Claude Code, set `roles.implementer` and `roles.designer` yourself. See [Roles and Models](Roles-and-Models.md).
3. **The folder.** The profile's `worktree` must be the checkout you will work in. If yours is elsewhere, copy the old file, correct `worktree` in the copy, and import the copy.

## What changes in the file

| Old key | New key |
| --- | --- |
| `agent_runner_profile` | Dropped |
| `remediation_budget` | `budgets.remediation` |
| `milestone_runner.quota_retries` | `budgets.quota_retries` |

## If it is refused

| Reason | Fix |
| --- | --- |
| An unknown key, a bad value or a budget over its limit | The error names the field. Correct it in the source file |
| The profile already exists | ProdCaptain never replaces one. Delete `~/.prodcaptain/projects/<id>.json` first |
| Another profile names the same folder | Keep one. A checkout has one profile |

> [!WARNING]
> Deleting a profile removes that project's settings, including checks you added by hand. Copy the file somewhere first.

Only the profile is converted. Finish old runs with the old tool.

## Next

[What Contracts Are](What-Contracts-Are.md), to see which documents your profile maps, then [Approve Contracts](Approve-Contracts.md).
