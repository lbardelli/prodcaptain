<img src="images/runs.png" alt="Runs. Follow, answer, stop, resume and recover the work." width="880">

# Usage Limits

[Home](Home.md) › Runs

Your Claude and ChatGPT plans limit how much agents can work in a period. When an account reaches its limit, the run pauses. It isn't damaged, and nothing is charged.

## What you see

The run shows `quota`, and says which step was stopped and when the limit resets, if the provider reported it.

## What to do

After the reset:

```sh
prodcaptain resume <run>
```

**A run doesn't resume by itself.** The one exception is an issue inside a milestone run: *Deliver milestone* waits for the reset and continues, up to three times by default.

If you can't wait, move the role to the other provider:

```sh
prodcaptain resume <run> --role implementer --provider codex
```

This uses the other plan's limit. It can also reduce the independence of the review, if the same model family then writes and judges.

## Several accounts

ProdCaptain is designed to switch to a second account of the same provider when the first reaches its limit.

> [!IMPORTANT]
> **Not available yet.** In this build each provider has one account. The commands for a second exist, but `prodcaptain account add` refuses with `account_refused` until the installed version of Claude Code or Codex has been qualified for it. So a run never switches accounts, and pauses at the first limit.

`prodcaptain doctor` shows it on the `accounts` line: `1 of 1`.

## What counts as a limit

Only a limit the provider's tool clearly reports. If the message is unclear, the run still pauses as `quota`, but says the limit couldn't be confirmed and gives no reset time. Check your usage on the provider's site.

An overloaded service, a server error or a sign-in problem isn't a limit. The step fails, and you resume it.

## Reduce how often it happens

- Deliver large milestones overnight, when you don't need the agents yourself.
- Use a lower effort for simple work: [Roles and Models](Roles-and-Models.md).
- Write smaller, clearer issues. Repairs and repeated fixes cost the most.

## Next

[Billing and Accounts](Billing-and-Accounts.md), [Budgets](Budgets.md).
