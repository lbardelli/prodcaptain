<img src="images/get-started.png" alt="Get started. Install it, sign in, and make a first run that changes nothing." width="880">

# Sign In to GitHub and the Agents

[Home](Home.md) › Get started

ProdCaptain uses three sign-ins, each held by its own tool: GitHub's `gh`, Claude Code, and Codex. ProdCaptain asks the tools whether you are signed in. It never reads, copies or stores a token.

Do these steps once, in your own terminal.

## 1. GitHub

Install `gh` with [its official instructions](https://github.com/cli/cli#installation), version 2.72.0 or later. Then sign in with the `project` scope, which ProdCaptain needs to place issues on a GitHub Project:

```sh
gh auth login --hostname github.com --scopes project
```

Already signed in? Add the scope:

```sh
gh auth refresh --hostname github.com -s project
```

## 2. ProdCaptain's own agent copies

```sh
prodcaptain install-cli
```

This installs the versions ProdCaptain is tested with, Claude Code 2.1.332 and Codex 0.177.4, about 550 MB in total. They go under `~/.prodcaptain/cli/`, and only ProdCaptain runs them. Your own installs, if you have any, are left alone.

**Why separate copies?** Agent tools update often, and a new version can change behaviour in the middle of a project. With pinned copies, every run uses a version ProdCaptain was tested with.

## 3. Claude Code

```sh
prodcaptain account login claude 1
```

Your browser opens Claude's sign-in page. Sign in with the account that has your subscription. If the page shows a code, paste it in the terminal.

## 4. Codex

```sh
prodcaptain account login codex 1
```

Sign in with the ChatGPT account that has your plan. Don't choose an API key: a run refuses one unless the project's profile allows API billing.

## 5. Confirm

```sh
prodcaptain account status
```

```text
claude 1: signed in (claude.ai)
codex 1: signed in: Logged in using ChatGPT
```

Account 1 is each tool's normal sign-in, so if you already use Claude Code or Codex on this Mac, it may show as signed in from the start.

## If a sign-in goes wrong

| What you see | What to do |
| --- | --- |
| `codex: command not found`, or the same for `claude` | Use `prodcaptain account login`. ProdCaptain's copies aren't on your `PATH` |
| `login_failed` | The browser sign-in was cancelled or refused. Run the command again |
| Signed in here, but `doctor` reports `accounts.signin` | The sign-in is an API key or a Console account. Sign out, then sign in with the subscription |
| `doctor` warns about `api_keys` | A variable such as `OPENAI_API_KEY` is set. Unset it, and remove it from your shell's startup files |

To sign out or change the account, see [Billing and Accounts](Billing-and-Accounts.md).

## Next

[Check Your Setup](Check-Your-Setup.md).
