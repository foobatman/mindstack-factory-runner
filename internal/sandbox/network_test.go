package sandbox

import (
	"slices"
	"testing"
)

func TestAnthropicIsNeverInspected(t *testing.T) {
	for _, p := range []string{"", "login", "node", "python", "go"} {
		n, err := NetworkFor(p)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(n.Bypass(), "api.anthropic.com") {
			t.Errorf("%q inspects Anthropic", p)
		}
		if slices.Contains(n.Bypass(), "github.com") {
			t.Errorf("%q does not inspect GitHub", p)
		}
	}
	if _, err := NetworkFor("anything"); err == nil {
		t.Error("unknown profile accepted")
	}
}
