<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Doctor Reference

[Home](Home.md) › Reference

What each check looks at, and the usual fix. Doctor always prints the exact fix for your Mac. For how to use it, see [Check Your Setup](Check-Your-Setup.md).

| Check | Looks for | Usual fix |
| --- | --- | --- |
| `platform` | macOS on Apple silicon | None. Other systems aren't supported |
| `home` | ProdCaptain's folder is outside every sign-in folder, and path variables are absolute | Correct the variable it names |
| `tool.git` | git | `xcode-select --install` |
| `tool.gh` | `gh` 2.72.0 or later | Install or upgrade `gh` |
| `gh.auth` | `gh`'s active account is signed in, with the `repo` scope | `gh auth login`, `refresh` or `switch`, as it says |
| `gh.project` | The `project` scope | `gh auth refresh -s project` |
| `tool.claude`, `tool.codex` | The agent tools at the tested version | `prodcaptain install-cli` |
| `tool.node` | Node. Only for building the extension | Install Node 24 |
| `cli.unused` | Old tool versions that nothing uses | `prodcaptain install-cli --prune` |
| `cli.newer_release` | A newer version from Anthropic or OpenAI | None. A ProdCaptain release brings it |
| `api_keys` | Variables that would charge an API account | `unset` them |
| `skills` | ProdCaptain's skills are complete | Rebuild from a clean checkout |
| `profiles` | Each profile is valid, and its folder exists | Correct the field it names |
| `profiles.documents` | Each contract document exists | Restore it, or correct the path |
| `leak_check` | Private project names in ProdCaptain's own source. Skipped elsewhere | For maintainers |
| `sandbox` | The check sandbox really blocks what it should | Run ProdCaptain outside other sandboxes |
| `accounts` | How many accounts each provider can have | Remove an account that isn't supported |
| `accounts.signin` | Each account is signed in, with its subscription | `prodcaptain account login <provider> <n>` |

## Good to know

- A **problem** makes the command exit with an error. A **warning** doesn't.
- When `home` has a problem, the checks that depend on that folder are skipped.
- Another version of an agent tool on your `PATH` still works, with a warning. With it, a usage limit is less reliably recognised.
- `cli.newer_release` asks the vendors at most once a day. "Couldn't check" stops nothing.
- `gh` must be signed in to the account that can reach your repository. If you have several, check which one is active.

## In a script

```sh
prodcaptain doctor --json
```

If it fails, the full report is in the error's `detail`.

## Related

[Check Your Setup](Check-Your-Setup.md) · [Troubleshooting](Troubleshooting.md)
