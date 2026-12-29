---
name: implement-cr
description: Implement accepted code review suggestions on the current PR or issue branch, update tests as needed, and post a compact PR update with the reason for the changes and a short overview. Use this when review feedback has already been triaged and the accepted items should now be applied without rewriting history.
version: 1.10.0
capabilities: [read-repo, edit-repo, git-write, github-read, github-write]
requires:
  - { path: .claude/templates.md, optional: true }
---

# Implement CR

Implement accepted code review suggestions on the existing working branch and update the PR with a compact explanation of what changed and why.

## Usage

`/implement-cr <accepted-suggestions> [base-branch]`

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, labels and milestones; the base branch is resolved as described below (the input, else the profile, else the open PR's base, else ask). Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it overrides the rest of this skill:

- Apply only the accepted finding IDs listed in the contract block, using the narrowed remedy where one is given. Each accepted finding carries its `invariant` (step 2). The same-pattern search of step 5 still applies; record the invariant, the sites checked and the sites fixed in the handoff `summary`. The fails-without-the-fix check of step 5 does not: never set a fix aside in the worktree, where an interrupted run would lose it. Say in the test notes that the test was not run without the fix.
- From cycle 2, an accepted finding also carries `previous_verdict` and `previous_evidence`: the verifier's verdict on the last cycle and what it found still broken. Fix what that evidence names; don't redo what it already accepts. If you judge the objection to be outside the accepted finding (its problem, at any site, and its remedy), don't act on it: record it in `follow_ups` and fix the rest. Only when that leaves nothing to change, write `status: "blocked"` with a `reason` naming the objection.
- Nothing is asked. Where a step says "stop and ask" because an accepted finding is unclear, or because its remedy leaves the problem in place at a site, the contract block's decision rules settle it: apply the remedy and the smallest further change that removes the problem from every site, and record the choice in `assumptions`. The re-read of earlier review findings doesn't apply: the contract block carries no earlier rounds.
- Checks: instead of step 6's commands, follow the contract block's tool rules. When they give a check command (`prodcaptain check <id>`, by its full path), run each registered check with it before writing the handoff, exactly as given, and fix what fails. A `NOT_APPLICABLE` check is skipped; report an optional check that fails. If a required check still fails and you can't fix it, hand off `done` with the failure in the `summary`, never `blocked`. When they say to run no checks, run none, and say so in the `summary`. The tool rules also say whether checks run after this step. Run no other test command.
- Skip the rest of steps 6–10 (secret scan, commit, push, DB detection commands, PR comment), and run no `git` or `gh` writes. They are not this step's work: a workflow that delivers the change does them itself (`prodcaptain`'s `deliver` steps), the scan included.
- Write the handoff to the path on the contract block's `Output:` line (never a path of your own) per the handoff schema the contract block shows, with every field present, and check it as the block says: `status` (`done` or `blocked`), `reason` (`null` when done), `summary` (each check you ran and its result, and the test notes from step 5 when tests changed), `addressed_ids[]` (only accepted IDs actually applied), `db_changes[]`, `operator_actions[]`, `assumptions[]` and `follow_ups[]` (as the contract block's decision rules say; `[]` when there are none), and the delivery evidence of this remediation:
  - `guide_disposition`: `{"status": "updated", "detail": "<the user guide's path and the sections changed>"}`, or `{"status": "not_needed", "detail": "<why the fix needs no guide change>"}`; `null` only when blocked.
  - `production_evidence[]`: for each production criterion the fix touches and its checks verify, `{"requirement", "verification", "result"}`: the criterion (its ID and name), the registered check ID that verifies it (and the test within it), and what that check asserts when it passes. The evidence is the factory's certified result for that check, which the readiness comment lists; never report the outcome of your own `prodcaptain check` run as the `result`.
  - `release_checks_due[]`: for each production criterion the fix touches whose verification runs later (at the phase's end or before release), `{"requirement", "verification", "timing"}`.

  Each is `[]` when there are none. The readiness comment shows all three.
- A finding no file edit fixes is still fixed in this round, through the handoff's `review` (null when every remedy is a file edit); never with `gh` or a `git` write, and never `blocked` for it:
  - A finding about the pull request's description: write the Summary of ProdCaptain's block of the description as it must read, in full, as `review.description`. The block holds the issue's closing keyword or `Part of #<n>`, the criteria not confirmed and the evidence; ProdCaptain writes them. The description as it is is `pr-body.md` in the agents' run folder: the latest `verify-<n>/` one, else `review/`. ProdCaptain writes it, and the verifier checks it there.
  - A finding about one line of another section of ProdCaptain's block, such as a false line under **Production evidence**: give `review.corrections`, `{"finding_id", "section", "line", "replacement"}` per edit: the accepted finding's ID, the section's title, the exact existing line as `pr-body.md` shows it, and its replacement line, or `null` to remove it. ProdCaptain applies it only when the finding is accepted, the section isn't **Criteria not confirmed** and the line matches exactly once; otherwise it leaves the line alone and says why in `description-skipped.txt` beside `pr-body.md`. Write no other change to the block's sections.
  - A finding whose remedy is evidence, such as the result of a command the issue names: run the command, and give its result as `review.proof`, `{"finding_id", "evidence"}`. Change no file for it: a round with proof and no file change commits nothing.
  - A finding all that is left of which is evidence for an acceptance criterion that no step of the run can produce, such as a device screenshot where the project registers no check that takes one: give it as `review.missing_evidence`, `{"finding_id", "criterion", "missing", "why"}`. Never for evidence a registered check can produce, a mobile check included, and never for a finding a file edit can still fix. The verifier decides whether it becomes a criterion not confirmed.
  - A finding no step can fix, which needs the operator: give it as `review.operator_needed`, `{"finding_id", "action"}`, the exact work to do. Fix the other findings all the same, and hand off `done`.

  A round with no file change, no proof and no description resolves nothing.
- The fix uses only the technologies of the technology set: the `architecture` role document's `## Technology set` section, each member only for the components it owns there; without that section, the technologies the `architecture` document explicitly adopts, each for the components it gives it, as `feature-intake` reads it; without an `architecture` document, the set is empty. A fix that needs a language, framework, service or tool outside it, or a member for components it does not own, is `status: "blocked"` with `reason: "out-of-set technology: <name>"`, and the run parks as `blocked`; there is no gate to pass it. Ordinary libraries within an approved language are not members, so never out-of-set technologies: they stay under normal dependency review and the security baseline.
- A contract edit an accepted finding needs, to a `context.docs[]` document or a new ADR under the `adr_dir` role, is made in this fix and listed in the `summary`: the pull request is approved before it is merged. It is no blocker, unless the contract documents are another project's (the contract block says so).
- If an accepted finding can't be applied (a needed edit outside `allowed_paths` or inside `deny_paths`, a missing input, a fix that contradicts a cited journey step or changes or drops a `SEC-<n>`, a contract edit of another project's documents), write `status: "blocked"` with a `reason` and stop. An ambiguity is never such a reason.
- The `Small Output Format` does not apply.

