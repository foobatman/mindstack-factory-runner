package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// The wire is read by another repository and, one day, by older runners, so its
// names and numbers are spelled out here.
func TestWireNames(t *testing.T) {
	for _, c := range []struct {
		value any
		want  string
	}{
		{EnrollRequest{Code: "c", PublicKey: []byte("k"), Name: "n", Version: "v", Protocol: Version, ControlPin: "p"},
			`{"code":"c","public_key":"aw==","name":"n","version":"v","protocol":1,"control_pin":"p"}`},
		{EnrollResponse{RunnerID: "r", Owner: "o", ControlKey: []byte("k"), Replaced: "old"},
			`{"runner_id":"r","owner":"o","control_key":"aw==","replaced":"old"}`},
		{SyncRequest{Version: "v", Protocol: Version, Instance: "i", LastSeq: 7, FreeSlots: 1, MaxSlots: 2, SignedIn: true,
			Acks: []Ack{{ID: "a"}, {ID: "b", Code: AckDraining, Error: "e"}}},
			`{"version":"v","protocol":1,"instance":"i","last_seq":7,"free_slots":1,"max_slots":2,"signed_in":true,` +
				`"acks":[{"id":"a"},{"id":"b","code":"draining","error":"e"}]}`},
		{EnrollResponse{RunnerID: "r", Owner: "o", ControlKey: []byte("k"), AwaitingApproval: true},
			`{"runner_id":"r","owner":"o","control_key":"aw==","awaiting_approval":true}`},
		{SyncResponse{LeaseSeconds: 90}, `{"lease_seconds":90}`},
		{SyncResponse{AwaitingApproval: true}, `{"lease_seconds":0,"awaiting_approval":true}`},
		{HelloRequest{Nonce: "n"}, `{"nonce":"n"}`},
		{HelloResponse{ControlKey: []byte("k"), Address: "a", Signature: []byte("s")}, `{"control_key":"aw==","address":"a","signature":"cw=="}`},
		{EventsRequest{Instance: "i", TaskID: "t", Events: []Event{}}, `{"instance":"i","task_id":"t","events":[]}`},
		{Question{ID: "1", Question: "q", Header: "h", Options: []Option{{Label: "l"}}, MultiSelect: true},
			`{"id":"1","question":"q","header":"h","options":[{"label":"l"}],"multi_select":true}`},
		{Error{Code: CodeRevoked, Message: "m"}, `{"code":"revoked","message":"m"}`},
	} {
		b, err := json.Marshal(c.value)
		if err != nil || string(b) != c.want {
			t.Errorf("%T:\n got %s %v\nwant %s", c.value, b, err, c.want)
		}
	}
	if PathUnenroll != "/v1/runner/unenroll" || PathHello != "/v1/runner/hello" || LeaseLength != 90*time.Second {
		t.Error(PathUnenroll, LeaseLength)
	}
	if MaxCommandBytes != 256<<10 || MaxPromptBytes != 64<<10 || MaxQuestions != 4 || MaxOptions != 10 || MaxEnrollBytes != 8<<10 {
		t.Error("a limit changed")
	}
}

func TestErrorStatus(t *testing.T) {
	for code, want := range map[ErrorCode]int{
		"bad_request": 400, "too_large": 413, "bad_signature": 401, "clock_skew": 401, "repeated_request": 401,
		"unknown_runner": 401, "bad_code": 403, "revoked": 410, "duplicate_runner": 409, "rate_limited": 429, "awaiting_approval": 403,
		"internal": 500, "something_new": http.StatusInternalServerError,
	} {
		if got := code.Status(); got != want {
			t.Errorf("%s: %d, want %d", code, got, want)
		}
	}
	var e *Error
	if err := fmt.Errorf("sync: %w", &Error{Code: CodeRevoked, Message: "gone"}); !errors.As(err, &e) || e.Code != CodeRevoked {
		t.Error("an Error is not found in a wrapped error")
	}
}

func TestAckCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		want AckCode
	}{
		{nil, ""},
		{errors.New("disk full"), "failed"},
		{Refuse(AckNotYours, "task %q", "t1"), "not_yours"},
		{fmt.Errorf("wrapped: %w", Refuse(AckQueueFull, "full")), "queue_full"},
	} {
		if got := CodeOf(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
	for _, known := range []AckCode{"", "repo_not_approved", "bad_profile", "queue_full", "draining", "no_task", "not_yours",
		"task_exists", "question_closed", "secret_in_answer", "bad_answer", "refused_command", "replayed", "failed"} {
		if got := known.Known(); got != known {
			t.Errorf("%q read as %q", known, got)
		}
	}
	if got := AckCode("invented_later").Known(); got != AckFailed {
		t.Errorf("an unknown code is read as %q", got)
	}
}

func TestFingerprint(t *testing.T) {
	// SHA-256 of "abc" is ba7816bf 8f01cfea ...
	if got := Fingerprint([]byte("abc")); got != "ba78 16bf 8f01 cfea" {
		t.Error(got)
	}
}
