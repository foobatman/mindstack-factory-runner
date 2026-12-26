#!/bin/bash
# Runs once, as root, inside a build microVM with public network access and no
# secrets. The resulting filesystem becomes the factory image.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y --no-install-recommends ca-certificates curl gnupg xz-utils \
  git gh jq ripgrep unzip build-essential python3 python3-venv python3-pip \
  postgresql redis-server bubblewrap socat procps iproute2 dnsutils

# Node 22 from the official distribution. Its hashes are kept here, because a
# checksum file from the same server would change along with a tampered download.
NODE_VERSION=22.22.0
case "$(uname -m)" in
  aarch64) NODE_ARCH=arm64 NODE_SHA256=1bf1eb9ee63ffc4e5d324c0b9b62cf4a289f44332dfef9607cea1a0d9596ba6f ;;
  x86_64) NODE_ARCH=x64 NODE_SHA256=9aa8e9d2298ab68c600bd6fb86a6c13bce11a4eca1ba9b39d79fa021755d7c37 ;;
  *) echo "unsupported processor" >&2; exit 1 ;;
esac
cd /tmp
F="node-v${NODE_VERSION}-linux-${NODE_ARCH}.tar.xz"
curl -fsSLO --retry 5 --retry-all-errors "https://nodejs.org/dist/v${NODE_VERSION}/${F}"
echo "${NODE_SHA256}  ${F}" | sha256sum -c -
tar -xJf "$F" -C /usr/local --strip-components=1
rm "$F"

npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}"
npm install -g "playwright@${PLAYWRIGHT_VERSION}"
# Try IPv4 first: the browser download can stall for good over a slow IPv6 route.
NODE_OPTIONS=--dns-result-order=ipv4first PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright playwright install --with-deps chromium
chmod -R a+rX /opt/ms-playwright /opt/factory /etc/claude-code

id factory >/dev/null 2>&1 || useradd --create-home --shell /bin/bash factory
git config --system credential.https://github.com.helper '!/usr/bin/gh auth git-credential'
git config --system user.name "factory[bot]"
git config --system user.email "factory-bot@users.noreply.github.com"
git config --system init.defaultBranch main

apt-get clean
rm -rf /var/lib/apt/lists/* /root/.npm /tmp/*
