package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/internal/runner"
)

// typed puts text where saveSecret reads it.
func typed(t *testing.T, text string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; r.Close() })
	w.WriteString(text + "\n")
	w.Close()
}

func TestTokenForOneRepository(t *testing.T) {
	dir, _ := freshMac(t) // approves o/one and o/two
	secret := func(name string) string {
		t.Helper()
		s, err := dir.Secret(name)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	c, out := typing("")
	typed(t, "not-for-this")
	if err := run(context.Background(), []string{"github-token", "-repo", "o/other"}, c); err == nil || !strings.Contains(err.Error(), "repo add o/other") {
		t.Errorf("a repository that is not approved: %v", err)
	}
	typed(t, "for-one")
	if err := run(context.Background(), []string{"github-token", "-repo", "O/One"}, c); err != nil {
		t.Fatal(err)
	}
	if got, err := runner.TokenFor(dir, "o/one"); got != "for-one" || err != nil {
		t.Errorf("token %q, %v", got, err)
	}
	if got, _ := runner.TokenFor(dir, "o/two"); got != "" || secret(runner.GitHubToken) != "" {
		t.Errorf("it is used for others too: %q", got)
	}
	if out.Len() != 0 {
		t.Errorf("a warning: %s", out)
	}

	// One repository without its own is what a general token is for.
	typed(t, "general")
	if err := run(context.Background(), []string{"github-token"}, c); err != nil || out.Len() != 0 {
		t.Errorf("%v, %s", err, out)
	}
	if err := run(context.Background(), []string{"repo", "add", "o/three"}, c); err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), "o/two, o/three", "factory runner github-token -repo")
	if strings.Contains(out.String(), "o/one") {
		t.Errorf("o/one has its own: %s", out)
	}

	if err := run(context.Background(), []string{"repo", "remove", "o/ONE"}, c); err != nil {
		t.Fatal(err)
	}
	if secret(runner.RepoToken("o/one")) != "" {
		t.Error("the token outlived the approval")
	}
}
