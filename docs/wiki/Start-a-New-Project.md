<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# Start a New Project

[Home](Home.md) › Set up your product

This workflow takes an idea to an active project with approved contracts and a first backlog on GitHub.

## Before you start

- [ ] A GitHub repository, cloned, with at least one commit
- [ ] `origin` points to that repository
- [ ] No product code and no delivery history yet
- [ ] No profile names this folder

## Start it

In VS Code: Home, **New project**, pick **confirmed** for `nothing_built_yet`, then **Start**.

```sh
prodcaptain run project-inception nothing_built_yet=confirmed
```

Leave `id` empty to name the project after its folder.

> [!NOTE]
> `nothing_built_yet=confirmed` is your statement, not a check. If there is already a product, use [Onboard an Existing Project](Onboard-an-Existing-Project.md), which starts from the evidence.

## What happens

| Step | Who | What you do |
| --- | --- | --- |
| 1. Profile | ProdCaptain | Nothing |
| 2. **Brief** | Agent and you | Answer an interview: problem, users, goals, limits, what success means, and each production requirement |
| 3. Research and project shape | Agent | Nothing |
| 4. **[Solution architecture](Design-the-Architecture.md)** | Agent and you | Discuss options and choose |
| 5. **Security baseline** | Agent and you | Answer up to five questions |
| 6. **Journeys** | ProdCaptain and you | Answer questions, one at a time |
| 7. **Contract documents** | Agent and you | Agree on the architecture text and decision records |
| 8. **Approval** | You | Read and approve every document |
| 9. **Plan** | Agent and you | Shape the first phases. An independent review follows |
| 10. **Checks** | You | Confirm the commands that will test the project |
| 11. Labels, milestones and issues | ProdCaptain | Nothing. **These are created on GitHub without another prompt** |
| 12. Profile made active | ProdCaptain | Nothing |

At the command line, each agent-and-you step waits for `prodcaptain resume <run> --attach`.

> [!IMPORTANT]
> Step 8 is the only approval. After the plan passes its independent review, issues are published with no further pause. If you want to change the scope, do it while you work on the plan in step 9.

The checks in step 10 don't have to pass yet, since there is no code. They do need to be the commands you intend to use.

> [!TIP]
> The brief's release scope is the **complete** first release, ready for real use. Nothing is postponed unless you say so and give a reason, and the agent doesn't suggest a smaller version. Answer each production requirement (deployment, security, reliability, recovery, support) with a number you can test, or say why it doesn't apply. One left open is listed as blocking the release.

## After it completes

1. Choose **Save the contracts**. Nothing was committed during the run. This opens one pull request with exactly the files the run wrote.
2. Read and merge it, then update your checkout with `git switch <base branch>` and `git pull`.
3. Start with the first issue: [Develop an Issue](Develop-an-Issue.md).

An issue can't be developed while those files are uncommitted. If you already started a run and it is blocked on them, you don't have to abandon it: choose **Save the contracts**, merge, update the checkout, then resume the run.

## If something stops

| What you see | What it means |
| --- | --- |
| Blocked: a profile already names the checkout | Abandon the run. Use onboarding, or keep the existing profile |
| The setup block of the project shape is refused | The document names another repository, or lacks a `release` label. Fix the document, then resume |
| The security step stops on a hit | The scan found a possible secret. See [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) |
| The plan review still finds Blockers | The review budget is spent. See [Plans and Plan Review](Plans-and-Plan-Review.md) |

## Next

[Develop an Issue](Develop-an-Issue.md), or read [Technology Set and Security Baseline](Technology-Set-and-Security-Baseline.md) to understand what step 5 decided.
