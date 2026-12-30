package protocol

import "time"

// Version is the number of this protocol. It changes only when the two sides
// could no longer understand each other.
const Version = 1

// The control plane's runner endpoints. Every connection is made by the runner,
// and every request but the first is signed: see SignRequest.
const (
	PathHello    = "/v1/runner/hello"
	PathEnroll   = "/v1/runner/enroll"
	PathSync     = "/v1/runner/sync"
	PathEvents   = "/v1/runner/events"
	PathUnenroll = "/v1/runner/unenroll"
)

// Limits on what either side accepts. Both sides use these, so that neither
// sends what the other refuses.
const (
	// MaxBodyBytes is the largest request or reply.
	MaxBodyBytes = 4 << 20
	// MaxEnrollBytes is the largest enrollment request. Anyone can send one, so
	// it is small.
	MaxEnrollBytes = 8 << 10
	// MaxPendingBytes is the largest request from a runner that nobody has
	// approved yet.
	MaxPendingBytes = 8 << 10
	MaxEventsBatch  = 100
	// MaxEventBytes is the largest single event. A larger one is replaced by a
	// warning rather than blocking the events behind it.
	MaxEventBytes = 64 << 10
	// MaxCommandBytes is the largest command, as signed.
	MaxCommandBytes = 256 << 10
	MaxPromptBytes  = 64 << 10
	// MaxRepos is how many repositories a sync names.
	MaxRepos = 200
	// MaxQuestions is the most questions in one round, and MaxOptions the most
	// suggested answers to one question.
	MaxQuestions = 4
	MaxOptions   = 10
)

// LeaseLength is how long the control plane's tasks may run without a sync, if
// SyncResponse does not say.
const LeaseLength = 90 * time.Second

// EnrollRequest exchanges a one-time code for an identity. It is signed with the
// key it brings and an empty runner id, which proves the sender holds that key;
// the code proves who is asking.
//
// The reply may be lost, so the same code with the same key gets the same reply
// again while the code is valid and the runner is not revoked.
type EnrollRequest struct {
	Code      string `json:"code"`
	PublicKey []byte `json:"public_key"` // PKIX DER, ECDSA P-256
	Name      string `json:"name"`
	Version   string `json:"version"`
	Protocol  int    `json:"protocol"`
	// ControlPin is the KeyPin of the server the runner means to join. As it is
	// signed, a server that passes the request on is found out by the real one.
	ControlPin string `json:"control_pin"`
}

// EnrollResponse tells the runner who it is and which key signs its commands.
type EnrollResponse struct {
	RunnerID   string `json:"runner_id"`
	Owner      string `json:"owner"`
	ControlKey []byte `json:"control_key"` // PKIX DER
	// Replaced is the name of the Mac this one took the place of, if any.
	Replaced string `json:"replaced,omitempty"`
	// AwaitingApproval means that the runner gets no work until an operator has
	// compared the fingerprint of its key. Replaced then says what approving it
	// will replace.
	AwaitingApproval bool `json:"awaiting_approval,omitempty"`
}

// LiveTask is a task the runner still holds: it has a slot, is queued or paused
// on the Mac, or has events the control plane has not saved yet.
type LiveTask struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt"`
	Lease   string `json:"lease"`
}

// SyncRequest reports the runner's state and asks for commands. It also renews
// the leases of the tasks it lists.
type SyncRequest struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
	// Instance is random per runner process: 32 hex characters. Two in use at
	// once mean the runner's folder was copied; see CodeDuplicateRunner.
	Instance string `json:"instance"`
	// LastSeq is the highest command sequence number the runner has accepted.
	LastSeq   uint64     `json:"last_seq"`
	FreeSlots int        `json:"free_slots"`
	MaxSlots  int        `json:"max_slots"`
	SignedIn  bool       `json:"signed_in"`
	Live      []LiveTask `json:"live,omitempty"`
	Acks      []Ack      `json:"acks,omitempty"`
	// Repos are the ones that the Mac may work on, for its owner to choose from: at
	// most MaxRepos. It is left out if the runner cannot say, and empty if there are none.
	Repos []string `json:"repos,omitzero"`
}

// SyncResponse carries signed commands, oldest first. A command is sent again
// until the runner acknowledges it.
type SyncResponse struct {
	Commands []Envelope `json:"commands,omitempty"`
	// LeaseSeconds is how long the runner may go on with the control plane's
	// tasks without another sync. The runner counts from when it sent this one.
	LeaseSeconds int `json:"lease_seconds"`
	// AwaitingApproval is as in EnrollResponse. There are no commands then.
	AwaitingApproval bool `json:"awaiting_approval,omitempty"`
}

// EventsRequest reports numbered events for one task, in order.
type EventsRequest struct {
	Instance string  `json:"instance"`
	TaskID   string  `json:"task_id"`
	Events   []Event `json:"events"`
}

// EventsResponse is the highest event number the control plane is done with.
type EventsResponse struct {
	Saved int `json:"saved"`
}
