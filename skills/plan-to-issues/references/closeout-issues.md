# Phase closeout issues

Every delivery group gets three closeout items, drafted with the group's delivery items. A delivery group is one plan phase or milestone; a phase and the milestone it maps to are one group, with one set. Each closeout runs through `develop-issue` like any other issue: a delivery PR, review, challenge, approval and merge. Closeouts never change merge policy.

The plan's release-readiness issue (`release-readiness-issue.md`) is not a closeout: it is operator-owned, closed by hand, and blocked by every closeout.

## Item IDs, milestone and dependencies

| Item ID | Title | `depends_on` |
| --- | --- | --- |
| `closeout-<group>-docs` | Reconcile code, issues and docs for <group name> | every delivery item of the group |
| `closeout-<group>-tests` | Audit and improve tests for <group name> | every delivery item of the group |
| `closeout-<group>-overview` | Write the <group name> phase overview | `closeout-<group>-docs`, `closeout-<group>-tests` |

- `<group>` is the lowercase slug (`a-z`, `0-9`, single `-`) of the group's milestone name. For a group without a milestone, it is the slug of `<plan file stem>-<phase name>`. Keep it stable across plan revisions: the same group always gets the same three IDs.
- A closeout's marker matches at any revision of the same plan, so equivalent closeout issues are reused across plan revisions. In factory mode, publication reuses an open issue that carries `<!-- factory-item: <any sha7>/<item-id> -->` and the plan's `Source: <plan path>` line. It keeps that issue in dependency links, milestone and Project placement. A closeout of another plan never matches, even with the same item ID. Natively, step 8 matches the same way. Always draft all three items, even when they already exist: reuse keeps the existing issue as a dependency where one applies.
- A closed closeout is complete and never takes new work. When the matching issue is closed, publication files a follow-up: marker item ID `<item-id>-<n>`, where `<n>` is the first number from 2 with no closed issue, title `<title> (follow-up <n>)`, and a body that names the completed closeout. The follow-up takes the item's dependencies of this revision, and the items that depend on the closeout depend on the follow-up. Validation picks it from the prefetched issues, so the preview shows it. A closeout that already took this revision's work is never refiled when the revision is published again: one filed from it carries its marker, and one reused for it gets `<!-- factory-covers: <plan-sha7>/<item-id> -->` under its original marker once its dependencies are linked. A closeout closed after the prefetch stops publication; one that already took this revision's work and closed after publication is reused as it is when every blocker this revision gives it is closed, and is linked once reopened otherwise. Natively, do the same by hand.
- Milestone: the group's milestone (`null` when it has none). Labels: the profile families, as for any item.
- `contract_refs[]`: every manifest entry of the group's delivery items, unchanged.
- The docs and tests items can run in parallel. The overview runs last.

## Every closeout body

Each body is self-contained and follows `issue-template.md`. It names:

- **Repositories**: every repository the group's delivery items target.
- **Delivery issues**: the group's delivery items (natively `#n`, in factory mode their item IDs and titles; publication links them under "Dependencies").
- **Plan sections**: the group's sections. The plan path is the `Source: <plan path>` line under the marker, which the contract gate reads (step 8; in factory mode publication renders it).
- **Baselines**: the approved plan revision (`<plan path>` sha256:`<64 hex>`) and, when the plan cites one, the contract manifest (`<manifest path>` sha256:`<64 hex>`). Corrections are compared against these baselines and never edit them, so drift stays visible.
- **Deliverable** and **verification**, as below.

## closeout-<group>-docs: reconcile code, issues and docs

- Gather evidence with `project-status-doc-triage`'s Evidence Sources and Workflow steps 1–4 (status snapshot, GitHub against the code, gap classification, confirmation in the docs), limited to the group's merged code, tests, issues, PRs and the canonical docs in scope.
- Run every executable check that the in-scope docs and plan sections cite, such as a documented import or setup check, and each verification command the plan gave the group's issues. A check that fails is a mismatch. So is a test command that passes without running the tests it names: confirm that each one selects them (for Go, `go test -list '<regex>' <pkg>`; a test in another package gives `[no tests to run]` and still passes).
- Read the group's verification issue and its comments. The operator's findings there are evidence. A verification issue closed without the record its Verification asks for (run IDs, PR and issue links) is listed in the PR body as an operator item.
- Work beyond documentation corrections, such as a code fix or a feature, is not this closeout's deliverable. When the operator directs it into the PR, the PR body lists it under "Deferred contract changes", with each contract location it contradicts and the `contract-doc-update` it needs. The overview closeout records it as unresolved drift until that update is approved.
- Deliverable: the delivery PR applies each verified documentation correction. Its body lists each mismatch that needs a code fix or an approved contract change, with evidence (file and line, PR, issue, test).
- When every in-scope document already matches the code, no change is the correct result: the run comments the reconciliation report on the issue and closes it, without a PR. The report lists any unfixed problem. A criterion the handoff lists as not confirmed keeps the issue open until `prodcaptain criteria` records its outcome (#84).
- Contract documents (`context.docs[]` roles) are not edited in this PR. A needed contract change goes through `contract-doc-update` and its approval. The PR records it as a mismatch.
- Verification: every correction cites the evidence it rests on; the PR's checks pass.

## closeout-<group>-tests: audit and improve tests

- Run `audit-tests` on the group's tests, from retained timing reports, or through the audit's bounded-run approval when the evidence is insufficient.
- Deliverable: the delivery PR applies the in-scope, behavior-preserving improvements. For each one, it records the evidence, the behavior preserved and the verification. When the evidence is insufficient or no change is justified, the PR body records that outcome and the report path. In that case, the deliverable is the report summary. A run whose agent reports `done` with no change opens no PR: the report is posted as a comment on the closeout issue, which is closed, so the issues that depend on it are unblocked (#71). The report lists any unfixed problem; a criterion listed as not confirmed keeps the issue open until `prodcaptain criteria` records its outcome (#84).
- Verification: the project's checks pass before and after; the audit report is attached or linked.

## closeout-<group>-overview: the phase overview

- Path: a repo-relative Markdown path named in the issue body. Take it from the plan, else from `context.skill_notes.plan-to-issues`, else use `<plan directory>/<group>-overview.md`.
- Compare the baselines (approved plan revision and contract manifest) with the merged result, and record:
  - **Shipped**: what merged, per delivery issue and PR.
  - **Approved deviations**: changes backed by a decision (an approved contract change, an ADR, an approved plan revision), each with its decision link.
  - **Unresolved drift**: differences with no decision behind them. Keep them separate from approved deviations.
  - **Deferred work**: with its issue, or a note that it has none.
  - **Closeout outcomes**: the docs and tests closeout results, with their PRs.
- Cite the supporting issues, PRs, revisions (commit or sha256) and checks.
- Deliverable: the overview committed at the named path in the delivery PR.
- Verification: every section is present; every claim cites an issue, PR, revision or check.
