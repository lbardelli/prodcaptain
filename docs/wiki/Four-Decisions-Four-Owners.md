<img src="images/contracts.png" alt="Contracts. The documents you approve, and that agents have to follow." width="880">

# Four Decisions, Four Owners

[Home](Home.md) › Contracts

Four moments in the process sound like approval. They answer different questions, and passing one says nothing about the others.

| Decision | The question | Who decides | What it is based on |
| --- | --- | --- | --- |
| **Contract approval** | Is this what we want? | **You** | Your knowledge of the product |
| **Plan review** | Can this plan deliver it? | A reviewing agent | The plan, the contracts, the code |
| **Readiness** | Did this pull request pass the process? | ProdCaptain | Check results, findings resolved, the exact commit |
| **Release approval** | Should users get this? | **You**, as release owner | Evidence, and someone actually using the product |

Between readiness and release there is a fifth moment, **merging**. It is yours too, unless you give it to ProdCaptain for a milestone with `auto_merge=true`.

## Why agents hold two of them

Plan review and readiness compare one thing with another: a plan with a contract, a commit with its results. That can be done by a process, and repeated after every change.

The other two need someone who carries the consequences.

## Mistakes to avoid

| Mistake | Why it is wrong |
| --- | --- |
| "The plan passed review, so the design is right" | The review takes the contracts as given. It can't tell you they are wrong |
| "It says Ready to merge, so I can skip reading it" | Ready means no accepted finding is open and the checks passed. The assumptions are for you |
| "Every issue is merged, so we can release" | Some criteria can only be tested on the finished whole |
| "I approved the contracts, so I approved the code" | Code can meet the words and miss the point |

## Next

[Evidence and Readiness](Evidence-and-Readiness.md) for the third, [Release Your Product](Release-Your-Product.md) for the fourth.
