#!/bin/sh
# Publishes the current commit of main from a Mac ("make release"). CI has no Mac,
# so this is the only way a build is published. It runs "make check-mac", asks, and
# makes a release of the files that were checked, here and in the public repository
# homebrew-factory. Everybody who installs or updates from then on gets it. It uses your
# "gh" sign-in; no token is needed.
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
# Puts a release in the public repository, where the app and the installer look: the files
# that were published here. Apps up to v0.1.8 look here, so both have them.
update_tap() {
  published=$(mktemp -d)
  trap 'rm -rf "$published"' EXIT
  gh release download "$1" --repo "$repo" --dir "$published"
  packaging/tap-release.sh runner "$1" "$published" true ||
    fail "$1 is published here but not in homebrew-factory: run this again"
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
# Already published from this commit: only the public repository may be left to do.
for n in $numbers; do
  if echo "$tags" | grep -qx "$commit	refs/tags/$base.$n"; then
    confirm "$base.$n is already published from this commit. Finish it in homebrew-factory?"
    update_tap "$base.$n"
    exit 0
  fi
done
last=$(echo "$numbers" | tail -n 1)
version=$base.$((${last:-0} + 1))
if echo "$tags" | grep -q "	refs/tags/$version\$"; then fail "the tag $version already exists"; fi

# The Linux programs are built by GitHub meanwhile, from the same commit.
gh workflow run linux.yml --repo "$repo" --ref main -f version="$version" -f commit="$commit"

# Builds dist/ for this version. Nothing is rebuilt after this.
make check-mac VERSION="$version"

run=
tries=0
while [ -z "$run" ]; do
  run=$(gh run list --repo "$repo" --workflow linux.yml --event workflow_dispatch --limit 20 --json databaseId,displayTitle \
    --jq "[.[] | select(.displayTitle == \"linux $version $commit\")][0].databaseId // empty")
  tries=$((tries + 1))
  [ -n "$run" ] || [ $tries -lt 30 ] || fail "the Linux build did not start"
  [ -n "$run" ] || sleep 2
done
gh run watch "$run" --repo "$repo" --exit-status >/dev/null || fail "the Linux build failed: gh run view $run --log-failed"
linux=$(mktemp -d)
trap 'rm -rf "$linux"' EXIT
gh run download "$run" --repo "$repo" --dir "$linux"
for arch in amd64 arm64; do
  cp "$linux"/*/factory-runner-linux-$arch.tar.gz dist/ || fail "there is no Linux build for $arch"
done
(cd dist && shasum -a 256 *.tar.gz *.pkg > SHA256SUMS)

echo
echo "version: $version"
echo "commit:  $(git log -1 --format='%H %s')"
confirm "Publish this for everybody?"
gh release create "$version" dist/factory-runner-darwin-arm64.tar.gz dist/factory-runner-darwin-arm64.pkg \
  dist/factory-runner-linux-amd64.tar.gz dist/factory-runner-linux-arm64.tar.gz dist/SHA256SUMS \
  --repo "$repo" --target "$commit" --title "$version" --latest --generate-notes
rm -rf "$linux"
update_tap "$version"
