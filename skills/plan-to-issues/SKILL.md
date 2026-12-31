---
name: plan-to-issues
description: Convert implementation plans, roadmap docs, architecture docs, or phase plans into well-scoped GitHub issues with acceptance criteria, labels, milestones, dependencies, and GitHub Project placement. Use when asked to turn plans into issues, create GitHub tickets from a phase plan, split roadmap work between developers, populate a GitHub Project, or label and milestone implementation tasks.
version: 1.1.0
capabilities: [read-repo, github-read, github-write]
requires:
  - { path: references/issue-template.md, optional: false }
  - { path: references/closeout-issues.md, optional: false }
  - { path: references/release-readiness-issue.md, optional: false }
---

# Plan To Issues

Convert implementation plans into a GitHub issue backlog that can be executed in parallel without losing the project timeline.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill also uses these profile fields: `github.repo`, `github.repos[]` (other targets, as `{repo, purpose}`), `github.lanes[]`, `github.labels{<family>: [..]}`, `github.milestones[]`, `github.project{owner, number, status}`, `context.docs[]` (journeys by role `user_journey` and `customer_journey`), `context.rules[]` and `context.skill_notes.plan-to-issues`.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it overrides steps 8 and 9 and the final summary:

- Take the plan, repositories, labels, milestones and existing issues from the contract block and its input manifest.
- Output only drafts JSON per `schemas/backlog.json`: `source{kind, path, sha256}` (`kind` is `plan` or `feature-brief`) and `items[]` with `item_id`, `kind: "issue"`, `repo`, `title`, `body`, `labels[]`, `milestone`, `depends_on[]` (item IDs), `source_refs[]`, `acceptance[]`, `evidence[]` and `contract_refs[]` (see Contract refs below; empty when there is no manifest).
- `body` follows `references/issue-template.md` without its "Dependencies / blockers", "Acceptance criteria", "Source references" and "Contract refs" sections, and without the marker line: put their content in `depends_on[]`, `acceptance[]`, `source_refs[]` and `contract_refs[]`, and evidence in `evidence[]`. The factory renders those sections from the fields. Never write a `## Dependencies`, `## Acceptance criteria`, `## Sources`, `## Evidence` or `## Contract refs` heading in `body`.
- `acceptance[]`: copy each plan `- Acceptance:` line for the item verbatim (strip the leading `- Acceptance: ` prefix only). Every criterion in the plan must appear unchanged in `acceptance[]`. Use the plan's exact wording.
- `milestone`: the milestone name from the plan's group/phase header (e.g., `M1`). For closeout items, use the group's milestone name. Set to `null` only when the plan names no milestone for the group.
- Every item's `acceptance[]` also carries, as Completion Criteria below says: the journey steps it delivers, the guide-review criterion (every item but the release-readiness item), the production criteria of its phase that its change touches and the check plan lines of the criteria it delivers.
- Draft the plan's one release-readiness item, `release-<slug>`, labelled `release` and with every other item in its `depends_on[]` (see Release Readiness).
- The factory refuses drafts that miss any of these, before it writes anything.
- Make no `gh` writes. The factory validates and publishes the drafts, with no preview, and adds the source marker. On a design path it runs right after the plan review passes at the plan's sha256, with no pause (D5).

## Core Rules

- Resolve the target repositories from the profile (see Resolve Target Repo and Project).
- Read the user-mentioned plan files first, then cross-check architecture and roadmap docs before drafting issues.
- Create issues only after deduplicating against existing GitHub issues.
- Prefer one issue per independently shippable unit of work.
- Preserve the plan's phase sequencing through milestones and dependencies.
- Bias toward parallelizable work: separate lanes (`github.lanes[]`) when they can progress independently.
- Use the profile's label families (`github.labels`).
- Include concrete acceptance criteria in every issue.
- Do not create speculative issues for out-of-scope or later-phase work unless the plan explicitly asks for its setup.
- Give every delivery group (phase or milestone) its three closeout issues (see Phase Closeout).
- Give the plan's release increment its one release-readiness issue (see Release Readiness).
- Carry the plan's completion criteria into every issue (see Completion Criteria).

## Read First

Use this minimum context:

1. The implementation plan(s) the user provided.
2. `README.md`, and `CLAUDE.md` or `AGENTS.md` if present, plus the profile's `context.rules[]`.
3. The `context.docs[]` entries by role: `user_journey`, `customer_journey`, `system_design`, `architecture`, `adr_dir`, `roadmap`.
4. `context.skill_notes.plan-to-issues`, if set.
5. Any phase-specific plan referenced by the target plan.

Report a missing role; don't invent its content. Read only the relevant sections when files are long. Keep exact file paths and section names for issue references.

## Contract refs

When the plan frontmatter has `contract_manifest: <path>@<sha256>`, read that manifest (`schemas/contract-manifest.json`). In factory mode it arrives in the contract block.

