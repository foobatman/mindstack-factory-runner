#!/bin/sh
# Puts the files of a release where anybody can download them: a release of the public
# repository homebrew-factory. It uses your "gh" sign-in, and can be run again to finish.
# This file is the same in the control plane's and the runner's repository.
#   tap-release.sh <control-plane or runner> <version> <folder with the files and SHA256SUMS> <latest: true or false>
# The release is named after the part, such as runner-v0.1.9. Only the runner's is the latest one.
set -eu
tap=${TAP_REPO:-foobatman/homebrew-factory}
part=$1 version=$2 latest=$4 release=$1-$2
cd "$3"
public=$(mktemp -d)
trap 'rm -rf "$public"' EXIT
fail() { echo "tap-release: $1" >&2; exit 1; }
shasum -a 256 -c SHA256SUMS >/dev/null || fail "the files are not those in SHA256SUMS"
files=$(awk '{ print $2 }' SHA256SUMS)

# Downloads what is there as anybody would, without a sign-in, and compares it.
downloads() {
  rm -rf "${public:?}"/*
  for f in SHA256SUMS $files; do
    curl -fsSL "https://github.com/$tap/releases/download/$release/$f" -o "$public/$f" 2>/dev/null || return 1
    cmp -s "$f" "$public/$f" || fail "$release in $tap has another $f, which differs from this one"
  done
}

downloads && exit 0
set -- SHA256SUMS
for f in $files; do set -- "$@" "$f"; done
if gh release view "$release" --repo "$tap" >/dev/null 2>&1; then
  # An earlier run was cut off: it may be a draft still, without all files.
  gh release upload "$release" "$@" --repo "$tap" --clobber
  gh release edit "$release" --repo "$tap" --draft=false --latest="$latest"
else
  # No --generate-notes: those of a private repository are not for everybody.
  gh release create "$release" "$@" --repo "$tap" --title "factory-$part $version" --latest="$latest" \
    --notes "How to install and update it: https://github.com/$tap#readme"
fi
tries=0
until downloads; do
  tries=$((tries + 1))
  [ $tries -lt 10 ] || fail "$release is there, but cannot be downloaded without a sign-in"
  sleep 3
done
