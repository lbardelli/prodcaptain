---
name: onboard-project
description: Bring an existing GitHub project into the factory from an evidence-backed assessment of what is built, released and in progress. Coordinates a pinned assessment, an operator interview, the security baseline, contract drafts, revision-bound approval, profile verification or activation, and a handoff to one chosen goal or issue. Use for a project that already has software, history or a backlog. Greenfield projects use project-intake --greenfield.
version: 1.0.0
capabilities: [read-repo, edit-repo, github-read, interactive]
requires:
  - { path: ../research-codebase/SKILL.md, optional: false }
  - { path: ../project-intake/SKILL.md, optional: false }
  - { path: ../security-baseline/SKILL.md, optional: false }
  - { path: ../contract-doc-update/SKILL.md, optional: false }
---

# Onboard Project

Take an existing project from what its repository and backlog show to approved contracts, a verified local profile and a native handoff for one goal or issue.

## Usage

`/onboard-project [run-id]`

A run ID resumes the run in `.factory/onboarding/<run-id>/`. Without one, list the existing runs and ask whether to resume one or start.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill uses `github.repo`, `github.base_branch`, `github.labels`, `github.milestones`, `github.project`, `context.docs[]`, `context.plans_dir`, `checks[]`, `require_contract_approval` and `lifecycle`.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it runs as an interactive step of ProdCaptain's `onboard-project` workflow. The block overrides the rest of this skill. The first word of its arguments names the step:

- **`assess`:** the assessment and the interview (steps 2 and 3), for the repository and the base commit the arguments name.
  - Skip step 1. The workflow pinned the base commit, and the checkout's HEAD is at it.
  - Read the research and the GitHub evidence from the input manifest. ProdCaptain ran step 2's reads into that file, so an unverified read stays unverified.
  - Write the assessment in step 2's format at the path the arguments name, with its `Repository: <owner/name>` and `Base: <branch> @ <sha>` lines, which ProdCaptain checks.
  - Review the readiness table with the operator, and interview them as step 3 says. Record each disposition, the technology-set decisions and the repository-wide tooling default in the table.
  - Leave `## Approvals` empty: the setup's contracts gate is its one approval.
  - On a reassessment, list every stale document and every proposed contract change, technology-set changes included, under `## Next step`.
  - **Contract setup.** When the arguments say that the profile maps no contract documents, have the operator choose where the contracts are, and write the choice at the path the arguments name, as one JSON document. ProdCaptain records it in the profile, then drafts and approves the contracts in its own steps:
    - `{"choice": "create"}`: the brief, journeys, architecture, roadmap and ADR folder, at their usual paths, drafted from this assessment, the research and the security report.
    - `{"choice": "map", "docs": [{"role": "architecture", "path": "docs/design.md"}]}`: the documents the project already has, each with its role (`brief`, `user_journey`, `customer_journey`, `system_design`, `architecture`, `adr_dir` or `roadmap`).
    - `{"choice": "link", "project": "<profile id>"}`: another ProdCaptain project holds them, such as a design repository. Offer the projects from the profiles list in the input manifest first, the related ones before the rest. Never ask the operator to create a profile for a project that list holds.
  - When the arguments say that another ProdCaptain project holds the contracts, read them there, and propose their changes for a run of that project.
- **`handoff`:** the hand-off (step 5), after the contracts gate and the profile's verification. Propose the goals, and have the operator choose one goal or one open issue of the repository. Write the hand-off at the path the arguments name, as one JSON document:

  ```json
  {"choice": {"kind": "issue", "issue": 12},
   "stale_documents": [{"path": "docs/architecture.md", "reason": "<why it is stale>"}],
   "contract_changes": [{"summary": "<the change>", "technology_set": true}]}
  ```

  - For a goal, `choice` is `{"kind": "goal", "goal": "<the goal>"}`.
  - Both lists come from the assessment, and are `[]` when it found none.
  - ProdCaptain reads the issue on GitHub, then ends the run with next actions: Develop issue or Feature intake, prefilled with the choice, then Doc triage for the stale documents and Feature intake for each contract change.
  - Setting up the contracts is never a goal. When a contract isn't mapped, written or approved, ProdCaptain's own first next action sets it up, in the project that holds the contracts, and offers Feature intake only once they are approved.

In both steps:

- ProdCaptain runs everything else as its own step: the profile (`profile.init`, `profile.verify` and `profile.activate`), the secret scan, the security baseline, the journeys, the brief, the contract drafts and the contracts gate. Run none of them, and write no profile.
- Write only the files the arguments name, and the handoff the contract block names, per the handoff schema the contract block shows, with every key it requires; check it as the block says.
- Run no `git` or `gh` command. The evidence is in the input manifest.

