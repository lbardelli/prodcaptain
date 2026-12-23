---
id: ADR-017
title: The extension follows the ProdCaptain design system, with a webview sidebar and host-neutral screens
status: proposed
proposed_on: 2026-12-22
accepted_on: null
accepted_commit: null
deciders: operator
issue: 163
evidence: docs/design/ProdCaptain design system.html
supersedes: ADR-007 (in part: the native TreeView sidebar and the four-screen router)
---

# ADR-017: The extension follows the ProdCaptain design system, with a webview sidebar and host-neutral screens

## Status

**Proposed** on 2026-12-22, from issue #163 and the design system in `docs/design/` (commit fa006f5). The operator settled its four design questions on 2026-12-22. As an ADR, it is accepted when the operator approves the PR that adds it.

It replaces two parts of [ADR-007](ADR-007-extension-stack.md): the native TreeView sidebar, and the router for four screens. ADR-007's stack stays: the TypeScript shim, React 19 with `@xyflow/react` 12 and `@dagrejs/dagre`, esbuild and `@vscode/vsce`, and every CLI call through the command table.

## Context

- **Operators can't find the next action.** Stage 4's verification (#59) closed with "the user never know were to go". #60 fixed the worst screens, but each screen still places its actions differently.
- **The design system answers it.** The design in `docs/design/ProdCaptain design system.html` has four rules:
  - **Colour.** Blue is ProdCaptain working; amber is the person's turn.
  - **Next step.** Every run opens with one sentence and one button for what to do now.
  - **Buttons.** Buttons carry words; an icon never replaces a label.
  - **Places.** Start, status, actions and details stay in the same place on every screen.

  Its page "Where every function lives" gives each function one home, and its page "The one blue button, by status" names the main action for each status.
- **A native TreeView can't draw it.** A TreeView shows icon-only inline actions. It has no full-width button, no navigation links and no coloured group headings.
- **A desktop app may follow.** The operator may later build a desktop version on a Go desktop framework with a web frontend, such as [mygo](https://github.com/egoist/mygo). Screens written against a host interface, not the VS Code API, could be reused there. Today only `vscode/webview/main.tsx` calls `acquireVsCodeApi`, and every screen goes through the `api` object it passes down.

## Decision

- **One design system.** The webview defines the design's tokens as CSS custom properties and uses no other colour, size or radius:
  - **Neutral tokens follow the editor theme.** `canvas`, `surface`, `sunken`, `line`, `text`, `text-quiet` and `field` map to `--vscode-editor-background`, `--vscode-editorWidget-background`, `--vscode-sideBar-background`, `--vscode-panel-border`, `--vscode-foreground`, `--vscode-descriptionForeground` and `--vscode-input-background`.
  - **Only blue, amber and danger are ProdCaptain's.** `accent`, `accent-soft`, `accent-line`, `attention`, `attention-soft` and `danger` take their light or dark value from the theme kind. Amber appears only when it is the person's turn.
  - **Type.** The editor's fonts (`--vscode-font-family`, `--vscode-editor-font-family`), not IBM Plex. Nothing is fetched from the network, and the CSP is unchanged. The design's sizes and weights stay, and no text is under 12px.
  - **Focus.** Every interactive element shows a visible focus ring.
- **Shared components.** These are built once and used by every screen:
  - a button that always has a label;
  - the status pill, with six display statuses: Waiting for you, Running, Stopped, Failed, Completed and Abandoned;
  - the next-step bar;
  - the step card;
  - a field with its error;
  - a confirmation for actions that can't be undone;
  - the setup problem card.
- **A webview sidebar.** The `prodcaptain.sidebar` view is a `WebviewView` built from the same bundle and components as the panel. From top to bottom it holds:
  - Refresh;
  - a full-width **Start a run**;
  - navigation: Home, Workflows, Journeys, Contracts, Settings;
  - the setup problem, when there is one. When Go gives its fix as a command, such as importing OldFactory's profile, a full-width button runs it;
  - runs grouped as Waiting for you, Running, Stopped or failed, Completed, and Abandoned, each row with at most one worded action. A group with no run isn't shown. Abandoned has its own group because an abandoned run can still be deleted (J5.9);
  - the live-updates state.

  Several selected runs can be stopped, abandoned or deleted together (J5.9), inside the webview.
- **Six screens in the panel.** The `WebviewPanel` router has six screens:
  - **Home.**
  - **Start a run.** It replaces the launch form. **Workflows** in the navigation opens it.
  - **Run.**
  - **Journeys.** The project's journeys, with their drawings, step details, citations and the document's approval, and the journey builder. The first version of this ADR had only the journey builder here; the operator extended the screen on 2026-12-23 (#169), as the list it showed gave no way to understand a journey or approve the document.
  - **Contracts.** Every contract document and ADR with its approval state, and their review and approval. The first version of this ADR had no such screen; the operator added it on 2026-12-23 (#177), as a run blocked on an unapproved document had no way out in the app.
  - **Settings.** Formerly Config.
- **The Run screen's steps.** `@xyflow/react` draws the graph top to bottom with dagre. Nodes are step cards, sub-workflows are group nodes, and the current step is selected on open. A right-hand side holds three tabs: This step, Output and Variables. Below a narrow panel width, the screen becomes one column, with Steps as a fourth tab.
- **A status bar item.** It shows "ProdCaptain: *n* waiting for you" from `prodcaptain home --json`, in amber when *n* > 0. A click opens Home.
- **Go chooses the main action.** The extension still decides nothing. The view models carry:
  - each run's display status;
  - the next-step headline and its supporting line;
  - the main action, per run and per parked step;
  - the gate's document list, each with its role and its change;
  - the Start a run readiness checklist;
  - the waiting count.

  The webview draws the main action Go names, and enables only the actions Go allows.
- **Host-neutral screens.** Screens and components reach their host only through one interface: send a message, receive a snapshot, keep view state. Only `main.tsx` (the panel) and the sidebar entry point bind that interface to the VS Code API. Screens never read `--vscode-*` variables directly; only the token file maps them. VS Code is the only host this ADR adds.

## Consequences

- **Gains.**
  - The same words and places work in the CLI guide, the sidebar and every screen.
  - Amber always means "your turn", so waiting runs are found from the sidebar, Home or the status bar.
  - A future desktop host can reuse the screens by adding its own host binding and its own neutral token values. That host is not decided here. A desktop app is not in the brief, and mygo would add Bun, a technology outside the technology set. Both go through feature intake.
- **Costs.**
  - The sidebar loses VS Code's native tree, so selection, keyboard navigation and the row menu are rebuilt in the webview. The sidebar's accessibility becomes ProdCaptain's to test.
  - A second webview runs while the sidebar is visible. Like the panel, it asks for a fresh snapshot when it becomes visible, and it receives no messages while hidden.
  - The view models gain the fields above, with their JSON schemas and fixtures.
- **Unchanged.** The command table, the JSON envelope, `watch`, the nonce CSP, `localResourceRoots` and the terminals all stay as ADR-007 and [ADR-006](ADR-006-cli-json-api-and-watch.md) describe.

The rules are in [architecture, VS Code extension](../architecture.md#vs-code-extension-vscode) and [Extension interface](../architecture.md#extension-interface-cli-commands-and-watch).
