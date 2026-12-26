package packaging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// releaseStubs stand in for the tools release.sh calls, and log what they change.
var releaseStubs = map[string]string{
	"uname": `#!/bin/sh
cat "$FAKE/uname"
`,
	"make": `#!/bin/sh
echo "make $*" >> "$FAKE/changes"
`,
	"gh": `#!/bin/sh
case "$1 $2" in
  "run list") cat "$FAKE/passed" ;;
  "release list") cat "$FAKE/list" ;;
  "release create") echo "gh $*" >> "$FAKE/changes" ;;
  "release download") : ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`,
}

func TestRelease(t *testing.T) {
	script, err := os.ReadFile("release.sh")
	if err != nil {
		t.Fatal(err)
	}
	type setup struct {
		uname, passed, list, answer string
		dirty, behind, tapFails     bool
		tagHere, tagElsewhere       string
		fails                       string
		made, tapped                string // versions released and put in the tap
	}
	ok := setup{uname: "Darwin arm64", passed: "1", list: "v0.1.2\nv0.1.10\nv0.1.0-rc.99\nv0.2.7\n", answer: "y\n"}
	with := func(change func(*setup)) setup { c := ok; change(&c); return c }
	for name, c := range map[string]setup{
		"the next number":     with(func(c *setup) { c.made, c.tapped = "v0.1.11", "v0.1.11" }),
		"the first ever":      with(func(c *setup) { c.list, c.made, c.tapped = "v0.1.0-rc.4\n", "v0.1.1", "v0.1.1" }),
		"answered no":         with(func(c *setup) { c.answer, c.fails = "n\n", "nothing was published" }),
		"no answer":           with(func(c *setup) { c.answer, c.fails = "", "nothing was published" }),
		"not a Mac":           with(func(c *setup) { c.uname, c.fails = "Linux x86_64", "needs an Apple silicon Mac" }),
		"uncommitted changes": with(func(c *setup) { c.dirty, c.fails = true, "uncommitted changes" }),
		"not main":            with(func(c *setup) { c.behind, c.fails = true, "not origin/main" }),
		"Linux checks":        with(func(c *setup) { c.passed, c.fails = "0", "have not passed" }),
		"the tag is taken":    with(func(c *setup) { c.tagElsewhere, c.fails = "v0.1.11", "already exists" }),
		"run again":           with(func(c *setup) { c.tagHere, c.tapped = "v0.1.10", "v0.1.10" }),
		"the tap fails": with(func(c *setup) {
			c.tapFails, c.made, c.tapped, c.fails = true, "v0.1.11", "v0.1.11", "run this again"
		}),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			work, origin := filepath.Join(dir, "work"), filepath.Join(dir, "origin")
			env := []string{"PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "FAKE=" + dir, "HOME=" + dir,
				"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
			git := func(args ...string) {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir, cmd.Env = work, env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
			}
			for _, sub := range []string{"bin", "work/packaging/homebrew", "origin"} {
				if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for tool, text := range releaseStubs {
				write(t, filepath.Join(dir, "bin", tool), text, 0o700)
			}
			write(t, filepath.Join(dir, "uname"), c.uname+"\n", 0o600)
			write(t, filepath.Join(dir, "passed"), c.passed+"\n", 0o600)
			write(t, filepath.Join(dir, "list"), c.list, 0o600)
			publish := "#!/bin/sh\necho \"tap $1 $2\" >> \"$FAKE/changes\"\n"
			if c.tapFails {
				publish += "exit 1\n"
			}
			write(t, filepath.Join(work, "packaging/release.sh"), string(script), 0o700)
			write(t, filepath.Join(work, "packaging/homebrew/publish.sh"), publish, 0o700)
			write(t, filepath.Join(work, "VERSION"), "0.1\n", 0o600)

			git("init", "-q", "-b", "main")
			git("init", "-q", "--bare", origin)
			git("remote", "add", "origin", origin)
			git("add", "-A")
			git("commit", "-qm", "one")
			git("push", "-q", "origin", "main")
			if c.tagElsewhere != "" {
				git("commit", "-qm", "other", "--allow-empty")
				git("push", "-q", "origin", "HEAD:refs/tags/"+c.tagElsewhere)
				git("reset", "-q", "--hard", "origin/main")
			}
			if c.tagHere != "" {
				git("push", "-q", "origin", "HEAD:refs/tags/"+c.tagHere)
			}
			if c.behind {
				git("commit", "-qm", "local only", "--allow-empty")
			}
			if c.dirty {
				write(t, filepath.Join(work, "new"), "x", 0o600)
			}

			cmd := exec.Command("sh", "packaging/release.sh")
			cmd.Dir, cmd.Env, cmd.Stdin = work, env, strings.NewReader(c.answer)
			out, err := cmd.CombinedOutput()
			changes, _ := os.ReadFile(filepath.Join(dir, "changes"))
			if (err != nil) != (c.fails != "") || !strings.Contains(string(out), c.fails) {
				t.Fatalf("%v: %s", err, out)
			}
			created := strings.Contains(string(changes), "gh release create ")
			if created != (c.made != "") {
				t.Errorf("changed %q: %s", changes, out)
			}
			if c.made != "" {
				for _, want := range []string{"make check-mac VERSION=" + c.made + "\n",
					"gh release create " + c.made + " dist/factory-" + c.made + "-darwin-arm64.tar.gz dist/factory dist/SHA256SUMS", "--prerelease"} {
					if !strings.Contains(string(changes), want) {
						t.Errorf("missing %q in %q", want, changes)
					}
				}
			}
			tapped := strings.Contains(string(changes), "tap factory-runner-latest "+c.tapped+"\n")
			if (c.tapped != "" && !tapped) || (c.tapped == "" && strings.Contains(string(changes), "tap ")) {
				t.Errorf("tap: changed %q", changes)
			}
		})
	}
}