## Rules

- This skill writes only the local files of its run and, in a new run, the local ignore line. The skills it composes write only their declared local outputs and the authorized contract files in the target worktree.
- The operator owns every profile write and every Git or GitHub mutation: fetches, worktrees, branches, commits, pushes, pull requests, issues and the lifecycle change. Show the exact command and wait.
- For an existing profile, show the specific field changes; the operator keeps a backup and validates a temporary candidate before replacing the original. Preserve `require_contract_approval` and every field not being changed.
- Reuse the repository, labels, milestones, Project, ADRs and issues that exist. No repository setup block, migration, topology design or automatic issue publication. A concrete ownership or access problem may be recommended for a separate decision.
- Never invent evidence or intent. Distinguish what is observed from what the operator confirmed, and keep unanswered questions explicit.
- Raw evidence stays in the run directory. A docs PR carries contracts and only reviewed, sanitized evidence summaries. The run directory is ignored, so a contract never cites a bare path inside it. It cites a committed summary, or marks the reference as `local evidence, not committed: onboarding run <run-id>, <file>[#<section>]`, with ` sha256 <64 hex>` appended for an approved file that no longer changes before the merge.
- Record no secret value anywhere.
- Use the later handoff skills (`feature-intake`, planning, development, doc triage) only when the chosen route needs them.

## Workflow

### 1. Bootstrap

1. Confirm the Factory checkout and the native skills. The operator runs `make install` there. Then:

   ```sh
   [ -L ~/.claude/skills/onboard-project ] || { echo "onboard-project is not linked: run make install"; exit 1; }
   factory_checkout="$(cd "$(dirname "$(readlink ~/.claude/skills/onboard-project)")/.." && pwd -P)"
   ```

2. Work from the consumer worktree. Reuse its profile. For a new project profile, the operator runs `"$factory_checkout/bin/factory" init <id> --worktree <path>` and maps the existing repository, base branch and document paths. A new profile stays `inception` until step 4 activates it. `init` maps `docs/adr/`: a project with no ADRs removes the `adr_dir` role, or commits a first file there through the docs PR.
3. Confirm GitHub read access: `gh repo view <repo> --json nameWithOwner,defaultBranchRef,visibility`.
4. Prepare the run directory, `local_onboarding_dir=.factory/onboarding/<run-id>` (run ID: the UTC time, `YYYYMMDDTHHMMSSZ`), and require `git check-ignore -q -- "$local_onboarding_dir/"`. If it fails, add `.factory/` to the file `git rev-parse --git-path info/exclude` names, and check again.
5. The operator fetches the confirmed remote. Pin `base_sha="$(git rev-parse <remote>/<base>)"`.
6. The operator creates a disposable detached checkout at a fresh path outside the project checkout: `git worktree add --detach "$research_worktree" "$base_sha"`. Require a clean status there and `HEAD` equal to `base_sha`.
7. Research that checkout:

   `/research-codebase --onboarding --repo <owner/name> --base-sha <sha> --worktree <research-worktree> --profile <profile-path> --output <local_onboarding_dir>/research.md <research-question>`

   The question covers the primary journeys, components, interfaces and data flows, and where documents contradict the code.
8. Before the checkout is removed, run the secret scan with the checkout root as the working directory. The command is the installed `prodcaptain`, never anything from the checkout. Run it as one command and keep its output, exit status and the base SHA:

   ```sh
   (cd "$research_worktree" && prodcaptain secret-scan) >"$local_onboarding_dir/scan.txt"; echo "$?" >"$local_onboarding_dir/scan.status"
   ```

   A refused or incomplete run is not a result: record it and stop before security approval.
9. The operator runs `git worktree remove "$research_worktree"`. If unexpected edits prevent that, preserve them for inspection.

### 2. Assess

Use the repository, profile and base SHA confirmed in step 1. Report the local `HEAD`, its divergence (`git rev-list --left-right --count HEAD..."$base_sha"`) and dirty files (`git status --porcelain`) apart from the baseline. Read the pinned baseline, CI and release records, open issues and pull requests, and operator notes.

Gather GitHub evidence with the repository named every time:

