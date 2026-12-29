#!/bin/sh
# Publishes the current commit of main from a Mac ("make release"). CI has no Mac,
# so this is the only way a build is published. It runs "make check-mac", asks, and
# makes a release of the files that were checked. Everybody who installs or updates
# from then on gets it. It uses your "gh" sign-in; no token is needed.
set -eu
cd "$(dirname "$0")/.."
repo=${GITHUB_REPOSITORY:-foobatman/mindstack-factory-runner}
fail() { echo "release: $1" >&2; exit 1; }

[ "$(uname -sm)" = "Darwin arm64" ] || fail "needs an Apple silicon Mac"
[ -z "$(git status --porcelain)" ] || fail "there are uncommitted changes"
git fetch -q origin main
commit=$(git rev-parse HEAD)
[ "$commit" = "$(git rev-parse origin/main)" ] || fail "HEAD is not origin/main"
passed=$(gh run list --repo "$repo" --workflow test.yml --commit "$commit" --status success --json databaseId --jq length)
[ "${passed:-0}" -gt 0 ] || fail "the Linux checks have not passed on $commit"

base=v$(cat VERSION)
all=$(gh release list --repo "$repo" --exclude-drafts --limit 1000 --json tagName --jq '.[].tagName')
numbers=$(echo "$all" | awk -F. -v b="$base" '$1 "." $2 == b && NF == 3 && $3 ~ /^[0-9]+$/ { print $3 }' | sort -n)
tags=$(git ls-remote --tags origin)
for n in $numbers; do
  if echo "$tags" | grep -qx "$commit	refs/tags/$base.$n"; then fail "$base.$n is already published from this commit"; fi
done
last=$(echo "$numbers" | tail -n 1)
version=$base.$((${last:-0} + 1))
if echo "$tags" | grep -q "	refs/tags/$version\$"; then fail "the tag $version already exists"; fi

# Builds dist/ for this version. Nothing is rebuilt after this.
make check-mac VERSION="$version"

echo
echo "version: $version"
echo "commit:  $(git log -1 --format='%H %s')"
printf 'Publish this for everybody? [y/N] '
read -r answer || answer=
case $answer in y | Y | yes) ;; *) fail "nothing was published" ;; esac
gh release create "$version" dist/factory-runner-darwin-arm64.tar.gz dist/SHA256SUMS \
  --repo "$repo" --target "$commit" --title "$version" --latest --generate-notes
