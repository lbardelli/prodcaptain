`readonly-structured.jsonl` was recorded on 2026-12-18 from Claude Code 2.1.332
running the read-only argument set (`claudeReadOnlyArgs`) with `--json-schema`,
in a scratch repository, on a Haiku model. Only the fields the tests read are
kept: paths, usage detail, account data and tool results are removed or
replaced. Its `system/init.tools` shows that `--json-schema` adds the
`StructuredOutput` tool, which `VerifyReadOnly` accepts.

`readonly-credential-read-{fresh,resumed}.jsonl` were recorded on 2026-12-18 by
`PRODCAPTAIN_RECORD_FIXTURES=1 go test -tags live -run TestClaudeCredentialReadLive`
on Claude Code 2.1.332, on a Haiku model. Each turn calls Read and Grep on
every OldFactory #243 credential fixture, placed inside the worktree so that only the
deny rules can stop them, then reads `README.md`. Only the `system/init` tools,
the tool calls, their results and the result event are kept, and the temporary
paths are replaced by `$WORKTREE`, `$HOME` (the fixture home) and `$SIGN_IN`.
Every fixture call is in the result's `permission_denials`. Run the live test
again, with recording on, when the Claude pin changes.
