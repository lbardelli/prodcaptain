<img src="images/idea-to-backlog.png" alt="Idea to backlog. Research, design and a reviewed plan, before any issue is published." width="880">

# Publish the Backlog

[Home](Home.md) › Idea to backlog

Publishing turns a reviewed plan into GitHub issues, each created once, with its criteria, dependencies and place on the Project.

After *Plan a new feature* or *New project*, this happens by itself. Start **Turn a plan into issues** only for a plan you wrote another way:

```sh
prodcaptain run plan-to-issues plan=docs/plans/export.md review=docs/plans/export.review.md
```

## What happens

```mermaid
flowchart TD
  plan["Reviewed plan"]
  bind{"Does the review match this exact<br/>plan, and are cited contracts approved?"}
  blocked["Blocked:<br/>review again, then resume"]
  setup["Create missing labels,<br/>milestones and Status option"]
  read["Read existing issues"]
  draft["Agent drafts all issues"]
  valid{"Do all drafts<br/>pass validation?"}
  redraft["Nothing published.<br/>Resume from the drafter"]
  publish["For each issue:<br/>find it by its marker, or create it"]
  deps["Link dependencies"]
  place["Place on the GitHub Project"]

  plan --> bind
  bind -->|"no"| blocked
  bind -->|"yes"| setup --> read --> draft --> valid
  valid -->|"no"| redraft --> draft
  valid -->|"yes"| publish --> deps --> place

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class setup,read,draft,publish,deps,place work
  class blocked,redraft stop
  class plan,bind,valid calm
```

**Blue:** ProdCaptain and its agents work. **Red:** stopped, blocked or ended. Pale: everything else.

**All drafts are checked before the first issue is created.** A refusal lists every problem at once: missing acceptance criteria, a dependency cycle, an unknown label, a criterion that isn't in the plan, no journey step cited, and others.

## What an issue contains

Context, scope, what is out of scope, dependencies, acceptance criteria as checkboxes, the production criteria it carries, how to verify it, and the contract documents it relies on with their exact revision.

Besides the work itself, each plan also creates:

| Issue | Purpose |
| --- | --- |
| **Reconcile code, issues and docs** | Per phase. Compares what was built with what is written |
| **Audit and improve tests** | Per phase |
| **Write the phase overview** | Per phase, after the other two. Records what shipped, what deviated and what was deferred |
| **Verify release readiness** | One per plan, labelled `release`. **Yours to close by hand.** See [Release Your Product](Release-Your-Product.md) |

## Milestones, dependencies and the Project

- **Milestones** group a phase. **Deliver milestone** works through one.
- **Dependencies** are written as "Blocked by #n". An issue waits while one that blocks it is open.
- **The Project** gets each issue, with the Status `Backlog` unless the profile names another. A Status somebody already set is kept. Direct-path issues aren't placed.

> [!TIP]
> If the profile's `ready_statuses` is set, a milestone run picks only issues with one of those statuses. Move an issue from `Backlog` to your ready status when you agree it should be built. That gives you a simple hold on work.

## Duplicates and interrupted publication

Each issue carries a hidden marker with the plan's revision and the item's ID. Before creating an issue, ProdCaptain looks for that marker in the repository.

| Situation | What to do |
| --- | --- |
| The run stopped halfway | Resume it. Published issues are reused, and the rest are created |
| The run's folder is lost | Run it again with the same plan. The markers are found on GitHub |
| GitHub's rate limit | ProdCaptain waits. If the limit lasts, resume later |
| Placement on the Project failed | The issues exist. Fix the cause, often `gh auth refresh -s project`, then resume |
| `gh` lacks permission to create a label | No issue was created. Create the label or get the permission, then resume |

> [!CAUTION]
> Don't delete the marker line from an issue, and don't copy it into another. It is how ProdCaptain recognises its own issues. Also, a **new revision of the plan** gets new markers for its delivery items. Issues from the old revision aren't matched, except the closeout and release issues. Check the open issues before publishing a revised plan.

## Next

[Deliver a Milestone](Deliver-a-Milestone.md), or [Traceability](Traceability.md).
