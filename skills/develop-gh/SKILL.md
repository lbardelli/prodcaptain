---
name: develop-gh
description: Implement a GitHub issue on a new feature branch, push changes, and open a pull request with gh CLI. Use this when asked to take a GitHub issue through implementation end-to-end with safe git hygiene, compact prompts and diffs, and a strict final status format.
version: 1.3.0
capabilities: [read-repo, edit-repo, git-write, github-read, github-write]
requires:
  - { path: .claude/templates.md, optional: true }
---

# Develop GH

Implement a GitHub issue in a new feature branch cut from an explicit base, and open a PR for review using `gh`.

## Usage

`/develop-gh <issue-number> [owner/repo] [base-branch]`

Examples:
- `/develop-gh 12`
- `/develop-gh #12`
- `/develop-gh 12 <owner>/<repo> <base-branch>`

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it overrides the rest of this skill:

- Do only the contract reading (step 3), the issue brief (step 5), the implementation (step 6) and the registered checks below. Take the issue, base, paths, contract documents and context from the contract block and its input manifest.
- Checks: instead of step 7, follow the contract block's tool rules. When they give a check command (`prodcaptain check <id>`, by its full path), run each registered check with it before writing the handoff, exactly as given, and fix what fails. A `NOT_APPLICABLE` check is skipped; report an optional check that fails. If a required check still fails and you can't fix it, hand off `done` with the failure in the `summary`, never `blocked`. When they say to run no checks, run none, and say so in the `summary`. The tool rules also say whether checks run after this step. Run no other test command.
- Run no secret scan, commit, push or PR step, and no `git` or `gh` writes. They are not this step's work: a workflow that delivers the change does them itself (`prodcaptain`'s `deliver` steps), the scan included.
- A contract edit the work needs (see Contract rules) is made in this change, and listed in the `summary`. Work that contradicts a contract (see Contract rules) is `status: "blocked"` with `reason: "contradicts the contract: <path>#<section>"`.
- An out-of-set technology (see Contract rules) is `status: "blocked"` with `reason: "out-of-set technology: <name>"`. The run parks as `blocked`; there is no gate to pass it.
- Write the handoff to the path on the contract block's `Output:` line (never a path of your own) per the handoff schema the contract block shows, with every field present, and check it as the block says: `status` (`done` or `blocked`), `reason` (`null` when done), `summary` (each check you ran and its result, and the test notes from step 6 when tests changed), `addressed_ids[]` (empty for an issue implementation), `db_changes[]`, `operator_actions[]`, `assumptions[]` and `follow_ups[]` (as the contract block's decision rules say; `[]` when there are none), and the delivery evidence:
  - `guide_disposition`: `{"status": "updated", "detail": "<the user guide's path and the sections changed>"}`, or `{"status": "not_needed", "detail": "<why the change needs no guide change>"}`; `null` only when blocked. ProdCaptain puts it in the PR body.
  - `production_evidence[]`: for each production criterion of the issue that this change's checks verify, `{"requirement", "verification", "result"}`: the criterion (its ID and name), the registered check ID that verifies it (and the test within it), and what that check asserts when it passes. The evidence is the factory's certified result for that check, which the readiness comment lists; never report the outcome of your own `prodcaptain check` run as the `result`.
  - `release_checks_due[]`: for each production criterion of the issue whose verification runs later (at the phase's end or before release), `{"requirement", "verification", "timing"}`.

  Each is `[]` when there are none. The readiness comment shows all three.
- If the work can't be completed (a needed edit outside `allowed_paths` or inside `deny_paths`, a missing input), write `status: "blocked"` with a `reason` and stop.
- Ambiguous requirements are never a reason for `blocked`, and step 6's "stop and ask" doesn't apply: settle them with the contract block's decision rules and go on.
- The `Small Output Format` does not apply.

## Contract rules

The contract is what step 3 reads: the documents cited in the issue's "Contract refs" section, the `## Security` section of the `architecture` role document and the technology set.

- The change must meet every journey step it cites and every `SEC-<n>` it touches.
- The **technology set** is the `architecture` role document's `## Technology set` section, each member only for the components it owns there; without that section, the technologies the `architecture` document explicitly adopts, each for the components it gives it, as `feature-intake` reads it; without an `architecture` document, the set is empty. The change uses only the technologies of that set. A language, framework, service or tool outside it, or a member serving components it does not own, is an **out-of-set technology**: stop, natively naming it and asking; in factory mode, block (see Factory Mode). Ordinary libraries within an approved language are not members, so never out-of-set technologies: they stay under normal dependency review and the security baseline. The set changes only through `feature-intake`, `contract-doc-update` and a milestone run's round (`milestone-contracts`).
- A **contract edit** is an edit the work needs to a `context.docs[]` document, a new ADR under the `adr_dir` role included, because the issue asks for it or the change makes the document out of date. Make it in this branch, with the code that needs it, and name each edited document and section in the PR body's `Contract` section (in factory mode, in the handoff `summary`). The pull request is then approved before it is merged: ProdCaptain compares its files with the contract documents, and never auto-merges one that changes them.
- A **part to be filled in later** is the text between `<!-- prodcaptain:later <id> -->` and `<!-- prodcaptain:end <id> -->` in a contract document: a milestone run's round approved the text around it, and the line between the markers says which issue fills it in, and with what. When this issue fills it in, change only what is between the two markers, and keep both. That edit needs no other approval; any other edit to the document is a contract edit.
- Work **contradicts the contract** when it contradicts a cited journey step, or changes or drops a `SEC-<n>`, or when it needs a contract edit and the contract documents are those of another project (the contract block says so). Stop: natively, name the path and section and ask; in factory mode, block (see Factory Mode).
- A missing role or a cited path that doesn't exist is reported, never invented. Natively, stop and ask.

## Operating Rules

- Never develop on the base branch, and never check it out to develop.
- The base branch is explicit: the input, else profile `github.base_branch`, else stop and ask.
- Abort immediately if the working tree is dirty.
- Abort if `gh` is unavailable or unauthenticated.
- Abort if issue lookup fails.
- Abort if a required check or test fails.
- Abort on work that contradicts the contract (see Contract rules), and on any secret-scan hit or a refused, failed or incomplete scan.
- Abort if branch creation, push or PR creation fails, or a changed path is outside `allowed_paths` or inside `deny_paths`.
- If `.claude/templates.md` exists, reuse its Minimal Diff Template.
- Final reply must follow the `Small Output Format` (step 12) exactly.
- **SQL surface rule (mandatory):** if the work requires any database change — new migration file, ad-hoc SQL, stored-procedure redeploy, manual data backfill, access-policy change, role grant — the SQL **must** be (a) committed to the PR (typically as a migration file matching profile `db.migration_globs`), (b) referenced in the PR body under a "DB changes" section with the exact command(s) to apply, and (c) surfaced verbatim in the final assistant reply. Never leave the operator to discover required SQL by reading the diff. If there are no DB changes, the final reply must say so explicitly (`SQL to run: none`).

## Token economy

- Batch independent read-only commands (preconditions, lookups, contract sections) into one shell call.
- Ask `gh` only for the fields you use (`--json <fields>`, `--jq`); never print raw API JSON.
- Read a cited document at its section (`sed -n '/^## <section>$/,/^## /p' <path>`), not whole.
- Don't print back what this session wrote: check your own changes with `git status` and `git diff --stat`.
- Never skip a contract read, check, scan or approval to save tokens.

## Workflow

### 1. Preconditions

Run:

```bash
git rev-parse --is-inside-work-tree >/dev/null || { echo "Not in a git repo"; exit 1; }
command -v gh >/dev/null || { echo "gh CLI is required"; exit 1; }
gh auth status >/dev/null || { echo "gh CLI is not authenticated"; exit 1; }

if [ -n "$(git status --porcelain)" ]; then
  echo "Working tree has uncommitted changes. Aborting."
  exit 1
fi

git fetch --all --prune
```

### 2. Resolve Inputs

Normalize the issue number. Resolve the repo (input, else profile `github.repo`, else ask) and the base branch (input, else profile `github.base_branch`, else stop and ask).

```bash
ISSUE_NUM="$(echo "$1" | sed 's/^#//')"
REPO="<input, else profile github.repo, else the user's answer>"
BASE="<input, else profile github.base_branch, else the user's answer>"

if [ -z "$ISSUE_NUM" ]; then
  echo "Usage: /develop-gh #<issue> [owner/repo] [base-branch]"
  exit 1
fi

git rev-parse --verify --quiet "origin/$BASE" >/dev/null || { echo "Base origin/$BASE not found"; exit 1; }

echo "Repo: $REPO   Base: $BASE   Issue: #$ISSUE_NUM"
```

### 3. Read Issue and Contract

Fetch the issue once, with the preconditions and inputs in the same shell call. Keep run files under `.factory/runs/<id>/` (`<id>` is `issue-<n>` when run manually), with `.factory/` in the local exclude file. The snapshot is saved there because shell variables don't survive between calls:

```bash
EXCLUDE="$(git rev-parse --git-common-dir)/info/exclude"
mkdir -p "$(dirname "$EXCLUDE")"
grep -qxF '.factory/' "$EXCLUDE" 2>/dev/null || printf '\n.factory/\n' >> "$EXCLUDE"
mkdir -p ".factory/runs/issue-$ISSUE_NUM"
ISSUE_FILE=".factory/runs/issue-$ISSUE_NUM/issue.json"

gh issue view "$ISSUE_NUM" --repo "$REPO" --json number,title,body,url >"$ISSUE_FILE" || { echo "Issue lookup failed"; exit 1; }
TITLE="$(jq -r .title "$ISSUE_FILE")"
BODY="$(jq -r .body "$ISSUE_FILE")"
jq -r '"# Issue #\(.number) — \(.title)\nURL: \(.url)\n\n\(.body)"' "$ISSUE_FILE"
```

Then read the contract, not just the body:

- **Contract refs.** List the refs in the issue's "Contract refs" section, one per line in the fixed form `- <role> \`<path>[#<section>]\` sha256:<64 hex>`:

  ```bash
  printf '%s\n' "$BODY" | sed -n '/^## Contract refs$/,/^## /p' |
    grep -E '^- [a-z_]+ `[^`#]+(#[^`]+)?` sha256:[0-9a-f]{64}$'
  ```

  Read each cited document, at its section when one is given. If a cited file's `shasum -a 256` differs from the ref, the document changed after the issue was filed: before implementing, name each changed path and ask whether to continue or stop, then record the answer in the PR body. In factory mode the factory's contract check has already blocked a changed ref whose current revision is not approved. No section means no refs.
