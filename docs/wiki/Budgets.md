<img src="images/costs.png" alt="Costs. Accounts, models and the limits on repeated work." width="880">

# Budgets

[Home](Home.md) › Costs

A budget limits how often a run may repeat something before it stops and tells you. Without one, an agent could try to fix the same failure all night.

| Budget | Limits | Default | Highest |
| --- | --- | --- | --- |
| `check_repair` | Repairs when a required check fails | 2 | 5 |
| `remediation` | Rounds of fixing and verifying review findings | 2 | 20 |
| `research` | Research passes in intake, and plan reviews in a design | 3 | 5 |
| `journey_turns` | Questions in the journey builder | 200 | 200 |
| `milestone_issues` | Issues in one milestone run | 100 | 100 |
| `quota_retries` | Waits for a usage limit in a milestone run | 3 | 10 |

You can lower them, or raise them to the highest value. No setting goes beyond it.

```sh
prodcaptain config set budgets.remediation 3
```

A project's profile can set them too, and wins over your settings.

## When one runs out

The run fails with a reason such as `remediation_budget_exhausted`, and shows what is still open. **It is information, not a malfunction**: the last attempts didn't converge.

| Raise it when | Don't raise it when |
| --- | --- |
| Each round solved something, and one was left | The same finding or failure keeps coming back |
| The issue is large, and splitting it isn't possible | The requirement is unclear, or documents disagree |

A run keeps the budgets it started with. After changing one, use `prodcaptain rerun <run>`.

## Quality, time and cost

- **More remediation** can resolve more findings. It takes time, and each round changes code again.
- **More research** helps when the answer can be found. It doesn't help when the answer is your decision.
- **More repairs** rarely help after the second.

A budget isn't a spending limit. One round can be small or large.

## Next

[Usage Limits](Usage-Limits.md), [Checks and Repairs](Checks-and-Repairs.md).
