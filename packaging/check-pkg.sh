#!/bin/sh
# Looks into the Mac installer in dist/ without installing it. "make check-mac" runs it.
#   check-pkg.sh <version>
set -eu
fail() { echo "check-pkg: $1" >&2; exit 1; }
pkg=$(cd "$(dirname "$0")/../dist" && pwd)/factory-runner-darwin-arm64.pkg
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pkgutil --expand-full "$pkg" "$work/x"
app="$work/x/app.pkg/Payload/Applications/Factory Runner.app"
[ -x "$work/x/app.pkg/Scripts/postinstall" ] || fail "nothing opens the app"
codesign --verify --strict --deep "$app" || fail "the app's signature is damaged"
got=$("$app/Contents/MacOS/factory-runner" version)
[ "$got" = "$1" ] || fail "the app has $got, want $1"
# It must start by itself, with a home folder of its own, and say that setup is needed.
status=$(env HOME="$work/home" FACTORY_HOME="$work/factory" "$app/Contents/MacOS/factory-runner" app status)
case $status in *'"needs_setup":true'*) ;; *) fail "unexpected status: $status" ;; esac
[ "$(lipo -archs "$app/Contents/MacOS/FactoryRunner")" = arm64 ] || fail "the app is not for Apple silicon"
echo "check-pkg: $got is fine"
