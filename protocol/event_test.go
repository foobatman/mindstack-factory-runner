package protocol

import "testing"

func TestValidPullRequest(t *testing.T) {
	for url, want := range map[string]bool{
		"https://github.com/o/r/pull/12":                        true,
		"https://github.com/O/R/pull/12":                        true, // GitHub ignores case
		"https://github.com/o/r/pull/0":                         false,
		"https://github.com/o/r/pull/12345678901":               false,
		"https://github.com/o/other/pull/12":                    false,
		"https://github.com/o/r/pull/12?x=1":                    false,
		"https://github.com/o/r/pull/12/files":                  false,
		"https://github.com.evil.example/o/r/pull/12":           false,
		"http://github.com/o/r/pull/12":                         false,
		"https://github.com/o/r/pull/12\nhttps://evil.example/": false,
		"":                                false,
		"javascript:alert(1)//o/r/pull/1": false,
	} {
		if got := ValidPullRequest(url, "o/r"); got != want {
			t.Errorf("%q: %v", url, got)
		}
	}
}

// A runner must not be able to report what only the control plane knows.
func TestFromRunner(t *testing.T) {
	for typ, want := range map[EventType]bool{
		EventQueued: true, EventNotice: true, EventStarted: true, EventClaude: true, EventTool: true, EventPullRequest: true,
		EventQuestion: true, EventResult: true, EventFailed: true, EventStopped: true, EventWarning: true, EventProgress: true,
		EventCreated: false, EventAssigned: false, EventApprovalNeeded: false, EventApproved: false,
		EventMessage: false, EventAnswered: false, EventStopRequested: false,
		"from a later runner": true,
	} {
		if got := typ.FromRunner(); got != want {
			t.Errorf("%s: %v", typ, got)
		}
	}
}

func TestAnswerText(t *testing.T) {
	q := []Question{{ID: "1", Question: "Which?"}, {ID: "2", Question: "Why?"}}
	if got := AnswerText(q, map[string][]string{"1": {"a", "b"}, "2": {"so"}}); got != "Which? a, b\nWhy? so" {
		t.Errorf("%q", got)
	}
}
