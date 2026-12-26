package protocol

// The control plane's runner endpoints. Every connection is made by the runner.
const (
	PathEnroll = "/v1/runner/enroll"
	PathSync   = "/v1/runner/sync"
	PathEvents = "/v1/runner/events"
)

// Limits on what either side accepts in one call.
const (
	MaxBodyBytes   = 4 << 20
	MaxEventsBatch = 100
	// MaxEventBytes is the largest single event. A larger one is replaced by a
	// warning rather than blocking the events behind it.
	MaxEventBytes = 64 << 10
)

// EnrollRequest exchanges a one-time code for an identity. It is the only call
// that is not signed: the code is what proves who is asking.
type EnrollRequest struct {
	Code      string `json:"code"`
	PublicKey []byte `json:"public_key"` // PKIX DER, ECDSA P-256
	Name      string `json:"name"`
	Version   string `json:"version"`
}

// EnrollResponse tells the runner who it is and which key signs its commands.
type EnrollResponse struct {
	RunnerID   string `json:"runner_id"`
	Owner      string `json:"owner"`
	ControlKey []byte `json:"control_key"` // PKIX DER
}

// LiveTask is a task the runner still holds: it has a slot, is queued on the
// Mac, or has events the control plane has not saved yet.
type LiveTask struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt"`
	Lease   string `json:"lease"`
}

// Ack is the runner's verdict on one command. An empty Error means applied.
type Ack struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

// SyncRequest reports the runner's state and asks for commands. It also renews
// the leases of the tasks it lists.
type SyncRequest struct {
	Version   string     `json:"version"`
	FreeSlots int        `json:"free_slots"`
	MaxSlots  int        `json:"max_slots"`
	SignedIn  bool       `json:"signed_in"`
	Live      []LiveTask `json:"live,omitempty"`
	Acks      []Ack      `json:"acks,omitempty"`
}

// SyncResponse carries signed commands, oldest first. A command is sent again
// until the runner acknowledges it.
type SyncResponse struct {
	Commands []Envelope `json:"commands,omitempty"`
}

// EventsRequest reports numbered events for one task, in order.
type EventsRequest struct {
	TaskID string  `json:"task_id"`
	Events []Event `json:"events"`
}

// EventsResponse is the highest event number the control plane is done with.
type EventsResponse struct {
	Saved int `json:"saved"`
}
