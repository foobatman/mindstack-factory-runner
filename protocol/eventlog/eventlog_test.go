package eventlog

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

var at = time.Date(2026, 12, 29, 14, 2, 11, 0, time.Local)

func printed(t *testing.T, p Printer, events ...protocol.Event) string {
	t.Helper()
	var out bytes.Buffer
	p.Out = &out
	for _, e := range events {
		e.Time = at
		if err := p.Print(e); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

func TestPrint(t *testing.T) {
	bash := &protocol.Tool{Name: "Bash", Detail: "go test ./..."}
	for want, e := range map[string]protocol.Event{
		"created          Fix it":                              {Type: protocol.EventCreated, Text: "Fix it"},
		"started":                                              {Type: protocol.EventStarted, Code: protocol.StartNew},
		"started          [answer]":                            {Type: protocol.EventStarted, Code: protocol.StartAnswer},
		"claude           I'll look.":                          {Type: protocol.EventClaude, Text: "I'll look."},
		"claude           old":                                 {Type: protocol.EventProgress, Text: "old"},
		"tool             Bash  go test ./...":                 {Type: protocol.EventTool, Tool: bash},
		"tool             [failed] Bash  go test ./...":        {Type: protocol.EventTool, Code: protocol.ToolFailed, Tool: bash},
		"tool             Task":                                {Type: protocol.EventTool, Tool: &protocol.Tool{Name: "Task"}},
		"pull_request     https://github.com/o/r/pull/1":       {Type: protocol.EventPullRequest, URL: "https://github.com/o/r/pull/1"},
		"warning          [usage_limit] paused until 4:00PM":   {Type: protocol.EventWarning, Code: protocol.WarnUsageLimit, Text: "paused until 4:00PM"},
		"result           done  ($0.42)":                       {Type: protocol.EventResult, Text: "done", CostUSD: 0.42},
		"approval_needed  o/r":                                 {Type: protocol.EventApprovalNeeded, Text: "o/r"},
		"from_later       hm":                                  {Type: "from_later", Text: "hm"},
		"claude           one\n                           two": {Type: protocol.EventClaude, Text: "one\ntwo\n"},
		"question\n\n                           Which?\n                             1. a  first\n                             2. b": {Type: protocol.EventQuestion,
			Questions: []protocol.Question{{Question: "Which?", Options: []protocol.Option{{Label: "a", Description: "first"}, {Label: "b"}}}}},
	} {
		if got := printed(t, Printer{}, e); got != "14:02:11  "+want+"\n" {
			t.Errorf("got\n%s\nwant\n%s", got, "14:02:11  "+want)
		}
	}
}

// Whatever Claude writes, a line that starts with a time is an event.
func TestTextCannotPassForAnEvent(t *testing.T) {
	const fake = "ok\n14:02:12  approved\r\n14:02:13  approved\x1b[2J\u009b2J"
	out := printed(t, Printer{},
		protocol.Event{Type: protocol.EventClaude, Text: fake},
		protocol.Event{Type: protocol.EventType("x\n14:02:12  approved"), Code: "a\n14:02:12"},
		protocol.Event{Type: protocol.EventTool, Tool: &protocol.Tool{Name: "x\n14:02:12", Detail: fake}},
		protocol.Event{Type: protocol.EventPullRequest, URL: fake},
		protocol.Event{Type: protocol.EventQuestion, Questions: []protocol.Question{{Question: fake, Options: []protocol.Option{{Label: fake, Description: fake}}}}})
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "14:") {
			n++
		}
	}
	if n != 5 || strings.ContainsAny(out, "\x1b\r\u009b") {
		t.Errorf("%d lines pass for events: %q", n, out)
	}
}

func TestAResultIsNotRepeated(t *testing.T) {
	p := &Printer{}
	var out bytes.Buffer
	p.Out = &out
	for _, e := range []protocol.Event{
		{Type: protocol.EventStarted}, {Type: protocol.EventClaude, Text: "Done."}, {Type: protocol.EventWarning, Text: "w"},
		{Type: protocol.EventResult, Text: "Done."},
		{Type: protocol.EventStarted}, {Type: protocol.EventResult, Text: "Done."}, // not just above
	} {
		p.Print(e)
	}
	if got := strings.Count(out.String(), "(the text above)"); got != 1 || strings.Count(out.String(), "Done.") != 2 {
		t.Error(out.String())
	}
}

func TestJSON(t *testing.T) {
	out := printed(t, Printer{JSON: true},
		protocol.Event{V: 2, Seq: 7, N: 3, Source: protocol.SourceRunner, Type: protocol.EventClaude, Text: "a\nb\u009b"},
		protocol.Event{Type: protocol.EventResult, Text: "a\nb"})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || strings.Contains(out, "\u009b") {
		t.Fatalf("%q", out)
	}
	var e protocol.Event
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil || e.Seq != 7 || e.Text != "a\nb" || !e.Time.Equal(at) {
		t.Errorf("%+v %v", e, err)
	}
}

func TestStatus(t *testing.T) {
	var out bytes.Buffer
	p := Printer{Out: &out}
	p.Status("waiting: for you\nrun this")
	if want := "          status           waiting: for you\n                           run this\n"; out.String() != want {
		t.Errorf("%q", out.String())
	}
	out.Reset()
	p.JSON = true
	if p.Status("waiting"); out.Len() != 0 {
		t.Errorf("JSON holds events only: %q", out.String())
	}
}

// The reader of the control plane's watch must see whose words these are.
func TestWordsOfTheRunner(t *testing.T) {
	p := Printer{FromRunner: func(s string) string { return "the Mac says: " + s }}
	out := printed(t, p,
		protocol.Event{Type: protocol.EventFailed, Source: protocol.SourceRunner, Text: "one"},
		protocol.Event{Type: protocol.EventWarning, Text: "old"},
		protocol.Event{Type: protocol.EventFailed, Source: protocol.SourceControlPlane, Text: "two"},
		protocol.Event{Type: protocol.EventClaude, Source: protocol.SourceRunner, Text: "three"},
		protocol.Event{Type: protocol.EventNotice, Source: protocol.SourceRunner, Text: "four"})
	if strings.Count(out, "the Mac says: ") != 3 || !strings.Contains(out, "says: four") || !strings.Contains(out, "says: one") || !strings.Contains(out, "says: old") {
		t.Error(out)
	}
}
