#!/bin/sh
# Applies the repository's protection settings (ADR-026):
#
#   sh .github/protect.sh [<owner/repo>]
#
# It needs gh, signed in as an admin of the repository. It can be run again:
# each ruleset is replaced by the file here, and nothing else is removed. Run it
# once now, and again as soon as the repository is public, because some settings
# exist only then.
set -eu

cd "$(dirname "$0")"
repo=${1:-lbardelli/prodcaptain}
visibility=$(gh api "repos/$repo" --jq .visibility)
echo "$repo is $visibility"

ruleset() {
  id=$(gh api --method GET "repos/$repo/rulesets" -f per_page=100 --jq '.[] | "\(.id) \(.name)"' |
    while read -r n rest; do
      if grep -qF "\"name\": \"$rest\"" "rulesets/$1"; then echo "$n"; fi
    done)
  if [ -n "$id" ]; then
    gh api --method PUT "repos/$repo/rulesets/$id" --input "rulesets/$1" --silent
  else
    gh api --method POST "repos/$repo/rulesets" --input "rulesets/$1" --silent
  fi
  echo "ruleset $1: on"
}

ruleset main.json
ruleset release-tags.json
ruleset release-tag-creation.json

gh api --method PUT "repos/$repo/immutable-releases" --silent
echo "immutable releases: on, for releases published from now on"

gh api --method PUT "repos/$repo/actions/permissions/workflow" \
  -f default_workflow_permissions=read -F can_approve_pull_request_reviews=false --silent
echo "Actions token: read-only, and can't approve pull requests"

if [ "$visibility" != public ]; then
  echo "Run this again once the repository is public. It then requires CI on main, holds"
  echo "outside contributors' workflows for approval, and turns on private vulnerability"
  echo "reporting and secret scanning."
  exit 0
fi

# Actions minutes are free only in a public repository: in a private one, a
# required check would block every merge once the month's minutes are used.
ruleset main-ci.json

gh api --method PUT "repos/$repo/actions/permissions/fork-pr-contributor-approval" \
  -f approval_policy=all_external_contributors --silent
echo "outside contributors' workflows: run only after your approval"

gh api --method PUT "repos/$repo/private-vulnerability-reporting" --silent
echo "private vulnerability reporting: on"

gh api --method PATCH "repos/$repo" --silent --input - <<'JSON'
{"security_and_analysis": {"secret_scanning": {"status": "enabled"}, "secret_scanning_push_protection": {"status": "enabled"}}}
JSON
echo "secret scanning and push protection: on"
