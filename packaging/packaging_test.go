// Package packaging tests the release scripts against a stand-in for gh.
package packaging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func TestFormula(t *testing.T) {
	sums := filepath.Join(t.TempDir(), "SHA256SUMS")
	sha := strings.Repeat("a1", 32)
	write(t, sums, sha+"  factory-v1.2.34-darwin-arm64.tar.gz\n", 0o600)
	for name, class := range map[string]string{"factory-runner": "FactoryRunner", "factory-runner-latest": "FactoryRunnerLatest"} {
		other := "factory-runner-latest"
		if name == other {
			other = "factory-runner"
		}
		out, err := exec.Command("sh", "homebrew/formula.sh", name, "v1.2.34", sums).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"class " + class + " < Formula", `sha256 "` + sha + `"`, `version "1.2.34"`,
			"releases/download/v1.2.34/factory-v1.2.34-darwin-arm64.tar.gz", `"run", "--wait"`, "stop_timeout 90",
			"services restart " + name + "\n", `#{bin}/factory version`,
			`conflicts_with "foobatman/mindstack-factory/` + other + `"`} {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s: missing %q in:\n%s", name, want, out)
			}
		}
	}
	for _, args := range [][]string{
		{"factory-runner", "v9.9.9", sums},             // no checksum for it
		{"factory-runner", `v1.0.0"; system "x`, sums}, // not a tag
		{"other", "v1.2.34", sums},
	} {
		if exec.Command("sh", append([]string{"homebrew/formula.sh"}, args...)...).Run() == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

// In GitHub Actions without a token the workflow still succeeds.
func TestPublishSkipsWithoutToken(t *testing.T) {
	cmd := exec.Command("sh", "homebrew/publish.sh", "factory-runner", "v1.2.3", "none")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GITHUB_ACTIONS=true"}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "not updated") {
		t.Fatalf("%v: %s", err, out)
	}
}

// fakeGH answers promote.sh from files in $FAKE and logs every change.
const fakeGH = `#!/bin/sh
case "$1 $2" in
  "release list") cat "$FAKE/list" ;;
  "release download") while [ "$1" != --dir ]; do shift; done; cp "$FAKE"/files/* "$2" ;;
  "release edit") echo "$*" >> "$FAKE/changes" ;;
  "api "*compare*) cat "$FAKE/compare" ;;
  "api "*generate-notes) echo notes; echo "$*" >> "$FAKE/changes" ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`

func TestPromote(t *testing.T) {
	const list = "v0.1.10 true\nv0.1.9 true\nv0.1.8 false\nv0.1.0-rc.99 true\n"
	const sum = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  a.tar.gz\n" // of "abc"
	for name, c := range map[string]struct {
		version, list, compare, content string
		promoted, fails                 string
	}{
		"the newest by default":    {"", list, "ahead", "abc", "v0.1.10", ""},
		"a chosen one":             {"v0.1.9", list, "ahead", "abc", "v0.1.9", ""},
		"the stable one again":     {"v0.1.8", list, "ahead", "abc", "v0.1.8", ""},
		"the first ever":           {"", "v0.1.7 true\n", "identical", "abc", "v0.1.7", ""},
		"older than stable":        {"v0.1.7", list + "v0.1.7 true\n", "ahead", "abc", "", "older than"},
		"an old release candidate": {"v0.1.0-rc.99", list, "ahead", "abc", "", "not a published build"},
		"never published":          {"v0.1.11", list, "ahead", "abc", "", "not a published build"},
		"no releases":              {"", "", "ahead", "abc", "", "nothing has been published"},
		"not from main":            {"", list, "diverged", "abc", "", "not built from main"},
		"files were changed":       {"", list, "ahead", "abd", "", "do not match"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, sub := range []string{"bin", "files"} {
				if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			write(t, filepath.Join(dir, "bin/gh"), fakeGH, 0o700)
			write(t, filepath.Join(dir, "list"), c.list, 0o600)
			write(t, filepath.Join(dir, "compare"), c.compare, 0o600)
			write(t, filepath.Join(dir, "files/a.tar.gz"), c.content, 0o600)
			write(t, filepath.Join(dir, "files/SHA256SUMS"), sum, 0o600)
			cmd := exec.Command("sh", "promote.sh", c.version)
			cmd.Env = []string{"PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "FAKE=" + dir, "GITHUB_ACTIONS=true"}
			out, err := cmd.CombinedOutput()
			changes, _ := os.ReadFile(filepath.Join(dir, "changes"))
			if c.fails != "" {
				if err == nil || !strings.Contains(string(out), c.fails) || len(changes) > 0 {
					t.Fatalf("%v, changed %q: %s", err, changes, out)
				}
				return
			}
			if err != nil || !strings.Contains(string(changes), "release edit "+c.promoted+" ") ||
				!strings.Contains(string(changes), "--prerelease=false --latest") {
				t.Fatalf("%v, changed %q: %s", err, changes, out)
			}
		})
	}
}
