package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// prints runs a command that ends by itself, or after a moment if it follows a task.
func prints(t *testing.T, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	err := run(ctx, args, console{in: strings.NewReader(""), out: &out})
	return out.String(), err
}

func trace(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRawOutput(t *testing.T) {
	dir, _ := freshMac(t)
	if err := os.MkdirAll(dir.Path("traces", "t-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	trace(t, dir.Path("traces", "t-1", "stream-001.jsonl"), "{\"one\":1}\n")
	trace(t, dir.Path("traces", "t-1", "stderr-001.log"), "went \x1b[2Jwrong\n")
	trace(t, dir.Path("traces", "t-1", "stream-002.jsonl"), "{\"two\":2}\n{\"half")
	trace(t, dir.Path("traces", "t-1", "stream-1000.jsonl"), "{\"last\":1}\n") // sorts first by name
	for _, c := range []struct {
		args string
		want string
		err  string
	}{
		{"t-1", "{\"last\":1}\n", ""},
		{"-turn 2 t-1", "{\"two\":2}\n{\"half", ""},
		{"-turn 1 -errors t-1", "went [2Jwrong\n", ""},
		{"-errors t-1", "", "wrote no errors in turn 1000"},
		{"-turn 7 t-1", "", "no turn 7"},
		{"-turn -1 t-1", "", "no turn -1"},
		{"t-2", "", "no output of Claude for task"},
		{"../../x", "", "no output of Claude for task"},
	} {
		out, err := prints(t, append([]string{"task", "raw"}, strings.Fields(c.args)...)...)
		if out != c.want || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: %q %v", c.args, out, err)
		}
	}
}

func TestWatchPrintsTheLog(t *testing.T) {
	dir, _ := freshMac(t)
	saveTask(t, dir, runner.Task{ID: "t-1", State: runner.Waiting})
	os.MkdirAll(dir.Path("traces", "t-1"), 0o700)
	var log strings.Builder
	for i, e := range []protocol.Event{
		{Type: protocol.EventStarted, Code: protocol.StartNew},
		{Type: protocol.EventTool, Tool: &protocol.Tool{Name: "Bash", Detail: "ls"}},
		{Type: protocol.EventQuestion, QuestionID: "q", Questions: []protocol.Question{{ID: "1", Question: "Which?"}}},
		{Type: protocol.EventFailed, Code: protocol.FailClaude, Text: "no", Turn: 3},
	} {
		e.N, e.Time = i+1, time.Now()
		b, _ := json.Marshal(e)
		log.Write(append(b, '\n'))
		if i == 0 {
			log.WriteString("{\"n\":9,\"ty\n") // a crash cut this one short
		}
	}
	trace(t, dir.Path("traces", "t-1", "events.jsonl"), log.String())
	out, err := prints(t, "task", "watch", "t-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  started\n", "Bash  ls\n", "Which?\n", "status           answer with: factory runner task answer t-1\n",
		"[claude] no\n", "status           Claude's raw output: factory runner task raw -turn 3 t-1\n"} {
		if strings.Count(out, want) != 1 {
			t.Errorf("not once %q in\n%s", want, out)
		}
	}
	out, err = prints(t, "task", "watch", "-json", "t-1")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || len(lines) != 4 {
		t.Fatalf("%v %q", err, out)
	}
	for _, l := range lines {
		var e protocol.Event
		if json.Unmarshal([]byte(l), &e) != nil || e.N == 0 {
			t.Errorf("%q", l)
		}
	}
}
