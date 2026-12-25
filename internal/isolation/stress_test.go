//go:build integration

package isolation

import (
	"context"
	"fmt"
	"testing"
)

func TestStressGitHub(t *testing.T) {
	var anthropic, github Check
	for _, c := range Checks("x", true, "") {
		switch c.Name {
		case "Anthropic is reachable and not inspected":
			anthropic = c
		case "GitHub is reachable and inspected":
			github = c
		}
	}
	for v := range 12 {
		t.Run(fmt.Sprint("vm", v), func(t *testing.T) {
			vm := boot(t, newVolume(t), fakeGitHubToken)
			for i := range 25 {
				if err := Run(context.Background(), vm, anthropic); err != nil {
					t.Errorf("anthropic %d: %v", i, err)
				}
				if err := Run(context.Background(), vm, github); err != nil {
					t.Errorf("github %d: %v", i, err)
				}
			}
		})
	}
}
