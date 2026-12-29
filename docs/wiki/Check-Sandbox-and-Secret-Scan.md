<img src="images/security.png" alt="Security. What ProdCaptain protects, and what it leaves to you." width="880">

# Check Sandbox and Secret Scan

[Home](Home.md) › Security

Your checks run code that an agent wrote minutes ago. ProdCaptain therefore runs them in macOS's own sandbox, and scans for secrets before each commit.

## What a check can reach

| | Allowed | Denied |
| --- | --- | --- |
| **Write** | The project folder, a private temporary folder, a cache home for the project | `.git`, shared `/tmp`, ProdCaptain's own records, everything else |
| **Read** | The above, and tools on your `PATH` | The rest of your home folder, credential files, the keychain |
| **Network** | Only if the check has `network: true` | Otherwise all of it, even `localhost` |
| **Environment** | `PATH`, language and user basics | All your other variables, including tokens |

The cache home is `~/.prodcaptain/checkhome/<project>/`. It is safe to delete.

**Doctor tests the sandbox** by trying six forbidden actions. If one isn't blocked, runs that edit files refuse to start. It can't run inside another sandbox, such as Codex's.

## What this doesn't cover

- A check may read and change the whole project folder, so it can break or alter your files. A check that changes the files being certified is recorded as failed.
- With `network: true`, a malicious dependency could send your source code out. Give the network only to checks that need it, such as one that installs dependencies.
- **Only checks run in this sandbox.** Agents don't, and neither do commands you run yourself.

## The secret scan

It runs before every commit ProdCaptain makes, and you can run it yourself:

```sh
prodcaptain secret-scan
```

It looks for passwords, tokens and keys written as values, private keys, AWS, GitHub and Slack tokens, and tracked `.env` files. It prints where, never what.

| Exit | Meaning |
| --- | --- |
| 0 | Nothing found |
| 1 | Something found |
| 2 | The scan failed. Never treat this as clean |
| 3 | Files are staged. Run `git reset -q`, scan, then stage again |

> [!WARNING]
> **A clean scan doesn't prove there are no secrets.** It recognises common patterns in the current files. It doesn't read git history, binary files or `*.lock` files, and an unusual format can pass.

## If it finds something

1. **If it was ever committed or pushed, replace it at the provider first.** Deleting the line doesn't remove it from history.
2. Remove it from the file. Use an environment variable or a secret store.
3. Scan again, then resume the run.

## If it isn't a secret

Change the text so that it no longer looks like one, for example with a placeholder such as `<token>`. If it must stay as it is, accept that line, then commit the list:

```sh
prodcaptain secret-scan allow scripts/dev.sh:26
git add -f .secret-scan-allow
git commit -m "Accept a false positive of the secret scan"
```

- The entry holds only while the line is unchanged.
- **A run uses the list from the base branch**, so merge the entry there first. An agent can't accept its own finding.
- A tracked `.env` file can't be accepted.

## Review a run's findings

In a run, a finding stops the run before any other check or check repair, with the reason `secret_scan_findings`. The Run screen shows **Review secret-scan findings** in red: each finding's path and line, never its value.

- **Positive threat**: remove the secret, and replace it at its provider if it was ever committed.
- **False positive**: prints the entry to merge and stays pending until the base branch holds it. Merge the entry there through a pull request of its own, never the run's: the review writes nothing in the run's worktree.
- **Open file**: opens the line in the editor, or says that only the scanned tree holds it.

The command line does the same with `prodcaptain secret-scan review <run> <path>:<line> threat|false-positive`. Then **Rescan and resume** (`prodcaptain resume <run>`) scans the worktree again, with the base branch's list as it is then. A finding still found keeps its decision; a changed line is reviewed again.

## Next

[Verify a Release](Verify-a-Release.md), or [Project Checks](Project-Checks.md) to adapt a check to the sandbox.
