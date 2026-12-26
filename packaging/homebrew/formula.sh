#!/bin/sh
# Prints the Homebrew formula for one release.
#   formula.sh factory|factory-runner|factory-runner-latest <tag> <SHA256SUMS> [download base URL] [tap]
set -eu
name=$1 tag=$2 sums=$3
base=${4:-https://github.com/foobatman/mindstack-factory-runner/releases/download/$tag}

# The name people tap the repository under.
tap=${5:-foobatman/mindstack-factory}

file=factory-$tag-darwin-arm64.tar.gz
case $name in
  factory) file=factory ;;
  factory-runner) class=FactoryRunner other=factory-runner-latest ;;
  # Not "@latest": Homebrew cannot turn that into a class name for a formula.
  factory-runner-latest) class=FactoryRunnerLatest other=factory-runner ;;
  *) echo "unknown formula $name" >&2; exit 1 ;;
esac
# The tag and checksum go into Ruby source, so accept only what they should be.
echo "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-dev\.[0-9a-f]+)?$' || { echo "bad tag $tag" >&2; exit 1; }
sha=$(awk -v f="$file" '$2 == f { print $1 }' "$sums")
echo "$sha" | grep -Eq '^[0-9a-f]{64}$' || { echo "no checksum for $file in $sums" >&2; exit 1; }

if [ "$name" = factory ]; then
  cat <<RUBY
class Factory < Formula
  desc "The factory command, which runs whichever parts of the factory are installed"
  homepage "https://github.com/foobatman/mindstack-factory-runner"
  url "$base/$file"
  version "${tag#v}"
  sha256 "$sha"
  license "Apache-2.0"

  def install
    bin.install "factory"
  end

  test do
    assert_match "Installed parts", shell_output("#{bin}/factory help")
  end
end
RUBY
  exit 0
fi

cat <<RUBY
class $class < Formula
  desc "Runs Claude Code tasks in disposable microVMs on your Mac"
  homepage "https://github.com/foobatman/mindstack-factory-runner"
  url "$base/$file"
  version "${tag#v}"
  sha256 "$sha"
  license "Apache-2.0"

  depends_on arch: :arm64
  depends_on :macos
  # The "factory" command is a package of its own, because the parts of the
  # factory come from different repositories and all need it.
  depends_on "$tap/factory"

  # Homebrew checks only the formula being installed, so each names the other.
  # A full name is ignored quietly while that formula is not in the tap yet.
  conflicts_with "$tap/$other", because: "both install factory-runner"

  def install
    bin.install "factory-runner"
  end

  # Runs as you, from login, never as root.
  service do
    run [opt_bin/"factory-runner", "start", "--wait"]
    keep_alive true
    # Time to shut microVMs down cleanly; killing them loses uncommitted work.
    stop_timeout 90
    process_type :interactive
    # The runner keeps its own capped log; this one only catches crashes.
    error_log_path var/"log/$name.log"
  end

  def caveats
    <<~TEXT
      Set up once, in a terminal:
        factory runner setup
      After an upgrade, restart the background runner:
        brew services restart $name
    TEXT
  end

  test do
    assert_equal "v#{version}", shell_output("#{bin}/factory-runner version").strip
  end
end
RUBY
