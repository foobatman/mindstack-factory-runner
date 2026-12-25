package homebrew

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormula(t *testing.T) {
	sums := filepath.Join(t.TempDir(), "SHA256SUMS")
	sha := strings.Repeat("a1", 32)
	if err := os.WriteFile(sums, []byte(sha+"  factory-v1.2.3-rc.4-darwin-arm64.tar.gz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "formula.sh", "factory-rc", "v1.2.3-rc.4", sums).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"class FactoryRc < Formula", `sha256 "` + sha + `"`, `version "1.2.3-rc.4"`,
		"releases/download/v1.2.3-rc.4/factory-v1.2.3-rc.4-darwin-arm64.tar.gz", `"run", "--wait"`, "stop_timeout 90",
		`conflicts_with "factory",`, `#{bin}/factory version`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, args := range [][]string{
		{"factory", "v9.9.9", sums},             // no checksum for it
		{"factory", `v1.0.0"; system "x`, sums}, // not a tag
		{"other", "v1.2.3-rc.4", sums},
	} {
		if exec.Command("sh", append([]string{"formula.sh"}, args...)...).Run() == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

// Without a token the release still succeeds.
func TestPublishSkipsWithoutToken(t *testing.T) {
	cmd := exec.Command("sh", "publish.sh", "factory", "v1.2.3", "none")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "not updated") {
		t.Fatalf("%v: %s", err, out)
	}
}
