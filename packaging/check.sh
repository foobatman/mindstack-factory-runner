#!/bin/sh
# Installs the archive in dist/ the way people do, into a temporary home folder, with
# the published installer. "make check-mac" runs it.
#   check.sh <version>
set -eu
dist=$(cd "$(dirname "$0")/../dist" && pwd)
home=$(mktemp -d)
trap 'rm -rf "$home"' EXIT
curl -fsSL https://raw.githubusercontent.com/foobatman/homebrew-factory/main/install.sh -o "$home/install.sh"
mkdir "$home/.mindstack-factory" # no check of the free disk space
env HOME="$home" FACTORY_HOME= FACTORY_RUNNER_URL="file://$dist" FACTORY_INSTALL_ONLY=1 sh "$home/install.sh"
got=$(env HOME="$home" "$home/.local/bin/factory" runner version)
[ "$got" = "$1" ] || { echo "check: installed $got, want $1" >&2; exit 1; }
