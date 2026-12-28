<img src="images/get-started.png" alt="Get started. Install it, sign in, and make a first run that changes nothing." width="880">

# Check Your Setup

[Home](Home.md) › Get started

Doctor checks everything a run depends on, before a run fails halfway because of it.

```sh
prodcaptain doctor
```

It prints one line per check, then a count. Under each warning or problem is the action that fixes it.

| Result | Meaning | What to do |
| --- | --- | --- |
| `ok` | The check passed | Nothing |
| `warning` | A run can still start | Read it. Fix it if it applies to you |
| `problem` | Something a run needs is missing or unsafe | Do the fix, then run `doctor` again |
| `skipped` | Not relevant here, or an earlier problem prevents it | Fix the problem it names, if any |

You are ready when the last line says `0 problems`.

## Warnings that are normal at first

- **`profiles`**: no project is set up yet. That is your next step.
- **`cli.newer_release`**: Anthropic or OpenAI has published a newer version. ProdCaptain keeps using the tested one, so there is nothing for you to do.
- **`tool.node`**: Node is needed only to build the VS Code extension.

## When to run it again

- after installing or updating ProdCaptain;
- after changing a sign-in, a profile or your shell's variables;
- whenever a run refuses to start with `setup_problem`.

A workflow also checks its own prerequisites each time you start it. In VS Code they appear under **Ready to start**, with **Fix it** where the extension can run the fix for you.

> [!NOTE]
> Doctor checks your setup, not your project. `0 problems` doesn't mean your tests pass or your documents are approved.

## Next

[VS Code and the Command Line](VS-Code-and-the-Command-Line.md) shows the two ways to work. For what each check looks at, see the [Doctor Reference](Doctor-Reference.md).
