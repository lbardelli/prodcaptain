---
name: audit-tests
description: Audit a project's test suite for slow tests, runtime regressions, suite growth, duplicate coverage, costly setup and fixture complexity, from timing reports or a bounded test run. Returns a report with ranked candidates and concrete, behavior-preserving simplifications. Use when asked to review test performance or test maintenance.
version: 1.2.0
capabilities: [read-repo]
---

# Audit Tests

Find what makes the test suite slow and say how to make it cheaper without losing coverage, cheapest change first: a runner setting before a code change, a code change before a refactor. The ranking is deterministic (`prodcaptain audit-tests`). You only review the few top-ranked candidates. Every entry point uses the same inputs, criteria and report: an interactive launch, a scheduled job and the factory's `audit-tests` workflow.

## Usage

`/audit-tests [<report.json|dir>...] [--runs <n>]`

- Arguments are timing reports, or directories that hold them. `--runs` caps a bounded test run (default: enough runs to reach 4 comparable runs, at most 3).
- Examples: `/audit-tests ~/.factory/test-reports`, `/audit-tests` (asks where the reports are, or offers a bounded run).

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its `checks[]` (`id`, `command`, `timeout_s`) for a bounded run. Otherwise ask the user for the test command. Never assume one.

## Inputs

- **Timing reports** in the version 1 format: `{version: 1, commit, dirty, timestamp, groups, runner: {os, arch, image, jobs?, cpus?}, complete, elapsed_ms, scenarios: [{id, group, outcome, duration_ms}]}`, where `outcome` is `PASS`, `FAIL` or `NOT_RUN`. Ask where the project keeps them when the user doesn't say.
- **Comparable evidence.** `prodcaptain audit-tests rank` keeps the complete runs with no `FAIL` whose `groups` and `runner` (`os`, `arch`, `image`, `jobs`) match the newest retained run. An absent job count means one job. Bounded runs with matching settings join the comparison. Bounded runs with different settings rank the current slow tests and keep the retained history for trends (`evidence.baseline`, `evidence.current`). Per-test statistics use the runs where that test passed. Suite growth compares elapsed time across those runs and reports the change in test count.
- **Signals.** `slow`: one of the five slowest tests by median, with a median of at least 1 s. `regression`: the newer half's median is at least 25% and 500 ms above the older half's. `suite-growth`: the same comparison for the suite, at least 15% and 2 s. Trends need 4 comparable runs. With fewer, the report says the evidence is insufficient and still ranks the slow tests.
- **Runner signals**, from the newest ranked run (`suite.concurrency`). The floor at `k` jobs is the serial time (`suite.concurrency.serial_ms`: the scenarios outside the `real` and `simulated` groups, which alone run concurrently, so every check of a `prodcaptain audit-tests time` report) plus the longer of the longest parallel scenario and the parallel scenario time divided by `k`. `idle-jobs`: the run took at least 25% and 2 s longer than the floor at its job count. `more-jobs`: the floor at the target job count (`runner.cpus` when it is above the job count, twice the job count when the CPU count is unknown) is at least 25% and 2 s lower. They form the `runner` candidate, which always ranks first: a runner setting is the cheapest change.

## Workflow

`R` is a run folder outside the worktree (`mktemp -d`).

