<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# Where Contracts Live

[Home](Home.md) › Set up your product

Contract documents are files in a repository. During setup you choose whether to create them, use the ones you have, or share another project's.

| Choice | When | What the run does |
| --- | --- | --- |
| **create** | The project has no such documents | Drafts them at the usual paths, for you to approve |
| **map** | You already have them | Records which file has which role. Drafts only a missing one |
| **link** | Another ProdCaptain project holds them | Records that project. Drafts and approves none here |

## The usual paths

A profile created by setup starts with these. You can change them in the profile.

| Role | Path |
| --- | --- |
| `brief` | `docs/brief.md` |
| `user_journey` | `docs/journeys.md` |
| `architecture` | `docs/architecture.md` |
| `adr_dir` (decision records) | `docs/adr/` |

[What Contracts Are](What-Contracts-Are.md) lists all seven roles.

## One repository

Keep the documents beside the code. A change to behaviour and the document that describes it can then travel in one pull request.

## Several repositories, one product

Choose one project to hold the documents, often a design repository. Each code project *links* to it.

- Runs in a code project read the holder's documents and check its approvals.
- The documents change, and are approved, **only in a run of the holder**. When a code project's run is blocked on an approval, its button opens the holder.
- To plan a feature that changes them, start it in the holder. A design started in a linked project stops and offers **Plan it in *project***.
- Each repository still has its own profile, checks and runs.

> [!NOTE]
> ProdCaptain delivers one issue in one repository at a time. For a feature that spans several, the plan puts issues in each repository. ProdCaptain doesn't merge or release them together.

**Why not copy the documents into each repository?** Two copies means two approvals of the same decision, and sooner or later they disagree.

## If the link breaks

Moving the holder's folder or deleting its profile makes every linked project refuse to read contracts. Correct the holder's profile, or change `context.contracts_project` in the linked one.

## Next

[What Contracts Are](What-Contracts-Are.md).