## Core Rules

- Do not modify git history.
- Do not switch to a new feature branch.
- Stay on the current PR or issue branch.
- The base branch is explicit: the input, else profile `github.base_branch`, else the open PR's base branch, else stop and ask.
- Do not implement rejected or speculative suggestions; stop and ask when an accepted one is unclear.
- Stop if a changed path is outside `allowed_paths` or inside `deny_paths`, if tests or the push fail, or if the secret scan is refused, fails or is incomplete. Report a failed PR update when it matters to the task.
- Apply an accepted security finding (one citing a `SEC-<n>` or a secret-scan hit) like any other accepted item.
- Keep the solution proportional to the accepted feedback.
- Prefer the simplest production-safe change that resolves the accepted review point.
- Update tests when behavior or coverage should change.
- Use the Minimal Prompt Envelope and Minimal Diff Template from `.claude/templates.md` if available.
- Final reply must follow the `Small Output Format` (step 12) exactly.
- **SQL surface rule (mandatory):** if the accepted suggestions require any database change — new migration file, ad-hoc SQL, stored-procedure redeploy, manual data backfill, access-policy change, role grant — the SQL **must** be (a) committed to the branch (typically as a migration file matching profile `db.migration_globs`), (b) referenced in the PR update comment under a "DB changes" line with the exact command(s) to apply, and (c) surfaced verbatim in the final assistant reply. Never leave the operator to discover required SQL by reading the diff. If there are no DB changes, the final reply must say so explicitly (`SQL to run: none`).

