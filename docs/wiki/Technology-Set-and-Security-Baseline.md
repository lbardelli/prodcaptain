<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# Technology Set and Security Baseline

[Home](Home.md) › Set up your product

Setup writes two sets of limits into your architecture document. Both exist to stop decisions being made by accident during implementation.

## The technology set

The technology set lists the languages, frameworks, data stores and services your product uses, and what each one is for.

**Why it exists.** Asked to add a search feature, an agent may reasonably reach for a new search service. That choice brings hosting, cost, security and upgrades, and it would arrive inside an ordinary pull request. With a technology set, it can't:

- an implementer that needs something outside the set stops, and the run is blocked with `out-of-set technology: <name>`;
- a reviewer's finding that cites the set is always accepted;
- a feature that needs a new technology is sent to the architecture path, where you decide.

**What belongs in it.** Languages, runtimes, frameworks, data stores, build tools and external services, each with the component it owns. Ordinary libraries within an approved language are not part of it. They are reviewed like any other dependency.

If the architecture has no `## Technology set` section, the set is whatever the document clearly adopts. With no architecture document at all, the set is empty.

## The security baseline

The baseline asks at most five questions, and skips any your documents already answer:

1. What are you building: web app, mobile app, API, command-line or desktop tool, library?
2. Do users sign in?
3. Does it store personal data or take payments?
4. Can it be reached from the public internet?
5. Should the source code be public?

"Not sure" is recorded as an open question and treated as the riskier answer.

It then does three checks: a scan for hard-coded secrets, whether the repository's visibility matches your answer, and a short list of common risks for your kind of product. Each gap becomes a numbered requirement, `SEC-1`, `SEC-2` and so on, in the architecture's Security section.

**How they are used later.** An implementer must stop if the work would change or drop a `SEC-` requirement. A review finding that cites one is always accepted.

> [!WARNING]
> **This is a baseline, not a security audit.** It covers common gaps for your type of product. The scan reads current files, not git history. Get a specialist review for payments, health data or anything where a breach would do serious harm.

If the scan finds a secret, removing it from the file isn't enough. It is already in git history, so replace it at its provider too.

## Change either one later

Both live in a contract document, so a change needs approval. Start [Plan a New Feature](Plan-a-New-Feature.md) and describe the change as the goal. That records why, updates the document, and opens the approval.

## Next

[Project Checks](Project-Checks.md).
