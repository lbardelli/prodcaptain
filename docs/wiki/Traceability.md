<img src="images/idea-to-backlog.png" alt="Idea to backlog. Research, design and a reviewed plan, before any issue is published." width="880">

# Traceability

[Home](Home.md) › Idea to backlog

Traceability answers two questions: *why does this code exist?* and *what breaks if this rule changes?* ProdCaptain keeps the links as it works.

| From | To | The link |
| --- | --- | --- |
| Journey step | Issue | The acceptance criterion "Delivers journey steps J2.4" |
| Contract revision | Issue | The *Contract refs* section, with each document's sha256 |
| Plan | Issue | The `Source:` line and the hidden marker |
| Production criterion | Issue | The criterion's number, such as **P1** |
| Issue | Branch | `feat/issue-<n>-<title>` |
| Issue | Commit | The message, and a `Factory-Step` line |
| Issue | Pull request | The pull request that closes it |
| Finding | Fix | Finding IDs, in the comments and the run's record |
| Pull request | Evidence | Its body, and the readiness comment |

## Find what cites a journey step

In VS Code, open **Journeys** and pick the step. You see the issues and pull requests that mention it, open ones first.

At the command line, `prodcaptain home --json` holds the same list, or search GitHub for the ID:

```sh
gh search issues "J2.4" --repo <owner>/<repo>
```

## Find what cites a contract document

The **Contracts** screen lists the open issues that cite each document. So does `prodcaptain contracts`.

## Keep the links useful

- **Don't renumber.** An ID that changes meaning breaks every old reference without any error.
- **Cite steps in issues you write by hand.** Agents and screens can only follow what is written.
- **Include the Contract refs section** when a hand-written issue depends on a document. Without it, ProdCaptain has nothing to check, unless the profile sets `require_contract_approval`, which refuses such an issue.

  ```md
  ## Contract refs
  - user_journey `docs/journeys.md` sha256:<64 hex characters>
  ```

  `shasum -a 256 docs/journeys.md` prints the value.

## What traceability doesn't prove

A citation shows that someone *claimed* a connection. An issue can cite J2.4 and deliver something else. The tests and the review check the claim, and you do when you read the pull request.

## Next

[Develop an Issue](Develop-an-Issue.md).