- **Security.** Read the `## Security` section of the `architecture` role document, and note each `SEC-<n>` the change touches. Without that section, the Security rules don't apply; say "no Security section".
- **Technology set.** Read the technology set (see Contract rules): the `## Technology set` section of the `architecture` role document, or, without that section, the technologies the document explicitly adopts.

Apply the Contract rules from here on.

### 4. Create Feature Branch

Use a deterministic, sanitized branch name:

```bash
SLUG="$(echo "$TITLE" | tr '[:upper:]' '[:lower:]' | perl -pe 's/[^a-z0-9]+/-/g; s/^-+|-+$//g' | cut -c1-50)"
BRANCH="feat/issue-${ISSUE_NUM}-${SLUG}"

git switch --no-track -c "$BRANCH" "origin/$BASE"
```

### 5. Create Local Issue Brief

Write `.factory/runs/<id>/issue.md` from the snapshot step 3 saved, never from a second `gh` call: the brief then holds the same body whose contract refs were checked, and nothing is retyped. In factory mode, render it from the issue in the contract block's input manifest. Its acceptance criteria are the issue's checkbox lines; when the body has none, add every criterion to that section by hand:

```bash
ISSUE_NUM=<n>
ISSUE_FILE=".factory/runs/issue-$ISSUE_NUM/issue.json"
[ -s "$ISSUE_FILE" ] || { echo "No issue snapshot at $ISSUE_FILE: run step 3"; exit 1; }
jq -r '
  "# Issue #\(.number) — \(.title)\nURL: \(.url)\n\n## Original description\n\(.body)\n\n## Acceptance criteria\n"
  + ([.body | splits("\r?\n") | select(test("^\\s*- \\[[ xX]\\] ")) | sub("^\\s*- \\[[ xX]\\] "; "- [ ] ")] | join("\n"))
  + "\n\n## Done\n- [ ] Code updated\n- [ ] Tests updated\n- [ ] Relevant docs or notes updated if needed"' \
  "$ISSUE_FILE" >".factory/runs/issue-$ISSUE_NUM/issue.md"
```

