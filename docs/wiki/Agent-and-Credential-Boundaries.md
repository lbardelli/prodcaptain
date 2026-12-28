<img src="images/security.png" alt="Security. What ProdCaptain protects, and what it leaves to you." width="880">

# Agent and Credential Boundaries

[Home](Home.md) › Security

This page says exactly what an agent can reach. The short version: read-only agents are closely limited, and editing agents much less.

## Credentials

ProdCaptain doesn't read, copy or store your tokens. GitHub's `gh`, Claude Code and Codex each keep their own sign-in, and ProdCaptain runs those tools.

Before starting any agent, it removes from the agent's environment:

- `GH_TOKEN` and `GITHUB_TOKEN`;
- variables that would charge an API account, unless the project allows it;
- settings inherited from another agent session.

## By kind of role

| | Read-only roles | Editing roles |
| --- | --- | --- |
| **Which** | Reviewer, challenger, verifier, drafter, and the designer in the journey builder | Implementer, and the designer elsewhere |
| **Tools** | Read and search only. Claude Code gets three reading tools. Codex reads through its shell, under a profile that allows no writing and no network | Editing, and what the agent tool allows |
| **Reading credential files** | Denied for the known paths | **Not denied by ProdCaptain** |
| **Writing** | None | Claude Code accepts edits automatically. Codex runs in its own `workspace-write` sandbox, which limits **writing**, not reading |
| **Your own Claude Code settings** | Your user settings load, with ProdCaptain's denials on top | Apply as in your own sessions, including permissions you have granted |
| **Asking for permission** | Never | In an unattended step nobody is there to grant it. In a terminal conversation, you are |
| **If it breaks the rule** | The step fails and the answer is discarded | Git changes and files outside the scope are detected afterwards, and the step fails |

> [!CAUTION]
> **An editing agent runs under your macOS account.** It is told not to use git or GitHub to write, and ProdCaptain checks git afterwards. Those are an instruction and a detection, not a wall. If you have allowed broad commands in your own Claude Code settings, editing agents have them too. Review that list.

The credential paths denied to read-only roles are known locations, such as `~/.ssh`, `~/.config/gh`, `~/.netrc` and the agents' own sign-in folders. A key you keep somewhere unusual isn't on the list.

## Files an agent may change

An editing step fails if it changed anything:

- outside the profile's `allowed_paths`, when set;
- inside `deny_paths`;
- in `.env*`, `*.pem`, `*.key`, `.prodcaptain/` or `.factory/`, always.

Use `deny_paths` for things that should never change in an ordinary delivery, such as deployment settings. This is checked after the edit and before the commit.

## Git state

Before an editing step, ProdCaptain notes the branch, the commit and the staging area. Afterwards it compares. A commit, a branch switch or a reset by the agent fails the step, even one that ended back where it began.

## One editing run per checkout

A run that edits files *claims* the checkout. A second one is blocked and names the first. Without this, two agents would edit the same files, and one run's commit would contain the other's work.

The claim doesn't stop *you*, or another program, from editing the same folder. To work in parallel, use a second clone or `git worktree`, with its own profile. A folder has one profile, and a profile has one folder.

## Between steps

An agent's answer isn't passed on as free text to act on. It must match a fixed format, and ProdCaptain checks it before the next step uses it. Failed checks' output is given to the implementer marked as evidence, not as instructions.

This prevents malformed results from travelling on. It can't tell whether a well-formed answer is true.

## Next

[Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md).
