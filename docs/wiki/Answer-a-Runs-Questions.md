<img src="images/runs.png" alt="Runs. Follow, answer, stop, resume and recover the work." width="880">

# Answer a Run's Questions

[Home](Home.md) › Runs

Runs ask in three ways. Only one of them is an approval.

| What you see | What it is | Your answer |
| --- | --- | --- |
| **Answer question** | One question from the journey builder | Becomes part of the journeys |
| **Answer**, or **Review the summary** | A conversation with an agent | Guides its work in this step |
| **Review *n* documents** | The contracts gate | **An approval.** See [Approve Contracts](Approve-Contracts.md) |

Setup also asks you to **confirm** the project's checks. See [Project Checks](Project-Checks.md).

## Work with an agent

In VS Code, the agent's questions appear on **This step**, up to four at a time. Each comes with context and suggestions.

1. Pick suggestions, write your own answer, or both. Press **Answer**.
2. To change an earlier answer, open **Earlier answers in this step**. The agent gets the change with your next reply.
3. When the agent has enough, it proposes to finish and shows a summary. **Accept**, or write what is wrong and press **Ask for this change**.

**Accept ends the step. It doesn't approve the documents.** If the step wrote contract documents, the gate still follows.

> [!TIP]
> Read the summary against what you said, not for style. The common mistake is something you mentioned in passing that became a firm requirement.

## At the command line

Open the conversation in your terminal:

```sh
prodcaptain resume <run> --attach
```

When you both agree the step is done, the agent ends it and the run continues in the background. If you close the terminal earlier, the step isn't complete. Run the command again: a new session starts, and it is told the answers you gave.

You can switch at any time. In VS Code, **Continue here** takes over a run started in a terminal.

To answer without opening a conversation:

```sh
prodcaptain answer <run> '{"action": "answer", "answers": {"<question>": "<answer>"}}'
prodcaptain answer <run> '{"action": "change", "text": "Leave out the export"}'
prodcaptain answer <run> '{"action": "accept"}'
```

## Good answers

- Say what you know and what you don't. Agents can work with "not decided".
- Give the reason with the rule. "No email, because we have no consent for it" helps with the next question too.
- Reject a suggestion you don't believe, even if it sounds reasonable.

## When agents don't ask

Agents that implement, review or draft never ask. They follow the documents and record assumptions. See [Handoffs, Assumptions and Follow-ups](Handoffs-Assumptions-and-Follow-ups.md).

## Next

[Approve Contracts](Approve-Contracts.md), or [Follow a Run](Follow-a-Run.md).
