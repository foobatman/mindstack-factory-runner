// Package runner turns commands into Claude turns inside microVMs.
package runner

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// State is where a task is in its life.
type State string

// The states a task moves through. See docs/architecture.md.
const (
	Queued  State = "queued"
	Running State = "running"
	Waiting State = "waiting" // for the owner's answer
	Idle    State = "done"    // finished; a follow-up reopens it
	Failed  State = "failed"
	Stopped State = "stopped"
)

// Input is something waiting to be given to Claude: a message, or an answer. An
// answer with a text is one that Claude has taken already: see resume.
type Input struct {
	Text       string           `json:"text,omitempty"`
	Context    []protocol.Quote `json:"context,omitempty"`
	QuestionID string           `json:"question_id,omitempty"`
	// Answers is what the answer file will hold: see claude.Answers.
	Answers map[string]string `json:"answers,omitempty"`
	// Begun says that Claude has begun on the text, so it is asked to continue
	// instead of being sent the text again. Killed says that it was cut off
	// without a result and Claude has not replied since, so the conversation may
	// lack the text.
	Begun  bool `json:"begun,omitempty"`
	Killed bool `json:"killed,omitempty"`
}

// answer reports whether the input completes a paused question, and so must be
// sent without a prompt.
func (in Input) answer() bool { return in.QuestionID != "" && in.Text == "" }

// reason says why Claude is started with the input.
func (in Input) reason(t *Task) protocol.Code {
	switch {
	case in.answer():
		return protocol.StartAnswer
	case in.Begun || in.QuestionID != "":
		return protocol.StartResumed
	case t.First:
		return protocol.StartNew
	}
	return protocol.StartMessage
}

// resume is the input for running a turn again that was cut short. killed says
// that it ended without a result.
//
// A text that Claude has begun on is in the conversation. Sent again, it reads as
// a new request, and Claude starts over. One it has not begun on is sent as it was.
//
// Claude Code takes an answer once. After that it refuses to resume without a
// prompt, so it is asked to continue. Before that a prompt would drop the paused
// question, so the answer is sent as it was. The answer file is written either
// way, because a killed Claude Code may not have saved that it took the answer.
func (in Input) resume(turn *claude.Turn, killed bool) Input {
	switch {
	case in.QuestionID == "":
		in.Begun = in.Begun || turn.Begun
		in.Killed = in.Begun && (killed || in.Killed && !turn.Begun)
	case in.answer() && turn.Begun:
		in.Text = claude.ContinuePrompt(in.Answers)
	}
	return in
}

// Question is an unanswered round.
type Question struct {
	ID        string              `json:"id"`
	Questions []protocol.Question `json:"questions"`
	Asked     time.Time           `json:"asked"`
}

// UnmarshalJSON also reads what v0.1.2 saved: questions without an ID, and
// "multiSelect" for "multi_select". Such a question may still be waiting.
func (q *Question) UnmarshalJSON(b []byte) error {
	type plain Question
	if err := json.Unmarshal(b, (*plain)(q)); err != nil {
		return err
	}
	var old struct {
		Questions []struct {
			MultiSelect bool `json:"multiSelect"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(b, &old); err != nil {
		return err
	}
	for i := range q.Questions {
		if x := &q.Questions[i]; x.ID == "" {
			x.ID, x.MultiSelect = strconv.Itoa(i+1), x.MultiSelect || old.Questions[i].MultiSelect
		}
	}
	return nil
}

// Task is the durable record. The microVM is disposable; this, the task volume
// and the branch are not.
type Task struct {
	ID        string    `json:"id"`
	Repo      string    `json:"repo"`
	Branch    string    `json:"branch"`
	Profile   string    `json:"network_profile,omitempty"`
	State     State     `json:"state"`
	SessionID string    `json:"session_id,omitempty"`
	Attempts  int       `json:"attempts"` // failed tries of the current input
	Attempt   int       `json:"attempt"`  // turns started
	Pending   []Input   `json:"pending,omitempty"`
	Current   *Input    `json:"current,omitempty"` // the input of the turn under way
	Question  *Question `json:"question,omitempty"`
	// First says that the task's first request is still to be done: no turn has
	// finished and nothing was dropped, so a new conversation given the input at
	// hand lacks nothing. Older versions did not save it, and false is the safe side.
	First bool `json:"first,omitempty"`
	// Paused says that a queued task waits for contact with the control plane. It
	// is for people, who see it through the task file; pausedLocked decides.
	Paused  bool    `json:"paused,omitempty"`
	Note    string  `json:"note,omitempty"`
	CostUSD float64 `json:"cost_usd,omitempty"`
	// CostBefore is the part of CostUSD from conversations that were lost. Claude
	// Code reports the total of the current one only.
	CostBefore float64 `json:"cost_before_usd,omitempty"`
	Events     int     `json:"events"`
	// Remote marks a task the control plane sent. Only those are reported to
	// it, and only those can it act on.
	Remote bool `json:"remote,omitempty"`
	// RunnerID is the enrollment that sent a remote task. Only the control
	// plane of that enrollment hears about it or may act on it.
	RunnerID string `json:"runner_id,omitempty"`
	// Lease and Claim are the control plane's lease and attempt number. Claim
	// is not Attempt: that one counts turns on this Mac.
	Lease string `json:"lease,omitempty"`
	Claim int    `json:"claim,omitempty"`
	Sent  int    `json:"sent,omitempty"` // events the control plane has saved
	// Applied holds recent command IDs, so a command delivered twice is
	// applied once.
	Applied []string  `json:"applied,omitempty"`
	Created time.Time `json:"created"`
	Queued  time.Time `json:"queued"`
}

// priority orders the queue: answers, then follow-ups, then new work.
func (t *Task) priority() int {
	switch {
	case len(t.Pending) > 0 && t.Pending[0].QuestionID != "":
		return 0
	case t.SessionID != "":
		return 1
	}
	return 2
}
