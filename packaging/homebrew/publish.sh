#!/bin/sh
# Writes a release's formula to the tap, and the formula of the shared "factory"
# command if that changed.
#   publish.sh factory-runner|factory-runner-latest <tag> <SHA256SUMS>
# By hand it uses your "gh" sign-in. In GitHub Actions it uses TAP_TOKEN, and does
# nothing, successfully, while the token or the tap is missing.
set -eu
tap=${TAP_REPO:-foobatman/mindstack-factory-homebrew-tap}
here=$(cd "$(dirname "$0")" && pwd)

if [ -n "${GITHUB_ACTIONS:-}" ] && [ -z "${TAP_TOKEN:-}" ]; then
  echo "::notice::HOMEBREW_TAP_TOKEN is not set; the tap was not updated"
  exit 0
fi
[ -z "${TAP_TOKEN:-}" ] || export GH_TOKEN="$TAP_TOKEN"
if ! gh repo view "$tap" >/dev/null 2>&1; then
  echo "::warning::$tap does not exist or this sign-in cannot see it; the tap was not updated"
  [ -n "${GITHUB_ACTIONS:-}" ] || exit 1
  exit 0
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for name in "$1" factory; do "$here/formula.sh" "$name" "$2" "$3" > "$work/$name.rb"; done
# gh hands git the sign-in when asked, so no token reaches a file or an argument.
helper='!gh auth git-credential'
git -c credential.helper= -c credential.helper="$helper" clone -q --depth 1 "https://github.com/$tap.git" "$work/tap"
mkdir -p "$work/tap/Formula"
# Two builds can finish in the wrong order. Never go back.
put() {
  old=$work/tap/Formula/$1.rb
  now=$(sed -n 's/^  version "\(.*\)"$/v\1/p' "$old" 2>/dev/null || true)
  if [ "$(printf '%s\n' "$now" "$2" | sort -V | tail -n 1)" != "$2" ]; then
    echo "::notice::the tap already has $1 $now, which is newer than $2"
    return
  fi
  cp "$work/$1.rb" "$old"
}
sha() { sed -n 's/^  sha256 "\(.*\)"$/\1/p' "$1" 2>/dev/null || true; }
put "$1" "$2"
# The shared "factory" command rarely changes; leave it alone unless it did.
if [ "$(sha "$work/factory.rb")" != "$(sha "$work/tap/Formula/factory.rb")" ]; then put factory "$2"; fi
cd "$work/tap"
git add Formula
if git diff --cached --quiet; then exit 0; fi
if [ -n "${GITHUB_ACTIONS:-}" ]; then
  git config user.name 'github-actions[bot]'
  git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
else
  # The tap is public: sign with the GitHub address that hides your own.
  git config user.name "$(gh api user --jq .login)"
  git config user.email "$(gh api user --jq '"\(.id)+\(.login)@users.noreply.github.com"')"
fi
git commit -qm "$1 $2"
push() { git -c credential.helper= -c credential.helper="$helper" push -q origin HEAD; }
# The other package's formula may have been pushed since the clone.
push || {
  git -c credential.helper= -c credential.helper="$helper" pull -q --rebase
  push
}
