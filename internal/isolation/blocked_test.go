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
