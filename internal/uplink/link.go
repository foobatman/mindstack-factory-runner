package uplink

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Tasks is what the link needs from the task manager.
type Tasks interface {
	Report(runnerID string) (free, limit int, live []protocol.LiveTask)
	// Repos lists the repositories that the Mac may work on.
	Repos() []string
	HandleRemote(*protocol.Command) error
	Unsent(runnerID string, skip map[string]bool) (string, []protocol.Event, error)
	Delivered(task string, n int)
	StopRemote(runnerID, reason string)
	StopOthers(runnerID, reason string)
	// Renew says that a sync sent at the given time was completed, so the
	// control plane's tasks may run until length after it.
	Renew(sent time.Time, length time.Duration)
}

// Options configure Run.
type Options struct {
	Dir     config.Dir
	Tasks   Tasks
	Log     *slog.Logger
	Version string
	// SignedIn reports whether a Claude sign-in is saved.
	SignedIn func() bool
	// Alert, if set, is called when the owner should be told that this Mac is
	// not connected any more and will not reconnect by itself, or that it was
	// approved.
	Alert func(Alert)

	poll    time.Duration // how often to look for local changes
	timeout time.Duration // longest one call may take
	backoff time.Duration // first wait after an error
	// waitEvery is how often at most to ask while this Mac waits for approval.
	waitEvery time.Duration
	minLease  time.Duration // shortest lease the server can ask for
	// statusEvery is how often at most the status file is written if only times change.
	statusEvery time.Duration
	forget      func(config.Dir) error // removes the identity
}

// state is what must survive a restart: the last command applied, so it cannot
// be replayed, and the verdicts the control plane has not heard yet.
type state struct {
	RunnerID string         `json:"runner_id"`
	LastSeq  uint64         `json:"last_seq"`
	Acks     []protocol.Ack `json:"acks,omitempty"`
	// Duplicate is set when another runner has taken over this identity. It is
	// here for "status" to read; a runner that starts tries again.
	Duplicate bool `json:"duplicate,omitempty"`
}

func statePath(dir config.Dir) string { return dir.Path("config", "control-plane-state.json") }

var (
	// errRevoked means the control plane no longer accepts this runner.
	errRevoked = errors.New("this runner was revoked")
	// errDuplicate means a newer runner process uses the same identity.
	errDuplicate = errors.New("another runner took over")
	// errOutdated means a held sync was given up because this Mac's report
	// changed. It says nothing about the control plane.
	errOutdated = errors.New("the report changed")
)

const (
	// serverHold is how long the control plane holds a sync with no news.
	serverHold = 25 * time.Second
	// defaultTimeout must leave room for a held call. It also has to keep
	//
	//	2*serverHold + defaultTimeout + defaultBackoff < protocol.LeaseLength
	//
	// The lease counts from when the last completed sync was sent. If the reply
	// after that is lost, the lease has to last through that first hold, the
	// timeout, the wait and one more hold, or one lost reply pauses every task.
	defaultTimeout = 30 * time.Second
	defaultBackoff = time.Second
	// defaultWaitEvery is short enough that whoever is on the call sees the
	// approval arrive.
	defaultWaitEvery = 5 * time.Second

	// shortestLease and maxLease bound what the server can ask for. A lease that
	// two held calls outlast would keep pausing tasks.
	shortestLease = time.Minute
	maxLease      = time.Hour
)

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
		o.timeout = defaultTimeout
	}
	if o.backoff == 0 {
		o.backoff = defaultBackoff
	}
	if o.waitEvery == 0 {
		o.waitEvery = defaultWaitEvery
	}
	if o.minLease == 0 {
		o.minLease = shortestLease
	}
	if o.statusEvery == 0 {
		o.statusEvery = defaultStatusEvery
	}
	if o.forget == nil {
		o.forget = forget
	}
	Starting(o.Dir)
	b := make([]byte, 16)
	rand.Read(b)
	instance := hex.EncodeToString(b)
	superseded, copied, revoked := "", "", "" // the runner ids this was found of
	for ctx.Err() == nil {
		seen := identityTime(o.Dir) // before it is read, so no change is missed
		rest := func() {
			for i := 0; i < 10 && ctx.Err() == nil && identityTime(o.Dir).Equal(seen); i++ {
				sleep(ctx, o.poll)
			}
		}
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
			rest()
			continue
		}
		if id.Copied() {
			if copied != id.RunnerID {
				copied = id.RunnerID
				o.Log.Error(CopiedProblem)
			}
			o.Tasks.StopRemote(id.RunnerID, "the runner's folder was copied from another Mac")
			rest()
			continue
		}
		if superseded == id.RunnerID {
			rest()
			continue
		}
		if revoked == id.RunnerID {
			// Its identity could not be removed, which was logged and told.
			if o.forget(o.Dir) == nil {
				o.Log.Info("removed the control plane settings")
			}
			rest()
			continue
		}
		l, err := newLink(o, id, instance)
		if err != nil {
			o.Log.Warn("control plane settings", "error", err)
			newRecorder(o, id.RunnerID).trouble(troubleLocal, "", err.Error())
			rest()
			continue
		}
		o.Log.Info("connecting to the control plane", "url", id.URL, "runner", id.RunnerID)
		switch err := l.run(ctx); {
		case errors.Is(err, errDuplicate):
			superseded = id.RunnerID
		case errors.Is(err, errRevoked):
			revoked = id.RunnerID
		}
	}
}