## Token economy

- Batch independent read-only commands (preconditions, lookups, contract sections) into one shell call.
- Ask `gh` only for the fields you use (`--json <fields>`, `--jq`); never print raw API JSON.
- Read a cited document at its section (`sed -n '/^## <section>$/,/^## /p' <path>`), not whole.
- Don't print back what this session wrote: check your own changes with `git status` and `git diff --stat`.
- Never skip a contract read, check, scan or approval to save tokens.

## Workflow

### 1. Confirm Branch Context

- Work on the current branch.
- Do not create a new branch.
- Resolve the base branch: the input, else profile `github.base_branch`, else the open PR's base branch (`baseRefName`), else stop and ask.
- If on the base branch, stop and ask before doing anything.
- If the PR's base differs from a base taken from the input or the profile, stop and ask.
- If there is no active PR, continue with implementation but skip the PR update step.

Suggested checks:

```bash
CURRENT_BRANCH="$(git rev-parse --abbrev-ref HEAD)"
PR_BASE="$(gh pr view --json state,baseRefName --jq 'select(.state=="OPEN") | .baseRefName' 2>/dev/null || true)"
BASE="<input, else profile github.base_branch, else $PR_BASE, else the user's answer>"
git fetch origin "$BASE"
git status --porcelain --untracked-files=all   # changes already present before you edit
```

If the working tree already has changes, stop and ask.

### 2. Review Accepted Suggestions Against Current Changes

- Read the accepted suggestions carefully.
- Compare them against the current branch state.
- Review the diff first.
- Keep scope tight to the accepted items only.
- Write down the invariant each accepted item restores: the rule that must hold on every path, not the reported symptom. State it without naming the fix's mechanism: "a revision never files a second issue for an item", not "the issue carries this revision's marker". Take it from the challenge decision when it has one (in factory mode, the `invariant` of each accepted finding). The invariant tells you which other sites to check for the item's problem; it adds no work of its own.

### 3. Inspect the Diff

Read the diff against the base before making changes: the stat first, then the full diff of the paths the accepted items name and of any other path the fix depends on:

```bash
git diff --stat "origin/$BASE...HEAD"
git diff "origin/$BASE...HEAD" -- <path> [<path>...]
```

### 4. Plan Before Editing

Create a short implementation plan mentally or in a local note:

- accepted suggestion: its problem, its remedy and its invariant
- every site where the same problem occurs (step 5)
- every state that can reach those sites (step 5)
- target files
- smallest viable fix that removes the problem from every site and applies the remedy
- the test that fails without the fix

Keep total touched paths as small as practical.

### 5. Implement

