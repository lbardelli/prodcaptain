<img src="images/quality.png" alt="Quality. What was proven, what wasn’t, and what is left before a release." width="880">

# Release Your Product

[Home](Home.md) › Quality

This page is about releasing **your** product. ProdCaptain prepares the evidence for a release, and stops there. It doesn't deploy, publish or approve one.

```mermaid
flowchart TD
  plan["Reviewed plan"]
  issue["Issue: Verify release readiness<br/>label release"]
  work["Delivery issues merged"]
  close["Closeout issues done:<br/>documents, tests, overview"]
  cand["You choose the exact<br/>release candidate"]
  evidence["Production criteria verified<br/>on the candidate"]
  walk["Someone follows your user guide<br/>from a clean start"]
  ok{"Anything failing<br/>or unproven?"}
  fix["Fix it.<br/>A new candidate"]
  approve{"You approve"}
  closeit["You record it and<br/>close the issue by hand"]

  plan --> issue
  plan --> work --> close --> cand
  issue -.->|"blocked until these close"| close
  cand --> evidence --> walk --> ok
  ok -->|"yes"| fix --> cand
  ok -->|"no"| approve --> closeit

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  class cand,evidence,walk,ok,fix,approve,closeit you
  class work,close work
  class plan,issue calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. Pale: everything else.

## The release-readiness issue

Each plan creates one: "Verify release readiness for …", with the label `release`. It is blocked by every other issue of the plan.

No workflow delivers it, no pull request closes it, and *Deliver milestone* never picks it. **It is yours.**

## How to work through it

1. **Fix the candidate.** One exact commit or build. Evidence from another one doesn't count.
2. **Collect what is still due.** Look under *Release checks due* in the readiness comments, and at the plan's production criteria.
3. **Verify in conditions like production:** deployment, settings, security, data migration, monitoring, and recovery from a failure.
4. **Have someone use the product with only the guide.** Not the person who built it. Start from nothing and complete the journeys.
5. **Write down the results** in the issue, including what failed.
6. **If anything changes, repeat what it affects.**
7. **Approve and close it.** Write who approved which candidate.

## Why the last approval is a person's

Every earlier step compared the work with documents. A release puts it in front of people whose situation the documents may not describe. Someone has to accept the consequences, and that can't be a process.

> [!CAUTION]
> A release can be hard or impossible to take back: data is migrated, messages are sent, users have seen it. Before you approve, know how you would undo it, and test that.

## Releasing without a plan

Direct issues and small projects may have no such issue. Create one yourself with the label `release`, and use the same list.

## Next

[Keep Docs and Tests Healthy](Keep-Docs-and-Tests-Healthy.md).
