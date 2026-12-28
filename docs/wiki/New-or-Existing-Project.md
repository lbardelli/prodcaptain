<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# New or Existing Project

[Home](Home.md) › Set up your product

Two workflows set up a project. Choose by one question: **has any product been built yet?**

```mermaid
flowchart TD
  start["A folder with no profile"]
  oldfactory{"Does a Old Factory<br/>profile name it?"}
  importp["Import OldFactory's profile"]
  built{"Is there product code,<br/>history or a backlog?"}
  git{"At least one commit, and<br/>origin on GitHub?"}
  prep["Create the repository<br/>and a first commit"]
  new["New project<br/>project-inception"]
  onboard["Onboard existing project<br/>onboard-project"]
  active["Active profile and<br/>contract documents to save"]

  start --> oldfactory
  oldfactory -->|"yes"| importp
  oldfactory -->|"no"| built
  built -->|"yes"| onboard
  built -->|"no"| git
  git -->|"no"| prep --> new
  git -->|"yes"| new
  new --> active
  onboard --> active

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  class oldfactory,built,git,importp,prep you
  class new,onboard work
  class start,active calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. Pale: everything else.

| | New project | Onboard existing project |
| --- | --- | --- |
| **Use it when** | Nothing is built and there is no delivery history | There is code, history or a backlog |
| **Starts from** | An interview about the idea | Evidence: the code, GitHub and the documents you have |
| **Produces** | Brief, design, journeys, contracts, plan and first issues | An assessment, contracts, and one goal or issue to start with |
| **You approve** | The contract documents, once | The contract documents, once. Usually none again at the hand-off |
| **Publishes issues** | Yes, the first backlog | No |

Missing documents don't make a project new. If code exists, onboard it: the workflow will help you write the documents.

## Why setup is thorough

Setup asks many questions, and it is the slowest thing you will do in ProdCaptain. There are three reasons.

**Everything later depends on it.** Each issue is implemented and reviewed against these documents. A wrong statement here isn't one mistake. It is repeated by every run that cites it.

**Code can't answer the important questions.** An agent can read that a loan has a `due_date`. It can't read whether overdue loans should block new ones, who may waive that rule, or whether you plan to drop the feature. If it guessed, the guess would look exactly like a fact.

**Evidence and intent are kept apart.** ProdCaptain gathers what can be observed: code, releases, pull requests, open issues, the result of a secret scan. It then asks you for what can't be. When a read fails, it is recorded as *unverified*, not as *nothing there*.

> [!TIP]
> "I don't know" is a useful answer. It becomes an open question you can see. An invented answer becomes a requirement nobody chose.

## Before either one

- The checkout has at least one commit, and its `origin` is the project's GitHub repository.
- You have an uninterrupted block of time, or accept stopping between questions. A waiting run costs nothing and keeps your answers.

## Next

[Start a New Project](Start-a-New-Project.md) or [Onboard an Existing Project](Onboard-an-Existing-Project.md).
