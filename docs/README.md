# ProdCaptain's documents

Which document answers which question. Start with the one for your question; each links to the rest.

## For people who use ProdCaptain

| Question | Document |
| --- | --- |
| What is ProdCaptain, and how do I start? | The [README](../README.md), then [Install and Update](wiki/Install-and-Update.md) and [Your First Run](wiki/Your-First-Run.md) |
| How do I do a task, step by step? | The [documentation pages](wiki/Home.md), one question each, published as the [GitHub Wiki](https://github.com/lbardelli/prodcaptain/wiki) |
| What does every command, option and screen do? | The [user guide](user-guide.md), the complete reference |
| What can't it do yet? | [Known Limitations](wiki/Known-Limitations.md) |
| What changed in a release? | The [changelog](../CHANGELOG.md) |
| How do I report a security problem? | [SECURITY.md](../SECURITY.md) |

## For contributors

| Question | Document |
| --- | --- |
| How do I build, test and propose a change? | [CONTRIBUTING.md](../CONTRIBUTING.md) |
| What is the product for, and for whom? | The [brief](brief.md) |
| What must each journey do, step by step? | The [journeys](journeys.md) |
| How is it built, with which technologies, and what are its security requirements? | The [architecture](architecture.md) |
| Why was a design decision made? | The [decision records](adr/), one per decision |

The brief, the journeys, the architecture and the decision records are the contract documents: where another document disagrees with them, they win. Their paths don't change, because the project's profile and earlier approvals name them.

## For maintainers

| Question | Document |
| --- | --- |
| How is ProdCaptain built with its own workflows? | [Building ProdCaptain with its own workflows](maintainers/factory-workflow.md) |
| How is the repository protected, and how is a release built, accepted and published? | [Protecting the repository and releasing ProdCaptain](maintainers/releasing.md) |
| How are the documentation pages changed and published to the Wiki? | [Maintaining and publishing the documentation pages](maintainers/wiki-maintenance.md), and [`wiki-publish.sh`](maintainers/wiki-publish.sh) |
| Which decisions of 2026-12-14 do the documents cite as D*n*? | [The operator's decisions](maintainers/decisions.md) |

## Media and design

| Folder | What it holds |
| --- | --- |
| [`brand/`](media/brand/) | The README's header, buttons and life-cycle diagram, each in a light and a dark version |
| [`videos/`](media/videos/README.md) | The README's clips: a GIF to show in place, and the narrated MP4 |
| [`design/`](design/) | The design system the VS Code extension follows ([ADR-017](adr/ADR-017-extension-design-system.md)) |
| [`wiki/images/`](wiki/images/) | The documentation pages' banners and pictures |
