// Package protocol holds the messages shared by the control plane and the runner.
//
// A command never carries a shell command, a file path, a program flag or a
// Claude setting. Unknown fields are rejected.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// CommandType names one of the only commands a runner accepts.
type CommandType string

// The commands. Adding one widens what the control plane can do to a Mac.
const (
	Start        CommandType = "start"
	Message      CommandType = "message"
	Answer       CommandType = "answer"
	Stop         CommandType = "stop"
	SaveAndStop  CommandType = "save_and_stop"
	RefreshToken CommandType = "refresh_token"
	DeleteTask   CommandType = "delete_task"
	Drain        CommandType = "drain"
	// ApproveRepo adds Repo to the ones the Mac may work on, because its owner
	// approved that at the control plane. TaskID is the task that asked; the Mac
	// need not have it. A runner that does not know this command answers it with
	// AckRefusedCommand.
	ApproveRepo CommandType = "approve_repo"
)

// Quote is background text written by someone who may not instruct Claude.
type Quote struct {
	Author string `json:"author"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

// Command is one instruction to a runner.
type Command struct {
	ID       string      `json:"id"`
	RunnerID string      `json:"runner_id"`
	Seq      uint64      `json:"seq"`
	Expires  time.Time   `json:"expires"`
	Type     CommandType `json:"type"`

	TaskID  string `json:"task_id,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Lease   string `json:"lease,omitempty"`
	// Repo is owner/name. A task may have none, and then it has no Branch, Profile or
	// GitHubToken either: it works with Claude alone.
	Repo    string  `json:"repo,omitempty"`
	Branch  string  `json:"branch,omitempty"`
	Profile string  `json:"network_profile,omitempty"`
	Prompt  string  `json:"prompt,omitempty"`
	Context []Quote `json:"context,omitempty"`

	QuestionID string `json:"question_id,omitempty"`
	// Answers maps Question.ID to the chosen options, the owner's own words, or
	// both. A question that is not MultiSelect takes one.
	Answers map[string][]string `json:"answers,omitempty"`

	GitHubToken string `json:"github_token,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

var (
	taskIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	repoRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	branchRe  = regexp.MustCompile(`^factory/[a-z0-9][a-z0-9._-]{0,80}$`)
	profileRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,20}$`)
)

// ValidTaskID reports whether id is safe to use as a file and sandbox name.
func ValidTaskID(id string) bool { return taskIDRe.MatchString(id) }

// ValidRepo reports whether repo looks like owner/name.
func ValidRepo(repo string) bool { return repoRe.MatchString(repo) }

// Decode parses a command strictly: unknown fields and trailing data are errors.
func Decode(data []byte) (*Command, error) {
	if len(data) > MaxCommandBytes {
		return nil, errors.New("command too large")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Command
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("decode command: %w", err)
	}
	if dec.More() {
		return nil, errors.New("trailing data after command")
	}
	return &c, c.Validate()
}

// Validate checks the shape of a command.
func (c *Command) Validate() error {
	needTask := c.Type != Drain
	switch c.Type {
	case Start, Message, Answer, Stop, SaveAndStop, RefreshToken, DeleteTask, Drain, ApproveRepo:
	default:
		return fmt.Errorf("unknown command type %q", c.Type)
	}
	if needTask && !ValidTaskID(c.TaskID) {
		return fmt.Errorf("invalid task id %q", c.TaskID)
	}
	if len(c.Prompt) > MaxPromptBytes {
		return errors.New("prompt too large")
	}
	switch c.Type {
	case Start:
		if c.Prompt == "" {
			return errors.New("start needs a prompt")
		}
		if c.Repo == "" {
			if c.Branch != "" || c.Profile != "" || c.GitHubToken != "" {
				return errors.New("a task without a repo has no branch, network profile or GitHub token")
			}
			break
		}
		if !ValidRepo(c.Repo) {
			return fmt.Errorf("invalid repo %q", c.Repo)
		}
		if !branchRe.MatchString(c.Branch) {
			return fmt.Errorf("branch %q must start with factory/", c.Branch)
		}
		if c.Profile != "" && !profileRe.MatchString(c.Profile) {
			return fmt.Errorf("invalid network profile %q", c.Profile)
		}
	case ApproveRepo:
		if !ValidRepo(c.Repo) {
			return fmt.Errorf("invalid repo %q", c.Repo)
		}
	case Message:
		if c.Prompt == "" {
			return errors.New("message needs a prompt")
		}
	case Answer:
		if c.QuestionID == "" || len(c.Answers) == 0 {
			return errors.New("answer needs a question id and answers")
		}
		if len(c.Answers) > MaxQuestions {
			return errors.New("answers to too many questions")
		}
		for id, a := range c.Answers {
			// Every option, and the owner's own words.
			if len(a) == 0 || len(a) > MaxOptions+1 {
				return fmt.Errorf("question %q has %d answers", id, len(a))
			}
		}
	case RefreshToken:
		if c.GitHubToken == "" {
			return errors.New("refresh_token needs a token")
		}
	}
	return nil
}
