#!/bin/sh
# Packs ./factory-runner and the Mac app around it into an installer in dist/
# ("make pkg"). Only for an Apple silicon Mac.
#   pkg.sh <version>
# It is not signed unless these are set, for which you need an Apple Developer account:
#   FACTORY_SIGN_APP        the name of a "Developer ID Application" certificate
#   FACTORY_SIGN_INSTALLER  the name of a "Developer ID Installer" certificate
#   FACTORY_NOTARY_PROFILE  what "xcrun notarytool store-credentials" saved
set -eu
cd "$(dirname "$0")/.."
sources=packaging/app
number=$(echo "$1" | sed -n 's/^v\([0-9][0-9.]*\).*/\1/p')
# A build of your own has no number. With version 0, productbuild leaves the app out of the
# installer without a word, and the installation fails.
number=${number:-0.0.1}
out=dist/factory-runner-darwin-arm64.pkg
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
app="$work/root/Applications/Factory Runner.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$work/scripts" dist

sed "s/NUMBER/$number/" $sources/Info.plist > "$app/Contents/Info.plist"
swiftc -O -parse-as-library -target arm64-apple-macos14.0 -o "$app/Contents/MacOS/FactoryRunner" $sources/App.swift
cp $sources/AppIcon.icns "$app/Contents/Resources/" # made from icon.svg
# The "factory" command, for the terminal. It is in a repository of its own, and is
# pinned here: change the commit to ship a newer one.
factory=fca669c30cacb31c6a96843923c48d83998a56a3
curl -fsSL https://raw.githubusercontent.com/foobatman/homebrew-factory/$factory/factory -o "$app/Contents/Resources/factory"
sh -n "$app/Contents/Resources/factory"
chmod 755 "$app/Contents/Resources/factory"
cp factory-runner "$app/Contents/MacOS/factory-runner"

sign() { # <identifier> <file> [more options]
  id=$1 file=$2
  shift 2
  if [ -n "${FACTORY_SIGN_APP:-}" ]; then set -- "$@" --options runtime --timestamp; fi
  codesign --force --sign "${FACTORY_SIGN_APP:--}" --identifier "$id" "$@" "$file"
}
sign com.mindstack.factory-runner "$app/Contents/MacOS/factory-runner" --entitlements $sources/entitlements.plist
sign com.mindstack.factory-runner.app "$app"

install -m 755 $sources/postinstall "$work/scripts/postinstall"
pkgbuild --quiet --root "$work/root" --component-plist $sources/component.plist --scripts "$work/scripts" \
  --identifier com.mindstack.factory-runner.app --version "$number" --install-location / "$work/app.pkg"
set --
if [ -n "${FACTORY_SIGN_INSTALLER:-}" ]; then set -- --sign "$FACTORY_SIGN_INSTALLER"; fi
productbuild --quiet --distribution $sources/distribution.xml --resources $sources/installer --package-path "$work" "$@" "$out"
pkgutil --expand "$out" "$work/check"
if ! grep -q '#app.pkg<' "$work/check/Distribution"; then
  echo "pkg: $out does not have the app in it, and cannot be installed" >&2
  rm "$out"
  exit 1
fi
if [ -n "${FACTORY_NOTARY_PROFILE:-}" ]; then
  xcrun notarytool submit "$out" --keychain-profile "$FACTORY_NOTARY_PROFILE" --wait
  xcrun stapler staple "$out"
fi
if [ -z "${FACTORY_SIGN_INSTALLER:-}" ]; then
  echo "pkg: $out is not signed. macOS blocks it on Macs that download it, until the person allows it." >&2
fi
