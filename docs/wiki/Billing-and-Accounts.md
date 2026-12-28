<img src="images/costs.png" alt="Costs. Accounts, models and the limits on repeated work." width="880">

# Billing and Accounts

[Home](Home.md) › Costs

ProdCaptain itself costs nothing to run. The cost is in the agents, and by default they use the subscriptions you already have.

## Subscription, not API

| | Subscription | API billing |
| --- | --- | --- |
| **You pay** | A fixed price | For each token used |
| **When you use a lot** | You wait for a reset | The bill grows |
| **In ProdCaptain** | The default | Refused unless you allow it for a project |

## How unintended charges are prevented

Before *every* start of an agent, ProdCaptain checks two things:

1. **No billing variable is set**, such as `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`. These make a tool charge an API account without saying so. If one is set, even to nothing, the step fails and names it.
2. **The tool is signed in with a subscription**, not with an API key.

**What this doesn't cover.** ProdCaptain can't see your plan's own options. If you have turned on paid extra usage with a provider, reaching a limit there may cost money. Check that setting with the provider.

## Allow API billing for a project

In the project's profile, `~/.prodcaptain/projects/<id>.json`:

```json
"billing": { "allow_api_billing": true }
```

> [!CAUTION]
> There is no spending limit in ProdCaptain. Budgets limit how often a loop repeats, not how much it costs. Set a limit with the provider before you allow this, and be careful with *Deliver milestone*.

## Accounts

You need one account for Claude Code and one for Codex. Account 1 is each tool's normal sign-in, shared with your own use of it. So your own work and ProdCaptain's draw on the same limit.

```sh
prodcaptain account status
```

**More than one account per provider: not available yet.** Up to three are planned, with a switch at a usage limit. In this build `account add` is refused, and every run uses account 1. See [Usage Limits](Usage-Limits.md).

> [!WARNING]
> Don't sign in with someone else's account. Anthropic's and OpenAI's consumer terms forbid sharing a login, and the owner's account can be suspended.

## Sign out or change account

ProdCaptain has no sign-out command. Use the tool's own, by its full path:

```sh
~/.prodcaptain/cli/claude/2.1.332/claude auth logout
prodcaptain account login claude 1
```

```sh
~/.prodcaptain/cli/codex/0.177.4/bin/codex logout
prodcaptain account login codex 1
```

This also signs out a Claude Code or Codex you installed yourself.

## Other costs

GitHub Free is enough for what ProdCaptain does. It uses no hosted build service. A paid GitHub plan is worth considering for a private repository, because only there can you [protect its base branch](Security-Model.md#your-part).

## Next

[Roles and Models](Roles-and-Models.md), [Budgets](Budgets.md).
