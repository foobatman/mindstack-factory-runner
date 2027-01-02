// Package packaging tests the release script against stand-ins for its tools.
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
mkdir -p dist
echo mac > dist/factory-runner-darwin-arm64.tar.gz
echo app > dist/factory-runner-darwin-arm64.pkg
`,
	"gh": `#!/bin/sh
case "$1 $2" in
  "run list") case "$*" in *linux.yml*) echo 42 ;; *) cat "$FAKE/passed" ;; esac ;;
  "workflow run") echo "gh $*" >> "$FAKE/changes" ;;
  "run watch") [ ! -e "$FAKE/linux-fails" ] ;;
  "run download")
    while [ "$1" != --dir ]; do shift; done
    mkdir "$2/a" "$2/b"
    echo intel > "$2/a/factory-runner-linux-amd64.tar.gz"
    echo arm > "$2/b/factory-runner-linux-arm64.tar.gz" ;;
  "release list") cat "$FAKE/list" ;;
  "release download") echo "gh $*" >> "$FAKE/changes" ;;
  "release create") echo "gh $*" >> "$FAKE/changes" ;;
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
		dirty, behind, linuxFails   bool
		tapFails                    bool
		tagHere, tagElsewhere       string
		fails                       string
		made, tapped                string // versions released here and in the public repository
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
		"Linux build":         with(func(c *setup) { c.linuxFails, c.fails = true, "the Linux build failed" }),
		"run again":           with(func(c *setup) { c.tagHere, c.tapped = "v0.1.10", "v0.1.10" }),
		"run again, no":       with(func(c *setup) { c.tagHere, c.answer, c.fails = "v0.1.10", "n\n", "nothing was published" }),
		"the public repository fails": with(func(c *setup) {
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
			for _, sub := range []string{"bin", "work/packaging", "origin"} {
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
			write(t, filepath.Join(work, "packaging/release.sh"), string(script), 0o700)
			tap := "#!/bin/sh\n[ -d \"$3\" ] && echo \"tap $1 $2 $4\" >> \"$FAKE/changes\"\n"
			if c.tapFails {
				tap += "exit 1\n"
			}
			write(t, filepath.Join(work, "packaging/tap-release.sh"), tap, 0o700)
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
			if c.linuxFails {
				write(t, filepath.Join(dir, "linux-fails"), "", 0o600)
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
			// In the public repository the runner's is the latest release: the app and the installer look there.
			tapped := strings.Contains(string(changes), "gh release download "+c.tapped+" ") &&
				strings.Contains(string(changes), "tap runner "+c.tapped+" true\n")
			if (c.tapped != "" && !tapped) || (c.tapped == "" && strings.Contains(string(changes), "tap ")) {
				t.Errorf("public repository: changed %q", changes)
			}
			created := strings.Contains(string(changes), "gh release create ")
			if created != (c.made != "") {
				t.Errorf("changed %q: %s", changes, out)
			}
			if c.made != "" {
				sums, _ := os.ReadFile(filepath.Join(work, "dist/SHA256SUMS"))
				if strings.Count(string(sums), "\n") != 4 || !strings.Contains(string(sums), "factory-runner-darwin-arm64.pkg") {
					t.Errorf("checksums: %q", sums)
				}
				for _, want := range []string{"make check-mac VERSION=" + c.made + "\n",
					"gh release create " + c.made + " dist/factory-runner-darwin-arm64.tar.gz dist/factory-runner-darwin-arm64.pkg dist/factory-runner-linux-amd64.tar.gz dist/factory-runner-linux-arm64.tar.gz dist/SHA256SUMS", "--latest",
					"gh workflow run linux.yml --repo foobatman/mindstack-factory-runner --ref main -f version=" + c.made + " -f commit="} {
					if !strings.Contains(string(changes), want) {
						t.Errorf("missing %q in %q", want, changes)
					}
				}
			}
		})
	}
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}
