<img src="images/reference.png" alt="Reference. Commands, settings, statuses and records, to look up." width="880">

# Profile and Settings Reference

[Home](Home.md) › Reference

Two files hold your configuration. A profile describes one project. Your settings apply to all of them.

| | Profile | Settings |
| --- | --- | --- |
| File | `~/.prodcaptain/projects/<id>.json` | `~/.prodcaptain/config.json` |
| Change it with | `profile set`, `profile add-check`, `profile add-task`, `profile runtime`, `profile devices`, **Settings** under **This project**, or an editor | `prodcaptain config set`, or **Settings** under **All projects** |
| Holds | Everything below | Roles, models, budgets, accounts |

For roles, models and budgets, the profile wins over your settings, and your settings win over the defaults. `PRODCAPTAIN_HOME` replaces `~/.prodcaptain`.

After editing a profile by hand, run `prodcaptain profile show`. An unknown key or a bad value is refused, with its place in the file.

## Profile: basics

| Key | Meaning |
| --- | --- |
| `version` | `1` |
| `id` | The project's name in ProdCaptain |
| `worktree` | Full path of the checkout |
| `lifecycle` | `inception` during setup, then `active` |
| `allowed_paths` | If set, only these paths may change |
| `deny_paths` | These never may. `.env*`, `*.pem`, `*.key`, `.prodcaptain/` and `.factory/` are always denied |
| `require_contract_approval` | `true`: an issue must cite an approved contract |
| `billing.allow_api_billing` | `true`: allow accounts that charge per use. See [Billing and Accounts](Billing-and-Accounts.md) |

## Profile: context

| Key | Meaning |
| --- | --- |
| `context.docs` | Contract documents: a list of `role`, `path` and optional `section` |
| `context.contracts_project` | The id of the project that holds the contracts instead. `docs` must then be empty |
| `context.rules` | Files with project rules that agents read |
| `context.canonical_docs` | Other documents that must stay true, such as the user guide |
| `context.plans_dir`, `research_dir`, `architecture_dir` | Where runs write these documents |
| `context.skill_notes` | Extra notes for named skills |

## Profile: checks

| Key | Meaning |
| --- | --- |
| `id` | One word. `secret-scan` is reserved |
| `command` | Runs in the project folder |
| `required` | `true`: must pass |
| `timeout_s` | Seconds |
| `network` | `true`: may use the network |
| `not_applicable_reason` | Skips the check, and says why |
| `skips` | `go-test-json`: reads the skipped tests from `go test -json`. Without it, they show as unknown |
| `runtime` | `true`: runs in the project's VM. Takes no `network` |
| `setup` | Tasks that run first, in order |
| `artifacts` | Files or folders to keep as evidence, such as screenshots |
| `devices` | `ios`, `android` or both: makes it a mobile check |

## Profile: runtime, tasks and devices

| Key | Meaning |
| --- | --- |
| `runtime` | The project's own Linux VM. Set it with `profile runtime` |
| `tasks` | Operations a check or an agent needs: `id`, `command`, `timeout_s`, `runtime`, `service`, `ports` |
| `devices.ios` | `device_type` and `runtime` of the simulator |
| `devices.android` | `avd`, the emulator's name |

The [user guide](../user-guide.md#a-projects-runtime-and-tasks) describes them in full.

## Profile: GitHub

| Key | Meaning |
| --- | --- |
| `github.repo` | `owner/name` |
| `github.repos` | More repositories that issues can go to, each with a `repo` and `purpose` |
| `github.base_branch` | The branch that pull requests target |
| `github.labels` | Labels by family |
| `github.milestones` | Milestones used by plans |
| `github.docs_label` | The label for documentation issues |
| `github.project` | `owner`, `number`, and `status` for new issues (default `Backlog`) |
| `github.lanes` | Areas of work, used when a plan is split into issues |

## Profile: milestone runner

| Key | Meaning |
| --- | --- |
| `milestone_runner.ready_statuses` | Only issues with one of these Project Statuses are picked. Needs `github.project` |
| `milestone_runner.exclude_labels` | Issues with one of these are never picked. `release` is always excluded |
| `milestone_runner.merge_method` | `merge` (default), `squash` or `rebase` |

## Profile: other

| Key | Meaning |
| --- | --- |
| `doc_triage_max_items` | Most issues from one doc triage. Default 20 |
| `db.migration_globs` | Where database migrations are, for the implementing skills |
| `identity_terms` | Names that must not appear in ProdCaptain's own source. For maintainers |
| `timeouts.agent_s` | How long one agent step may run, in seconds. Default 1800 |

## Both: roles

`roles.<role>.<field>`. Roles: `implementer`, `designer`, `reviewer`, `challenger`, `verifier`, `drafter`.

| Field | Values | Default |
| --- | --- | --- |
| `cli` | `claude`, `codex` | `codex` for the reviewer, `claude` for the others |
| `model` | A model name | The tool's own |
| `effort` | `low`, `medium`, `high`, `xhigh` | The tool's own |
| `label` | Any text | none |

## Both: models

`models.<provider>.<model>.<field>`

| Field | Values |
| --- | --- |
| `label` | Any text |
| `efforts` | A comma-separated list of efforts |
| `family` | `anthropic`, `openai`, `google` |

A provider's list in a profile replaces your list for that provider.

## Both: budgets

`budgets.<name>`. Names, defaults and highest values are in [Budgets](Budgets.md).

## An example

```json
{
  "version": 1,
  "id": "toolshare",
  "worktree": "/Users/you/code/toolshare",
  "lifecycle": "active",
  "deny_paths": ["deploy/"],
  "context": {
    "docs": [
      { "role": "brief", "path": "docs/brief.md" },
      { "role": "user_journey", "path": "docs/journeys.md" },
      { "role": "architecture", "path": "docs/architecture.md" },
      { "role": "adr_dir", "path": "docs/adr" }
    ],
    "canonical_docs": ["docs/user-guide.md"]
  },
  "checks": [
    { "id": "unit", "command": "go test ./...", "required": true, "timeout_s": 600 }
  ],
  "github": {
    "repo": "example/toolshare",
    "base_branch": "main",
    "docs_label": "docs"
  },
  "milestone_runner": { "merge_method": "squash" }
}
```

## Related

[Project Checks](Project-Checks.md) · [Roles and Models](Roles-and-Models.md) · [Budgets](Budgets.md) · [Where Contracts Live](Where-Contracts-Live.md)
