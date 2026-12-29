package protocol

import (
	"regexp"
	"strings"
	"time"
)

// EventVersion is the version of Event's form. An event without one is from before
// events had tools and codes.
const EventVersion = 2

// Source says who recorded an event.
type Source string

// The sources of events.
const (
	SourceRunner       Source = "runner"
	SourceControlPlane Source = "control_plane"
)

// EventType names what happened to a task.
type EventType string

// What a runner reports.
const (
	EventQueued      EventType = "queued" // for a place on the Mac
	EventNotice      EventType = "notice" // see the Notice codes
	EventStarted     EventType = "started"
	EventClaude      EventType = "claude" // Claude wrote Text
	EventTool        EventType = "tool"   // Claude used Tool
	EventPullRequest EventType = "pull_request"
	EventQuestion    EventType = "question"
	EventResult      EventType = "result"
	EventFailed      EventType = "failed"
	EventStopped     EventType = "stopped"
	EventWarning     EventType = "warning"
	// EventProgress is what runners sent before EventClaude and EventTool.
	EventProgress EventType = "progress"
)

// What the control plane records. It may also record a notice, a warning, a failure
// or a stop. A runner records a message or an answer only for its own Mac's tasks.
const (
	EventCreated        EventType = "created"
	EventAssigned       EventType = "assigned" // to a Mac
	EventApprovalNeeded EventType = "approval_needed"
	EventApproved       EventType = "approved"
	EventMessage        EventType = "message" // a follow-up
	EventAnswered       EventType = "answered"
	EventStopRequested  EventType = "stop_requested"
)

// FromRunner reports whether a runner may send events of this type. Types that this
// version does not know count as a later runner's.
func (t EventType) FromRunner() bool {
	switch t {
	case EventCreated, EventAssigned, EventApprovalNeeded, EventApproved, EventMessage, EventAnswered, EventStopRequested:
		return false
	}
	return true
}

// Code says more about an event in a form that programs can use.
type Code string

// Why Claude was started.
const (
	StartNew     Code = "new"
	StartMessage Code = "message"
	StartAnswer  Code = "answer"
	StartResumed Code = "resumed" // it had been cut short
)

// ToolFailed marks a second event for a tool, once it has failed.
const ToolFailed Code = "failed"

// The notices.
const (
	NoticeMachineStarting Code = "machine_starting"
	NoticeMachineReady    Code = "machine_ready"
	NoticeMacOnline       Code = "mac_online"
)

// The warnings. The task goes on, now or later.
const (
	WarnUsageLimit       Code = "usage_limit"
	WarnRetrying         Code = "retrying"
	WarnActionsRefused   Code = "actions_refused"
	WarnConversationLost Code = "conversation_lost"
	WarnLostContact      Code = "lost_contact"
	WarnRunnerStopped    Code = "runner_stopped"
	WarnTokenSeen        Code = "token_seen"
	WarnProgressCut      Code = "progress_cut"
	WarnTooLarge         Code = "too_large"
	WarnRefused          Code = "refused" // the Mac did not take a follow-up or an answer
	WarnMacOffline       Code = "mac_offline"
	WarnLowDisk          Code = "low_disk" // no task starts until the Mac has room
)

// Why a task failed.
const (
	FailSignIn          Code = "sign_in"
	FailRepoNotApproved Code = "repo_not_approved"
	FailMachine         Code = "machine"
	FailClaude          Code = "claude"
	FailRefused         Code = "refused" // the Mac did not take the task
	FailDeclined        Code = "declined"
	FailLost            Code = "lost" // by its Mac
)

// Tool is one use of a tool by Claude.
type Tool struct {
	Name string `json:"name"`
	// Detail is the command, file, pattern or address, on one line and cut short.
	Detail string `json:"detail,omitempty"`
}

var pullRequestRe = regexp.MustCompile(`^https://github\.com/([^/\s]+/[^/\s]+)/pull/[1-9][0-9]{0,8}$`)

// ValidPullRequest reports whether url is a pull request's address in repo.
func ValidPullRequest(url, repo string) bool {
	m := pullRequestRe.FindStringSubmatch(url)
	return m != nil && strings.EqualFold(m[1], repo)
}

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

// AnswerText puts the answers to a round, by question ID, in words.
func AnswerText(questions []Question, answers map[string][]string) string {
	var lines []string
	for _, q := range questions {
		lines = append(lines, q.Question+" "+strings.Join(answers[q.ID], ", "))
	}
	return strings.Join(lines, "\n")
}

// Event is one thing that happened to a task. Text, Tool and the questions come
// from Claude or people and are untrusted: show them as plain text and never act on
// them.
type Event struct {
	V int `json:"v,omitempty"` // EventVersion
	// Seq is the event's place in the control plane's stream of the task, from 1. A
	// reader goes on from the last one it saw. A runner does not know it.
	Seq        int64      `json:"seq,omitempty"`
	N          int        `json:"n"` // the source's own number
	Source     Source     `json:"source,omitempty"`
	Time       time.Time  `json:"time"`
	TaskID     string     `json:"task_id"`
	Attempt    int        `json:"attempt"`
	Turn       int        `json:"turn,omitempty"` // which run of Claude on the Mac, and so which raw output
	Type       EventType  `json:"type"`
	Code       Code       `json:"code,omitempty"`
	Text       string     `json:"text,omitempty"`
	Tool       *Tool      `json:"tool,omitempty"`
	URL        string     `json:"url,omitempty"` // see ValidPullRequest
	QuestionID string     `json:"question_id,omitempty"`
	Questions  []Question `json:"questions,omitempty"`
	CostUSD    float64    `json:"cost_usd,omitempty"`
}