### 6. Implement

- Make the smallest sufficient code and test changes.
- Before writing new logic, reuse what the project already has for the same job, such as a validation, a parser or a command's text.
- When the issue reports a defect, search the whole repository for other sites with the same problem and fix each one. Never limit the search to the package, file or function the issue names.
- Update tests with the implementation.
- Keep test changes focused. Before adding a test, read the tests nearest the changed code and extend a suitable existing case first. Choose the smallest scope that exercises the behavior; use integration coverage when the interaction between components is itself the contract, rather than mocking one side of it.
- Add a new mock, fixture, helper or service setup only when no existing one fits, and justify each material one in the test notes below.
- Write tests that pass when run in parallel and in any order. Before adding one, read how the project runs its tests (job count, which groups run concurrently, the setup helpers). Keep each test's state in its own temporary directory or under a unique name, and take home, config, port and database setup from the project's helpers; never write global config or a fixed shared path. Wait on a condition, never a fixed sleep, and fix time and randomness where a result depends on them.
- Assert observable behavior, not implementation details, and make a failure show what was expected and what was found.
- Show that each new test case fails without the change it covers; one failing case per test is not enough. For a bug fix, check that the new test fails without the fix: set the fix aside (for example `git stash push -- <path>`), run the test and see each new case fail, restore the fix and see it pass, and say so in the test notes. A case that passes without the change proves nothing: fix the case. In factory mode, never set a change aside in the worktree, where an interrupted run would lose it: say in the test notes that the cases were not run without the change.
- For each refusal or error the change adds, the test follows the recovery step it tells the operator, and checks that the refusal clears. A recovery step that leads back to the same refusal, or to a refusal by a later step, is a bug.
- If the issue requirements are ambiguous, stop and ask before proceeding (in factory mode, see Factory Mode).
- Meet every cited journey step and every `SEC-<n>` the change touches. Make a contract edit the work needs in this branch, and stop on work that contradicts the contract (see Contract rules).