```sh
gh release list --repo <repo> --limit 30 --json tagName,publishedAt,isDraft,isPrerelease
gh release view <tag> --repo <repo> --json tagName,targetCommitish,publishedAt,url
gh api "repos/<repo>/deployments?per_page=30" --jq '.[] | {id, sha, ref, environment, created_at}'
gh api "repos/<repo>/deployments/<id>/statuses" --jq '.[] | {state, environment, created_at}'
gh run list --repo <repo> --branch <base> --limit 20 --json databaseId,workflowName,headSha,conclusion,createdAt,url
gh pr list --repo <repo> --state open --limit 100 --json number,title,url,headRefName,baseRefName,isDraft,updatedAt
gh pr list --repo <repo> --state merged --limit 50 --json number,title,url,baseRefName,mergeCommit,mergedAt
gh issue list --repo <repo> --state open --limit 200 --json number,title,url,labels,milestone,updatedAt
gh label list --repo <repo> --limit 200 --json name
gh api "repos/<repo>/milestones?state=all" --jq '.[] | {title, state, due_on}'
gh project list --owner <owner> --format json
```

Optional data may be unavailable (no permission, no scope, none recorded). Record the command and its result; a failed read is `unverified`, never "none". A list that reaches its limit is reported as truncated.

| Status | Minimum evidence |
| --- | --- |
| Deployed | A successful deployment to the named environment tied to a revision or release, or an explicit operator attestation when deployment records are unavailable. Label the evidence source. |
| Released | A published release record or other authoritative distribution evidence tied to the revision. Tags and changelogs can corroborate it. |
| Merged | A merge record, or reachability from the pinned base. |
| In progress | An open pull request or operator-confirmed work underway. An open issue alone supports planned work. |
| Planned or unverified | An issue or approved roadmap supports planned work. Where evidence is missing, record an unverified status and a question. |

Prefer CI evidence. Run only trusted configured checks, or exact commands the operator confirmed; record the revision, command and result. List other discovered commands as `checks[]` candidates, with a suggested timeout and required status, for review.

Write `<local_onboarding_dir>/assessment.md`. It must let a new session resume the run without chat history:

```md
# Onboarding assessment — <profile id>

Onboarding run: <run-id>
Repository: <owner/name>
Base: <branch> @ <base sha>
Profile: <path> (<lifecycle>)
Local checkout: HEAD <sha>, <ahead>/<behind>, dirty: <files or none>

## Evidence and verification log
## Delivery status
## Readiness
| Item | Role or setup field | Path | Section | State | Evidence | Next action | Blocks |
| --- | --- | --- | --- | --- | --- | --- | --- |
## Goals
## Open decisions
## Approvals
## Next step
```

- `State` is `ready`, `missing`, `stale`, `conflicting`, `unverified` or `not applicable`. Document rows are matched by role, path and section; `Path` holds the mapped or proposed project-relative path.
- Cover the brief, user and customer journeys, architecture and a separately maintained system design, ADRs, roadmap, scope, rules, checks, security, related repositories and their purpose, and existing GitHub metadata. Optional roles depend on the project; every role actually mapped is validated.
- Cover the technology set: one technology-set row per entry of the research's `## Technologies in use` (Item `technology-set: <technology>`, role `architecture`, Section `Technology set`, Evidence its research row), and one `technology-set: repository-wide tooling default` row. A technology found in the code is not approved until the operator decides its row (step 3).

### 3. Interview, security and drafts

Review the readiness table with the operator and confirm which gaps, contradictions and destinations to address. Ask only about gaps and conflicts, one topic at a time:

- **Product and release:** who relies on the project, what it delivers today, what is live, what counts as success.
- **Production requirements:** the same questions as `project-intake` (deployment and configuration, security, reliability, recovery, support), answered first from the existing product's evidence: deployment and CI records, configuration files, runbooks, backup and restore records, incident and support records. Every delivery increment is production-quality within its scope. Record what the product observably meets, and ask the operator which requirements and thresholds are intended. An unknown threshold is an open question that names the increment it blocks. The answers reach the brief's Constraints, Success measures and Open questions through `project-intake`.
- **Journeys:** who starts each important flow, the outcome that matters, the failure, recovery and trust conditions to preserve, whether observed behavior is intended. Draft journeys with stable step IDs, actor, trigger, steps, observable outcomes, success conditions and edge states, citing evidence for what is observed.
- **Architecture and operations:** the boundaries, dependencies, data, deployment assumptions, operational owners and accepted decisions that constrain change, and who owns each unresolved risk.
- **Delivery and goals:** work and commitments already active, what should improve next, what should wait.

Add an `Operator disposition` column to the readiness table:

| Disposition | Meaning |
| --- | --- |
| `doc-wrong` | The observed behavior is intended. On a staged profile it authorizes an agreed correction (a brief correction goes through `project-intake`). On an active profile it goes to doc triage (`project-status-doc-triage`). |
| `code-wrong` | The contract is preserved; record or link a remediation goal. |
| `intent-change` | Goes through `feature-intake`. |
| empty | Undecided: no edit authority. |