// identityTime is when this Mac was enrolled last, or zero if it is not enrolled.
// It is cheap enough to ask for at every poll.
func identityTime(dir config.Dir) time.Time {
	st, err := os.Stat(identityPath(dir))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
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
	instance string
	lease    time.Duration
	raised   bool      // the server asked for too short a lease, which was logged
	synced   time.Time // when the last completed sync was sent; at first, now
	awaiting bool      // the last reply said that this Mac has to be approved
	record   *recorder
}

func newLink(o Options, id *Identity, instance string) (*link, error) {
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
	l := &link{Options: o, id: id, key: key, client: httpClient(), instance: instance, lease: protocol.LeaseLength, synced: time.Now(),
		record:   newRecorder(o, id.RunnerID),
		verifier: &protocol.Verifier{RunnerID: id.RunnerID, Key: control}}
	err = config.ReadJSON(statePath(o.Dir), &l.state)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if l.state.RunnerID != id.RunnerID {
		l.state = state{RunnerID: id.RunnerID}
	}
	l.verifier.SetLastSeq(l.state.LastSeq)
	if l.state.Duplicate { // before a restart
		l.state.Duplicate = false
		return l, l.save()
	}
	return l, nil
}

// changed reports whether this Mac has been enrolled again or unenrolled, or reaches
// the control plane at another address now.
func (l *link) changed() bool {
	id, err := Load(l.Dir)
	return err == nil && (id == nil || !id.same(l.id))
}

// moved reports whether only the address is another one now. What is still said at the
// old one then no longer counts.
func (l *link) moved() bool {
	id, err := Load(l.Dir)
	return err == nil && id != nil && id.RunnerID == l.id.RunnerID && id.URL != l.id.URL
}

// current reports whether this Mac is still enrolled as this link is.
func (l *link) current() bool {
	id, err := Load(l.Dir)
	return err == nil && id != nil && id.same(l.id)
}

// run syncs and sends events until the identity changes, another runner takes
// over (errDuplicate) or ctx ends. It returns errRevoked if the control plane
// ended the enrollment but the identity could not be removed.
func (l *link) run(ctx context.Context) error {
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
			if l.record.connected(l.awaiting) {
				l.Log.Info("this Mac was approved")
				l.alert(AlertApproved)
			}
			if l.awaiting {
				sleep(ctx, l.waitEvery)
			}
		case ctx.Err() != nil, errors.Is(err, errOutdated):
		case l.moved():
			return nil
		case errors.Is(err, errDuplicate):
			l.Log.Error(DuplicateProblem)
			l.Tasks.StopRemote(l.id.RunnerID, "another runner took over the Mac's connection")
			if l.current() {
				l.state.Duplicate = true
				if err := l.save(); err != nil {
					l.Log.Error("saving the control plane state", "error", err)
					l.record.trouble(troubleDuplicate, "", "")
				}
				l.alert(AlertDuplicate)
			}
			return errDuplicate
		case errors.Is(err, errRevoked):
			l.Log.Warn("the control plane revoked this runner; stopping its tasks. Enroll again to reconnect")
			l.Tasks.StopRemote(l.id.RunnerID, "this runner was revoked")
			// Read first: unenroll removes the identity before its note.
			asked := unenrolling(l.Dir, l.id.RunnerID)
			// The answer may be late: this Mac may have been enrolled again
			// while the request was on its way, and that must be kept.
			if !l.current() {
				return nil
			}
			if !asked {
				l.recordDisconnected(ctx)
				// That may have taken a while. If the runner is stopping, the
				// identity stays, so that the next one hears of this again.
				if ctx.Err() != nil || !l.current() {
					return nil
				}
			}
			err := l.forget(l.Dir)
			if id, unread := Load(l.Dir); err != nil && id == nil && unread == nil {
				l.Log.Warn("disconnected, but some old control plane files are left: delete them by hand", "error", err)
				err = nil
			}
			if err != nil {
				l.Log.Error("removing the control plane settings; the runner keeps trying", "error", err)
				err = errRevoked
			}
			if !asked {
				l.alert(AlertRevoked)
			}
			return err
		default:
			if err.Error() != last {
				last = err.Error()
				if refusal(err) == protocol.CodeClockSkew {
					l.Log.Error("this Mac's clock is wrong; "+setClock, "error", last)
				} else {
					l.Log.Warn("control plane", "error", last)
				}
			}
			l.recordTrouble(err)
			sleep(ctx, wait)
			wait = min(2*wait, 30*l.backoff)
		}
	}
	return nil
}