- Apply only the accepted suggestions. The work for each one is the problem it reports, at every site where it occurs, not only at the cited line, and its accepted remedy. Before editing, use the invariant to search the code for every other site with the same defect (the same function, the same pattern, the same call to the same tool or API) and fix each one that has it. Search the whole repository: never limit the search to the package, file or function the finding names. That is part of the accepted fix, not a refactor. A different case, outside that problem and remedy, is not, even when the invariant covers it: don't fix or test it, and report it in the PR update (the handoff `summary` in factory mode). For a site you leave unchanged, say why. List the sites checked and fixed in the PR update.
- When the fix depends on state (a status, a flag, a marker, a record), list every way an entity can reach each state the fix reads, not only the one the finding reproduced: how it was created (new or reused), its status, and whether that status changed before, during or after the run. The fix removes the problem for each, and the tests cover each. A rule that reads data some of those entities never get (a marker only new items carry) doesn't hold for them: record the missing data in the same fix instead.
- If the remedy given leaves the reported problem in place at any site, stop and ask; don't ship a partial fix.
- Avoid opportunistic refactors beyond those sites.
- Keep production complexity flat or lower whenever possible.
- Before writing new logic, reuse what the project already has for the same job, such as a validation, a parser or a command's text.
- Keep test changes focused. Before adding a test, read the tests nearest the changed code and extend a suitable existing case first. Choose the smallest scope that exercises the behavior; use integration coverage when the interaction between components is itself the contract, rather than mocking one side of it.
- Add a new mock, fixture, helper or service setup only when no existing one fits, and justify each material one in the test notes below.
- Write tests that pass when run in parallel and in any order. Before adding one, read how the project runs its tests (job count, which groups run concurrently, the setup helpers). Keep each test's state in its own temporary directory or under a unique name, and take home, config, port and database setup from the project's helpers; never write global config or a fixed shared path. Wait on a condition, never a fixed sleep, and fix time and randomness where a result depends on them.
- Assert observable behavior, not implementation details, and make a failure show what was expected and what was found. Show that each new test case fails without the change it covers; one failing case per test is not enough. For a bug fix, check that the new test fails without the fix: set the fix aside (for example `git stash push -- <path>`), run the test and see each new case fail, restore the fix and see it pass, and say so in the test notes. A test that passes without the fix proves nothing: fix the test, and when the cause is a fake, stub or fixture that behaves differently from the real tool it stands in for, correct the fake in the same commit. When the finding gives reproduction steps with a real tool that is installed, rerun them after the fix as well.
- For each refusal or error the fix adds or changes, the test follows the recovery step it tells the operator, and checks that the refusal clears. A recovery step that leads back to the same refusal, or to a refusal by a later step, is a bug.
- Outside factory mode, before running the tests, re-read this PR's earlier review findings and check that the diff doesn't break any of their invariants again.

Test notes: when tests change, name the behavior each added test group protects, and the reason for each material new mock, fixture, helper or service setup. They go in the PR update's `Tests` section, or the handoff `summary` in factory mode.

### 6. Run Tests

When a profile exists and lists `checks[]`, run each `command` within its `timeout_s`. A failing `required` check stops the work. Report a check with a `not_applicable_reason` as not applicable, with that reason.

Without a profile, or with no `checks[]`, run the smallest relevant test command first, then expand only if needed. Preferred order:

```bash
if [ -f Makefile ] && grep -q '^test:' Makefile 2>/dev/null; then
  make test
elif [ -f package.json ]; then
  npm test
elif [ -f pytest.ini ] || [ -f pyproject.toml ]; then
  pytest
else
  echo "No known test command found."
  exit 1
fi
```

If tests fail, stop and report `FAIL`.

**Secret scan.** When the `architecture` role document has a `## Security` section, run the secret scan before staging anything. It is `prodcaptain secret-scan`, the scan of the `security-baseline` skill; never copy its patterns. Run it from the worktree root, as one command on its own:

```bash
prodcaptain secret-scan
```

