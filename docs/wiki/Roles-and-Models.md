<img src="images/costs.png" alt="Costs. Accounts, models and the limits on repeated work." width="880">

# Roles and Models

[Home](Home.md) › Costs

You can choose, for each role, which tool does the work, which model, and how much effort it spends.

## The defaults

The reviewer uses Codex, and every other role uses Claude Code. No model or effort is set, so each tool uses its own default.

That works from the first day, with one consequence: ProdCaptain can't tell which model ran, so it reports the review's independence as **reduced**.

## Get an independent review

Name a model for the reviewer and the challenger, from different families:

```sh
prodcaptain config set roles.reviewer.model <an OpenAI model>
prodcaptain config set roles.challenger.model <an Anthropic model>
```

The family is recognised from the model's name. If it isn't, say it:

```sh
prodcaptain config set models.codex.<model>.family openai
```

Use model names your plan offers. ProdCaptain doesn't check that a model exists, and the first run that uses it would fail.

## All settings for a role

```sh
prodcaptain config set roles.<role>.<field> <value>
```

| Field | Values |
| --- | --- |
| `cli` | `claude` or `codex` |
| `model` | A model name. Empty means the tool's default |
| `effort` | `low`, `medium`, `high`, `xhigh`. Empty means the tool's default |
| `label` | A name shown to you |

In VS Code, use **Settings**. An empty value removes a setting.

## Model lists

You can keep a list of models per provider, with the efforts each supports. ProdCaptain then refuses an effort the model doesn't have, before a run starts.

```sh
prodcaptain config set models.codex.<model>.efforts low,medium,high
```

The lists start empty. A model that isn't listed isn't checked.

## One project, different settings

A project's profile can set the same `roles`, `models` and `budgets`. Each field is decided separately: the profile first, then your settings, then the default.

In VS Code, **Settings** has two tabs. **This project** changes only the open project, and shows the value its next run will use and where it comes from. **All projects** changes your settings for every project. At the command line, in the project's checkout:

```sh
prodcaptain profile set roles.implementer.effort high
prodcaptain profile set budgets.remediation 6 --profile=<id>
prodcaptain profile set roles.implementer.effort ""   # back to your setting
```

A project's own model lists can only be edited in its profile.

`prodcaptain profile show` prints the result for the project you are in.

## Where to spend

| Situation | Suggestion |
| --- | --- |
| Limited quota | Lower the drafter's effort first |
| Subtle or risky code | More effort for the implementer *and* the reviewer |
| Reviews that find nothing useful | A different model for the reviewer, before more effort |
| Many repairs | Improve the issues and checks. Effort rarely fixes unclear requirements |
| Architecture work | A strong model for the designer. These choices last longest |

These are starting points, not measurements. Compare a few of your own runs: `metrics.json` in a run's folder has time and tokens per step.

A change applies to the next run. For a run in progress, see [Recover a Run](Recover-a-Run.md).

## Next

[Budgets](Budgets.md).
