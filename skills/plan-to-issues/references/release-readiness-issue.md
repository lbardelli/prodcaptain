# The release-readiness issue

Every plan is one release increment, and gets exactly one release-readiness issue: **Verify release readiness for <increment>**. It is drafted with the plan's delivery and closeout items, last.

## Item ID, label, milestone and dependencies

- Item ID: `release-<slug>`, where `<slug>` is the lowercase slug (`a-z`, `0-9`, single `-`) of the release increment, such as `release-1-0`. Keep it stable across plan revisions.
- Label: `release`, which must exist in the repository; plus the profile families, as for any item.
- Milestone: the plan's last milestone, or `null` when it has none.
- `depends_on[]`: every delivery and closeout item of the plan, so it is blocked by all of them.
- `contract_refs[]`: every manifest entry of the plan's other items, unchanged; empty when the plan cites no manifest.
- Like a closeout, its marker matches at any revision of the same plan, so a revised plan reuses its open release-readiness issue. A closed one was released: a revised plan files a follow-up, `release-<slug>-<n>`.

## Who closes it

It is operator-owned, and is not a closeout. No `develop-issue` run, delivery pull request or merge closes it, and no pull request names it as closing: the release owner closes it by hand, after recording approval of the verified candidate. The Milestone Runner never picks it (its `release` label), so the milestone stays incomplete while it is open.

## Its body

Follow `issue-template.md`. The body says that it is closed by hand by the release owner, and names the release owner and the release label the plan gives.

## Its acceptance criteria

- The exact release candidate, and linked evidence for the increment's production requirements: deployment and configuration, security, migration, monitoring and recovery, as the plan's production criteria give them.
- A representative user, or an independent reviewer, follows the guide at the release's version in a production-like environment, from a clean setup through the increment's journeys and its changed troubleshooting or recovery steps, and confirms that the guide and the version are reachable through the planned entry points.
- The results and blockers are recorded against the candidate.
- The issue stays open while a required check fails or lacks evidence; the affected checks run again if the candidate changes.
- Only the release owner closes it, after recording approval of the verified candidate.

It carries no guide-review criterion: no pull request delivers it.
