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
| How is ProdCaptain built with its own skills and workflows? | [Building ProdCaptain with the factory skills](factory-workflow.md) |
| How is the repository protected, and how is a release built, accepted and published? | The user guide's [Repository settings](user-guide.md#repository-settings) |
| How are the documentation pages changed and published to the Wiki? | [Maintaining and publishing the documentation pages](wiki-maintenance.md), and [`wiki-publish.sh`](wiki-publish.sh) |
| Where did each imported skill and schema come from? | [Imports](imports.md) |

## Media and design

| Folder | What it holds |
| --- | --- |
| [`brand/`](brand/) | The README's header, buttons and life-cycle diagram, each in a light and a dark version |
| [`videos/`](videos/README.md) | The README's clips: a GIF to show in place, and the narrated MP4 |
| [`design/`](design/) | The design system the VS Code extension follows ([ADR-017](adr/ADR-017-extension-design-system.md)) |
| [`wiki/images/`](wiki/images/) | The documentation pages' banners and pictures |

## Records

Working papers kept for their history. They describe the project when they were written, not as it is now; the contract documents above are current.

| Document | What it holds |
| --- | --- |
| [`plans/`](plans/) | The plans, and the contract files that runs write before they deliver |
| [`research/`](research/) | Research, test audits and the qualification record |
| [Solution architecture of 2026-12-14](2026-12-14-prodcaptain-solution-architecture.md) | The first research and the alternatives. Parts predate later decisions |
| [Security baseline of 2026-12-14](2026-12-14-security.md) | The first security baseline |
| [Project overview](PROJECT_OVERVIEW.md) | The original project overview |
| [Project shape](project-shape.md) | Repository and GitHub project structure, as recommended before the build |
| [Wiki migration](wiki-migration.md) | How the documentation pages were made from the user guide |
