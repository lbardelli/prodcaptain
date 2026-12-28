<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Skills Reference

[Home](Home.md) › Reference

A skill is a set of written instructions for one kind of work. Workflows use them for you. Use this list with **Run one skill**, or to understand what a step is doing.

## Useful on their own

| Skill | Use it to | Class |
| --- | --- | --- |
| `research-codebase` | Understand how something works today | `read-only`, `edit` or `interactive` |
| `code-review` | Get a review without changing anything | `read-only` |
| `challenge-cr` | Judge a list of review comments | `read-only` |
| `implementation-plan` | Write a plan with an agent | `interactive` |
| `implementation-plan-review` | Review a plan independently | `read-only` |
| `solution-architecture` | Compare options for a design | `interactive` |
| `project-shape` | Get advice on how to organise repositories | `edit` |

## Used inside workflows

| Skill | Workflow |
| --- | --- |
| `project-intake` | New project, Onboard existing project: the brief |
| `onboard-project` | Onboard existing project: the assessment and hand-off |
| `security-baseline` | New project, Onboard existing project |
| `user-journeys` | Map user journeys |
| `feature-intake` | Plan a new feature: the brief |
| `contract-doc-update` | Setup and design: the contract text |
| `plan-to-issues` | Turn a plan into issues |
| `develop-gh` | Develop an issue |
| `implement-cr` | The review cycle: fixes |
| `milestone-report` | Deliver milestone: the report at the start |
| `milestone-contracts` | Deliver milestone: the round that approves the contract changes, before the first issue |
| `project-status-doc-triage` | Doc triage |
| `audit-tests` | Audit tests |

Prefer the workflow over the bare skill for these. The workflow adds the checks, approval and records.

## Run one

```sh
prodcaptain run run-skill skill=<name> args="<what you want>"
```

| Class | The agent | Result |
| --- | --- | --- |
| `edit` (default) | Works alone and may edit files | Uncommitted edits. Your checks aren't run |
| `read-only` | Reads only | A document in the run's folder |
| `interactive` | Talks with you | Depends on the skill |

- Only some skills are interactive. Others are refused in that class, with the classes to use.
- For `read-only`, `schema` is the kind of answer, such as `findings`, and `answer` is its file name. Both are optional for a general answer.
- In `edit` and `read-only` the agent can't ask you. Say everything in `args`.

## Related

[Maintenance Workflows](Maintenance-Workflows.md) · [Engineering Roles](Engineering-Roles.md)
