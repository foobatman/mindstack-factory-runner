#!/bin/sh
# Writes a release's formula to the tap. Does nothing, successfully, while the
# tap or the token that can write to it is missing.
#   TAP_TOKEN=... publish.sh <tag> <SHA256SUMS>
set -eu
tap=${TAP_REPO:-foobatman/homebrew-tap}
here=$(cd "$(dirname "$0")" && pwd)

if [ -z "${TAP_TOKEN:-}" ]; then
  echo "::notice::HOMEBREW_TAP_TOKEN is not set; the tap was not updated"
  exit 0
fi
export GH_TOKEN="$TAP_TOKEN"
if ! gh repo view "$tap" >/dev/null 2>&1; then
  echo "::warning::$tap does not exist or the token cannot see it; the tap was not updated"
  exit 0
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
name=factory-runner
formula=$work/$name.rb
"$here/formula.sh" "$1" "$2" > "$formula"
# The token stays in the environment: gh hands it to git when asked.
git -c credential.helper='!gh auth git-credential' clone -q --depth 1 "https://github.com/$tap.git" "$work/tap"
mkdir -p "$work/tap/Formula"
cp "$formula" "$work/tap/Formula/$name.rb"
cd "$work/tap"
git add Formula
if git diff --cached --quiet; then exit 0; fi
git -c user.name='github-actions[bot]' -c user.email='41898282+github-actions[bot]@users.noreply.github.com' \
  commit -qm "$name $1"
git -c credential.helper='!gh auth git-credential' push -q origin HEAD
