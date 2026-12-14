#!/bin/sh
# Publishes the actionable findings of a test-audit report as GitHub issues,
# one per stable key (`scenario:<id>` or `suite`). Deterministic: no model.
#
#   publish.sh <report.json> --repo <owner/repo> --label <label> [--run-url <url>] [--dry-run]
#
# The report must pass schemas/validate/test-audit.jq. Each issue body carries
# the marker `<!-- test-audit-key: <key> -->`. An open issue with the label and
# the key's marker is updated in place; otherwise a new issue is opened with
# the label. Closed issues are left alone, so a finding that returns after its
# issue was closed opens a new one. No actionable findings means no writes.
# Prints one line per key: CREATED <key> <url>, UPDATED <key> #<n>, or, with
# --dry-run, WOULD-CREATE / WOULD-UPDATE. `gh` is $FACTORY_GH when set.
set -eu
here=$(cd "$(dirname "$0")" && pwd -P)
root=${FACTORY_ROOT:-$(cd "$here/../../.." && pwd -P)}
gh=${FACTORY_GH:-gh}
die() { echo "publish.sh: $*" >&2; exit 1; }

[ $# -ge 1 ] || die "usage: publish.sh <report.json> --repo <owner/repo> --label <label> [--run-url <url>] [--dry-run]"
report=$1; shift
repo= label= run_url= dry=
while [ $# -gt 0 ]; do
  case $1 in
    --repo) repo=${2:-}; shift 2 ;;
    --label) label=${2:-}; shift 2 ;;
    --run-url) run_url=${2:-}; shift 2 ;;
    --dry-run) dry=1; shift ;;
    *) die "unknown option $1" ;;
  esac
done
[ -n "$repo" ] && [ -n "$label" ] || die "--repo and --label are required"
[ -f "$report" ] || die "no report $report"
jq -e -f "$root/schemas/validate/test-audit.jq" "$report" >/dev/null ||
  die "$report fails schemas/validate/test-audit.jq"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/audit-publish.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
jq -r '.findings[] | select(.actionable) | .key' "$report" >"$tmp/keys"
if [ ! -s "$tmp/keys" ]; then
  echo "NONE no actionable findings"
  exit 0
fi
"$gh" issue list --repo "$repo" --label "$label" --state open --limit 500 --json number,body >"$tmp/open" ||
  die "could not list open issues in $repo"

while IFS= read -r key; do
  marker="<!-- test-audit-key: $key -->"
  jq -r --arg key "$key" --arg marker "$marker" --arg run "$run_url" '
    . as $r
    | (.findings[] | select(.key == $key)) as $f
    | (.candidates[] | select(.key == $key)) as $c
    | $marker,
      "Test audit finding for `\($key)` (\($c.signals | join(", "))), from the audit of \($r.generated_at[:10]) at commit \($r.commit // "unknown")\(if $run != "" then " ([run](\($run)))" else "" end).",
      "",
      "- **Timing evidence:** \($f.timing_evidence)",
      "- **Ranked signal:** \($c.reason)",
      "- **Effort:** \($f.effort)",
      "- **Simplification:** \($f.simplification)",
      "- **Behavior to preserve:** \($f.preserve)",
      "- **Verify before and after:** \($f.verify)",
      "",
      "Evidence: \($r.evidence.status), \($r.evidence.comparable_runs) comparable run(s)\($r.evidence | if .current == null then "" else
        " (regressions, suite growth: \(.baseline.image // "unknown image") at \(.baseline.commit // "unknown" | .[:12]); slow tests: \(.current.runs) bounded run(s) on \(.current.image // "unknown image") at \(.current.commit // "unknown" | .[:12]))" end). Make the change through the regular pull request workflow. The next audit updates this issue while the finding remains."
  ' "$report" >"$tmp/body"
  title=$(jq -r --arg key "$key" '
    if $key == "suite" then "Test audit: reduce test suite runtime growth"
    elif $key == "runner" then "Test audit: run the test suite faster"
    else "Test audit: simplify \($key | ltrimstr("scenario:"))" end' "$report")
  n=$(jq -r --arg m "$marker" '[.[] | select(.body | contains($m)) | .number] | sort | first // empty' "$tmp/open")
  if [ -n "$n" ]; then
    if [ -n "$dry" ]; then echo "WOULD-UPDATE $key #$n"; continue; fi
    "$gh" issue edit "$n" --repo "$repo" --title "$title" --body-file "$tmp/body" >/dev/null ||
      die "could not update #$n for $key"
    echo "UPDATED $key #$n"
  else
    if [ -n "$dry" ]; then echo "WOULD-CREATE $key"; continue; fi
    url=$("$gh" issue create --repo "$repo" --label "$label" --title "$title" --body-file "$tmp/body") ||
      die "could not open an issue for $key"
    echo "CREATED $key $url"
  fi
done <"$tmp/keys"
