#!/bin/sh
# Publishes docs/wiki/ to the repository's GitHub Wiki. See docs/maintainers/wiki-maintenance.md.
#
#   sh docs/maintainers/wiki-publish.sh <source ref> <release tag>
#
# The source ref holds the pages. Links to other documents go to the release
# tag. It works in a temporary folder and leaves the checkout as it is. It shows
# what changes, and pushes only after you type y.
set -eu

ref=${1:?usage: wiki-publish.sh <source ref> <release tag>}
tag=${2:?usage: wiki-publish.sh <source ref> <release tag>}
repo=https://github.com/lbardelli/prodcaptain
remote=${WIKI_REMOTE:-$repo.wiki.git}

commit=$(git rev-parse --verify "$ref^{commit}")
git rev-parse --verify --quiet "$tag^{commit}" >/dev/null || { echo "no tag $tag here: run git fetch --tags" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git archive --format=tar --output="$tmp/pages.tar" "$commit:docs/wiki"
mkdir "$tmp/pages"
tar -xf "$tmp/pages.tar" -C "$tmp/pages"
git clone --quiet "$remote" "$tmp/wiki"

rm -rf "$tmp/wiki"/*.md "$tmp/wiki/images"
if [ -d "$tmp/pages/images" ]; then
  cp -R "$tmp/pages/images" "$tmp/wiki/images"
fi
for f in "$tmp/pages"/*.md; do
  # Page links lose .md. Links out of the folder and images become addresses:
  # Home has another address depth than the other pages, so a relative image
  # path can't work on all of them.
  # The Wiki shows the file name as the title, so the page's own title goes.
  sed -E \
    -e '1,5{/^# /d;}' \
    -e 's/\]\(([A-Za-z0-9_-]+)\.md(#[^)]*)?\)/](\1\2)/g' \
    -e "s#href=\"([A-Za-z0-9_-]+)\.md\"#href=\"${repo}/wiki/\1\"#g" \
    -e "s#\]\(\.\./#](${repo}/blob/${tag}/docs/#g" \
    -e "s#(src=\"|srcset=\"|\]\()images/#\1${repo}/wiki/images/#g" \
    "$f" >"$tmp/wiki/$(basename "$f")"
done

cd "$tmp/wiki"
git add -A
if git diff --cached --quiet; then
  echo "The Wiki is already up to date."
  exit 0
fi
git --no-pager diff --cached --stat
printf 'Publish this to %s? It is live at once. [y/N] ' "$remote"
read -r answer </dev/tty
case $answer in
y | Y | yes) ;;
*) echo "Nothing was published."; exit 1 ;;
esac
git commit --quiet -m "Publish the documentation of $tag" -m "Source: $repo/tree/$commit/docs/wiki"
git push --quiet origin HEAD
echo "Published: $repo/wiki"
