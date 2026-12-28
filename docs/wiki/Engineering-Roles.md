<img src="images/agents.png" alt="Agents. Who writes, who reviews, and why they are never the same session." width="880">

# Engineering Roles

[Home](Home.md) › Agents

A role is a job with limits. It decides what an agent may do, and which model does it. ProdCaptain uses six.

| Role | Job | May edit files | Default |
| --- | --- | --- | --- |
| **Designer** | Researches, writes design documents, contracts and plans with you | Yes. In the journey builder, no | Claude Code |
| **Implementer** | Writes code and tests for one issue, repairs failed checks, fixes accepted findings | Yes | Claude Code |
| **Drafter** | Drafts briefs and issues, reports on milestones, triages documents | No | Claude Code |
| **Reviewer** | Reviews changes and plans | No | **Codex** |
| **Challenger** | Decides whether each review finding should be accepted | No | Claude Code |
| **Verifier** | Checks that each accepted finding was really fixed | No | Claude Code |

## Why split the work

One agent doing everything reviews its own reasoning. It already believes its assumptions. Splitting the work gives three protections:

- **A fresh look.** Each reviewing role starts a new session. It gets the change, the documents and the check results, not the conversation that produced the change.
- **Narrow permission.** A role that only judges can't also change what it judges.
- **A different model, if you choose.** Two model families are less likely to share a blind spot. See [Independent Review](Independent-Review.md).

## Read-only and editing roles

**Read-only roles** get tools for reading only. Each answers with one document, which ProdCaptain checks and saves. If a session changed the checkout anyway, the step fails with `permission_violation` and its answer is thrown away.

**Editing roles** work in the project's checkout and leave their changes uncommitted.

## Why an agent never commits or pushes

Agents don't commit, push, open pull requests or create issues. ProdCaptain does, in its own steps.

- **Order.** Checks and the secret scan happen before the commit, not after a push.
- **Exactly once.** ProdCaptain can look for its own earlier commit or issue. An agent restarted after a crash can't reliably do that.
- **Traceable.** Each write belongs to a step of a run.

ProdCaptain also verifies it. If git's history or branch moved while an editing agent worked, the step fails, even when it moved back.

> [!NOTE]
> An editing agent on your Mac runs as you. Removing GitHub tokens from its environment and checking git afterwards aren't the same as a locked room. [Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md) says precisely what is and isn't blocked.

## New sessions, same documents

A new session doesn't remember earlier ones, and that is intended. What must survive is in the documents, the issue and the run's records. If an agent needed to "remember" something that isn't there, the document is incomplete.

The exception is a repair. When a check fails, the implementer's own session continues, because it knows what it just did.

## Choose the agent for a role

See [Roles and Models](Roles-and-Models.md).

## Next

[Independent Review](Independent-Review.md).
