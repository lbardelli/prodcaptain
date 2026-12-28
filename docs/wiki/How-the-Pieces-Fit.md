<img src="images/understand.png" alt="Understand. What ProdCaptain does, why it works this way, and what stays yours." width="880">

# How the Pieces Fit

[Home](Home.md) › Understand

Seven terms explain most of ProdCaptain's screens and messages.

```mermaid
flowchart LR
  you(["You"])
  subgraph mac["Your Mac"]
    ui["VS Code extension<br/>or terminal"]
    oldfactory["prodcaptain"]
    profile["Profile<br/>one per project"]
    run["Run<br/>one execution of a workflow"]
    agents["Claude Code and Codex<br/>playing roles, using skills"]
    subgraph checkout["Project checkout"]
      contracts["Contract documents"]
      code["Code"]
    end
  end
  github["GitHub<br/>issues, pull requests, Project"]

  you --> ui --> oldfactory
  profile --> oldfactory
  oldfactory -->|"starts"| run
  run -->|"starts"| agents
  contracts -->|"guide"| agents
  agents -->|"edit"| code
  run -->|"commits, pushes,<br/>comments"| github

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  style mac fill:none,stroke:#7FA6EA
  style checkout fill:none,stroke:#7FA6EA
  class you you
  class oldfactory,run,agents work
  class ui,profile,contracts,code,github calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. Pale: everything else.

| Term | What it is | Where it lives |
| --- | --- | --- |
| **Project** | One product checkout that ProdCaptain works on | Your repository folder |
| **Profile** | What ProdCaptain knows about a project: its folder, documents, checks, agents and GitHub settings | `~/.prodcaptain/projects/<id>.json`, never committed |
| **Contract document** | A document you approve, which agents must follow: the brief, journeys, architecture, decision records and others | Your repository |
| **Workflow** | A fixed sequence of steps, such as **Develop an issue** | Inside `prodcaptain` |
| **Run** | One execution of a workflow on one project | `~/.prodcaptain/runs/<project>/<run>/` |
| **[Role](Engineering-Roles.md)** | The job an agent does in a step, such as implementer or reviewer. It sets the agent's permissions and model | Settings and profile |
| **Skill** | Written instructions for one kind of work, such as reviewing code. A step gives a skill to a role | Inside `prodcaptain` |

## An example

You start **Develop an issue** for issue 42. That creates a *run* of the `develop-issue` *workflow*. The run reads the *profile* to find the checks and the *contract documents*. It starts Claude Code in the *implementer role* with the `develop-gh` *skill*. When the agent finishes, ProdCaptain runs the checks, commits, and opens the pull request.

## What a run fixes at its start

A run copies the workflows, skills and schemas it uses, and records which agents, models and budgets it will use. Changing your settings or updating ProdCaptain affects the next run, not one already started. See [What a Run Records](What-a-Run-Records.md).

## Projects with several repositories

One profile describes one checkout. A product with several repositories uses one profile for each, and they can share one set of contract documents. See [Where Contracts Live](Where-Contracts-Live.md).

## Next

Read [Your Responsibilities](Your-Responsibilities.md), or look a term up in the [Glossary](Glossary.md).