1. **Rank.** `prodcaptain audit-tests rank --mode interactive <reports...> >"$R/draft.json"`.
2. **Bounded run, only when evidence is insufficient.** Ask before running anything. Run at most `--runs` times, so that the total reaches 4 comparable runs and the extra runs are never more than 3:
   - If the project has a command that writes version 1 reports (this factory's `make test-report`, for example), run it with each report written into `$R/bounded/`.
   - Otherwise, time the configured checks, honoring each `timeout_s`: `prodcaptain audit-tests time --timeout <s> "$R/bounded/<n>.json" <id>=<command>...`. Each check counts as one test, so the audit ranks checks, not individual tests. Say so in the report.
   - Only retained runs on the current runner count toward the 4. Rank again with every input plus `--bounded "$R/bounded"`. Never edit a file to make a run pass. A failing run doesn't count toward the comparable runs.
3. **Review.** Inspect only the first `review.limit` candidates in rank order (default 5). Read each test, its setup, and the fixtures, helpers and stubs it uses, plus any test that may cover the same behavior. Apply the Review criteria below. Change nothing.
4. **Merge and render.** Write `{"inspected": [<keys>], "findings": [...]}` to `$R/review.json`. Then run `prodcaptain audit-tests merge "$R/draft.json" --review "$R/review.json" >"$R/report.json"` and `prodcaptain audit-tests render "$R/report.json"`. With no candidates, merge with `--not-run "no candidates"` instead. If the merge is rejected, fix `review.json` and merge again.
5. **Return the report.** Return the rendered Markdown and the path of `report.json`. An interactive run opens no issues: the user acts on findings through the regular pull request workflow.

## Review criteria

For each inspected candidate, write one finding with `key` (the candidate's key), `actionable`, `effort`, `timing_evidence`, `simplification`, `preserve` and `verify`. Look for the cheapest change that removes the cost, and only then for larger ones:

- **Runner settings** (the `runner` candidate, and `suite` growth). Read the test runner itself: the default job count against the CPU count, groups that run serially and whether they must, the order scenarios start in (the longest first, so none runs alone at the end), a worker that waits for the oldest job rather than the first to finish, and shared state that stops scenarios running at once (fixed ports, a shared `$HOME`, global git config, one temporary directory). `idle-jobs` points at scheduling or serial groups; `more-jobs` at the job count. Propose the setting or the small runner change, and how to check the scenarios are independent when concurrency rises.

- **Duplicate coverage.** The test asserts behavior that another test already asserts at the same or lower cost. Name the other test.
- **Costly setup.** Repeated expensive setup that could be shared or reduced: repository or tool initialization, a build repeated in each test instead of once per suite, installs, network, fixed `sleep`s or long polling intervals where waiting for the condition would do, a loop that starts one `jq`, `git` or other process per item where one call would do, or running the whole program when a smaller scope exercises the behavior. Search the candidate's files for these patterns before reading them in full.
- **Fixture complexity.** Fixtures, helpers or stubs larger than the behavior needs, or a stub that replaces an interaction that is itself the contract. Integration coverage stays when the interaction is what the test protects.
- **Actionable** means one concrete change, with:
  - `effort`: `config` (a setting or flag), `code` (a small change in a test, helper or runner) or `refactor` (restructuring tests or fixtures). Prefer the cheapest effort that removes the cost. The report lists actionable findings in that order.
  - `timing_evidence` quoting the candidate's numbers from the report (median, runs, older and newer half, growth). Never invent or round a number differently.
  - `simplification`: the change, naming files and steps.
  - `preserve`: the behavior and assertions that must still be covered, and where.
  - `verify`: how to check before and after. Give the command that runs and times the test, the same assertions passing, and the comparison of durations over the same runner.
- **Not actionable** when the cost is inherent to the behavior, or when you can't name a concrete change. Set `actionable: false`, `effort: null`, and use `simplification` to say why. Never propose dropping coverage without saying where that behavior stays covered.

## Scheduled mode

When the prompt names a draft report and says `SCHEDULED AUDIT`, it overrides the Workflow:
- Do only step 3 on that draft, with read-only tools. Run no project code or check, and write and change no file.
- Your final message is only the review JSON object, `{"inspected": [...], "findings": [...]}`.
- The job ranks, runs any bounded run, merges, renders, and publishes the report, plus one issue per actionable finding by stable key (`prodcaptain audit-tests publish`).

## Factory Mode

When a `FACTORY CONTRACT` block is present, ProdCaptain's `audit-tests` workflow runs the deterministic steps itself, as the `prodcaptain audit-tests` commands do, and it overrides the Workflow:

- ProdCaptain ranks the timing reports the run names (`prodcaptain audit-tests rank`) before you start. The ranked draft is the input the contract block's manifest names.
- Do only step 3 on that draft, with read-only tools: inspect the first candidates in rank order, as many as the contract block's note says. Run no project code or check, and write and change no file. Never run a bounded run: an audit with insufficient evidence ranks the slow tests it has.
- Answer with one JSON document per `schemas/test-audit-review.json`, the answer the contract block names: `{"inspected": [<keys>], "findings": [...]}`, one finding for each inspected key, as the Review criteria say.
- ProdCaptain merges the answer into the report (`prodcaptain audit-tests merge`), which must pass `schemas/test-audit.json`, renders it, and opens or updates one issue per actionable finding by its stable key (`prodcaptain audit-tests publish`). A refused answer is reviewed again, told why.
- Ask nothing.

## Output Format

- The rendered report, ending with its findings. Each actionable finding includes the timing evidence, the simplification, the behavior to preserve, and how to verify before and after.
- Last line: `Report: <path to report.json>`. Evidence: `sufficient|insufficient`. Review: `done|not_run|failed`.
