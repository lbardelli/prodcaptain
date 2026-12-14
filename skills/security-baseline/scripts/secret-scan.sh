#!/bin/sh
# The secret scan. Run from the worktree root: sh <path to this file>.
# Prints `path:line` for each match and a bare path for each tracked env file,
# never a value. Exit 0: clean. 1: hits. 2: the scan failed. 3: something is
# staged. The patterns live only here.
git rev-parse --show-toplevel >/dev/null || exit 2
git diff --cached --quiet || { echo 'staged changes: unstage them (git reset -q) and rerun; stage and commit only after a clean scan' >&2; exit 3; }
hits=$(git grep -nIiE --untracked \
  -e '(password|passwd|pwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token)["'\'']?[[:space:]]*[:=][[:space:]]*["'\''][^"'\''$ {<(][^"'\'' ]{5,}["'\'']' \
  -e '^[[:space:]]*(export[[:space:]]+)?[A-Za-z0-9_.-]*(password|passwd|pwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token)[[:space:]]*[:=][[:space:]]*[^"'\''$[:space:]{<(][^[:space:],;().]{5,}[[:space:]]*$' \
  -e '-----BEGIN [A-Z ]*PRIVATE KEY-----' \
  -e 'AKIA[0-9A-Z]{16}' \
  -e 'gh[pousr]_[A-Za-z0-9]{36}' \
  -e 'xox[abprs]-[A-Za-z0-9-]{10,}' \
  -- . ':(exclude)*.lock'); rc=$?
[ "$rc" -le 1 ] || exit 2
tracked=$(git ls-files) || exit 2
envs=$(printf '%s\n' "$tracked" | grep -E '(^|/)\.env($|\.)' | grep -vE '\.(example|sample|template)$')
found=0
[ -z "$hits" ] || { printf '%s\n' "$hits" | cut -d: -f1,2; found=1; }
[ -z "$envs" ] || { printf '%s\n' "$envs"; found=1; }
exit "$found"
