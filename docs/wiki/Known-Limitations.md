<img src="images/quality.png" alt="Quality. What was proven, what wasn’t, and what is left before a release." width="880">

# Known Limitations

[Home](Home.md) › Quality

What this build can't do, what hasn't been proven, and what to do about it. It describes v1.0.2-beta.2.

## Not available yet

| Limitation | In practice |
| --- | --- |
| One account per provider | A run pauses at the first usage limit |
| Runs don't resume by themselves after a usage limit | Resume by hand. Only issues inside a milestone run continue alone |
| A design run commits nothing | Commit and merge its documents yourself |
| *Run one skill* doesn't run your checks | Run them yourself before keeping its edits |
| No `--help` for commands | See [Command Reference](Command-Reference.md) |
| Model lists start empty | Name models yourself. See [Roles and Models](Roles-and-Models.md) |

## Built, with limited practical evidence

These work in automated tests, but have had little or no use on real projects:

- **A milestone's usage-limit wait** was qualified with a simulated limit, not a real one.
- **Stopping after three issues set aside in a row** has only been tested automatically.
- **Home's cards for milestones, doc triage and test audit** haven't been part of a recorded trial. The same workflows were tried from the command line.
- **v1.0.2-beta.2 as a whole** is published after its checks and its live tests on real tools and devices pass, but release acceptance, which runs every journey, isn't run for a beta.
- **Large repositories.** The recorded trials used small ones.
- **Independent review with two model families.** The recorded trials all ran with *reduced* independence.

Start small with them, and watch the first run.

## By design

- macOS on Apple silicon only.
- The program isn't notarized by Apple. A download with `gh` runs as it is. One from a browser needs [an extra step](Install-and-Update.md#install-a-release).
- Installing and updating need `gh` signed in to an account that can read `lbardelli/prodcaptain` (any account).
- `prodcaptain update` doesn't update the VS Code extension or the linked skills. Run their commands after it.
- One product issue in one repository at a time. No coordinated merge across repositories.
- One editing run per checkout.
- Approvals and run records are on one Mac. They aren't shared with a team.
- Git submodules aren't supported.
- Pull requests from forks can't be reviewed.
- Nothing is scheduled. Doc triage and audits run when you start them.

## Limits of the safety measures

- Editing agents aren't isolated from your account: [Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md).
- The secret scan recognises common patterns in current files only: [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md).
- Budgets limit repetition, not money: [Budgets](Budgets.md).
- Review can miss defects, above all those that come from a wrong contract: [Independent Review](Independent-Review.md).

## Recommended practice

1. Deliver one issue alone before you deliver a milestone.
2. Keep `auto_merge` off until you trust your checks.
3. Commit design and setup documents the same day.
4. Approve only what you have read.
5. Read assumptions before code.
6. Write small issues with observable criteria.
7. Name models for the reviewer and the challenger.
8. Keep the checks fast and reliable.

## Next

[Troubleshooting](Troubleshooting.md).
