package protocol

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorCode says why the control plane refused a request.
type ErrorCode string

// The reasons a request is refused.
const (
	CodeBadRequest      ErrorCode = "bad_request"
	CodeTooLarge        ErrorCode = "too_large"
	CodeBadSignature    ErrorCode = "bad_signature"
	CodeClockSkew       ErrorCode = "clock_skew"
	CodeRepeatedRequest ErrorCode = "repeated_request"
	CodeUnknownRunner   ErrorCode = "unknown_runner"
	CodeBadCode         ErrorCode = "bad_code" // an enrollment code
	CodeRevoked         ErrorCode = "revoked"
	// CodeDuplicateRunner means a newer runner process uses the same identity.
	CodeDuplicateRunner ErrorCode = "duplicate_runner"
	CodeRateLimited     ErrorCode = "rate_limited"
	// CodeAwaitingApproval refuses everything but a sync and unenrolling to a
	// runner that nobody has approved yet.
	CodeAwaitingApproval ErrorCode = "awaiting_approval"
	CodeInternal         ErrorCode = "internal"
)

// Status is the HTTP status that goes with a code.
func (c ErrorCode) Status() int {
	switch c {
	case CodeBadRequest:
		return http.StatusBadRequest
	case CodeTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeBadSignature, CodeClockSkew, CodeRepeatedRequest, CodeUnknownRunner:
		return http.StatusUnauthorized
	case CodeBadCode, CodeAwaitingApproval:
		return http.StatusForbidden
	case CodeRevoked:
		return http.StatusGone
	case CodeDuplicateRunner:
		return http.StatusConflict
	case CodeRateLimited:
		return http.StatusTooManyRequests
	}
	return http.StatusInternalServerError
}

// Error is the body of every reply that is not 200.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

// Error implements error.
func (e *Error) Error() string { return fmt.Sprintf("%s (%s)", e.Message, e.Code) }

// AckCode is the runner's verdict on a command. Empty means it was applied.
type AckCode string

// The reasons a command is not applied.
const (
	AckRepoNotApproved AckCode = "repo_not_approved"
	AckBadProfile      AckCode = "bad_profile"
	AckQueueFull       AckCode = "queue_full"
	AckDraining        AckCode = "draining"
	AckNoTask          AckCode = "no_task"
	// AckNotYours means the task was started on the Mac, or belongs to an
	// earlier enrollment of it.
	AckNotYours       AckCode = "not_yours"
	AckTaskExists     AckCode = "task_exists"
	AckQuestionClosed AckCode = "question_closed"
	AckSecretInAnswer AckCode = "secret_in_answer"
	AckBadAnswer      AckCode = "bad_answer"
	// AckRefusedCommand means the signature, the runner id or the form is wrong.
	AckRefusedCommand AckCode = "refused_command"
	AckReplayed       AckCode = "replayed"
	AckFailed         AckCode = "failed" // anything else
)

// Known returns the code, or AckFailed for one this version does not know.
func (c AckCode) Known() AckCode {
	switch c {
	case "", AckRepoNotApproved, AckBadProfile, AckQueueFull, AckDraining, AckNoTask, AckNotYours, AckTaskExists,
		AckQuestionClosed, AckSecretInAnswer, AckBadAnswer, AckRefusedCommand, AckReplayed:
		return c
	}
	return AckFailed
}

// Ack is the runner's verdict on one command. An empty Code means applied. Error
// explains the code to a person; never decide anything by its text.
type Ack struct {
	ID    string  `json:"id"`
	Code  AckCode `json:"code,omitempty"`
	Error string  `json:"error,omitempty"`
}

// CommandError is a refusal of a command, with its code.
type CommandError struct {
	Code AckCode
	Err  error
}

// Error implements error.
func (e *CommandError) Error() string { return e.Err.Error() }

// Unwrap returns the cause.
func (e *CommandError) Unwrap() error { return e.Err }

// Refuse makes a CommandError. The format is that of fmt.Errorf.
func Refuse(code AckCode, format string, args ...any) error {
	return &CommandError{Code: code, Err: fmt.Errorf(format, args...)}
}

// CodeOf is the code to acknowledge a command with, given the error from
// applying it.
func CodeOf(err error) AckCode {
	var refusal *CommandError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refusal):
		return refusal.Code
	}
	return AckFailed
}
