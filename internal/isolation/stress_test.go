//go:build integration

package isolation

import (
	"testing"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
)

func TestDiagnoseDNS(t *testing.T) {
	vm := boot(t, newVolume(t), fakeGitHubToken)
	out, _ := guest(t, vm, claude.User, `cat /etc/resolv.conf
for n in api.github.com github.com codeload.github.com api.anthropic.com registry.npmjs.org; do for q in A AAAA; do echo "== $n $q"; dig +tries=1 +time=5 $n $q | grep -vE '^$|^;; (Got|MSG|OPT)'; done; done
for i in 1 2 3; do getent ahosts api.github.com; echo "getent rc=$?"; sleep 2; done`, "", nil)
	t.Log(out)
}