Test notes: when tests change, name the behavior each added test group protects, and the reason for each material new mock, fixture, helper or service setup. They go in the PR body's `Test updates` line, or the handoff `summary` in factory mode.

### 7. Run Checks

When a profile exists and lists `checks[]`, run each `command` within its `timeout_s`. A failing `required` check stops the work. Report a check with a `not_applicable_reason` as not applicable, with that reason.

Without a profile, or with no `checks[]`, use the first applicable command:

```bash
if [ -f Makefile ] && grep -q '^test:' Makefile 2>/dev/null; then
  make test
elif [ -f package.json ]; then
  npm test
elif [ -f pytest.ini ] || [ -f pyproject.toml ]; then
  pytest
else
  echo "No known test command found. Ask before proceeding."
  exit 1
fi
```

If checks fail, stop.

**Secret scan.** When the `architecture` role document has a `## Security` section, run the secret scan before staging anything. It is `prodcaptain secret-scan`, the scan of the `security-baseline` skill; never copy its patterns. Run it from the worktree root, as one command on its own:

```bash
prodcaptain secret-scan
```

- `PASS` is only a completed run that exits 0 and prints nothing.
- `NOT RUN` means only that `prodcaptain` is not installed. A refused, failed or incomplete scan blocks the commit.
  - Not installed: `command -v prodcaptain` finds nothing. Confirm it before reporting `NOT RUN — prodcaptain not installed`; if that can't be confirmed, the scan is incomplete.
  - Refused (a denied or rejected command), failed (any output, or an exit other than 0) or incomplete (no exit status): don't stage, commit or push. Never work around it with your own search or a copy of its patterns, and never report it as `NOT RUN`. Report `secret scan: FAIL — <reason>` and stop.
