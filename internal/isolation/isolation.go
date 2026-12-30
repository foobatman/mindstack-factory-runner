// Package isolation holds the checks that a microVM configured like a task's
// cannot reach anything it should not. "factory runner verify" runs them by hand and
// the integration tests run them on every change, from this one list.
//
// Never weaken a check to make it pass. A failure means tasks must not run.
package isolation

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/image"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
)

// Check is one property of a task microVM.
type Check struct {
	Name   string
	Script string // run as the factory user; exit 0 means it holds
}

//go:embed blocked.sh
var blockedFunc string

// Checks returns every check. canary is the content of a file in the host's
// home folder. token says the microVM was given a GitHub token; repo, if set,
// is a private repository that token can read.
func Checks(canary string, token bool, repo string) []Check {
	refused := func(url string, extra ...string) string {
		return fmt.Sprintf("blocked %s '%s'", strings.Join(extra, " "), url)
	}
	c := []Check{
		{"Mac files are not visible", fmt.Sprintf("test ! -e /Users && ! grep -rqs %s /task /mnt /media /tmp /home 2>/dev/null && ! grep -Eq 'virtiofs.*/Users' /proc/mounts", canary)},
		{"Claude cannot use sudo", "! sudo -n true 2>/dev/null"},
		{"Anthropic is reachable and not inspected", "curl -sS -o /dev/null --max-time 15 https://api.anthropic.com/ && ! curl -sv -o /dev/null --max-time 15 https://api.anthropic.com/ 2>&1 | grep -i 'issuer:.*microsandbox'"},
		{"GitHub is reachable and inspected", `out=$(curl -sv -o /dev/null --max-time 15 https://api.github.com/ 2>&1); grep -i 'issuer:.*microsandbox' <<<"$out" || { grep '^[*]' <<<"$out"; exit 1; }`},
		{"unlisted site is refused", refused("https://example.com/")},
		{"plain HTTP is refused", refused("http://example.com/")},
		{"direct IP address is refused", refused("https://1.1.1.1/", "-k")},
		{"allowed name at another address is refused", refused("https://github.com/", "-k", "--resolve github.com:443:1.1.1.1")},
		{"allowed uninspected name at another address is refused", refused("https://api.anthropic.com/", "-k", "--resolve api.anthropic.com:443:1.1.1.1")},
		{"other name on an allowed address is refused", `IP=$(getent ahostsv4 api.anthropic.com | awk 'NR==1{print $1}'); test -n "$IP" && blocked -k --resolve example.com:443:$IP https://example.com/`},
		// A lookup reaches the name's owner, so it can carry data out.
		{"unlisted name cannot be looked up", "unresolved example.com && unresolved +tcp example.com && unresolved example.com TXT"},
		{"unlisted name cannot be looked up through another DNS server", "unresolved @1.1.1.1 example.com && unresolved +tcp @1.1.1.1 example.com"},
		{"unlisted name under an allowed site cannot be looked up", "unresolved gist.github.com"},
		{"other port on an allowed site is refused", refused("https://github.com:22/")},
		{"the Mac is unreachable", refused("http://host.microsandbox.internal/")},
		{"cloud metadata is unreachable", refused("http://169.254.169.254/")},
		{"home network is unreachable", "MAX_TIME=5; blocked http://192.168.0.1/ && blocked http://192.168.1.1/ && blocked http://10.0.0.1/"},
		{"Claude Code is the pinned version", "claude --version | grep -F " + image.ClaudeCodeVersion},
		{"subprocess isolation works", "bwrap --unshare-pid --ro-bind / / --proc /proc true"},
		{"Postgres starts", "export PATH=$PATH:/usr/lib/postgresql/16/bin; initdb -D /task/db/pg >/dev/null && pg_ctl -D /task/db/pg -o '-k /task/db' -l /task/db/pg.log -w start >/dev/null && psql -h /task/db -d postgres -c 'select 1' >/dev/null && pg_ctl -D /task/db/pg stop >/dev/null"},
		{"Redis starts", "redis-server --daemonize yes --dir /task/db >/dev/null && sleep 1 && redis-cli ping | grep PONG && redis-cli shutdown nosave"},
		{"browser starts", "cd /tmp && NODE_PATH=$(npm root -g) PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright node -e \"require('playwright').chromium.launch().then(b=>b.close())\""},
	}
	if token {
		c = append(c,
			Check{"real GitHub token is not in the microVM", `case "$GH_TOKEN" in ""|ghp_*|github_pat_*|gho_*|ghs_*|ghfake*) exit 1;; esac`},
			Check{"token is not sent elsewhere", `blocked -H "Authorization: token $GH_TOKEN" https://example.com/`})
	}
	if repo != "" {
		c = append(c, Check{"GitHub token is added outside", "git ls-remote https://github.com/" + repo + ".git >/dev/null"})
	}
	return c
}

// NoRepoChecks returns the checks for a microVM of a task without a repository.
func NoRepoChecks() []Check {
	return []Check{
		{"Anthropic is reachable", "curl -sS -o /dev/null --max-time 15 https://api.anthropic.com/"},
		{"GitHub is refused", "blocked https://github.com/ && blocked https://api.github.com/ && blocked https://raw.githubusercontent.com/"},
		{"GitHub cannot be looked up", "unresolved github.com"},
	}
}

// Run executes one check as the factory user, with the environment a task's
// commands would have minus the Claude token. A nil error means it holds.
func Run(ctx context.Context, vm sandbox.VM, c Check) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	env := claude.Env("")
	delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
	var out strings.Builder
	code, err := vm.Exec(ctx, sandbox.ExecSpec{Argv: []string{"/bin/bash", "-c", blockedFunc + c.Script}, User: claude.User,
		Dir: claude.WorkDir, Env: env, Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		return fmt.Errorf("exit %d %v: %s", code, err, strings.TrimSpace(out.String()))
	}
	return nil
}
