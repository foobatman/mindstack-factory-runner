#!/bin/sh
# Writes a release's formula to the tap. Does nothing, successfully, while the
# tap or the token that can write to it is missing.
#   TAP_TOKEN=... publish.sh factory-runner|factory-runner-latest <tag> <SHA256SUMS>
set -eu
tap=${TAP_REPO:-foobatman/mindstack-factory-homebrew-tap}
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
formula=$work/$1.rb
"$here/formula.sh" "$1" "$2" "$3" > "$formula"
# The token stays in the environment: gh hands it to git when asked.
git -c credential.helper='!gh auth git-credential' clone -q --depth 1 "https://github.com/$tap.git" "$work/tap"
mkdir -p "$work/tap/Formula"
# Two builds can finish in the wrong order. Never go back.
now=$(sed -n 's/^  version "\(.*\)"$/v\1/p' "$work/tap/Formula/$1.rb" 2>/dev/null || true)
if [ "$(printf '%s\n' "$now" "$2" | sort -V | tail -n 1)" != "$2" ]; then
  echo "::notice::the tap already has $1 $now, which is newer than $2"
  exit 0
fi
cp "$formula" "$work/tap/Formula/$1.rb"
cd "$work/tap"
git add Formula
if git diff --cached --quiet; then exit 0; fi
git config user.name 'github-actions[bot]'
git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
git commit -qm "$1 $2"
push() { git -c credential.helper='!gh auth git-credential' push -q origin HEAD; }
# The other package's formula may have been pushed since the clone.
push || {
  git -c credential.helper='!gh auth git-credential' pull -q --rebase
  push
}
