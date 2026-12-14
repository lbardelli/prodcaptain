#!/bin/sh
# The greenfield guard. Run from the worktree root:
#   sh <path to this file> <profile-path>
# Exit 0 only when .factory/inception/selection.json records a greenfield
# decision for this profile and worktree whose starting commit is an ancestor
# of HEAD. Anything else prints the stop message and exits nonzero.
set -u
profile=${1-}
record=.factory/inception/selection.json
id=$(jq -er '.id | strings' "$profile" 2>/dev/null) || id=${profile##*/} id=${id%.json}

stop() {
  printf 'no greenfield selection for %s: run /project-intake --greenfield for a new project, or /onboard-project for an existing one\n' "${id:-<unknown>}" >&2
  printf 'greenfield guard: %s\n' "$1" >&2
  exit 1
}

[ $# -eq 1 ] && [ -f "$profile" ] || stop "no profile file given"
[ -f "$record" ] || stop "no $record"
# One object with every field, each a non-blank string.
jq -e -s 'length == 1 and (.[0] | . as $r | type == "object"
  and all("profile_id", "worktree", "starting_commit", "mode", "approver", "decided_at";
          $r[.] | type == "string" and test("\\S")))' "$record" >/dev/null 2>&1 ||
  stop "$record is not a record with every field"
field() { jq -r ".$1" "$record"; }
[ "$(field mode)" = greenfield ] || stop "mode is not greenfield"
[ "$(field profile_id)" = "$(jq -r '.id // empty' "$profile" 2>/dev/null)" ] || stop "the record is for another profile"
top=$(git rev-parse --show-toplevel 2>/dev/null) || stop "not in a git worktree"
[ "$(field worktree)" = "$top" ] || stop "the record is for another worktree"
start=$(field starting_commit)
# A full object ID only: a name such as HEAD would move with the branch.
printf '%s' "$start" | jq -R -s -e 'test("\\A([0-9a-f]{40}|[0-9a-f]{64})\\z")' >/dev/null ||
  stop "starting_commit is not a full commit ID"
git merge-base --is-ancestor "$start" HEAD 2>/dev/null || stop "starting commit is not an ancestor of HEAD"
