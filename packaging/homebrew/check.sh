#!/bin/sh
# Installs both packages from a throwaway tap, on a Mac that has Homebrew.
# "make check-mac" runs it. It installs and removes the packages on this machine.
#   check.sh <tag> <folder made by "make dist">
set -eu
here=$(cd "$(dirname "$0")" && pwd)
dist=$(cd "$2" && pwd)
tap=factory-check/tap
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1

if brew list --formula | grep -q '^factory-runner'; then
  echo "factory-runner is installed here; not touching it" >&2
  exit 1
fi
work=$(mktemp -d)
trap 'brew uninstall --force factory-runner factory-runner-latest >/dev/null 2>&1; brew untap "$tap"; rm -rf "$work"' EXIT
mkdir "$work/Formula"
for name in factory-runner factory-runner-latest; do
  "$here/formula.sh" "$name" "$1" "$dist/SHA256SUMS" "file://$dist" > "$work/Formula/$name.rb"
done
git -C "$work" init -q
git -C "$work" add Formula
git -C "$work" -c user.name=check -c user.email=check@example.invalid commit -qm check
# With an address, as people add the real tap.
brew tap "$tap" "$work"

for name in factory-runner factory-runner-latest; do
  brew install "$tap/$name"
  brew test "$tap/$name"
  # Both install the same command, so the second must be refused.
  other=factory-runner-latest
  if [ "$name" = "$other" ]; then other=factory-runner; fi
  if brew install "$tap/$other"; then
    echo "$other was installed next to $name" >&2
    exit 1
  fi
  brew uninstall "$name"
done
