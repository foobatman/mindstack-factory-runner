package isolation

import (
	"os/exec"
	"testing"
)

// The fake curl prints what real curl would with -w '\n%{http_code}'.
const fakeCurl = `curl() { printf '%s\n%s' "$BODY" "$CODE"; return "$RC"; }
`

const denied = `{"code":"network_policy_denied","domain":"example.com","message":"Request blocked by network policy."}`

func TestBlocked(t *testing.T) {
	for _, c := range []struct {
		name, body, code, rc string
		blocked              bool
	}{
		{"filter's block reply", denied, "403", "0", true},
		{"connection fails", "", "000", "7", true},
		{"request gets through", "<html>ok</html>", "200", "0", false},
		{"site's own 403", "Request forbidden by administrative rules.", "403", "0", false},
		{"site's own JSON 403", `{"code":"forbidden"}`, "403", "0", false},
		{"block code among other text", "<p>" + denied + "</p>", "403", "0", false},
		{"block body with another status", denied, "200", "0", false},
		{"reply cut short", "partial", "200", "18", false},
	} {
		cmd := exec.Command("bash", "-c", fakeCurl+blockedFunc+"blocked https://example.com/")
		cmd.Env = []string{"PATH=/usr/bin:/bin", "BODY=" + c.body, "CODE=" + c.code, "RC=" + c.rc}
		out, err := cmd.CombinedOutput()
		if (err == nil) != c.blocked {
			t.Errorf("%s: blocked = %v, want %v\n%s", c.name, err == nil, c.blocked, out)
		}
	}
}

// The fake dig prints the part of a real reply that names its status.
const fakeDig = `dig() { printf '%s\n' "$REPLY_TEXT"; return "$RC"; }
`

func TestUnresolved(t *testing.T) {
	header := func(status string) string {
		return ";; Got answer:\n;; ->>HEADER<<- opcode: QUERY, status: " + status + ", id: 4242\n;; flags: qr rd ra; QUERY: 1, ANSWER: 0"
	}
	for _, c := range []struct {
		name, reply, rc string
		refused         bool
	}{
		{"filter's refusal", header("NXDOMAIN"), "0", true},
		{"name resolves", header("NOERROR") + "\nexample.com. 300 IN A 192.0.2.1", "0", false},
		{"name exists without this record", header("NOERROR"), "0", false},
		{"upstream server fails", header("SERVFAIL"), "0", false},
		{"no answer", ";; no servers could be reached", "9", false},
		{"dig is missing", "dig: command not found", "127", false},
	} {
		cmd := exec.Command("bash", "-c", fakeDig+blockedFunc+"unresolved example.com")
		cmd.Env = []string{"PATH=/usr/bin:/bin", "REPLY_TEXT=" + c.reply, "RC=" + c.rc}
		out, err := cmd.CombinedOutput()
		if (err == nil) != c.refused {
			t.Errorf("%s: refused = %v, want %v\n%s", c.name, err == nil, c.refused, out)
		}
	}
}
