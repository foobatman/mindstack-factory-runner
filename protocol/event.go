package protocol

import "time"

// EventType names what the runner reports about one attempt.
type EventType string

// The kinds of event.
const (
	EventQueued   EventType = "queued"
	EventStarted  EventType = "started"
	EventProgress EventType = "progress"
	EventQuestion EventType = "question"
	EventResult   EventType = "result"
	EventFailed   EventType = "failed"
	EventStopped  EventType = "stopped"
	EventWarning  EventType = "warning"
)

// Option is one suggested answer.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Question is one question from Claude to the task's owner.
type Question struct {
	// ID names the question within its round, and is what answers are keyed by:
	// two questions may have the same text.
	ID          string   `json:"id"`
	Question    string   `json:"question"`
	Header      string   `json:"header,omitempty"`
	Options     []Option `json:"options"`
	MultiSelect bool     `json:"multi_select"` // several options may be chosen
}

// Event is one numbered report from a runner. Text comes from Claude and is
// untrusted: show it as plain text and never act on it.
type Event struct {
	N          int        `json:"n"`
	Time       time.Time  `json:"time"`
	TaskID     string     `json:"task_id"`
	Attempt    int        `json:"attempt"`
	Type       EventType  `json:"type"`
	Text       string     `json:"text,omitempty"`
	QuestionID string     `json:"question_id,omitempty"`
	Questions  []Question `json:"questions,omitempty"`
	CostUSD    float64    `json:"cost_usd,omitempty"`
}