For a missing contract, record which observed behavior the operator confirms as intended before drafting.

**Technology set.** The operator decides each individual technology row with the same dispositions; only these rows become members of the set:

- `doc-wrong`: the technology is intended. It joins the set for the components the row names, and the operator's decision at the onboarding base commit is its recorded reason; no ADR is needed.
- `code-wrong`: the technology is unwanted. Record or link a goal to remove it. It stays out of the set, and development does not extend it meanwhile: a change that uses it further is outside the set; only its removal goal touches it.
- `intent-change`: goes through `feature-intake`, and stays out of the set until that route decides it.

On the `repository-wide tooling default` row, the operator names one technology the set holds as the default for CI, developer setup and other repository-wide tooling. That row only names the default: whatever its disposition, it never becomes a member. The handoff (step 5) waits until every technology-set row has a disposition and the default is named. On a staged profile, `contract-doc-update` writes the decided set into the architecture's `## Technology set`.

Then, in order:

1. **Brief.** Run `/project-intake <local_onboarding_dir>/assessment.md` when the brief is missing or has a `doc-wrong` row on a staged profile. Whether the brief is reused, new or corrected, the operator approves it before contract drafting, recorded under `## Approvals`, one line per approved artifact:

   ```md
   - brief: <path> sha256=<64 hex> approver=<login> at=<YYYY-MM-DDTHH:MM:SSZ>
   ```

   A changed brief needs a new approval.
2. **Security.**

   `/security-baseline --onboarding --research <local_onboarding_dir>/research.md --report <local_onboarding_dir>/security.md --scan-output <local_onboarding_dir>/scan.txt --scan-status <n> --scan-sha <base-sha>`

   Security approval needs exit 0 with no output, or exit 1 with every hit listed and resolved as that skill describes. Anything else blocks. After the operator decides each changed or retired ID, record:

   ```md
   - security: <local_onboarding_dir>/security.md sha256=<64 hex> approver=<login> at=<YYYY-MM-DDTHH:MM:SSZ>
   ```
3. **Contracts.** On a docs branch the operator creates:

   `/contract-doc-update --onboarding <local_onboarding_dir>/assessment.md <brief-path> <local_onboarding_dir>/research.md <local_onboarding_dir>/security.md`

**Active profile.** Keep it active. Stale documents go to doc triage and proposed contract changes to feature intake. The decided technology set is a contract change: it goes through `/feature-intake` with the technology-set rows, never through doc triage or the contract command below. For a missing role, the operator approves its local mapping and creates the mapped file, holding only its title, on a docs branch; record the confirmed intent on its row, then run the contract command above, which fills only that stub. Until it is approved and verified, block the handoff that depends on it.

### 4. Approve, verify and activate

1. **Approve.** For changed contracts, the operator opens a docs PR against the confirmed base. Read it:

   ```sh
   gh pr view "$pr_url" --repo "$repo" --json state,baseRefName,headRefOid,mergeCommit
   ```

   Pin the head (`headRefOid`) and the confirmed base, fetched, and check the docs PR for references into the run directory:

   ```sh
   prodcaptain onboarding check-citations "$base_sha" "$head_sha"
   ```

   Only exit 0 allows approval. Exit 1 lists each `path:line`: rewrite it in the form the Rules give, and review the new head. Any other result blocks.

   Before the merge, record the reviewed head SHA and the SHA-256 of each approved blob at that head. The operator records approval before merging and checks the head again: a moved head needs review of the new revision. Repository review requirements still apply; a solo operator may approve their own where policy permits. Reused contracts without a PR need explicit approval against the assessed base SHA.
2. **Record.** The operator writes `<local_onboarding_dir>/approval.json` (`schemas/onboarding-approval.json` in the Factory checkout):

   ```json
   {"repo": "owner/name", "base_branch": "main",
    "assessed_base_sha": "<40 hex>", "reviewed_sha": "<40 hex>",
    "decision": "approve", "approver": "<login>", "decided_at": "<YYYY-MM-DDTHH:MM:SSZ>",
    "pr_url": "https://github.com/owner/name/pull/1", "merge_sha": null,
    "docs": [{"role": "brief", "path": "docs/brief.md", "section": null, "sha256": "<64 hex>"},
             {"role": "adr_dir", "path": "docs/adr/", "section": null, "sha256": null}]}
   ```

   - `docs[]` has an entry for every mapped file role, with the profile's role, path and section. The operator removes a mapped role that isn't applicable before verifying. `adr_dir` has one entry with a null hash; new ADRs need none.
   - Each hash comes from the reviewed blob: `git show "$reviewed_sha:$path" | shasum -a 256`.
   - A reused baseline has null `pr_url` and `merge_sha`, and `reviewed_sha` equal to `assessed_base_sha`. After a merge, add the verified `merge_sha` and keep the reviewed SHA and hashes.
