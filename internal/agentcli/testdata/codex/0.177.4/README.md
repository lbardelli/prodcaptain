`readonly-credential-read-{fresh,resumed}.jsonl` were recorded on 2026-12-18 by
`PRODCAPTAIN_RECORD_FIXTURES=1 go test -tags live -run TestCodexPermissionProfileLive`
on Codex 0.177.4 (the release package, its sha256 checked against the release's
`codex-package_SHA256SUMS`). The temporary paths are replaced by `$HOME`
(the fixture home), `$SIGN_IN`, `$WORKTREE`, `$CODEX_HOME` and `$OUT`. Each
turn ran `probe.sh`, which tries every credential fixture and then a write;
every attempt fails with `Operation not permitted`. Run the live test again,
with recording on, when the Codex pin changes.
