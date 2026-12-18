`readonly-structured.jsonl` was recorded on 2026-12-18 from Claude Code 2.1.332
running the read-only argument set (`claudeReadOnlyArgs`) with `--json-schema`,
in a scratch repository, on a Haiku model. Only the fields the tests read are
kept: paths, usage detail, account data and tool results are removed or
replaced. Its `system/init.tools` shows that `--json-schema` adds the
`StructuredOutput` tool, which `VerifyReadOnly` accepts.
