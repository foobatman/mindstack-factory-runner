#!/bin/sh
# Installs both packages from a throwaway tap, on a Mac that has Homebrew.
# "make check-mac" runs it. It installs and removes the packages on this machine.
#   check.sh <tag> <folder made by "make dist">
set -eu
here=$(cd "$(dirname "$0")" && pwd)
dist=$(cd "$2" && pwd)
tap=factory-check/tap
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1

if brew list --formula | grep -Eqx 'factory|factory-runner.*'; then
  echo "factory or factory-runner is installed here; not touching it" >&2
  exit 1
fi
work=$(mktemp -d)
# "brew test" turns developer mode on; put it back as it was.
developer=$(brew developer)
cleanup() {
  # Under "set -e" one failure here would skip the rest and fail the check.
  # Full names, here and below: the real tap has packages with the same names.
  for name in factory-runner factory-runner-latest factory; do
    brew uninstall --force "$tap/$name" >/dev/null 2>&1 || true
  done
  brew untrust "$tap" >/dev/null 2>&1 || true
  brew untap "$tap" || echo "check: could not untap $tap" >&2
  case $developer in *disabled*) brew developer off >/dev/null 2>&1 || true ;; esac
  rm -rf "$work"
}
trap cleanup EXIT
mkdir "$work/Formula"
for name in factory factory-runner factory-runner-latest; do
  "$here/formula.sh" "$name" "$1" "$dist/SHA256SUMS" "file://$dist" "$tap" > "$work/$name.rb"
done
# Until the first promotion the tap holds only the latest package.
cp "$work/factory.rb" "$work/factory-runner-latest.rb" "$work/Formula/"
git -C "$work" init -q
git -C "$work" add Formula
git -C "$work" -c user.name=check -c user.email=check@example.invalid commit -qm check
# With an address, as people add the real tap.
brew tap "$tap" "$work"
# Homebrew loads the "factory" dependency only from a trusted tap.
brew trust "$tap"

brew install "$tap/factory-runner-latest" 2>&1 | tee "$work/alone.log"
brew list --formula | grep -qx factory-runner-latest
if grep -q 'conflicts_with' "$work/alone.log"; then
  echo "installing the only package warned about the missing one" >&2
  exit 1
fi
brew uninstall "$tap/factory-runner-latest"
cp "$work/factory-runner.rb" "$(brew --repository "$tap")/Formula/"

for name in factory-runner factory-runner-latest; do
  brew install "$tap/$name"
  brew test "$tap/$name"
  test "$("$(brew --prefix)/bin/factory" runner version)" = "$1"
  # Both install the same program, so the second must be refused.
  other=factory-runner-latest
  if [ "$name" = "$other" ]; then other=factory-runner; fi
  if brew install "$tap/$other" > "$work/second.log" 2>&1; then
    echo "$other was installed next to $name" >&2
    exit 1
  fi
  grep -i 'conflicting formulae' "$work/second.log" || { cat "$work/second.log" >&2; exit 1; }
  brew uninstall "$tap/$name"
done
