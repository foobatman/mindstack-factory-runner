package redact

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	r := New("my-very-secret-token")
	in := "a sk-ant-oat01-abcdefghijk b ghp_abcdefghijklmnopqrstuvwx c my-very-secret-token"
	out := r.String(in)
	for _, leak := range []string{"sk-ant", "ghp_", "my-very"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q still present in %q", leak, out)
		}
	}
	if !r.Leaked(in) || r.Leaked("nothing here") {
		t.Error("Leaked is wrong")
	}
}
