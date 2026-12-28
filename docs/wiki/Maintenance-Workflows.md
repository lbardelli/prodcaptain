<img src="images/workflows.png" alt="Workflows. Every workflow, when to use it, and when not to." width="880">

# Maintenance Workflows

[Home](Home.md) › Workflows

Three workflows for looking after a project between features. None of them runs on a schedule. They run when you start them.

## Doc triage

`doc-triage` · more in [Keep Docs and Tests Healthy](Keep-Docs-and-Tests-Healthy.md)

| | |
| --- | --- |
| **Solves** | Documents drift from the code, and agents believe documents |
| **Use it when** | After a milestone, before a release, or when a document misled someone |
| **Don't use it when** | You know which sentence is wrong. Fix it |
| **You need** | `gh` signed in, and `github.docs_label` in the profile |
| **What it does** | Compares code, documents and issues, and opens one issue for each stale document or contradiction, with evidence |
| **It needs you** | No |
| **You get** | Issues with your documentation label. Code that contradicts an approved journey becomes a bug, not a documentation issue |
| **Risks and limits** | At most 20 issues per run by default. It can miss things. It changes no document |
| **Next** | Deliver the issues, or fix them by hand |

## Audit tests

`audit-tests` · more in [Keep Docs and Tests Healthy](Keep-Docs-and-Tests-Healthy.md)

| | |
| --- | --- |
| **Solves** | A slow test suite makes every run slower, and nobody knows which test to blame |
| **Use it when** | Checks take long, and you have timing reports |
| **Don't use it when** | You want to know whether coverage is good enough. It looks at cost, not completeness |
| **You need** | Timing reports: `reports=<file or folder>` |
| **What it does** | Ranks the slowest tests, has an agent review up to five, and opens an issue for each change worth making |
| **It needs you** | No |
| **You get** | A report, and issues that say what to change, what to preserve and how to verify it |
| **Risks and limits** | Trends need at least four comparable reports. Only tests of a second or more count as slow |
| **Next** | Deliver the issues |

## Run one skill

`run-skill` · the list is in [Skills Reference](Skills-Reference.md)

| | |
| --- | --- |
| **Solves** | You want one bounded piece of work with the project's context, not a whole process |
| **Use it when** | You have a question about the code, or need a second opinion |
| **Don't use it when** | The result should be a pull request. This workflow doesn't commit, run your checks or review |
| **You need** | A profile, and a skill. `skill=<name> args="…"` |
| **What it does** | Runs the skill in one of three classes: `edit`, `read-only` or `interactive` |
| **It needs you** | In the interactive class, to talk with the agent. In the others the agent can't ask, so put everything in `args` |
| **You get** | An answer, or uncommitted edits in the checkout |
| **Risks and limits** | `edit` is the default, and its edits are **unreviewed**. Read `git diff` before you keep them |
| **Next** | Commit or discard the edits yourself |

## Next

[Choose a Workflow](Choose-a-Workflow.md), or [Plan a New Feature](Plan-a-New-Feature.md) to turn a finding into work.
