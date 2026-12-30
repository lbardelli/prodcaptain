#!/usr/bin/env bash
# Checks a published release against the release keys of this checkout:
#
#   .github/verify-release.sh <owner/repo> [<tag>]
#
# Without a tag it checks the latest full release, or the newest published
# beta while there is none. Run it from a checkout of main
# with its whole history. It needs gh, git, ssh-keygen, go and jq.
set -euo pipefail

repo=${1:?usage: verify-release.sh <owner/repo> [<tag>]}
tag=${2:-}
cd "$(dirname "$0")/.."
keys=$PWD/release/allowed_signers
signer=prodcaptain-release

fail() { echo "verify-release: $*" >&2; exit 1; }
sha256() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }

# With no tag, the latest full release, or the newest published beta while
# there is none: never a test release or a draft.
if [ -z "$tag" ]; then
  tag=$(gh api "repos/$repo/releases/latest" --jq .tag_name 2>/dev/null) ||
    tag=$(gh api "repos/$repo/releases?per_page=100" \
      --jq '[.[] | select((.draft | not) and (.tag_name | test("^v[0-9]+\\.[0-9]+\\.[0-9]+-beta\\.[1-9][0-9]*$")))][0].tag_name // empty')
  [ -n "$tag" ] || fail "there is no full release and no published beta to check; name a tag"
fi
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-(beta|test)\.[1-9][0-9]*)?$ ]] || fail "$tag is not a release tag"
pre_release=${BASH_REMATCH[1]}

# The tag: signed by the release key, on a commit of main.
git fetch --quiet --force origin "refs/tags/$tag:refs/tags/$tag" 2>/dev/null ||
  git rev-parse --quiet --verify "refs/tags/$tag" >/dev/null || fail "there is no tag $tag"
[ "$(git cat-file -t "refs/tags/$tag")" = tag ] || fail "the tag $tag is not signed"
git -c gpg.ssh.program=ssh-keygen -c "gpg.ssh.allowedSignersFile=$keys" verify-tag "refs/tags/$tag" ||
  fail "the tag $tag is not signed by a key in release/allowed_signers"
commit=$(git rev-parse --verify "refs/tags/$tag^{commit}")
git merge-base --is-ancestor "$commit" HEAD || fail "the tag $tag is not on main"

# The files: exactly the ones a release has.
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
gh release download "$tag" --repo "$repo" --dir "$dir"
tarball=prodcaptain-$tag-darwin-arm64.tar.gz
want=$(printf '%s\n' "$tarball" checksums.txt checksums.txt.sig)
[ -n "$pre_release" ] || want=$(printf '%s\n' "$want" acceptance-report.json)
[ "$(find "$dir" -type f -exec basename {} \; | LC_ALL=C sort)" = "$(LC_ALL=C sort <<<"$want")" ] ||
  fail "the release doesn't hold exactly these files: ${want//$'\n'/, }"

# The signature of the checksums, the checksum of the tarball, the binary alone in it.
ssh-keygen -Y verify -f "$keys" -I "$signer" -n "$signer" -s "$dir/checksums.txt.sig" <"$dir/checksums.txt" ||
  fail "checksums.txt is not signed by a key in release/allowed_signers"
[ "$(cat "$dir/checksums.txt")" = "$(sha256 "$dir/$tarball")  $tarball" ] || fail "the tarball is not the one that was signed"
[ "$(tar -tzf "$dir/$tarball")" = prodcaptain ] || fail "the tarball must hold the binary prodcaptain alone"

# The binary: built from the tag's commit, and the one acceptance ran on.
tar -xzOf "$dir/$tarball" prodcaptain >"$dir/prodcaptain"
info=$(go version -m "$dir/prodcaptain")
for setting in "vcs.revision=$commit" vcs.modified=false GOOS=darwin GOARCH=arm64; do
  grep -qE "[[:space:]]${setting//./\\.}\$" <<<"$info" || fail "the binary's build information doesn't say $setting"
done
if [ -z "$pre_release" ]; then
  [ "$(jq -r 'select(.ok == true).binary_sha256' "$dir/acceptance-report.json")" = "$(sha256 "$dir/prodcaptain")" ] ||
    fail "the acceptance report is not a pass for this binary"
fi
echo "$tag is verified: commit $commit, binary sha256 $(sha256 "$dir/prodcaptain")"
