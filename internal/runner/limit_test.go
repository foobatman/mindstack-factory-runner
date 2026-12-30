package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// A program in the microVM can print lines that look like Claude's as fast as it
// likes. Every one would go to the control plane.
func TestProgressIsLimited(t *testing.T) {
	for name, end := range map[string]string{"result": `"result":"done"`, "question": ask} {
		t.Run(name, func(t *testing.T) {
			f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
				var b strings.Builder
				for i := range 5000 {
					fmt.Fprintf(&b, `{"type":"assistant","message":{"content":[{"type":"text","text":"line %d"}]}}`+"\n", i)
				}
				e.Stdout.Write([]byte(b.String()))
				result(e.Stdout, end)
				return 0, nil
			}}
			m := setup(t, f, time.Millisecond)
			if err := m.Handle(start("t1")); err != nil {
				t.Fatal(err)
			}
			state, kind := Idle, protocol.EventResult
			if end == ask {
				state, kind = Waiting, protocol.EventQuestion
			}
			wait(t, m, "t1", state)
			log := events(m, "t1")
			if n := strings.Count(log, `"type":"claude"`); n != 2000 {
				t.Errorf("%d progress events, want 2000", n)
			}
			if n := strings.Count(log, "rest of its progress"); n != 1 {
				t.Errorf("%d warnings", n)
			}
			logged(t, m, "t1", kind)
			if !strings.Contains(log, "line 1999") || strings.Contains(log, "line 2000") {
				t.Error("not the first 2000")
			}
		})
	}
}

// The control plane decides over its own tasks only.
func TestRemoteDrainLeavesLocalTasksAlone(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	m.paused = time.Now().Add(time.Hour) // so that the next one stays queued
	if err := m.HandleRemote(remoteStart("queued")); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleRemote(&protocol.Command{Type: protocol.Drain, ID: "drain", RunnerID: "r1"}); err != nil {
		t.Fatal(err)
	}
	m.paused = time.Time{}
	if free, _, _ := m.Report("r1"); free != 0 {
		t.Errorf("offers %d slots", free)
	}
	var refused *protocol.CommandError
	if err := m.HandleRemote(remoteStart("late")); !errors.As(err, &refused) || refused.Code != protocol.AckDraining {
		t.Errorf("a remote start: %v", err)
	}
	if err := m.Handle(start("mine")); err != nil {
		t.Fatalf("a local start: %v", err)
	}
	wait(t, m, "mine", Idle)
	m.Tick()
	wait(t, m, "queued", Queued)

	if err := m.Handle(&protocol.Command{Type: protocol.Drain}); err != nil {
		t.Fatal(err)
	}
	if err := m.Handle(start("later")); !errors.As(err, &refused) || refused.Code != protocol.AckDraining {
		t.Errorf("after a local drain: %v", err)
	}
}

// specs keeps what each microVM was made with.
type specs struct {
	*fake
	mu     sync.Mutex
	tokens []string
	all    []sandbox.Spec
}

func (s *specs) made() []sandbox.Spec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.all)
}

func (s *specs) Create(ctx context.Context, spec sandbox.Spec) (sandbox.VM, error) {
	s.mu.Lock()
	s.tokens = append(s.tokens, spec.GitHubToken)
	s.all = append(s.all, spec)
	s.mu.Unlock()
	return s.fake.Create(ctx, spec)
}

func TestRepositoryTokenComesFirst(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	p := &specs{fake: &fake{claude: ok}}
	m.Provider = p
	run := func(id, repo string) string {
		t.Helper()
		if _, err := m.Dir.ApproveRepo(repo); err != nil {
			t.Fatal(err)
		}
		c := start(id)
		c.Repo = repo
		if err := m.Handle(c); err != nil {
			t.Fatal(err)
		}
		wait(t, m, id, Idle)
		return p.tokens[len(p.tokens)-1]
	}
	if got := run("t1", "o/r"); got != "" {
		t.Errorf("without a token: %q", got)
	}
	m.Dir.SetSecret(GitHubToken, "general")
	m.Dir.SetSecret(RepoToken("O/Own"), "own")
	if got := run("t2", "o/r"); got != "general" {
		t.Errorf("without its own: %q", got)
	}
	if got := run("t3", "o/oWN"); got != "own" {
		t.Errorf("with its own: %q", got)
	}
}

// Taking a repository's approval back must not let its tasks go on, least of all
// with the token that reaches the others.
func TestARemovedRepositoryRunsNoMore(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	p := &specs{fake: &fake{claude: ok}}
	m.Provider = p
	m.Dir.SetSecret(GitHubToken, "general")
	m.Dir.SetSecret(RepoToken("o/r"), "own")
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	m.Dir.RemoveRepo("o/r")
	m.Dir.SetSecret(RepoToken("o/r"), "")
	message := func() {
		if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: "more"}); err != nil {
			t.Fatal(err)
		}
	}
	message()
	if got := wait(t, m, "t1", Failed); !strings.Contains(got.Note, "factory runner repo add o/r") {
		t.Errorf("%+v", got)
	}
	if len(p.tokens) != 1 || p.tokens[0] != "own" {
		t.Errorf("tokens used: %q", p.tokens)
	}
	if _, err := m.Dir.ApproveRepo("o/r"); err != nil {
		t.Fatal(err)
	}
	message()
	wait(t, m, "t1", Idle)
}

func TestRepoTokenNames(t *testing.T) {
	seen := map[string]bool{GitHubToken: true, ClaudeToken: true}
	for _, repo := range []string{"a/b", "a-b/c", "a/b-c", "a/..", "a/b.c"} {
		name := RepoToken(repo)
		if seen[name] || strings.ContainsAny(name, "/\\") {
			t.Errorf("%s: %q", repo, name)
		}
		seen[name] = true
	}
}
