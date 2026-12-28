<img src="images/agents.png" alt="Agents. Who writes, who reviews, and why they are never the same session." width="880">

# Independent Review

[Home](Home.md) › Agents

Every pull request from **Develop an issue**, **Deliver milestone** or **Review a pull request** goes through the same cycle. Its purpose is to find real defects without turning every opinion into a change.

```mermaid
flowchart TD
  change["Change on the pull request"]
  reviewer["Reviewer<br/>finds problems"]
  challenger["Challenger<br/>accepts or rejects each one"]
  any{"Any accepted?"}
  implementer["Implementer<br/>fixes accepted findings only"]
  checks["ProdCaptain: checks, secret scan,<br/>commit, push"]
  verifier["Verifier<br/>is each one fixed?"]
  solved{"All resolved?"}
  budget{"Budget left?"}
  failed["Run fails with<br/>remediation_budget_exhausted"]
  ready["ProdCaptain<br/>decides readiness"]

  change --> reviewer --> challenger --> any
  any -->|"no"| ready
  any -->|"yes"| implementer --> checks --> verifier --> solved
  solved -->|"yes"| ready
  solved -->|"no"| budget
  budget -->|"yes"| implementer
  budget -->|"no"| failed

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class reviewer,challenger,implementer,checks,verifier,ready work
  class failed stop
  class change,any,solved,budget calm
```

**Blue:** ProdCaptain and its agents work. **Red:** stopped, blocked or ended. Pale: everything else.

## The steps

1. **Review.** The reviewer reads the full change since the branch left the base, with the issue, the contracts and the check results. Each finding gets an ID and names what must be true once it is fixed.
2. **Challenge.** Another session decides each finding. Many review comments are matters of taste, or describe a problem that can't occur. Accepting all of them makes code larger, not better.
3. **Fix.** The implementer gets only the accepted findings. The checks run again before the commit.
4. **Verify.** A new session checks each fix against what the finding said must be true. It doesn't rely on the implementer's word.

This repeats while accepted findings remain, twice by default.

## Findings that can't be argued away

- **Enforced by ProdCaptain:** a finding that cites the technology set or a `SEC-` requirement counts as accepted, even if the challenger rejected it. The readiness comment says so.
- **Instructed to agents:** a finding backed by a journey step or a secret-scan hit must be accepted too. This is a rule the challenger is given, not one ProdCaptain enforces.

## Independence

The readiness comment states whether the reviewer and the challenger ran models of *different families*: Anthropic, OpenAI or Google.

| | Meaning |
| --- | --- |
| **Independent** | Different families |
| **Reduced** | The same family, or one that can't be determined |

**With default settings you will see "reduced".** The reviewer is Codex and the challenger is Claude Code, but no model is named, so ProdCaptain can't confirm which one the tool chose. Name both to fix it. [Roles and Models](Roles-and-Models.md) shows how.

Reduced independence doesn't stop a run or make it unready. It tells you to read the change more carefully yourself.

> [!IMPORTANT]
> Independent doesn't mean correct. Two models can miss the same defect, above all one that comes from a wrong contract, because both were told the contract is right.

## If the cycle runs out

`remediation_budget_exhausted` means accepted findings are still open. The pull request exists, with the fixes made so far. Read the open findings. If the same one keeps coming back, it usually needs a decision from you, not another attempt. Fix it by hand on the branch, or abandon the run and correct the issue.

## Next

[Handoffs, Assumptions and Follow-ups](Handoffs-Assumptions-and-Follow-ups.md).
