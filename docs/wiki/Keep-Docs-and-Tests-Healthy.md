<img src="images/quality.png" alt="Quality. What was proven, what wasn’t, and what is left before a release." width="880">

# Keep Docs and Tests Healthy

[Home](Home.md) › Quality

Agents believe your documents and are judged by your tests. When either decays, every later run gets worse, and nothing reports an error.

## Find outdated documents: Doc triage

```sh
prodcaptain run doc-triage
```

An agent compares the documents with the code and the issues. It opens one issue for each document that is stale or contradicts another, with evidence. Something already covered by an issue isn't reported twice.

- It needs the profile's `github.docs_label`.
- It changes no document. You deliver or edit.
- Code that contradicts an *approved journey* is filed as a **bug**, not as a documentation problem. The document was agreed, so the code is wrong until you decide otherwise.

Home shows how many of these issues are open, and when the last triage ran.

## Find slow tests: Audit tests

```sh
prodcaptain run audit-tests reports="$HOME/test-reports/<id>"
```

Slow checks are paid for again and again: after each implementation, repair and fix. The audit ranks the slowest tests and opens an issue for each change worth making, with what must stay covered.

If your test runner doesn't write timing reports, time the commands:

```sh
mkdir -p "$HOME/test-reports/<id>"
prodcaptain audit-tests time --timeout 600 "$HOME/test-reports/<id>/1.json" store='go test ./store/...' api='go test ./api/...'
```

Keep the reports outside the checkout. With four or more comparable reports, it can also show tests that became slower.

> [!WARNING]
> The audit is about cost, not about coverage. When you deliver one of its issues, check that the replacement still fails when the product is broken.

## Closeouts: once per phase

A published plan adds three issues to each phase: reconcile documents, audit tests, and write an overview of what shipped, deviated or was deferred. They are easy to skip when the features are done. They are also what keeps the next phase's documents true.

## A rhythm that works

| When | Do |
| --- | --- |
| Each pull request | Read the *user guide* line. Is "not needed" true? |
| End of a phase | Deliver the closeouts |
| Before a release | Doc triage |
| After months away, or work done outside ProdCaptain | [Reassess a Project](Reassess-a-Project.md) |

## Your user guide

Every issue ProdCaptain drafts asks for the guide to be updated, or for a reason why not. Name your guide in the profile's `context.canonical_docs`. For the direct path, exactly one file in that list must have `guide` in its name.

## Next

[Known Limitations](Known-Limitations.md).
