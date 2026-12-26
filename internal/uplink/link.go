package uplink

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Tasks is what the link needs from the task manager.
type Tasks interface {
	Report(runnerID string) (free, limit int, live []protocol.LiveTask)
	HandleRemote(*protocol.Command) error
	Unsent(runnerID string, skip map[string]bool) (string, []protocol.Event, error)
	Delivered(task string, n int)
	StopRemote(runnerID, reason string)
	StopOthers(runnerID, reason string)
}

// Options configure Run.
type Options struct {
	Dir     config.Dir
	Tasks   Tasks
	Log     *slog.Logger
	Version string
	// SignedIn reports whether a Claude sign-in is saved.
	SignedIn func() bool

	poll    time.Duration // how often to look for local changes
	timeout time.Duration // longest one call may take
	backoff time.Duration // first wait after an error
}

// state is what must survive a restart: the last command applied, so it cannot
// be replayed, and the verdicts the control plane has not heard yet.
type state struct {
	RunnerID string         `json:"runner_id"`
	LastSeq  uint64         `json:"last_seq"`
	Acks     []protocol.Ack `json:"acks,omitempty"`
}

func statePath(dir config.Dir) string { return dir.Path("config", "control-plane-state.json") }

// errRevoked means the control plane no longer accepts this runner.
var errRevoked = errors.New("this runner was revoked")

// Run keeps this Mac connected until ctx ends. It waits while the Mac is not
// enrolled, so enrolling does not need a restart.
func Run(ctx context.Context, o Options) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.poll == 0 {
		o.poll = 2 * time.Second // each look runs vm_stat on a Mac
	}
	if o.timeout == 0 {
		o.timeout = 40 * time.Second // the server holds a sync for up to 25
	}
	if o.backoff == 0 {
		o.backoff = time.Second
	}
	for ctx.Err() == nil {
		id, err := Load(o.Dir)
		if err != nil {
			o.Log.Warn("reading the control plane settings", "error", err)
		}
		// Unenrolling and enrolling again end up here, whether or not the
		// runner was running at the time.
		var current string
		if id != nil {
			current = id.RunnerID
		}
		if err == nil {
			o.Tasks.StopOthers(current, "this Mac is no longer enrolled with the control plane that sent it")
		}
		if id == nil {
			sleep(ctx, 10*o.poll)
			continue
		}
		l, err := newLink(o, id)
		if err != nil {
			o.Log.Warn("control plane settings", "error", err)
			sleep(ctx, 10*o.poll)
			continue
		}
		o.Log.Info("connecting to the control plane", "url", id.URL, "runner", id.RunnerID)
		l.run(ctx)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

type link struct {
	Options
	id       *Identity
	key      *ecdsa.PrivateKey
	verifier *protocol.Verifier
	client   *http.Client
	state    state
}

func newLink(o Options, id *Identity) (*link, error) {
	if _, err := CheckURL(id.URL); err != nil {
		return nil, err
	}
	key, err := deviceKey(o.Dir)
	if err != nil {
		return nil, err
	}
	control, err := protocol.ParsePublicKey(id.ControlKey)
	if err != nil {
		return nil, err
	}
	l := &link{Options: o, id: id, key: key, client: httpClient(),
		verifier: &protocol.Verifier{RunnerID: id.RunnerID, Key: control}}
	err = config.ReadJSON(statePath(o.Dir), &l.state)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if l.state.RunnerID != id.RunnerID {
		l.state = state{RunnerID: id.RunnerID}
	}
	l.verifier.SetLastSeq(l.state.LastSeq)
	return l, nil
}

// changed reports whether this Mac has been enrolled again or unenrolled.
func (l *link) changed() bool {
	id, err := Load(l.Dir)
	return err == nil && (id == nil || id.RunnerID != l.id.RunnerID)
}

// current reports whether this Mac is still enrolled as this link is.
func (l *link) current() bool {
	id, err := Load(l.Dir)
	return err == nil && id != nil && id.RunnerID == l.id.RunnerID
}

// run syncs and sends events until the identity changes or ctx ends.
func (l *link) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		l.sendEvents(ctx)
	}()
	defer func() { cancel(); <-sent }()

	wait, last := l.backoff, ""
	for ctx.Err() == nil && !l.changed() {
		err := l.sync(ctx)
		switch {
		case err == nil:
			if last != "" {
				l.Log.Info("connected to the control plane again")
			}
			wait, last = l.backoff, ""
		case ctx.Err() != nil:
		case errors.Is(err, errRevoked):
			l.Log.Warn("the control plane revoked this runner; stopping its tasks. Enroll again to reconnect")
			l.Tasks.StopRemote(l.id.RunnerID, "this runner was revoked")
			// The answer may be late: this Mac may have been enrolled again
			// while the request was on its way, and that must be kept.
			if !l.current() {
				return
			}
			if err := Remove(l.Dir); err != nil {
				l.Log.Error("removing the control plane settings", "error", err)
			}
			return
		default:
			if err.Error() != last {
				last = err.Error()
				l.Log.Warn("control plane", "error", last)
			}
			sleep(ctx, wait)
			wait = min(2*wait, 30*l.backoff)
		}
	}
}

