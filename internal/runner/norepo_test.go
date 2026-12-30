package runner

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// A task without a repository needs no approval, and gets none of what a
// repository would bring: no token, whoever offers one, and no other site.
func TestATaskWithoutARepository(t *testing.T) {
	f := &fake{claude: ok}
	m := setup(t, f, time.Second)
	p := &specs{fake: f}
	m.Provider = p
	m.Dir.SetSecret(GitHubToken, "general")
	if err := m.Handle(&protocol.Command{Type: protocol.Start, TaskID: "t1", Prompt: "Compare these plans"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if err := m.Handle(&protocol.Command{Type: protocol.RefreshToken, TaskID: "t1", GitHubToken: "sent later"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: "Now look at o/r"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); len(p.made()) < 2 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	wait(t, m, "t1", Idle)
	made := p.made()
	if len(made) != 2 {
		t.Fatalf("%d microVMs", len(made))
	}
	for i, spec := range made {
		var hosts []string
		for _, h := range spec.Network.Hosts {
			hosts = append(hosts, h.Name)
		}
		if spec.GitHubToken != "" || !slices.Equal(hosts, []string{"api.anthropic.com", "platform.claude.com"}) {
			t.Errorf("microVM %d: token %q, sites %v", i, spec.GitHubToken, hosts)
		}
	}
	if !strings.Contains(f.stdins[0], "no repository") {
		t.Errorf("%q", f.stdins[0])
	}
}

func TestReposAreReported(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if got := m.Repos(); !slices.Equal(got, []string{"o/r"}) {
		t.Errorf("%v", got)
	}
	many := []string{"not a repository"}
	for range protocol.MaxRepos + 5 {
		many = append(many, "o/r")
	}
	m.Dir.Save(config.Config{Repos: many})
	if got := m.Repos(); len(got) != protocol.MaxRepos || slices.Contains(got, "not a repository") {
		t.Errorf("%d: %v", len(got), got[0])
	}
}
