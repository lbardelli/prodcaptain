<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Troubleshooting

[Home](Home.md) › Reference

Find what you see. Most runs already tell you the next action, so look there first: `prodcaptain status <run>`.

## Installing and starting

| You see | Cause and fix |
| --- | --- |
| `command not found: prodcaptain` | `~/.local/bin` isn't on your `PATH`. See [Install and Update](Install-and-Update.md) |
| `unsupported_platform` | ProdCaptain needs a Mac with Apple silicon |
| VS Code can't find ProdCaptain | Run **ProdCaptain: Find the prodcaptain Binary Again**, or set `prodcaptain.path` |
| The extension says `prodcaptain` is too old | Update the program and the extension together. See [Install and Update](Install-and-Update.md) |
| `setup_problem` | Run `prodcaptain doctor` and do the fixes |
| Live updates are off | **Restart Live Updates**. Runs continue either way |
| `update_refused` | On a source build: it can't update itself, so pull and build again. On a release: a signature or checksum was wrong and nothing changed, so tell the maintainer |

## Sign-in and accounts

| You see | Cause and fix |
| --- | --- |
| A variable such as `OPENAI_API_KEY` is refused | It would charge an API account. Unset it. See [Billing and Accounts](Billing-and-Accounts.md) |
| Signed in, but refused | You signed in with an API key instead of the subscription. Sign out, then in |
| `account_refused` | A second account isn't available in this build |
| GitHub says a repository isn't found | `gh` is on another account, or lacks access. Try `gh auth status` |
| Issues aren't placed on the Project | `gh auth refresh -s project`, then resume |

## Starting a run

| You see | Cause and fix |
| --- | --- |
| Uncommitted changes | Commit or stash. If they belong to a setup run, use **Save the contracts**. If to a design, commit them |
| Another run holds the worktree | Finish or abandon the run it names |
| No required check | [Project Checks](Project-Checks.md) |
| **Set up contracts** | The project maps no contract documents. See [Where Contracts Live](Where-Contracts-Live.md) |
| **Review and approve *n* documents** | [Unblock a Run Waiting for Approval](Unblock-a-Run-Waiting-for-Approval.md) |

## During a run

| You see | Cause and fix |
| --- | --- |
| It is `running` for a long time | Agent steps can be slow. `status <run> --follow` shows progress |
| `interrupted` | The Mac restarted, or the process ended. Resume |
| `quota` | [Usage Limits](Usage-Limits.md) |
| `terminal` | `prodcaptain resume <run> --attach`, or **Continue here** in VS Code |
| `approval_stale` | The document changed while you were reading. Resume, and read the new version |
| `out-of-set technology` | [Technology Set and Security Baseline](Technology-Set-and-Security-Baseline.md) |
| The handoff is invalid | **Ask the agent to fix its handoff** |
| A step moved HEAD or changed the branch | Put git back as the message says, then abandon and re-run |
| Changed paths out of scope | The agent edited a path the profile doesn't allow. Revert it, or change the profile, then re-run |

## Checks

| You see | Cause and fix |
| --- | --- |
| Works for you, fails in a run | Usually the sandbox. See [Project Checks](Project-Checks.md) |
| "this check may need `network: true`" | Set it on the check in the profile |
| `check_repair_exhausted` | [Checks and Repairs](Checks-and-Repairs.md) |
| `secret_found` | [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) |
| `secret_scan_staged` | `git reset -q`, then scan again |

## Contracts and journeys

| You see | Cause and fix |
| --- | --- |
| Everything needs approval on a new Mac | Approvals are stored on each Mac. Review the documents and approve them there |
| "contract changed since planning" | The document was edited after the issue was written. Read both, then approve |
| The journey builder stops before asking | The document was edited by hand. See [Change a Journey](Change-a-Journey.md) |
| `context.docs` must be empty | A project either holds contracts or links to another. Not both |

## Publishing

| You see | Cause and fix |
| --- | --- |
| The plan is blocked after an edit | It must be reviewed again. See [Plans and Plan Review](Plans-and-Plan-Review.md) |
| The drafts are refused | Nothing was published. Resume from the drafter with the command shown |
| A brief, summary or manifest already exists | ProdCaptain doesn't replace files it didn't write. Move the file, then resume |
| Issues seem duplicated | Were they from two revisions of the plan? See [Publish the Backlog](Publish-the-Backlog.md) |

## Delivery and review

| You see | Cause and fix |
| --- | --- |
| `not ready:` | [Evidence and Readiness](Evidence-and-Readiness.md) |
| Independence is *reduced* | Name models for the reviewer and the challenger: [Roles and Models](Roles-and-Models.md) |
| A milestone run skips an issue | `status` says why: a label, a Status, a blocking issue, or an open pull request |
| A milestone run stopped overnight | The lid was closed, the Mac lost power, or three issues in a row were set aside |
| **Approve and merge** is refused | It works only for an open pull request a milestone run is waiting on |

## Still stuck?

1. Collect the run's ID, the message, and `prodcaptain version`.
2. Run `prodcaptain doctor`.
3. Open an issue in the ProdCaptain repository. **Remove private content**: don't attach a run's folder.