// post sends one signed request.
func (l *link) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.id.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := protocol.SignRequest(req, body, l.id.RunnerID, l.key, time.Now()); err != nil {
		return err
	}
	err = do(l.client, req, out)
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusGone {
		return errRevoked
	}
	return err
}

func (l *link) report() protocol.SyncRequest {
	free, limit, live := l.Tasks.Report(l.id.RunnerID)
	return protocol.SyncRequest{Version: l.Version, FreeSlots: free, MaxSlots: limit, Live: live,
		SignedIn: l.SignedIn == nil || l.SignedIn()}
}

// sync makes one held call: report, then apply whatever comes back. The call is
// given up and made again as soon as the report is out of date, so that a slot
// that frees up is offered at once. Nothing is lost: commands are sent again
// until acknowledged.
func (l *link) sync(ctx context.Context) error {
	// Acks are read before the report, so a report that carries an ack also
	// shows its effect.
	acks := slices.Clone(l.state.Acks)
	in := l.report()
	in.Acks = acks

	held, abandon := context.WithCancel(ctx)
	defer abandon()
	done := make(chan struct{})
	defer close(done)
	stale := make(chan struct{})
	go func() {
		t := time.NewTicker(l.poll)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			now := l.report()
			if now.FreeSlots != in.FreeSlots || now.MaxSlots != in.MaxSlots || now.SignedIn != in.SignedIn ||
				!slices.Equal(now.Live, in.Live) || l.changed() {
				close(stale)
				abandon()
				return
			}
		}
	}()

	var out protocol.SyncResponse
	start := time.Now()
	if err := l.post(held, protocol.PathSync, in, &out); err != nil {
		select {
		case <-stale:
			return nil
		default:
			return err
		}
	}
	l.state.Acks = l.state.Acks[len(acks):]
	if err := l.save(); err != nil {
		return err
	}
	for i := range out.Commands {
		if err := l.apply(&out.Commands[i]); err != nil {
			return err
		}
	}
	// A server that answers at once with nothing must not be asked in a loop.
	if len(out.Commands) == 0 {
		sleep(ctx, l.backoff-time.Since(start))
	}
	return nil
}

// apply verifies and applies one command, and saves the verdict. A command
// that is only out of date gets no verdict: the error ends the batch, so that
// no later command overtakes it, and it is sent again.
func (l *link) apply(e *protocol.Envelope) error {
	var ack protocol.Ack
	c, err := l.verifier.Verify(e)
	if errors.Is(err, protocol.ErrNotCurrent) {
		return fmt.Errorf("left a command for later: %w", err)
	}
	if err == nil {
		ack.ID = c.ID
		err = l.Tasks.HandleRemote(c)
		l.Log.Info("command", "type", c.Type, "task", c.TaskID, "error", err)
	} else {
		// Nothing in a refused command is trusted. The ID is read only to tell
		// the sender which one to stop sending.
		var refused struct {
			ID string `json:"id"`
		}
		json.Unmarshal(e.Payload, &refused)
		ack.ID = refused.ID
		l.Log.Warn("refused a command", "error", err)
	}
	if err != nil {
		ack.Error = truncate(err.Error(), 500)
	}
	l.state.Acks = append(l.state.Acks, ack)
	l.state.LastSeq = l.verifier.LastSeq()
	return l.save()
}

func truncate(s string, n int) string { return s[:min(len(s), n)] }

func (l *link) save() error { return config.WriteJSON(statePath(l.Dir), l.state) }

// sendEvents delivers events as they appear. A task whose events fail is set
// aside, for longer each time, so it does not hold up the others.
func (l *link) sendEvents(ctx context.Context) {
	skip := map[string]bool{}
	type failure struct {
		delay time.Duration
		until time.Time
	}
	failed := map[string]failure{}
	setAside := func(id string) {
		f := failed[id]
		f.delay = min(max(2*f.delay, l.backoff), 60*l.backoff)
		f.until = time.Now().Add(f.delay)
		failed[id], skip[id] = f, true
	}
	wait := l.backoff
	for ctx.Err() == nil {
		for id := range skip {
			if time.Now().After(failed[id].until) {
				delete(skip, id)
			}
		}
		id, events, err := l.Tasks.Unsent(l.id.RunnerID, skip)
		if err != nil {
			l.Log.Warn("reading events", "task", id, "error", err)
			setAside(id)
			continue
		}
		if len(events) == 0 {
			sleep(ctx, l.poll)
			continue
		}
		var out protocol.EventsResponse
		err = l.post(ctx, protocol.PathEvents, protocol.EventsRequest{TaskID: id, Events: events}, &out)
		var status *statusError
		switch {
		case err == nil && out.Saved >= events[0].N:
			l.Tasks.Delivered(id, min(out.Saved, events[len(events)-1].N))
			delete(failed, id)
			wait = l.backoff
		case err == nil || errors.As(err, &status):
			// The server answered, so the trouble may be with this task only.
			l.Log.Warn("the control plane did not take events", "task", id, "error", err)
			setAside(id)
		default:
			if ctx.Err() == nil && !errors.Is(err, errRevoked) { // sync deals with revocation
				l.Log.Warn("sending events", "task", id, "error", err)
			}
			sleep(ctx, wait)
			wait = min(2*wait, 30*l.backoff)
		}
	}
}
