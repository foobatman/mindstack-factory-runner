#!/bin/sh
# Installs both packages from a throwaway tap, on a Mac that has Homebrew.
# For CI: it installs and removes the packages on the machine it runs on.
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
brew tap-new --no-git "$tap"
trap 'brew uninstall --force factory-runner factory-runner-latest >/dev/null 2>&1; brew untap "$tap"' EXIT
formulas=$(brew --repository "$tap")/Formula
mkdir -p "$formulas"
for name in factory-runner factory-runner-latest; do
  "$here/formula.sh" "$name" "$1" "$dist/SHA256SUMS" "file://$dist" > "$formulas/$name.rb"
done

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
