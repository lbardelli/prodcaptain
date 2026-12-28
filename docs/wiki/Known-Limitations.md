<img src="images/quality.png" alt="Quality. What was proven, what wasn’t, and what is left before a release." width="880">

# Known Limitations

[Home](Home.md) › Quality

What this build can't do, what hasn't been proven, and what to do about it. It describes v1.0.0.

## Not available yet

| Limitation | In practice |
| --- | --- |
| One account per provider | A run pauses at the first usage limit |
| Runs don't resume by themselves after a usage limit | Resume by hand. Only issues inside a milestone run continue alone |
| A design run commits nothing | Commit and merge its documents yourself |
| *Run one skill* doesn't run your checks | Run them yourself before keeping its edits |
| No `--help` for commands | See [Command Reference](Command-Reference.md) |
| Model lists start empty | Name models yourself. See [Roles and Models](Roles-and-Models.md) |

## Known faults in v1.0.0

Each has a way around it, and an open issue in the repository.

| What happens | What to do |
| --- | --- |
| *Review pull request* stops because a required check failed for a reason outside the code. You fix the cause and resume, and it stops the same way ([#251](https://github.com/lbardelli/prodcaptain/issues/251)) | `prodcaptain rerun <run>` instead of resuming |
| A run stops after you accept a plan, saying that production criteria have no number, when the plan only lists requirements that *don't apply* ([#260](https://github.com/lbardelli/prodcaptain/issues/260)) | In the plan, write those requirements as one sentence instead of bullets, then resume |
| A design run changes a journey in `journeys.md`, and `journeys.json` keeps the old one. The next *journey builder* run is then blocked ([#248](https://github.com/lbardelli/prodcaptain/issues/248)) | In the design run, don't accept an offer to edit `journeys.json` too: the run stops. Before the next builder run, follow [Change a Journey](Change-a-Journey.md) to keep the edited document |

## Built, with limited practical evidence

These work in automated tests, but have had little or no use on real projects:

- **A milestone's usage-limit wait** was qualified with a simulated limit, not a real one.
- **Stopping after three issues set aside in a row** has only been tested automatically.
- **Home's cards for milestones, doc triage and test audit** haven't been part of a recorded trial. The same workflows were tried from the command line.
- **Large repositories.** The recorded trials used small ones.
- **Independent review with two model families.** The recorded trials all ran with *reduced* independence.

Start small with them, and watch the first run.

## By design

- macOS on Apple silicon only.
- The program isn't notarized by Apple. A download with `gh` runs as it is. One from a browser needs [an extra step](Install-and-Update.md#install-a-release).
- Releases are private. Installing and updating need `gh` signed in to an account that can read the repository.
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
