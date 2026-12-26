#!/bin/sh
# Throwaway trial for an Apple silicon Mac. It builds in a temporary folder and
# loads a temporary LaunchAgent, and removes both. It touches nothing of factory's.
#   sh run.sh            then lock the screen when it says so
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
label=com.mindstack.sekey-trial
cleanup() {
  launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT INT TERM

sdk=$(xcrun --show-sdk-path)
swiftlib=$(dirname "$(xcrun -f swiftc)")/../lib/swift/macosx

build() { # build number, output
  CGO_ENABLED=1 CGO_LDFLAGS="$tmp/libsekey.a -L$sdk/usr/lib/swift -L$swiftlib -framework CryptoKit -framework Security -framework Foundation" \
    go build -trimpath -ldflags "-X main.build=$1" -o "$2" .
}

echo "== versions"
sw_vers -productVersion; go version; xcrun swiftc --version 2>&1 | head -1

echo "== build"
xcrun swiftc -parse-as-library -emit-library -static -module-name sekey -O \
  -target arm64-apple-macosx13.0 -o "$tmp/libsekey.a" "$here/sekey.swift"
cd "$here"
build 1 "$tmp/trial"
codesign -dv "$tmp/trial" 2>&1 | grep -E '^(Signature|TeamIdentifier)' || true
otool -L "$tmp/trial" | sed 1d

echo "== create and sign, from this shell"
"$tmp/trial" create "$tmp/key"
"$tmp/trial" check "$tmp/key"

echo "== a different build of the program uses the same key (an upgrade)"
build 2 "$tmp/trial2"
"$tmp/trial2" check "$tmp/key"

echo "== as a background LaunchAgent: LOCK THE SCREEN NOW, unlock after 2 minutes"
cat > "$tmp/agent.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>$label</string>
  <key>ProgramArguments</key><array><string>$tmp/trial</string><string>loop</string><string>$tmp/key</string></array>
  <key>RunAtLoad</key><true/>
  <key>StandardOutPath</key><string>$tmp/agent.log</string>
  <key>StandardErrorPath</key><string>$tmp/agent.log</string>
</dict></plist>
PLIST
launchctl bootstrap "gui/$(id -u)" "$tmp/agent.plist"
sleep 130
cat "$tmp/agent.log"