// recordTries is how often a disconnection is written down before the identity,
// the only other trace of the enrollment, is removed all the same.
const recordTries = 4

// recordDisconnected saves for "status" that the control plane ended the
// enrollment.
func (l *link) recordDisconnected(ctx context.Context) {
	for try := 1; ; try++ {
		err := l.record.disconnected(l.id.URL)
		if err == nil {
			return
		}
		l.Log.Error("recording that the control plane disconnected this Mac", "error", err, "try", try, "of", recordTries)
		if try == recordTries {
			return
		}
		sleep(ctx, l.backoff)
		if ctx.Err() != nil || !l.current() {
			return
		}
	}
}

func (l *link) alert(a Alert) {
	if l.Alert != nil {
		l.Alert(a)
	}
}

func (l *link) recordTrouble(err error) {
	var local *localError
	var answer *statusError
	switch {
	case errors.As(err, &answer) && answer.refused != nil:
		l.record.trouble(troubleRefused, string(answer.refused.Code), answer.refused.Message)
	case errors.Is(err, protocol.ErrNotCurrent):
		l.record.trouble(troubleNotCurrent, "", err.Error())
	case errors.As(err, &local):
		l.record.trouble(troubleLocal, "", err.Error())
	default:
		l.record.trouble(troubleUnreachable, "", reason(err))
	}
}

// localError is a sync that the control plane answered but this Mac could not
// finish.
type localError struct{ error }

func (e *localError) Unwrap() error { return e.error }

// post sends one signed request.
func (l *link) post(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	clock, err := post(ctx, l.client, l.id.URL, l.id.RunnerID, l.key, path, in, out)
	l.record.replied(clock, err == nil)
	switch refusal(err) {
	case protocol.CodeRevoked:
		return errRevoked
	case protocol.CodeDuplicateRunner:
		return errDuplicate
	}
	return err
}

func (l *link) report() protocol.SyncRequest {
	free, limit, live := l.Tasks.Report(l.id.RunnerID)
	return protocol.SyncRequest{Version: l.Version, Protocol: protocol.Version, Instance: l.instance, FreeSlots: free, MaxSlots: limit, Live: live,
		Repos: l.Tasks.Repos(), SignedIn: l.SignedIn == nil || l.SignedIn()}
}

// sync makes one held call: report, then apply whatever comes back. The call is
// given up and made again as soon as the report is out of date, so that a slot
// that frees up is offered at once. Nothing is lost: commands are sent again
// until acknowledged.
//
// A call that is given up does not renew the lease. So once a third of the lease
// has gone by, the call is left alone until it completes, however often the
// report changes: a held call is much shorter than the rest of the lease.
func (l *link) sync(ctx context.Context) error {
	// Acks are read before the report, so a report that carries an ack also
	// shows its effect.
	acks := slices.Clone(l.state.Acks)
	in := l.report()
	in.Acks, in.LastSeq = acks, l.verifier.LastSeq()

	held, abandon := context.WithCancel(ctx)
	defer abandon()
	done := make(chan struct{})
	defer close(done)
	stale := make(chan struct{})
	keep := l.synced.Add(l.lease / 3)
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
			outdated := now.FreeSlots != in.FreeSlots || now.MaxSlots != in.MaxSlots || now.SignedIn != in.SignedIn ||
				!slices.Equal(now.Live, in.Live) || !slices.Equal(now.Repos, in.Repos)
			if outdated && time.Now().Before(keep) || l.changed() {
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
			return errOutdated
		default:
			return err
		}
	}
	if l.awaiting = out.AwaitingApproval; l.awaiting {
		return nil // nothing else in the reply counts: this Mac gets no work yet
	}
	if out.LeaseSeconds > 0 {
		l.lease = time.Duration(min(out.LeaseSeconds, int(maxLease/time.Second))) * time.Second
		if l.lease < l.minLease {
			l.lease = l.minLease
			if !l.raised {
				l.raised = true
				l.Log.Warn("the control plane asked for too short a lease", "seconds", out.LeaseSeconds, "using", l.lease)
			}
		}
	}
	// Counted from the start of the call, as the server does. Told last, so that
	// a command to stop a task comes before the task can go on.
	l.synced = start
	defer l.Tasks.Renew(start, l.lease)
	l.state.Acks = l.state.Acks[len(acks):]
	if err := l.save(); err != nil {
		return &localError{err}
	}
	for i := range out.Commands {
		if err := l.apply(&out.Commands[i]); err != nil {
			return &localError{err}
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
		ack.Code, ack.Error = protocol.CodeOf(err), truncate(err.Error(), 500)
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
		err = l.post(ctx, protocol.PathEvents, protocol.EventsRequest{Instance: l.instance, TaskID: id, Events: events}, &out)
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
			if ctx.Err() == nil && !errors.Is(err, errRevoked) && !errors.Is(err, errDuplicate) { // sync deals with those
				l.Log.Warn("sending events", "task", id, "error", err)
			}
			sleep(ctx, wait)
			wait = min(2*wait, 30*l.backoff)
		}
	}
}