- For each item, copy the manifest `docs[]` entries the item delivers or depends on into `contract_refs[]` as `{role, path, section, sha256}`, unchanged. Use the phase's "Journey steps" line to choose them. Never write a ref that is not in the manifest, and never recompute a sha256.
- An item with no relevant entry gets an empty `contract_refs[]`. Say so in the final summary.
- Natively, append the section below last in the body, one line per ref, exactly in this form; the contract gate parses it. Omit the section when the list is empty.

  ```
  ## Contract refs
  - <role> `<path>[#<section>]` sha256:<64 hex>
  ```

## Workflow

### 1. Resolve Target Repo and Project

The default issue repo is `github.repo`. For work that belongs elsewhere, pick the `github.repos[]` entry whose `purpose` matches. If no entry clearly matches, or there is no profile, ask. Always pass `--repo` explicitly; do not assume the current checkout's remote is the target.

Resolve the target Project of each plan separately: the plan's top-level `github_project: <owner>/<number>` frontmatter line when it has one, else `github.project`. A plan with no top-level `github_project` key, or the line written exactly `github_project: none` (a plain, unquoted `none`), targets the profile's Project; text inside another value is neither a choice nor malformed. Any other value, a blank or a quoted `none` included, that is not `<owner>/<number>` is malformed, and so is the key written in another spelling (`github_project :`, `'github_project':`): stop and create no issue. Keep each plan's target for Steps 1 and 9: with several plans, every issue goes to the target of the plan it came from. In factory mode, read and validate the `github_project` value as above (absent, plain `none`, valid `<owner>/<number>`, or malformed: stop), but run none of the live checks below: the drafter has no GitHub credentials, and the publisher checks the Project before it creates any issue. In native mode, for every Project a plan names, before creating any issue of any plan, check that it exists, that the account can update it (`gh project view <number> --owner <owner>`, and `viewerCanUpdate` on its node) and that the `gh` token has the `project` scope (`gh api -i user`: when its `X-Oauth-Scopes` header is present it must list `project`); if not, stop and create no issue, never falling back to the profile's Project. Place with this `gh` backend; use a GitHub connector for a plan-chosen Project only if you verified its write access to that Project in this step. When the target is the profile's `github.project` and project commands fail, create the issues and report that project placement needs manual follow-up.

### 2. Extract Work Items

Parse the plan into candidate work items, for example:

- schema and migrations
- user-facing screens or components
- backend services and APIs
- data jobs and bootstrap work
- external services and operational setup
- analytics and instrumentation
- testing and release gates
- documentation and ADR work
- manual operational tasks

Merge work items when they are too small to review separately. Split work items when they cross lanes or would block parallel work unnecessarily.

### 3. Build a Parallelization Map

Before creating issues, make a compact execution map:

- **Critical path:** blockers that must land first.
- **Lanes:** one coherent chain per `github.lanes[]` entry; without lanes, group by independent surface.
- **Manual lane:** tasks that can progress outside the code path.
- **Blocked by:** explicit dependencies by title.

Good splits:

- A schema migration separate from the UI that uses the schema.
- A public web page separate from an in-app flow once the schema is stable.
- Setup of one external service separate from the integration of another.
- Automated data collection separate from manual verification.

Bad splits:

- One issue per tiny component with no acceptance boundary.
- One mega issue that mixes UI, schema, payments and operations.
- Duplicating the same data contract in multiple issues without a single owner.

### 4. Phase Closeout

For every delivery group in the plan, add the three closeout items in `references/closeout-issues.md`: reconcile code, issues and docs; audit and improve tests; write the phase overview. A phase and its corresponding milestone are one group, with one set. A plan with two groups gets six closeout items. Use that file's item IDs, dependencies, milestone and body contents. The closeouts are ordinary items, in native and factory mode alike: in factory mode, they validate against `schemas/backlog.json` and go through the same preview and publication.

### 4b. Release Readiness

Add the plan's one release-readiness item, as `references/release-readiness-issue.md` describes: item ID `release-<slug>`, the `release` label, blocked by every delivery and closeout item of the plan. It is operator-owned and is not a closeout. A plan is one release increment, so it has exactly one.

### 4c. Completion Criteria

Each item's acceptance criteria carry, besides its own:

- **Journey steps.** The journey and step IDs it delivers, from the profile's `user_journey` (and `customer_journey`) documents, as one criterion: `Delivers journey steps J7.1, J7.2 (<journeys path>).` Use the phase's "Journey steps" line. An item that delivers no step, such as a closeout, says which journeys its group delivered instead.
- **Guide review.** Every item but the release-readiness item carries, word for word: `` `<guide path>` is updated for this change, or the PR body says why it needs no change. `` The guide path is the one the plan's `## User guide` section names.
- **Production criteria.** Each of its phase's production criteria that its change touches, copied from the plan's "Production criteria" with its threshold, verification method, owner and timing, as one criterion: `**P<n> (<name>).** Threshold: <value>. Verification: <test, check, drill or manual step>. Owner: <role>. Timing: <PR checks, end of the phase or before release>.` Copy the verification steps and ADR references the plan gives for them. Use the plan's own `P<n>`; never make one up. A `Not applicable — <requirement>: <reason>` line of the section is no criterion: never copy it. When none of them applies to the item, as in a phase whose criteria say `None apply`, carry instead `No production criterion applies: <reason>`, with the phase's reason or the item's own. ProdCaptain refuses an item that has neither.
- **Check plan.** Each line of the plan's `## Check plan` section, starting `**T<n> (check plan).**`, goes word for word, as one criterion, into the item that delivers the testing criterion it names; every line goes into at least one item. Never change, shorten or merge one, and never make one up: ProdCaptain refuses drafts that drop or change a line, and gives each item that carries one a `Required checks:` line naming its checks, so its delivery runs them. Write no `Required checks:` line yourself.
- **Requirement links.** An item that carries a requirement of another tracker's issue links back to that issue.

### 5. Assign Labels

Use only labels listed in `github.labels{<family>: [..]}`, or confirmed by the user. Apply at least one label from each relevant family. A profile might define families such as:

- area: `frontend`, `backend`, `data`, `docs`
- type: `feature`, `bug`, `research`, `adr`
- phase: `phase-1`, `phase-2`

Check them with `gh label list --repo <owner/repo> --limit 500`. If a label doesn't exist, leave it off and report it.

### 6. Assign Milestones

Use the exact names in `github.milestones[]`, or those the user confirms. If the exact milestone does not exist, create the issue without a milestone and report the missing milestone. Do not silently invent a different milestone name.

### 7. Draft Issue Bodies

Use the template in `references/issue-template.md`.

Every issue must include:

- short context from the plan
- scope
- out of scope
- implementation notes
- dependencies/blockers
- acceptance criteria
- verification steps
- labels and milestone
- source references
- contract refs, last, when the item has any (see Contract refs)

Acceptance criteria should be observable and testable:

- bad: "Signup works"
- good: "Submitting the signup form with a valid email creates one account record, sends one confirmation email and shows the confirmation screen."

### 8. Deduplicate

Each issue body carries a source marker: `<!-- factory-item: <plan-sha7>/<item-id> -->`, where `<plan-sha7>` is the first seven characters of the plan file's sha256 (`shasum -a 256 <plan>`) and `<item-id>` is stable within the plan. On the next line, it carries `Source: <plan path>` (repo-relative). The contract gate of `develop-issue` resolves the plan approval through that line. In factory mode, publication renders both lines.

Before creating any issue, fetch existing issues through the list endpoint, which is consistent, unlike search:

```bash
gh issue list --repo <owner/repo> --state all --limit 1000 --json number,title,body,url
```

If it returns as many issues as the limit, raise the limit and fetch again. Match each draft by marker first, then by reading titles and bodies for the same work (feature, component, service or flow). A closeout item's marker matches at any `<plan-sha7>` when the issue's `Source:` line names the same plan: such an issue is the same closeout from an earlier plan revision. Another plan's closeout with the same item ID is not a match. A closed closeout is complete and takes no new work: file a follow-up instead (see `references/closeout-issues.md`).

If an existing issue covers the work, do not create a duplicate. Record the existing issue URL in the final summary.

### 9. Create Issues

Use `gh issue create`.

Recommended command shape:

```bash
gh issue create \
  --repo <owner/repo> \
  --title "<title>" \
  --body-file <temp-body.md> \
  --label "<label>,<label>" \
  --milestone "<milestone>"
```

Then add each issue of the plan to the target Project of Step 1 when it has one (the plan's, else `github.project`): for a Project the plan chose, the issues that deduplication reused for this plan as well as the ones just created, so that a retry after a failed placement still places them, and finish only when every one is on it; for the profile's Project, only the issues just created, as before, never adding a reused issue or setting its Status. Set the Status to `github.project.status` (default `Backlog`) only on an item you just added or one that has no Status; never change a Status an item already has on the target Project (a reused issue may be `In progress`). Never add an issue of a plan that names a Project to the profile's Project:

```bash
gh project item-add <number> --owner <owner> --url <issue-url>
```

Use the GitHub connector instead if the session exposes one, except for a Project a plan named, which Step 1 checked through `gh`. Place each issue on the target of its own plan. If project insertion is not available for the profile's Project, state that manual project placement is needed; for a Project the plan named, Step 1 has already stopped before any issue.

### 10. Final Summary

Return:

- plan files reviewed
- architecture/roadmap files checked
- issues created with URLs
- issues skipped as duplicates with URLs
- closeout issues per delivery group (created or reused), with URLs
- missing labels/milestones/project access
- suggested execution order by lane

## Quality Bar

The output is good when:

- a developer can pick up any issue and know what done means
- parallel lanes can start without immediately stepping on the same files
- the milestone sequence reflects the roadmap, not just the plan order
- labels support GitHub Project filtering by label family
- dependencies are explicit enough to prevent blocked work
- issue titles are narrow and action-oriented

## Safety Notes

- Do not file issues until the user has either requested creation or approved the drafted issue list. Any drafted list you show for approval, and the statement before placement when creation was already authorized, names the resolved target Project as `<owner>/<number>` with its Status (Step 1); this adds no approval step.
- If the user asks to "write at the GitHub Project" or "create the issues", creation is approved after dedupe.
- If `gh` is unauthenticated or project access is missing, draft issue bodies locally and report the blocker.
