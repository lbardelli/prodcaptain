<img src="images/contracts.png" alt="Contracts. The documents you approve, and that agents have to follow." width="880">

# Approve Contracts

[Home](Home.md) › Contracts

Approval is the only formal gate in ProdCaptain. It is short to do and has long effects, so this page is mostly about how to read what you approve.

```mermaid
flowchart TD
  written["A run writes or lists<br/>contract documents"]
  manifest["ProdCaptain records each<br/>document's sha256 and HEAD"]
  gate{"Contracts gate<br/>you read the diffs"}
  edit["Edit and save,<br/>then Resume"]
  stop["Stop: the gate stays open"]
  same{"Still the text<br/>you were shown?"}
  refused["Refused as approval_stale.<br/>Review the new version"]
  record["Approval recorded"]
  go["The run continues"]
  later["A listed document<br/>changes later"]

  written --> manifest --> gate
  gate -->|"needs a change"| edit --> manifest
  gate -->|"not now"| stop
  stop -->|"Resume"| gate
  gate -->|"Approve this version"| same
  same -->|"no"| refused --> manifest
  same -->|"yes"| record --> go
  go -.-> later
  later -.->|"a new approval is needed"| manifest

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class gate,edit you
  class written,manifest,record,go work
  class refused,stop stop
  class same,later calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. **Red:** stopped, blocked or ended. Pale: everything else.

## When you are asked

| Where | Which documents |
| --- | --- |
| New project, Onboard existing project | All of them, once |
| Plan a new feature, on a design path | The ones the design changed. Unchanged ones are listed for reference |
| Map user journeys | The journeys |
| A blocked run | The ones it needs. See [Unblock a Run Waiting for Approval](Unblock-a-Run-Waiting-for-Approval.md) |
| **Approve and merge** | The contract changes in one pull request. See [Merge a Pull Request](Merge-a-Pull-Request.md) |
| Any time | The ones you choose, on the **Contracts** screen |

## How to review

Open each document with **Open diff**. For each change, ask:

- [ ] **Is it true?** Do I want this behaviour, or did I only fail to object?
- [ ] **Is anything gone?** Read removed lines as carefully as added ones
- [ ] **Is it specific enough to be wrong?** "Fast" and "secure" can't be tested
- [ ] **What do the open questions say?** Can work start without the answer?
- [ ] **Did a `SEC-` requirement, the technology set or a decision record change?** Those affect everything

To change something: edit the file, save, then choose **Resume** under **More actions**. The gate shows the new text. Then approve.

## Approve

In VS Code, press **Approve this version**. It approves every document in the list, so there is no partial approval at a gate.

At the command line, `prodcaptain status <run>` prints the diffs and the exact command:

```sh
prodcaptain approve <run> --sha256 <manifest-sha256>
```

To approve outside a design or setup:

```sh
prodcaptain contracts
prodcaptain run approve-contracts documents=docs/journeys.md,docs/architecture.md
```

**There is no Reject button.** *Stop* leaves the gate open for later. *Abandon* ends the run. To disagree, edit.

## Four actions people confuse

| Action | What it does | What it doesn't do |
| --- | --- | --- |
| **Approve** | Records that you agree with this exact text | Commit, push or merge anything |
| **Save the contracts** | Opens a pull request with a setup run's files | Approve, or merge |
| **Commit** | Puts the files in your branch's history | Approve |
| **Merge** | Puts them on the base branch, for everyone | Approve, except with **Approve and merge**, which does both |

You need approval *and* a merge before others can build on a document. Committing or merging an approved document doesn't undo the approval, as long as the text is the same.

> [!NOTE]
> Approvals are kept on your Mac, in `~/.prodcaptain/approvals/`, not in the repository. A colleague's ProdCaptain doesn't see them. Back up that folder if they matter to you.

## If you approve something wrong

You can't withdraw an approval, but you can replace it. Correct the document. Its new text isn't approved, so runs that cite it stop. Then check what was built in the meantime: [Traceability](Traceability.md) shows how to find it.

## Next

[Four Decisions, Four Owners](Four-Decisions-Four-Owners.md).
