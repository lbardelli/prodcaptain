<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# Project Checks

[Home](Home.md) › Set up your product

A check is a command that shows the project works, such as your test suite. Checks decide what ProdCaptain will commit, so they are the most important setting in a profile.

**At least one check must be required.** Without one, **Develop an issue** and **Deliver milestone** are blocked before any agent starts. A missing check never counts as a pass.

## Choose good checks

| Question | Guidance |
| --- | --- |
| Does it fail when the product is broken? | A linter alone doesn't show that. Include tests |
| Does it give the same result twice? | A flaky check wastes repair attempts and hides real failures |
| Does it run without your credentials? | Checks run in a sandbox that can't read them |
| Is it fast enough to repeat? | It runs after each implementation, repair and fix |

Make a check **required** when a failure should stop the work. Make it **optional** when you want the result but not the stop.

## Add a check

In VS Code, use **Add a check** when a blocked run or a completed setup offers it. At the command line:

```sh
prodcaptain profile add-check unit --command='go test ./...'
```

| Option | Effect |
| --- | --- |
| `--timeout=<seconds>` | Time limit. The default is 600 |
| `--optional` | The check runs but doesn't block |
| `--network` | Lets the check use the network. Needed to download dependencies, and for tests that use `localhost` |
| `--for=<run>` | Continues that run if it was blocked because no check was required |

Adding a check doesn't run it. The next delivery does. To change an existing check, edit `~/.prodcaptain/projects/<id>.json`.

## If a check passes for you but fails in a run

It is probably the sandbox:

- **A network error:** the check needs `--network`, even for `localhost`.
- **Can't write to `/tmp`:** use the `TMPDIR` variable instead.
- **A cache or tool isn't found:** the sandbox hides most of your home folder. Put the tool on your `PATH`, or the cache inside the project.

[Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) lists exactly what a check can reach.

## Next

[Where Contracts Live](Where-Contracts-Live.md), or [Checks and Repairs](Checks-and-Repairs.md) to see how a failure is handled.
