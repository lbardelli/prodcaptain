---
id: ADR-019
title: Interactive steps ask in the extension's box, and in a terminal only from the command line
status: proposed
proposed_on: 2026-12-24
accepted_on: null
accepted_commit: null
deciders: operator
issue: 188
evidence: null
supersedes: null
---

# ADR-019: Interactive steps ask in the extension's box, and in a terminal only from the command line

## Status

**Proposed** on 2026-12-24, with issue #188. It is accepted when the operator approves the PR that adds it, once the trial below has run. It replaces one part of [ADR-009](ADR-009-interactive-steps-attach.md): a terminal is no longer the only way to run an interactive step. The rest of ADR-009, `resume --attach` included, stays as it is.

## Context

- **Two places to answer.** In one onboarding run in VS Code, the journeys questions showed in the extension's box (`form.ask`), and the assessment, security, brief, contract drafts and hand-off questions showed in a terminal. The operator had to move between the two, and the box is much easier to use.
- **The interactive steps already ask structured questions.** In 7 terminal steps from two runs, every exchange went through Claude's `AskUserQuestion` tool: 45 questions in 17 stops, each with 2 to 4 options, some with several choices, a few answered in the operator's own words (#188, research findings).
- **A new session per question is too costly here.** These steps hold 76k to 243k tokens of reading and reasoning, which a new session would rebuild at each stop. The journey builder keeps its new session per question: its whole state fits in one file.
- **Claude can pause a session at a question.** A `PreToolUse` hook that answers `defer` ends a `claude -p` turn with `stop_reason: "tool_deferred"` and the call in `deferred_tool_use`. `claude -p --resume <session>` fires the same call again, and the hook then answers `allow` with the answers. With `-p`, the question tool is offered only to a run with a permission host. In an interactive terminal, the hook's `defer` is ignored and the question shows as usual.
- **Codex has no such pause in `codex exec`.** Its question request exists only in the experimental app server. `codex exec resume` exists.
- **J5.3** forbids going back to an interrupted conversation. A pause at a question is a completed turn, not an interruption.

## Decision

- **Where a run asks.** Each run records where it asks, in `<run>/asking.json`: `box` or `terminal`. The command that last started its driver decides it:
  - the extension sets `PRODCAPTAIN_ASK=box` on every command it runs, so a run it starts, resumes or re-runs asks in the box;
  - any other caller, a person at the command line or a script, asks in a terminal, as before;
  - `prodcaptain resume <run> --attach` sets `terminal`;
  - `approve` and `answer` don't change it.
- **The box.** In a run that asks in the box, the driver runs an interactive step itself, headless, and never parks it as `terminal`:
  - **Claude** runs with `-p`, the step's permission mode passed on every turn, the `PreToolUse` hook `prodcaptain internal ask-hook pre <run-dir> <step>` on `AskUserQuestion`, and the permission host `prodcaptain internal permission-host` as its MCP server and `--permission-prompt-tool`. The host denies every permission prompt: the step's permissions don't grow, and no permission question is answered for the operator.
  - **Codex** is told, at the start of its prompt, to end its turn with its questions as JSON between `<prodcaptain-questions>` and `</prodcaptain-questions>`, and to ask nothing else.
  - **A question.** The turn ends with up to 4 questions, each with a header, options with descriptions, and single or multiple choice. The driver records them in the step's record, `<run>/questions/<step>.json`, and parks the run as `form`, with the questions as the park's data, kind `step`. The box shows the step, each question with its context, a table or a long text readably, the options, and a place for a free answer.
  - **A turn with no question** proposes to finish: its last message is the summary. The run parks as `form` again, with the summary. The operator accepts it, or asks for a change. Only an accept ends the step, and it starts no agent.
  - **The reply.** `prodcaptain answer <run> '{"action": "answer"|"accept"|"change", …}'` records it in the step's record, then starts the driver. A reply may carry `revised`, a new answer to an earlier question of the step, which goes to the agent with it; an accept can't, since no agent would get it.
  - **The next turn** continues the same session: Claude with `--resume` and no prompt, the hook answering the same call with the answers; Codex with `exec resume` and the answers as its prompt. A change, and every Codex reply, goes as the next prompt.
  - **A lost session.** A turn that fails or is stopped keeps no session. The next turn starts a new session with the step's prompt and every answer so far, so no answered question is asked again, and with a change the operator asked for that no turn finished. The same holds when the CLI or the account changes.
  - **Going back.** A resume that moves the run back, as `--from`, `--fix-handoff` or a contracts gate that opens again, closes every step record not yet done: a step the run reaches again starts over, in a new session from its prompt.
  - **An accept** completes the step with no agent however the step is taken up next: in the box, by a driver that asks in a terminal, or by `resume --attach`.
  - **While the agent works,** the driver keeps a one-line description of what it is doing in `<run>/questions/activity.json`, and the Run screen shows it.
- **The terminal.** In a run that asks in a terminal, an interactive step parks as `terminal` and `resume --attach` runs it, as ADR-009 has it. The attach's agent is told the answers the step already has, and any question still waiting in the box, and its Claude session has the `PostToolUse` hook `prodcaptain internal ask-hook post <run-dir> <step>`, which records each answer given there in the same record.
- **Moving between the two.** A step that waits in the box can go on in a terminal with `resume --attach`, and a step a terminal left can go on in the box with the extension's **Continue**, from the same step, with the answers given so far. The terminal starts its own session, told the pending question; it doesn't resume the box's paused session.
- **No approval.** An answer, an accept and a change are input. The contracts gate stays the only approval.

## Consequences

- In VS Code, no interactive step opens a terminal. `resume --json` from the extension never answers with a terminal spec; `account login` still does.
- At the command line nothing changes: an interactive step parks as `terminal`, and `resume --attach` runs it.
- A question waits in the run folder, with no process running. Closing the panel or VS Code loses nothing.
- A Claude step that asks in the box runs headless, as the step's edit permission mode allows, with a host that denies every other permission prompt. The agent is told the action was denied, and may go on without it or ask the operator, in the box, to run it themselves.
- The step's record keeps each answer with where it was given, `box` or `terminal`, and when.

## To settle with a short trial

Nothing below was run with a live agent before this ADR was proposed. Try `assess` and `plan` on a test project before it is accepted:

- the pause and resume with the pinned Claude, more than once in one step, and the exact answer a `defer` hook gives;
- the time from **Answer** to the next question, and the tokens each resume adds at 80k and at 240k of context, also after more than an hour;
- the smallest set of permissions these steps need without a terminal;
- moving a step from the box to a terminal and back with a question pending;
- the Codex route on one step.

## Approval record

- Proposed: 2026-12-24, with issue #188, at the operator's direction to change the contracts in its pull request.
- Accepted: pending the trial above, then the operator's approval of the PR.
