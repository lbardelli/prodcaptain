<img src="images/understand.png" alt="Understand. What ProdCaptain does, why it works this way, and what stays yours." width="880">

# What ProdCaptain Is

[Home](Home.md) › Understand

ProdCaptain runs an engineering process on your GitHub projects. It uses Claude Code and Codex to research, design, write code and review it. ProdCaptain itself decides the order of the steps, runs the checks, and makes every commit, push, pull request and issue.

It is one command-line program, `prodcaptain`, with a VS Code extension on top. Every button in the extension runs a `prodcaptain` command, so you can switch between the two at any time.

## The problem it solves

An AI coding agent can write a working change in minutes. The hard questions come before and after that:

- Is this the change the product needs?
- What did the agent assume, and did anyone agree to it?
- Who checked the work, and were they the same model that wrote it?
- If the session dies halfway, what has already been pushed?

ProdCaptain answers these with a fixed process and written evidence. You approve what the product should do. Agents work within that approval. A separate agent reviews the result, and the pull request says what was checked and what was assumed.

## Compared with using an agent directly

| | Agent in a terminal | ProdCaptain |
| --- | --- | --- |
| What guides the work | Your prompt and the repository | Your approved documents, the issue and the profile |
| Gaps in the request | The agent fills them, often silently | The smallest option that contradicts no document, recorded as an assumption |
| Who writes to GitHub | The agent, with your credentials | ProdCaptain, after the required checks and the secret scan pass |
| Review | You, or the same session | A new session that never saw the implementation conversation |
| Interrupted work | You work out what happened | The run resumes from its incomplete step and doesn't repeat a commit or an issue |
| Speed for a tiny edit | Fast | Slower: the process has a fixed cost |

## When not to use it

Use an agent directly, or your editor, when:

- you are exploring and expect to throw the code away;
- the change is a typo or a one-line fix you can check by eye;
- the project has no tests or other check to run. ProdCaptain won't deliver an issue without a required check;
- you are not on a Mac with Apple silicon. ProdCaptain runs nowhere else.

## What it doesn't promise

ProdCaptain makes the process repeatable and leaves evidence. It doesn't make agents correct. A reviewer can miss a defect, and an approved document can be wrong. Merging and releasing stay your decisions, and [Your Responsibilities](Your-Responsibilities.md) lists the others.

## Next

Read [The Methodology](The-Methodology.md) for the lifecycle, or go to [Install and Update](Install-and-Update.md).
