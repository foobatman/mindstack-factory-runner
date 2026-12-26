#!/bin/sh
# Makes a published build the stable release. The files are not rebuilt, so what
# was tested is what ships. Safe to run again for the same version.
# The "promote" workflow runs it; by hand it uses your "gh" sign-in.
#   promote.sh [version]
set -eu
here=$(cd "$(dirname "$0")" && pwd)
repo=${GITHUB_REPOSITORY:-foobatman/mindstack-factory-runner}
fail() { echo "::error::$1" >&2; exit 1; }
newest() { sort -V | tail -n 1; }

all=$(gh release list --repo "$repo" --exclude-drafts --limit 1000 --json tagName,isPrerelease \
  --jq '.[] | "\(.tagName) \(.isPrerelease)"' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+ ') || fail "nothing has been published yet"
stable=$(echo "$all" | awk '$2 == "false" { print $1 }' | newest)
version=${1:-$(echo "$all" | awk '{ print $1 }' | newest)}

echo "$all" | awk -v v="$version" '$1 == v { found = 1 } END { exit !found }' || fail "$version is not a published build"
# Homebrew does not move anyone back, so a bad release is fixed by a newer one.
[ "$(printf '%s\n' "$stable" "$version" | newest)" = "$version" ] || fail "$version is older than the stable release, $stable"
case $(gh api "repos/$repo/compare/$version...main" --jq .status) in
  ahead | identical) ;;
  *) fail "$version was not built from main" ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
gh release download "$version" --repo "$repo" --dir "$work"
# A Mac may lack sha256sum; shasum does the same.
if command -v sha256sum >/dev/null; then sum=sha256sum; else sum="shasum -a 256"; fi
(cd "$work" && $sum --check --strict SHA256SUMS) || fail "the files of $version do not match their checksums"

# The notes list everything since the last stable release, not the last build.
if [ -n "$stable" ] && [ "$stable" != "$version" ]; then
  gh api "repos/$repo/releases/generate-notes" -f tag_name="$version" -f previous_tag_name="$stable" --jq .body > "$work/notes"
  gh release edit "$version" --repo "$repo" --notes-file "$work/notes"
fi
gh release edit "$version" --repo "$repo" --prerelease=false --latest
"$here/homebrew/publish.sh" factory-runner "$version" "$work/SHA256SUMS"
echo "::notice::$version is now the stable release"
