package runner

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// written is the answer file Claude's hook reads.
func (f *fake) written(t *testing.T) map[string]string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var got map[string]string
	if err := json.Unmarshal([]byte(f.files["/run/factory/answers/toolu_1.json"]), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSeveralChoicesReachClaude(t *testing.T) {
	options := []protocol.Option{{Label: "a"}, {Label: "b"}, {Label: "c"}}
	f := &fake{claude: asks(t, []protocol.Question{
		{Question: "Which?", Options: options, MultiSelect: true},
		{Question: "Which?", Options: options},
	})}
	m := setup(t, f, time.Minute)
	m.Handle(start("t1"))
	wait(t, m, "t1", Waiting)
	if q := logged(t, m, "t1", protocol.EventQuestion).Questions; q[0].ID != "1" || q[1].ID != "2" || !q[0].MultiSelect || q[1].MultiSelect {
		t.Errorf("sent %+v", q)
	}
	c := answer("")
	c.Answers = map[string][]string{"1": {"a", "c"}, "2": {"b"}}
	if err := m.Handle(c); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if got := f.written(t)["Which?"]; got != "a, c; b" {
		t.Errorf("Claude was told %q", got)
	}
}

func TestBadAnswers(t *testing.T) {
	f := &fake{claude: asks(t, []protocol.Question{
		{Question: "One?", Options: []protocol.Option{{Label: "a"}, {Label: "b"}}},
		{Question: "Many?", Options: []protocol.Option{{Label: "a"}, {Label: "b"}}, MultiSelect: true},
	})}
	m := setup(t, f, time.Minute)
	m.Handle(start("t1"))
	wait(t, m, "t1", Waiting)
	for name, c := range map[string]struct {
		answers map[string][]string
		want    protocol.AckCode
	}{
		"one missing":          {map[string][]string{"1": {"a"}}, protocol.AckBadAnswer},
		"keyed by text":        {map[string][]string{"One?": {"a"}, "Many?": {"b"}}, protocol.AckBadAnswer},
		"a question not asked": {map[string][]string{"1": {"a"}, "2": {"b"}, "3": {"b"}}, protocol.AckBadAnswer},
		"two where one goes":   {map[string][]string{"1": {"a", "b"}, "2": {"b"}}, protocol.AckBadAnswer},
		"empty":                {map[string][]string{"1": {"a"}, "2": {""}}, protocol.AckBadAnswer},
		"secret among several": {map[string][]string{"1": {"a"}, "2": {"b", "sk-ant-oat01-aaaaaaaaaaaa"}}, protocol.AckSecretInAnswer},
	} {
		a := answer("")
		a.Answers = c.answers
		if err := m.Handle(a); protocol.CodeOf(err) != c.want {
			t.Errorf("%s: %q, want %q (%v)", name, protocol.CodeOf(err), c.want, err)
		}
	}
	if m.Tasks()[0].Question == nil {
		t.Error("a refused answer closed the question")
	}
}

func TestRefusalCodes(t *testing.T) {
	m := setup(t, &fake{claude: asksOnce}, time.Minute)
	m.Handle(start("local"))
	wait(t, m, "local", Waiting)
	m.HandleRemote(remoteStart("t1"))
	wait(t, m, "t1", Waiting)
	change := func(id string, f func(*protocol.Command)) *protocol.Command {
		c := remoteStart(id)
		c.ID = "other-" + id
		f(c)
		return c
	}
	on := func(id string, kind protocol.CommandType) *protocol.Command {
		return &protocol.Command{ID: "c", RunnerID: "r1", Type: kind, TaskID: id, Prompt: "p", QuestionID: "gone", Answers: map[string][]string{"1": {"a"}}}
	}
	check := func(name string, c *protocol.Command, want protocol.AckCode) {
		t.Helper()
		if err := m.HandleRemote(c); protocol.CodeOf(err) != want {
			t.Errorf("%s: %q, want %q (%v)", name, protocol.CodeOf(err), want, err)
		}
	}
	check("repo", change("n1", func(c *protocol.Command) { c.Repo = "o/other" }), protocol.AckRepoNotApproved)
	check("profile", change("n2", func(c *protocol.Command) { c.Profile = "login" }), protocol.AckBadProfile)
	check("exists", change("t1", func(*protocol.Command) {}), protocol.AckTaskExists)
	check("local", on("local", protocol.Stop), protocol.AckNotYours)
	check("no task", on("nope", protocol.Stop), protocol.AckNoTask)
	check("closed", on("t1", protocol.Answer), protocol.AckQuestionClosed)
	check("malformed", &protocol.Command{Type: "exec", TaskID: "t1"}, protocol.AckRefusedCommand)
	check("not built", on("t1", protocol.SaveAndStop), protocol.AckFailed)
	earlier := on("t1", protocol.Stop)
	earlier.RunnerID = "r2"
	check("earlier enrollment", earlier, protocol.AckNotYours)

	m.mu.Lock()
	for i := range config.MaxQueued {
		id := "q" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		m.tasks[id] = &Task{ID: id, State: Queued}
	}
	m.paused = time.Now().Add(time.Hour)
	m.mu.Unlock()
	check("queue full", change("n3", func(*protocol.Command) {}), protocol.AckQueueFull)
	check("drain", &protocol.Command{Type: protocol.Drain}, "")
	check("draining", change("n4", func(*protocol.Command) {}), protocol.AckDraining)
}

// What v0.1.2 saved, exactly as it wrote it.
const (
	waitingV012 = `{
  "id": "t-old001",
  "repo": "o/r",
  "branch": "factory/t-old001-x",
  "state": "waiting",
  "session_id": "sess-1",
  "attempts": 0,
  "attempt": 1,
  "question": {
    "id": "toolu_1",
    "questions": [
      {
        "question": "Which?",
        "header": "Pick",
        "options": [{"label": "a"}, {"label": "b", "description": "bee"}],
        "multiSelect": true
      },
      {
        "question": "And?",
        "options": [{"label": "c"}],
        "multiSelect": false
      }
    ],
    "asked": "2026-12-20T10:00:00Z"
  },
  "events": 3,
  "created": "2026-12-20T09:00:00Z",
  "queued": "2026-12-20T09:00:00Z"
}`
	answeredV012 = `{
  "id": "t-old002",
  "repo": "o/r",
  "branch": "factory/t-old002-x",
  "state": "queued",
  "session_id": "sess-1",
  "attempts": 0,
  "attempt": 1,
  "pending": [
    {
      "question_id": "toolu_1",
      "answers": {"Which?": "b"}
    }
  ],
  "events": 1,
  "created": "2026-12-20T09:00:00Z",
  "queued": "2026-12-20T09:00:00Z"
}`
	eventsV012 = `{"n":1,"time":"2026-12-20T09:00:00Z","task_id":"t-old001","attempt":0,"type":"queued"}
{"n":2,"time":"2026-12-20T09:00:01Z","task_id":"t-old001","attempt":1,"type":"started"}
{"n":3,"time":"2026-12-20T09:01:00Z","task_id":"t-old001","attempt":1,"type":"question","question_id":"toolu_1","questions":[{"question":"Which?","header":"Pick","options":[{"label":"a"},{"label":"b","description":"bee"}],"multiSelect":true}]}
`
)

func loadV012(t *testing.T, f *fake, id, task string) *Manager {
	t.Helper()
	m := setup(t, f, time.Second)
	if err := os.WriteFile(m.Dir.Path("tasks", id+".json"), []byte(task), 0o600); err != nil {
		t.Fatal(err)
	}
	appendLog(t, m, id, eventsV012)
	f.deferred = true // the question was asked before
	next, err := New(context.Background(), m.Options)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestWaitingQuestionFromV012(t *testing.T) {
	f := &fake{claude: asksOnce}
	m := loadV012(t, f, "t-old001", waitingV012)
	q := m.Tasks()[0].Question
	if q == nil || len(q.Questions) != 2 || q.Questions[0].ID != "1" || q.Questions[1].ID != "2" ||
		!q.Questions[0].MultiSelect || q.Questions[1].MultiSelect {
		t.Fatalf("loaded %+v", q)
	}
	c := answer("")
	c.TaskID, c.Answers = "t-old001", map[string][]string{"1": {"a", "b"}, "2": {"c"}}
	if err := m.Handle(c); err != nil {
		t.Fatal(err)
	}
	task := wait(t, m, "t-old001", Idle)
	if got := f.written(t); got["Which?"] != "a, b" || got["And?"] != "c" {
		t.Errorf("Claude was told %v", got)
	}
	if task.Events <= 3 {
		t.Errorf("event numbers started again: %d", task.Events)
	}
}

func TestPendingAnswerFromV012(t *testing.T) {
	f := &fake{claude: asksOnce}
	m := loadV012(t, f, "t-old002", answeredV012)
	m.Tick()
	wait(t, m, "t-old002", Idle)
	if got := f.written(t); got["Which?"] != "b" {
		t.Errorf("Claude was told %v", got)
	}
}
