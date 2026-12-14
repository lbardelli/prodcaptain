#!/bin/sh
# Checks a docs PR for references into the ignored onboarding run directory.
# Run from the consumer repository:
#   sh <path to this file> <base-sha> <head-sha>
# Read-only. It searches every file the head changes since its merge base with
# <base-sha>, as committed at <head-sha>. Prints `path:line` per reference.
# Exit 0: none. 1: references found. 2: usage, or the check could not run.
set -u
die() { printf 'citations: %s\n' "$*" >&2; exit 2; }
[ $# -eq 2 ] || die 'usage: check-citations.sh <base-sha> <head-sha>'
for c in "$1" "$2"; do
  [ "$(git cat-file -t "$c" 2>/dev/null)" = commit ] || die "missing commit $c: fetch it"
done
files=$(git -c core.quotePath=false diff --name-only --no-renames --diff-filter=d "$1...$2" --) ||
  die "cannot list the changes in $1...$2"
[ -n "$files" ] || die "no changed files in $1...$2"
found=0
while IFS= read -r f; do
  # git still quotes a name with a quote, backslash or control character.
  case $f in '"'*) die "cannot check the quoted file name $f" ;; esac
  s=0
  hits=$(git grep -n -a -F --full-name --no-color -e '.factory/onboarding/' "$2" -- ":(top,literal)$f") || s=$?
  case $s in
    0) printf '%s\n' "$hits" | awk -v p="$2:$f:" '{ r = substr($0, length(p) + 1); sub(/:.*/, "", r); print substr(p, index(p, ":") + 1) r }'
       found=1 ;;
    1) ;;
    *) die "cannot search $f at $2" ;;
  esac
done <<LIST
$files
LIST
[ "$found" -eq 0 ] || exit 1
