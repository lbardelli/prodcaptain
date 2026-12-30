<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Records and JSON Reference

[Home](Home.md) › Reference

For scripts, and for looking inside a run. They describe v1.0.2-beta.1.

## JSON output

`--json` prints one document:

```json
{ "v": 1, "run_id": "…", "result": { } }
```

or

```json
{ "v": 1, "run_id": "…", "error": { "kind": "run_not_found", "message": "…" } }
```

`run_id` is there for commands about a run. Failure exits with status 1, except `secret-scan` and the `onboarding` commands, which have their own codes.

`prodcaptain watch --json` is different. It prints one line for each change until its input closes: `runs_changed`, `run_event` or `config_changed`.

### Examples

```sh
# Runs that need you
prodcaptain runs --json | jq '.result'

# The next step of one run
prodcaptain status <run> --graph --json | jq '.result.next_step'
```

## ProdCaptain's folder

`~/.prodcaptain`, or `PRODCAPTAIN_HOME`:

| Path | Holds |
| --- | --- |
| `projects/<id>.json` | Profiles |
| `config.json` | Settings and the list of accounts. Never a token |
| `runs/<project>/<run>/` | Run records |
| `approvals/<project>/` | Contract approvals. **Back this up** |
| `cli/` | The agent tools |
| `criteria/<project>/<issue>.json` | Acceptance criteria a run couldn't confirm, and the outcomes you recorded. Kept when the run is deleted |
| `checkhome/<project>/` | Caches for checks. Safe to delete |
| `accounts/` | Sign-in folders of accounts 2 and 3 |
| `state/` | Usage limits, and the last check for new versions |

## A run's folder

| File | Holds |
| --- | --- |
| `run.json` | What was started. Written once |
| `snapshot/` | The workflow, skills and schemas it follows |
| `pins.json` | Agents, models, budgets, accounts, and later `changes` |
| `state.json` | Where it is |
| `events.jsonl` | What happened |
| `metrics.json` | Time and tokens per step |
| `driver.log` | Output of the background process |
| `prompt.md` | What the agent was given |
| `handoff.json` | What the agent reported |
| `answers/` | Your answers, and the read-only roles' documents |
| `approvals/contracts.json` | The approval given in this run |
| `checks/<tree>/<id>.json`, `.out` | Each check's result and output |
| `findings.json`, `review-cycle.json` | The review |
| `remediation-<n>.json` | Each round of fixes |
| `reported-problems.json` | Problems a step reported and didn't fix, with their outcomes |
| `runtime.json`, `devices.json` | The VM, services and test devices the run started |
| `readiness.json`, `independence.json` | The verdict |
| `summary.json` | The end result |
| `publish/ledger.json` | Issues created or reused |
| `milestone.json` | Each issue of a milestone run, and why it waited |

Which files exist depends on the workflow. Don't edit them: a run may refuse to continue.

## In the project's checkout

`.prodcaptain/runs/<run>/` holds the files agents exchange with ProdCaptain. Git ignores it.

## Markers on GitHub

Hidden comments let ProdCaptain recognise what it wrote. Leave them in place.

| Marker | On |
| --- | --- |
| `factory-item:` | Issues from a plan |
| `factory-intake:` | An issue from the direct path |
| `factory-doc:` | Issues from doc triage |
| `test-audit-key:` | Issues from the test audit |
| `factory:` | Comments |
| `prodcaptain:handoff` | The generated part of a pull request's body |

## Related

[What a Run Records](What-a-Run-Records.md) · [Command Reference](Command-Reference.md)
