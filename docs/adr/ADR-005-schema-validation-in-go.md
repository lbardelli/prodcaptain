---
id: ADR-005
title: Port the imported JSON Schema subset to Go
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#schema-validation-internalschema
supersedes: null
---

# ADR-005: Port the imported JSON Schema subset to Go

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

The earlier product validates the handoffs and documents the imported schemas describe with a `jq` implementation of a JSON Schema subset, plus 17 predicates of extra rules. The brief asks for Go only, with no external runtime. Codex sends `--output-schema` as a strict schema, and the imported schemas already follow that rule.

## Decision

- **A Go port of the subset.** `internal/schema` implements eight keywords: `$schema`, `type`, `enum`, `required`, `properties`, `additionalProperties`, `items` and `minimum`. Any other keyword is an error.
- **The predicates** become Go functions.
- **The schema files stay the single source of truth.** They live in `schemas/` and are loaded from the run snapshot.
- **The fixtures.** The 27 valid and 69 invalid fixtures imported with the schemas become table tests.
- **Validation fails closed,** with errors that give JSON paths.

## Consequences

- No new dependency.
- A schema that uses a new keyword needs a code change. That keeps the schemas Codex-strict.

## Alternatives

- **A JSON Schema library,** such as `santhosh-tekuri/jsonschema`, would give complete draft support. **Rejected:** it is a new dependency, while the schemas use only eight keywords.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
