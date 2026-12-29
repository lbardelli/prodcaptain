<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Run Status and Error Reference

[Home](Home.md) › Reference

Look up a status, a failure reason or an error kind. For what to do in general, see [Recover a Run](Recover-a-Run.md).

## Statuses

| Status | Meaning | Allowed actions |
| --- | --- | --- |
| `running` | Working | stop |
| `approval` | Waits at the contracts gate | approve, resume, stop, abandon |
| `form` | Waits for an answer | answer, resume, stop, abandon |
| `terminal` | Waits for a conversation in a terminal | resume, stop, abandon |
| `blocked` | A condition isn't met | resume, stop, abandon, and at an invalid handoff also resume with `--fix-handoff` |
| `quota` | A usage limit | resume, stop, abandon |
| `interrupted` | Its process ended unexpectedly | resume, stop, abandon |
| `stopped` | You stopped it | resume, rerun, abandon |
| `failed` | A step failed | resume, rerun, abandon |
| `completed` | Finished | rerun, delete |
| `abandoned` | Closed | rerun, delete |

Each works as a filter: `prodcaptain runs --status blocked,failed`.

## Why a run failed

| Reason | Meaning | See |
| --- | --- | --- |
| `check_repair_exhausted` | A required check still fails after the repairs | [Checks and Repairs](Checks-and-Repairs.md) |
| `secret_scan_findings` | The secret scan found possible secrets: the run is blocked for your review | [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) |
| `remediation_budget_exhausted` | Accepted findings are still open | [Independent Review](Independent-Review.md) |
| `research_budget_exhausted` | Open questions still block the design | [Plan a New Feature](Plan-a-New-Feature.md) |
| `plan_review_budget_exhausted` | The plan still has Blockers | [Plans and Plan Review](Plans-and-Plan-Review.md) |
| `journey_turn_budget_exhausted` | 200 questions were asked | [Use the Journey Builder](Use-the-Journey-Builder.md) |
| `milestone_issues_exhausted` | The most issues for one run were delivered, and some remain | [Deliver a Milestone](Deliver-a-Milestone.md) |
| `quota_retries_exhausted` | The limit outlasted the waits | [Usage Limits](Usage-Limits.md) |
| `permission_violation` | A read-only agent changed something, or had a tool that could | [Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md) |
| `not ready:` … | A readiness condition isn't met | [Evidence and Readiness](Evidence-and-Readiness.md) |

## Error kinds

A refused command prints its kind in parentheses. With `--json` it is `error.kind`.

**The run doesn't allow that now**

| Kind | Meaning |
| --- | --- |
| `run_active` | The run is still running, or not closed yet |
| `run_completed` | It has finished |
| `run_closed` | It was abandoned |
| `run_not_found` | No such run |
| `not_waiting` | It isn't waiting at a gate or question |
| `approval_stale` | A document or the commit changed after the gate opened. Read the new version |

**Your input or setup**

| Kind | Meaning |
| --- | --- |
| `invalid_input` | A wrong value or combination. The message says which |
| `setup_problem` | A prerequisite or a doctor check fails |
| `unsupported_platform` | Not a Mac with Apple silicon |
| `profile_exists`, `profile_not_found` | Self-explanatory |
| `account_refused` | An account can't be added or removed, with the reason |
| `login_failed` | The sign-in was cancelled or refused |
| `github_error` | GitHub or `gh` refused. The message holds its answer |

**Installing**

| Kind | Meaning |
| --- | --- |
| `install_refused` | An agent tool didn't pass its checks. Nothing was installed |
| `update_refused` | A release didn't pass its checks, or this is a source build |
| `extension_refused` | A source build, `code` isn't on your `PATH`, or `code` failed |
| `skills_link_refused` | The skills couldn't be linked |

**Checks and scans**

| Kind | Meaning |
| --- | --- |
| `check_failed` | The check ran and failed |
| `check_refused` | The check couldn't be run |
| `secret_found` | A possible secret |
| `secret_allow_refused` | That line can't be accepted, or an agent step asked |
| `secret_scan_error` | The scan failed. Not a pass |
| `secret_scan_staged` | Files are staged |
| `test_audit_error` | A step of the test audit was refused |

**From agents, skills and maintenance**

`handoff_invalid`, `plan_invalid`, `control_error`, `greenfield_refused`, `approval_not_verified`, `citations_found`, `onboarding_check_error`, `leak_found`, `leak_check_error`, `leak_check_not_run`, `acceptance_failed`, `acceptance_refused`.

`internal` is a defect in ProdCaptain. Report it with the message and the run's ID, without private content.

## Related

[Troubleshooting](Troubleshooting.md) · [Recover a Run](Recover-a-Run.md) · [Command Reference](Command-Reference.md)
