---
id: ADR-007
title: The extension is a TypeScript shim with a React Flow webview
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#watch-and-the-extension
supersedes: null
---

# ADR-007: The extension is a TypeScript shim with a React Flow webview

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

The brief asks for a VS Code GUI with four screens (Goal 6):

- Home;
- Config;
- Run, a canvas of the workflow graph with a side panel per node;
- the journey builder, with a live graph.

The extension holds no business logic. VS Code extensions run TypeScript or JavaScript in the extension host, and webviews run browser code.

## Decision

- **A TypeScript 5 shim.** It:
  - finds `prodcaptain` and checks `prodcaptain version --json`;
  - runs `prodcaptain <command> --json` for every read and action, with `spawn(binary, argv)` and no shell, and keeps one `prodcaptain watch --json` per window ([ADR-006](ADR-006-cli-json-api-and-watch.md));
  - registers commands and a native TreeView sidebar;
  - hosts one `WebviewPanel` with an internal router for the four screens;
  - opens transient terminals from specs that Go supplies.
- **The webview** uses React 19 with `@xyflow/react` 12, and `@dagrejs/dagre` for layout.
- **The build.** esbuild bundles two outputs: Node/CJS for the shim, and browser/IIFE for the webview. `@vscode/vsce` packages the VSIX.
- **Node.js 24 with npm** builds, tests and packages `vscode/`. It is for development and checks only.
- **The tests** use `@vscode/test-cli` and `@vscode/test-electron`, with Playwright for the webview.
- **Compatibility and security.** `engines.vscode` is `^1.100.0`. The webview has a nonce-based CSP, and `localResourceRoots` is limited to `dist/`.

## Consequences

- TypeScript, Node.js 24, the VS Code Extension API, React with `@xyflow/react`, esbuild and `@vscode/vsce` are members of the technology set, owning `vscode/` only.
- React Flow 13 was released on 2026-11-16. ProdCaptain pins 12.x and moves to 13 deliberately.
- `retainContextWhenHidden` stays off, and the webview asks for a fresh snapshot whenever it becomes visible.

## Alternatives

- **Cytoscape.js:** draws on a canvas, makes HTML nodes awkward, and needs a plugin for the minimap.
- **Svelte Flow:** has the same features, but most examples and the Dify reference use React.
- **elkjs:** 448 KB gzipped, under EPL-2.0 or GPL-3.0, against dagre's 16 KB under MIT. Revisit only if edge routing is needed.

All three are rejected.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
