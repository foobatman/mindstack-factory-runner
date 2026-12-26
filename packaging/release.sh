#!/bin/sh
# Publishes the current commit of main from a Mac ("make release"). CI has no Mac,
# so this is the only way a build is published. It runs "make check-mac", asks,
# then makes a pre-release of the files that were checked and points
# factory-runner-latest at it. It uses your "gh" sign-in; no token is needed.
# If it fails after the release was made, run it again to finish.
set -eu
cd "$(dirname "$0")/.."
repo=${GITHUB_REPOSITORY:-foobatman/mindstack-factory-runner}
fail() { echo "release: $1" >&2; exit 1; }
confirm() {
  printf '%s [y/N] ' "$1"
  read -r answer || answer=
  case $answer in y | Y | yes) ;; *) fail "nothing was published" ;; esac
}
# Points factory-runner-latest at a release, from the checksum that was published.
update_tap() {
  published=$(mktemp -d)
  trap 'rm -rf "$published"' EXIT
  gh release download "$1" --repo "$repo" --pattern SHA256SUMS --dir "$published"
  packaging/homebrew/publish.sh factory-runner-latest "$1" "$published/SHA256SUMS" ||
    fail "$1 is published but the tap was not updated: run this again"
}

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

# Already published from this commit: only the tap may be left to do.
for n in $numbers; do
  if echo "$tags" | grep -qx "$commit	refs/tags/$base.$n"; then
    confirm "$base.$n is already published from this commit. Update the tap?"
    update_tap "$base.$n"
    exit 0
  fi
done

last=$(echo "$numbers" | tail -n 1)
version=$base.$((${last:-0} + 1))
echo "$tags" | grep -q "	refs/tags/$version\$" && fail "the tag $version already exists"

# Builds dist/ for this version. Nothing is rebuilt after this.
make check-mac VERSION="$version"

echo
echo "version: $version"
echo "commit:  $(git log -1 --format='%H %s')"
confirm "Publish this as a pre-release?"
gh release create "$version" "dist/factory-$version-darwin-arm64.tar.gz" dist/factory dist/SHA256SUMS \
  --repo "$repo" --target "$commit" --title "$version" --prerelease --generate-notes
update_tap "$version"
