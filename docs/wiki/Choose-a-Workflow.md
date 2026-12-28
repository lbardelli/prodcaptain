<img src="images/workflows.png" alt="Workflows. Every workflow, when to use it, and when not to." width="880">

# Choose a Workflow

[Home](Home.md) › Workflows

Start from what you have and what you want at the end.

```mermaid
flowchart TD
  q0{"Does the project<br/>have a profile?"}
  q1{"Is anything<br/>built yet?"}
  newp["New project"]
  onb["Onboard existing project"]
  q2{"What do you<br/>want to do?"}
  q3{"What do you have?"}
  q4{"How many?"}
  q5{"What needs<br/>attention?"}
  jb["Map user journeys"]
  fi["Plan a new feature"]
  pti["Turn a plan into issues"]
  di["Develop an issue"]
  dm["Deliver milestone"]
  rp["Review a pull request"]
  dt["Doc triage"]
  at["Audit tests"]
  re["Onboard existing project again:<br/>reassess"]
  rs["Run one skill"]

  q0 -->|"no"| q1
  q1 -->|"no"| newp
  q1 -->|"yes"| onb
  q0 -->|"yes"| q2
  q2 -->|"Describe who uses the<br/>product and how"| jb
  q2 -->|"Change the product"| q3
  q3 -->|"an idea, or an issue<br/>that needs design"| fi
  q3 -->|"a reviewed plan"| pti
  q3 -->|"issues ready to build"| q4
  q4 -->|"one"| di
  q4 -->|"a milestone"| dm
  q2 -->|"Check someone's<br/>pull request"| rp
  q2 -->|"Maintain"| q5
  q5 -->|"outdated documents"| dt
  q5 -->|"slow tests"| at
  q5 -->|"the whole picture<br/>has drifted"| re
  q2 -->|"Ask one question or<br/>do one bounded task"| rs

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  class q0,q1,q2,q3,q4,q5 you
  class newp,onb,jb,fi,pti,di,dm,rp,dt,at,re,rs work
```

**Amber:** a question for you. **Blue:** the workflow to start.

## By situation

| You are thinking… | Start |
| --- | --- |
| "I have an idea and an empty repository" | [New project](Setup-and-Journey-Workflows.md#new-project) |
| "I have a product and want ProdCaptain to work on it" | [Onboard existing project](Setup-and-Journey-Workflows.md#onboard-existing-project) |
| "The agents don't seem to know who this is for" | [Map user journeys](Setup-and-Journey-Workflows.md#map-user-journeys) |
| "Someone asked for a feature" | [Plan a new feature](Design-and-Backlog-Workflows.md#plan-a-new-feature) |
| "This needs a new service or database" | [Plan a new feature, architecture path](Design-the-Architecture.md) |
| "I wrote a plan and it passed review" | [Turn a plan into issues](Design-and-Backlog-Workflows.md#turn-a-plan-into-issues) |
| "Issue 42 is clear. Build it" | [Develop an issue](Delivery-Workflows.md#develop-an-issue) |
| "Work through this milestone overnight" | [Deliver milestone](Delivery-Workflows.md#deliver-milestone) |
| "A colleague opened a pull request" | [Review a pull request](Delivery-Workflows.md#review-a-pull-request) |
| "The README is wrong again" | [Doc triage](Maintenance-Workflows.md#doc-triage) |
| "The test suite takes too long" | [Audit tests](Maintenance-Workflows.md#audit-tests) |
| "How does billing work in this code?" | [Run one skill](Maintenance-Workflows.md#run-one-skill) |

## Three common mix-ups

**An issue that needs design.** *Develop an issue* builds what the issue says. If the issue changes a journey, needs a new service, or leaves out what "done" means, give it to *Plan a new feature* with `issue=<number>` instead.

**Your own plan.** *Turn a plan into issues* needs a plan with an independent review that passed. *Plan a new feature* writes and reviews the plan for you.

**Files changed on GitHub or not?** *Doc triage* and *Audit tests* find problems and open issues. They don't fix them. You deliver those issues like any other.

## What each workflow writes

| Workflow | Changes your checkout | Writes to GitHub |
| --- | --- | --- |
| New project | Documents, uncommitted | Labels, milestones, issues |
| Onboard existing project | Documents, uncommitted | Missing labels, milestones and Status option |
| Map user journeys | A branch with the journeys | A pull request |
| Plan a new feature | Documents, uncommitted | Issues |
| Turn a plan into issues | Nothing | Issues, and missing labels, milestones and Status option |
| Develop an issue | A branch with the change | A pull request and comments |
| Deliver milestone | A branch for each issue | Pull requests, comments, and merges only if you turn that on |
| Review a pull request | The pull request's branch | Fix commits and comments |
| Doc triage, Audit tests | Nothing | Issues and missing labels |
| Run one skill | Depends on the class. Uncommitted | Nothing |

## Next

The four catalog pages describe each workflow in the same order: [Setup and Journey Workflows](Setup-and-Journey-Workflows.md), [Design and Backlog Workflows](Design-and-Backlog-Workflows.md), [Delivery Workflows](Delivery-Workflows.md), [Maintenance Workflows](Maintenance-Workflows.md).