- `PASS` is only a completed run that exits 0 and prints nothing.
- `NOT RUN` means only that `prodcaptain` is not installed. A refused, failed or incomplete scan blocks the commit.
  - Not installed: `command -v prodcaptain` finds nothing. Confirm it before reporting `NOT RUN — prodcaptain not installed`; if that can't be confirmed, the scan is incomplete.
  - Refused (a denied or rejected command), failed (any output, or an exit other than 0) or incomplete (no exit status): don't stage, commit or push. Never work around it with your own search or a copy of its patterns, and never report it as `NOT RUN`. Report `secret scan: FAIL — <reason>` and stop.
- With exit 1, each line on stdout is a hit; the `prodcaptain: … (secret_found)` line on stderr is not one. Report each hit as `path:line` only; never open the hit's line or print its value. The operator removes the secret (and rotates it if it was ever committed), then reruns the scan.
- `NOT RUN` is never a pass. Report it in the PR update and the final output's `Security` line.

### 7. Commit

Commit the accepted review changes on the current branch. Do not rewrite previous commits.

Stage only the paths you changed for the accepted items, that fall inside profile `allowed_paths` (when set) and outside `deny_paths` (always `.factory/`, `.env*`, `*.pem`, `*.key`). For any other changed or untracked path, stop and ask. Never stage the whole tree.

```bash
git status --porcelain --untracked-files=all
git add -- <path> [<path>...]
git commit -m "fix: address accepted review feedback"
```

### 8. Push

Push the current branch:

```bash
git push
```

### 9. Detect DB Changes

Before updating the PR, find the database changes the operator must apply. Use profile `db.migration_globs`; the generic default is `**/migrations/**` and `**/*.sql`.

```bash
git diff --name-only "origin/$BASE...HEAD" -- ':(glob)**/migrations/**' ':(glob)**/*.sql'
```

Also account for ad-hoc SQL that may not live in a migration file (stored-procedure redeploys, manual backfills, role grants, access-policy changes). For each required action, record one line: `<file or "ad-hoc"> — <one-line what it does> — <how to apply>`.

```bash
DB_CHANGES="$(...)"   # multi-line; use "None." if there are no DB changes
```

### 10. Update PR

If the current branch has a PR, post a compact update describing:

- why the review suggestions were accepted
- what changed
- what was tested
- which DB changes (if any) the operator must apply

Suggested commands:

```bash
PR_URL="$(gh pr view --json url --jq .url 2>/dev/null || true)"
CHANGED_PATHS="$(git show --name-only --format= HEAD)"

if [ -n "$PR_URL" ]; then
  gh pr comment --body "$(cat <<EOF
Addressed accepted review feedback.

Reason:
- Applied the accepted suggestions that improved correctness, safety, or maintainability without expanding scope.

Overview:
$(echo "$CHANGED_PATHS" | sed 's/^/- /')

Invariant:
- <ID>: <the rule the problem broke>

Same-pattern sites:
- checked: <sites>; fixed: <sites>; left: <site — reason, or none>
- other cases found, not fixed: <case — site, or none>

DB changes:
$DB_CHANGES

Tests:
- <command run> — <one-line result>
- <test notes, or: no test changes>

Secret scan: <PASS | NOT RUN — prodcaptain not installed | not applicable: no Security section>
EOF
)"
fi
```

### 11. Check the Final Diff

Confirm that the new commit holds only the paths of the accepted changes. This session wrote them, so read a path's full diff only when the stat shows something unexpected:

```bash
git show --stat --format=%H HEAD
```

### 12. Final Output (Small Output Format)

Return only the block below. **Always include the `SQL to run` line**, even when there are no DB changes (`none`). When non-empty, list each migration file or ad-hoc statement plus how to apply it. If there are multiple, expand into a fenced block under the line:

```md
- Branch: <branch>
- Commit: <sha>
- PR: <url>
- Test: PASS/FAIL — <one line>
- Security: secret scan PASS | FAIL — <reason> | NOT RUN — prodcaptain not installed | not applicable: no Security section
- SQL to run: none | <path/to/migration.sql> — apply with <command>
- Note: <optional one-line rollback hint>
```