3. **Verify.** The operator fetches the confirmed base and, for a PR, the reviewed commit, which also works after a squash merge: `git fetch "$remote" "refs/pull/<n>/head"`. Confirm from `gh pr view` that the PR is merged into the intended base with the recorded head and merge SHA. Pin the fresh `base_sha`, then run from the consumer repository:

   ```sh
   prodcaptain onboarding verify-approval "$approval_record" "$profile" "$base_sha"
   ```

   An `approval:` failure means the evidence doesn't hold: a changed document reopens its approval, and an unsupported or ambiguous section needs a mapping correction. A `checkout:` failure is fixed in the local checkout. If the base was rolled back or rewritten, re-run the assessment.

   When the fresh base differs from `assessed_base_sha`, the verifier lists the commits. The operator re-runs the assessment, or accepts the drift after a new secret scan on a detached checkout of the new base (as in step 1), with its result and hit resolutions recorded for that revision in the security report. Acceptance is a line under `## Approvals`:

   ```md
   - drift: <assessed>..<base> approver=<login> at=<YYYY-MM-DDTHH:MM:SSZ>
   ```

   A changed security report needs its `security:` line again. Handoff requires a re-assessment or this line.
4. **Profile and Doctor.**

   ```sh
   jq -e -f "$factory_checkout/schemas/validate/profile.jq" "$profile"
   "$factory_checkout/bin/factory" doctor --json >"$local_onboarding_dir/doctor.json"; echo "$?"
   ```

   A nonzero status calls for reading the diagnostics; missing or invalid JSON blocks. For a staged profile require:

   ```sh
   jq -e --arg id "$id" --arg worktree "$worktree" '
     [.profiles[] | select(.id == $id)]
     | length == 1 and .[0].valid and .[0].problems == []
       and .[0].worktree == $worktree and .[0].worktree_exists
       and .[0].lifecycle == "inception" and .[0].to_be_created == []
   ' "$local_onboarding_dir/doctor.json"
   ```

   For an active profile, require `lifecycle == "active"` and drop the `to_be_created` clause. Resolve tool or auth diagnostics that block the chosen route; report other profiles' problems apart.
5. **Activate.** Check every declared path and section on the pinned base (the verifier does), not through Doctor alone. The verifier's local-checkout check must pass: if the checkout is behind, the operator fast-forwards a clean one, or uses an up-to-date one and updates the profile mapping. Pause when local edits or divergence prevent that. Then the operator backs up the profile, sets `lifecycle` to `active`, and validation and Doctor run again. For an active profile, confirm its status and keep its settings.
6. **Re-verify** immediately before invoking the chosen native skill: the operator refetches the base and item 3's verifier runs again. A changed referenced document reopens its approval.

### 5. Choose a goal and hand off

Propose goals in order, each with its intended outcome, outcome measure, journey or component references, dependencies and linked issues or PRs. A recovery or documentation goal is valid when it is the most useful next step. Reconcile each with the existing backlog and ask the operator to pick the first.

- New scope and ambiguous legacy issues go through `/feature-intake`, with the existing issue cross-referenced.
- A ready issue has the operator's explicit authorization for delivery, actionable scope and acceptance criteria, and a plan to satisfy the existing checks.
- With `require_contract_approval: true`, it also needs valid `Contract refs` for the applicable mapped paths and sections, their whole-file hashes matching the freshly fetched base, and separate issue-level approval evidence the project's policy accepts. Matching hashes and the onboarding record only show the baseline is fresh. No native skill writes `Contract refs` onto an existing issue, so every legacy issue that requires approval ends at feature intake plus a pause before development.
- With the flag `false`, operator authorization and the ordinary scope, check and security prerequisites still apply, including resolving stale refs under the existing rules. Don't change the flag or the issue's state.

Begin the selected workflow only after the operator chooses it and its prerequisites hold, and only when every technology-set row has a disposition and the repository-wide tooling default is named (step 3). Record the outcome under `## Next step` and end with:

```md
- Assessment: <path>
- Drafts: <paths or none>
- Approval record: <path | not yet>
- Profile: <path> (<lifecycle>); Doctor: <exit status and result>
- Goal: <chosen goal or issue, or undecided>
- Next: <native invocation, or the blocking decision>
```
