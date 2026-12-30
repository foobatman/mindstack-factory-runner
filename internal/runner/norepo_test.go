package runner

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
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

func TestATaskWithoutARepositoryLosesItsConversation(t *testing.T) {
	f := &fake{claude: ok}
	m := setup(t, f, time.Second)
	if err := m.Handle(&protocol.Command{Type: protocol.Start, TaskID: "t1", Prompt: "Compare these plans"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	f.claude = func(f *fake, e sandbox.ExecSpec) (int, error) {
		if len(f.stdins) == 2 {
			return lost(e)
		}
		return ok(f, e)
	}
	if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: "And plan C?"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	last := f.stdins[len(f.stdins)-1]
	if len(f.stdins) != 3 || !strings.Contains(last, "no repository") || strings.Contains(last, "Repository:") || !strings.HasSuffix(last, "And plan C?") {
		t.Errorf("%d prompts, the last: %q", len(f.stdins), last)
	}
}

func TestReposAreReported(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if got := m.Repos(); !slices.Equal(got, []string{"o/r"}) {
		t.Errorf("%v", got)
	}
	m.Dir.Save(config.Config{})
	if j, _ := json.Marshal(protocol.SyncRequest{Repos: m.Repos()}); !strings.Contains(string(j), `"repos":[]`) {
		t.Errorf("a Mac without repositories does not say so: %s", j)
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