- With exit 1, each line on stdout is a hit; the `prodcaptain: … (secret_found)` line on stderr is not one. Report each hit as `path:line` only; never open the hit's line or print its value. The operator removes the secret (and rotates it if it was ever committed), then reruns the scan.
- `NOT RUN` is never a pass. Report it in the PR body and the final output.

### 8. Commit

Commit only after checks pass and the secret scan is `PASS`, `NOT RUN` (scanner not installed) or not applicable. List every changed path:

```bash
git status --porcelain --untracked-files=all
```

Stage only the paths this issue changed, that fall inside profile `allowed_paths` (when set) and outside `deny_paths`. For any other changed or untracked path, stop and ask. Never stage the whole tree.

```bash
git add -- <path> [<path>...]
git commit -m "feat: implement #$ISSUE_NUM - $TITLE"
```

### 9. Check the Commit and Push

Check that the commit holds exactly the paths this issue changed, then push. This session wrote the changes, so read the full diff of a path only when the stat shows something unexpected:

```bash
git diff --stat "origin/$BASE...HEAD"
git push -u origin "$BRANCH"
```

### 10. Detect DB Changes

Before opening the PR, find the database changes the operator must apply. Use profile `db.migration_globs`; the generic default is `**/migrations/**` and `**/*.sql`.

```bash
git diff --name-only "origin/$BASE...HEAD" -- ':(glob)**/migrations/**' ':(glob)**/*.sql'
```

Also look for ad-hoc SQL in the description or implementation notes (stored-procedure redeploys, manual backfills, role grants, access-policy changes) that may not live in a migration file. Capture each required action as a one-line entry: `<file or "ad-hoc"> — <one-line what it does> — <how to apply>`.

Record this list for reuse in the PR body and the final output:

```bash
DB_CHANGES="$(...)"   # multi-line; use "None." if there are no DB changes
```

### 11. Open Pull Request

Create a PR with deterministic structure. Include a **DB changes** section even when empty (write `None.` so reviewers see the explicit signal):

```bash
gh pr create \
  --repo "$REPO" \
  --base "$BASE" \
  --head "$BRANCH" \
  --title "$TITLE" \
  --body "$(cat <<EOF
Closes #$ISSUE_NUM

## Summary
- Brief summary of the change

## Changes
- Key implementation changes
- Test updates: <per added test group, the behavior it protects; the reason for each material new mock, fixture, helper or service setup; or none>
- Docs or notes updates if needed

## DB changes
$DB_CHANGES

## Contract
- Refs read: <path#section per contract ref, or none>
- Contract edits: <path#section per edited contract document, each needing approval before merge, or none>
Security: <SEC-1, SEC-4 applied | none touched | no Security section>

## Test Results
- <command run>
- <one-line result>
- Secret scan: <PASS | NOT RUN — prodcaptain not installed | not applicable: no Security section>

## Acceptance Criteria
- [ ] Every criterion mapped from the issue

## Rollback Plan
Revert this PR if needed. If DB changes were applied, list the manual rollback SQL here.
EOF
)"
```

### 12. Final Output (Small Output Format)

Return only the block below. **Always include the `SQL to run` line**, even when there are no DB changes (`none`). When non-empty, list each migration file or ad-hoc statement plus how to apply it. If there are multiple, expand into a fenced block under the line:

```md
- Branch: <branch>
- Commit: <sha>
- PR: <url>
- Test: PASS/FAIL — <one line>
- Security: <SEC-<n> applied | none touched | no Security section>; secret scan PASS | FAIL — <reason> | NOT RUN — prodcaptain not installed | not applicable
- SQL to run: none | <path/to/migration.sql> — apply with <command>
- Note: No changes were made on the base branch; all work happened on the feature branch.
```
