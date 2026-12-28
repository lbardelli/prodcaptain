<img src="images/journeys.png" alt="Journeys. Say who uses the product, what they want, and what can go wrong." width="880">

# Use the Journey Builder

[Home](Home.md) › Journeys

**Map user journeys** interviews you, one question at a time, and writes the journeys document from your answers. ProdCaptain fixes the order of the questions. An agent phrases each one and suggests answers.

## Start it

In VS Code: **Start a run**, **Map user journeys**, **Start**. The question appears beside a drawing that grows with each answer.

```sh
prodcaptain run journey-builder
```

The checkout must have no uncommitted changes. During a project setup, the builder starts by itself.

## How it runs

```mermaid
flowchart TD
  personas["Personas:<br/>who uses the product?"]
  more{"Does anyone else<br/>use it?"}
  goals["Goals of each persona.<br/>Each goal becomes a journey"]
  detail["For each journey: trigger, steps,<br/>decisions, what can go wrong, success"]
  done["You choose Done"]
  review["Review: what is covered,<br/>and what no journey covers"]
  add{"Add a missing<br/>journey?"}
  write["Journeys document<br/>and journeys.json written"]
  mode{"Inside a<br/>project setup?"}
  setup["The setup's own gate<br/>approves it later"]
  gate["You approve at the<br/>contracts gate"]
  checks["Checks and secret scan"]
  pr["Pull request opened"]
  merge["You merge it"]

  personas --> more
  more -->|"yes"| personas
  more -->|"no"| goals --> detail --> done --> review --> add
  add -->|"yes"| detail
  add -->|"Done again"| write --> mode
  mode -->|"yes"| setup
  mode -->|"no"| gate --> checks --> pr --> merge

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  class personas,more,goals,detail,done,add,gate,merge you
  class review,write,checks,pr work
  class mode,setup calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. Pale: everything else.

You can choose **Done** at any question, not only at the end.

## Answering

| Button | Use it when |
| --- | --- |
| **Answer** | You picked suggestions, typed your own words, or both. For a list, one entry per line |
| **Don't know** | Nobody has decided this yet. It becomes an open question in the document |
| **Skip** | You want to come back to it. If you never do, it becomes an open question |
| **Back** | Your last answer was wrong |
| **Remove** | A persona, journey, step or entry shouldn't be there. A persona goes with its journeys |
| **No, that's all** | There are no more personas |
| **Done** | You want the review |

At the command line the same answers are JSON:

```sh
prodcaptain answer <run> '{"action": "answer", "text": "Return a borrowed item"}'
prodcaptain answer <run> '{"action": "back"}'
prodcaptain answer <run> '{"action": "answer", "text": "Done"}'
```

You can stop at any time. Your answers are kept, and **Resume** continues at the same question. The limit is 200 questions per run.

## The review, and gaps

The first **Done** doesn't finish. It shows each persona with their journeys, each persona with none, and what your brief, research or code describes that no journey covers. For each gap:

- add it, as `P1: Lend an item`; its questions follow;
- or leave it, by choosing **Done** again. The gap is written down as an open question starting "No journey covers".

**Open questions are part of the document, and you see them again at approval.** They tell the next designer what isn't decided. Approving a document with open questions is fine if you know what they are. Approving one without reading them isn't.

## Stable IDs

Personas are `P1`, `P2`. Journeys are `J1`, `J2`. Steps are `J1.1`, `J1.2`. An ID is never reused, even after you remove what it named. That is what lets an issue from last year still point at the right step. See [Traceability](Traceability.md).

## If you already have a journeys document

The builder converts it once. It keeps your wording and IDs, leaves unclear points as open questions, and asks you to **Confirm** before anything else.

## After you approve

The run opens a pull request named "Write the user journeys", with the document and `journeys.json`. **You merge it.** The checkout is left on the run's branch, `docs/journeys-<run>`, so switch back to your base branch afterwards.

> [!NOTE]
> Don't edit the generated document by hand. The builder doesn't overwrite an edit it didn't make: its next run stops instead. [Change a Journey](Change-a-Journey.md) shows the way to do it.

## Next

[A Journey from Idea to Test](A-Journey-from-Idea-to-Test.md), or [Plan a New Feature](Plan-a-New-Feature.md) when the journeys are merged.
