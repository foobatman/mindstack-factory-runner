package uplink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"syscall"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Status is what the link last knew of the control plane. The link keeps it in a
// file for "factory runner status", which is another process. It is for people
// only: nothing is decided by it, and it may be missing, damaged or old.
type Status struct {
	RunnerID string `json:"runner_id"`
	// Connected is set while syncs succeed. It is only true of the process that
	// wrote it, and only for as long as LastContact is recent.
	Connected bool `json:"connected"`
	// Awaiting is set until an operator has approved this Mac. It is kept with
	// Disconnected, to say that this never happened.
	Awaiting bool `json:"awaiting,omitempty"`
	// LastContact is when the control plane last accepted a call.
	LastContact time.Time `json:"last_contact,omitzero"`
	Trouble     *Trouble  `json:"trouble,omitempty"`
	// Clock is how far this Mac's clock was off at the last reply.
	Clock *Clock `json:"clock,omitempty"`
	// Disconnected is set once the control plane has ended the enrollment. It
	// outlives the identity, until the next enrollment or unenroll.
	Disconnected *Disconnected `json:"disconnected,omitempty"`
}

// Clock compares this Mac's clock with the control plane's.
type Clock struct {
	Ahead int       `json:"ahead"` // seconds; negative if this Mac is behind
	At    time.Time `json:"at"`
}

// Disconnected is when the control plane ended an enrollment.
type Disconnected struct {
	URL string    `json:"url"`
	At  time.Time `json:"at"`
}

// Alert is something the owner is told at once.
type Alert string

// The alerts.
const (
	AlertRevoked   Alert = "revoked"
	AlertDuplicate Alert = "duplicate"
	AlertApproved  Alert = "approved"
)

// Trouble is why the last sync failed.
type Trouble struct {
	Kind troubleKind `json:"kind,omitempty"`
	// Code is the control plane's reason for refusing, in its own words. It is
	// set only for troubleRefused.
	Code  string    `json:"code,omitempty"`
	Text  string    `json:"text,omitempty"`
	Since time.Time `json:"since"`
}

// troubleKind is this program's own word for what went wrong. It is apart from
// Code, so that no code a server sends can pass for one.
type troubleKind string

const (
	troubleUnreachable troubleKind = ""            // no answer from the control plane
	troubleRefused     troubleKind = "refused"     // Code says why
	troubleLocal       troubleKind = "local"       // on this Mac, such as a full disk
	troubleNotCurrent  troubleKind = "not_current" // a command that looks expired, or valid too long
	troubleDuplicate   troubleKind = "duplicate"   // another runner took over, and state could not be saved
)

const (
	// defaultStatusEvery is how often at most the file is written if only times
	// change. It is less than a held sync takes, so each of those is written and
	// the last contact is not shown as older than it is.
	defaultStatusEvery = 5 * time.Second
	// freshFor is how old a contact may be and still count as being connected.
	// A held sync and the time between two writes fit in it.
	freshFor = protocol.LeaseLength
	// clockShown is the smallest clock difference worth showing. The control
	// plane's Date header counts whole seconds, and a reply takes time.
	clockShown = 30 * time.Second
	// clockRight is when a difference that was logged counts as gone.
	clockRight = 15 * time.Second
	// newWorkStops is the clock difference from which the control plane gives this
	// Mac no new tasks, although requests are accepted up to protocol.MaxClockSkew.
	// It is 10 seconds less than a command lives (3 minutes), for the time one
	// takes to arrive: with this Mac 3 minutes ahead a new command has expired, and
	// with it that far behind the command has more time left than
	// protocol.Verifier allows (6 minutes). The number is the control plane's
	// (store.ClockStopsWork) and not in the protocol, so change both together. Here
	// it is for display only.
	newWorkStops = 170 * time.Second
	// newWorkStopsAbout is newWorkStops as people read it.
	newWorkStopsAbout = 3 * time.Minute
	// clockSlack is how far in the future a contact may be and still be put
	// down to the time between two readings of the clock.
	clockSlack = 5 * time.Second
)

// statusPath is beside the log rather than the settings, so that a disconnection
// can still be told if the settings folder cannot be written to.
func statusPath(dir config.Dir) string { return dir.Path("logs", "control-plane-status.json") }

// readStatus returns nothing if the file is missing or damaged.
func readStatus(dir config.Dir) Status {
	var s Status
	if config.ReadJSON(statusPath(dir), &s) != nil {
		return Status{}
	}
	return s
}

// Starting notes that a new runner process has not reached the control plane
// yet, so that "status" does not repeat what an earlier process saw.
func Starting(dir config.Dir) {
	s := readStatus(dir)
	if s.Connected || s.Trouble != nil || s.Clock != nil {
		s.Connected, s.Trouble, s.Clock = false, nil, nil
		config.WriteJSON(statusPath(dir), s)
	}
}

// recorder keeps the status file of one enrollment.
type recorder struct {
	path  string
	every time.Duration
	log   *slog.Logger

	mu      sync.Mutex
	status  Status
	written time.Time
	failed  bool          // a write failed, which was logged
	clock   time.Duration // the clock difference that was logged
}

func newRecorder(o Options, runnerID string) *recorder {
	r := &recorder{path: statusPath(o.Dir), every: o.statusEvery, log: o.Log, status: readStatus(o.Dir)}
	if r.status.RunnerID != runnerID {
		r.status = Status{RunnerID: runnerID}
	}
	r.status.Disconnected = nil // it was not finished: the identity is still here
	return r
}

// update changes the status and writes it if people would notice, or if the
// file has become old.
func (r *recorder) update(change func(*Status)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateLocked(false, change)
}

// updateLocked is update with r.mu held. With notable, it always writes.
func (r *recorder) updateLocked(notable bool, change func(*Status)) {
	if r.status.Disconnected != nil {
		return // events may still be on their way
	}
	was := r.status
	change(&r.status)
	noticed := notable || was.Connected != r.status.Connected || was.Awaiting != r.status.Awaiting || (was.Trouble == nil) != (r.status.Trouble == nil) ||
		was.Trouble != nil && *was.Trouble != *r.status.Trouble
	// Go's own clock stands still while a Mac sleeps, so the wall clock is used.
	since := time.Now().Round(0).Sub(r.written.Round(0))
	if !noticed && since >= 0 && since < r.every {
		return
	}
	if err := r.write(); err != nil && !r.failed {
		r.failed = true
		r.log.Warn("saving what the status command shows", "error", err)
	}
}

// write saves the status, with r.mu held.
func (r *recorder) write() error {
	r.written = time.Now()
	return config.WriteJSON(r.path, r.status)
}

// replied notes a reply: how far this Mac's clock is off by it, which is logged
// when that changes, and whether the call was accepted. c is nil if not known.
// Both are written at once, or a changed clock would hold up the contact.
func (r *recorder) replied(c *Clock, accepted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	contact := func(s *Status) {
		if accepted {
			s.LastContact = time.Now()
		}
	}
	if c == nil {
		if accepted {
			r.updateLocked(false, contact)
		}
		return
	}
	ahead := time.Duration(c.Ahead) * time.Second
	changed := (ahead-r.clock).Abs() >= clockShown || r.clock != 0 && ahead.Abs() < clockRight
	if changed {
		if ahead.Abs() < clockShown {
			r.clock = 0
			r.log.Info("this Mac's clock agrees with the control plane's again")
		} else {
			r.clock = ahead
			r.log.Warn(c.problem() + "; " + setClock)
		}
	}
	r.updateLocked(changed, func(s *Status) { s.Clock = c; contact(s) })
}

// problem says how far the clock is off, rounded to the nearest minute from 2
// minutes on. The limits are named beside it, so a difference that rounds to one
// of them is said to be under or over it.
func (c *Clock) problem() string {
	side := "ahead of"
	if c.Ahead < 0 {
		side = "behind"
	}
	d, unit := c.off(), time.Second
	switch {
	case d >= 48*time.Hour:
		unit = 24 * time.Hour
	case d >= 2*time.Hour:
		unit = time.Hour
	case d >= 2*time.Minute:
		unit = time.Minute
	}
	near, about := d.Round(unit), ""
	switch {
	case d < newWorkStops && near == newWorkStopsAbout, d < near && near == protocol.MaxClockSkew:
		about = "almost "
	case d > near && near == protocol.MaxClockSkew:
		about = "more than "
	}
	return fmt.Sprintf("this Mac's clock is %s%s %s the control plane", about, span(near), side)
}

const setClock = "set the clock automatically in System Settings > General > Date & Time"

// off is how far the clock is off, in either direction. c may be nil.
func (c *Clock) off() time.Duration {
	if c == nil {
		return 0
	}
	return (time.Duration(c.Ahead) * time.Second).Abs()
}

const newWorkStopped = "new work has stopped because of the clock"

// clockWarning is for a clock that is off while requests are still accepted.
func clockWarning(c *Clock) string {
	effect := fmt.Sprintf("new work stops at about %s, and all work at %s", span(newWorkStopsAbout), span(protocol.MaxClockSkew))
	switch {
	case c.off() >= protocol.MaxClockSkew: // still accepted, by a second or so
		effect = newWorkStopped + ", and all work is about to stop"
	case c.off() >= newWorkStops:
		effect = fmt.Sprintf("%s, and all work stops at %s", newWorkStopped, span(protocol.MaxClockSkew))
	}
	return fmt.Sprintf("%s; %s; %s", c.problem(), effect, setClock)
}

// notCurrentBecause explains commands that look out of date. c may be nil.
func notCurrentBecause(c *Clock) string {
	if c.off() < clockShown {
		return "this Mac's clock may be wrong; " + setClock
	}
	return fmt.Sprintf("%s; %s; %s", c.problem(), newWorkStopped, setClock)
}

// clockRefusal explains a request refused for the clock. c may be nil.
func clockRefusal(c *Clock) string {
	if c == nil {
		return "this Mac's clock is wrong; " + setClock
	}
	if c.off() <= protocol.MaxClockSkew { // measured before the clock was changed, or only to the second
		return fmt.Sprintf("this Mac's clock is wrong by more than %s; %s", span(protocol.MaxClockSkew), setClock)
	}
	return fmt.Sprintf("%s, and at most %s are allowed; %s", c.problem(), span(protocol.MaxClockSkew), setClock)
}

// clockAhead is how far this Mac's clock is ahead of a reply's Date header. The
// reply is dated when it is sent, which for a held call is long after the
// request, so it is compared with the time it was received.
//
// wall and awake are how long the call took by the wall clock and by Go's own.
// If they differ, the Mac slept or its clock was set, and the reply may have
// been waiting for a while: it says nothing then.
func clockAhead(date string, received time.Time, wall, awake time.Duration) (time.Duration, bool) {
	sent, err := http.ParseTime(date)
	if err != nil || (wall-awake).Abs() > 2*time.Second {
		return 0, false
	}
	return received.Round(0).Sub(sent).Truncate(time.Second), true
}

// connected notes that a sync was completed, and whether this Mac still has to be
// approved. It reports whether that has just happened.
func (r *recorder) connected(awaiting bool) (approved bool) {
	r.update(func(s *Status) {
		approved = s.Awaiting && !awaiting
		s.Connected, s.Trouble, s.Awaiting = true, nil, awaiting
	})
	return approved
}

// trouble notes that a sync failed. The time stays that of the first failure of
// its kind.
func (r *recorder) trouble(kind troubleKind, code, text string) {
	r.update(func(s *Status) {
		since := time.Now()
		if s.Trouble != nil && s.Trouble.Kind == kind && s.Trouble.Code == code {
			since = s.Trouble.Since
		}
		s.Connected, s.Trouble = false, &Trouble{Kind: kind, Code: code, Text: oneLine(text, 200), Since: since}
	})
}

// disconnected notes that the control plane ended the enrollment. Nothing else
// will say so once the identity is gone, so the caller must deal with an error.
// It can be called again after one, and keeps the first time.
func (r *recorder) disconnected(url string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.status; s.Disconnected == nil {
		r.status = Status{RunnerID: s.RunnerID, LastContact: s.LastContact, Awaiting: s.Awaiting, Disconnected: &Disconnected{URL: url, At: time.Now()}}
	}
	return r.write()
}

// reason says in a few words why the control plane could not be reached.
func reason(err error) string {
	var (
		dns     *net.DNSError
		timeout net.Error
		syntax  *json.SyntaxError
		status  *statusError
		address *url.Error
	)
	switch {
	case errors.As(err, &status) && status.refused == nil:
		return fmt.Sprintf("something else answered at its address: %d %s", status.status, status.text)
	case errors.As(err, &syntax):
		return "something else answered at its address"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "no answer in time"
	case errors.As(err, &dns):
		return "its address was not found"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETDOWN):
		return "no network connection"
	case errors.Is(err, io.EOF), errors.Is(err, syscall.ECONNRESET):
		return "the connection was cut off"
	case errors.As(err, &address):
		err = address.Err // without the address, which status shows already
	}
	return err.Error()
}

// Runner is what Describe has to know about the runner on this Mac.
type Runner struct {
	Running  bool // one is up now
	Outdated bool // it is of another version than this program
	Paused   bool // tasks from the control plane are paused now
}

// Describe says, for people, how the link to the control plane is doing, a line
// each.
func Describe(dir config.Dir, id *Identity, r Runner, now time.Time) []string {
	lines := DescribeLink(dir, id, r, now)
	if fingerprint := AwaitingApproval(dir, id); fingerprint != "" {
		lines = append(lines, "waiting for approval: read this Mac's key fingerprint to the operator, in person or on a call: "+fingerprint)
	}
	return lines
}

// DescribeLink is Describe without what it says about an approval.
func DescribeLink(dir config.Dir, id *Identity, r Runner, now time.Time) []string {
	return describe(dir, readStatus(dir), id, r, now)
}

// AwaitingApproval returns the fingerprint of this Mac's key while the Mac waits to be
// approved with it, and otherwise nothing.
func AwaitingApproval(dir config.Dir, id *Identity) string {
	s := readStatus(dir)
	if id == nil || s.RunnerID != id.RunnerID || !s.Awaiting || s.Disconnected != nil || id.Copied() {
		return ""
	}
	fingerprint, err := Fingerprint(dir)
	if err != nil {
		return ""
	}
	return fingerprint
}

func describe(dir config.Dir, s Status, id *Identity, r Runner, now time.Time) []string {
	running := r.Running
	if id == nil {
		if s.Disconnected == nil {
			return nil
		}
		return []string{disconnectedLine(s)}
	}
	if p := Problem(dir, id); p != "" {
		return []string{"not connected: " + p}
	}
	if s.RunnerID != id.RunnerID {
		s = Status{}
	}
	if s.Disconnected != nil {
		return []string{fmt.Sprintf("%s. Its old settings are still there and must go before you enroll: if this message stays, "+
			"make sure that you can write to %s, then run factory runner unenroll", disconnectedLine(s), dir.Path("config"))}
	}
	if running && r.Outdated && s.RunnerID == "" { // it may be from before there was a status file
		return []string{"not known: restart the runner"}
	}
	age := now.Sub(s.LastContact)
	future := age < -clockSlack // the clock was set back since
	last := "last contact " + span(age) + " ago"
	switch {
	case s.LastContact.IsZero():
		last = "no contact yet"
	case future:
		last = "last contact unknown, because this Mac's clock was changed"
	}
	clock := s.Clock // only as good as it is recent
	if clock != nil && (now.Sub(clock.At) > freshFor || clock.At.Sub(now) > clockSlack) {
		clock = nil
	}
	const soon = "This can take up to 30 seconds"
	pause, goOn := "Its tasks pause after 90 seconds without contact", " and go on when it is back"
	if r.Paused {
		pause, goOn = "Its tasks are paused now", " and go on by themselves when it is back"
	}
	pauses := pause + goOn
	notCurrent := s.Trouble != nil && s.Trouble.Kind == troubleNotCurrent
	// While the clock is the trouble, times it gave earlier cannot be compared with
	// what it says now, so none is shown.
	wrongClock := notCurrent || s.Trouble != nil && s.Trouble.Kind == troubleRefused && s.Trouble.Code == string(protocol.CodeClockSkew)
	switch {
	case !running && wrongClock:
		return []string{"not checked, because the runner is not running: run factory runner start"}
	case !running:
		return []string{"not checked, because the runner is not running (" + last + "): run factory runner start"}
	case s.Trouble != nil && !notCurrent:
		text, since := oneLine(s.Trouble.Text, 200), clockTime(s.Trouble.Since, now)
		switch s.Trouble.Kind {
		case troubleUnreachable:
			return []string{fmt.Sprintf("cannot reach it since %s: %s (%s). %s. The runner keeps trying; if this lasts, "+
				"check this Mac's network, or ask its operator whether it is running", since, text, last, pauses)}
		case troubleLocal:
			return []string{fmt.Sprintf("not working since %s, because of a problem on this Mac: %s. If this lasts, look in factory runner logs", since, text)}
		case troubleDuplicate:
			return []string{"not connected: " + DuplicateProblem}
		}
		tasks := pauses
		switch protocol.ErrorCode(s.Trouble.Code) {
		case protocol.CodeUnknownRunner, protocol.CodeBadSignature: // only a new enrollment helps
			tasks = pause + ", and unenrolling stops them"
		}
		if wrongClock {
			return []string{fmt.Sprintf("refused: %s. %s", refusedBecause(s.Trouble, clock), tasks)}
		}
		return []string{fmt.Sprintf("refused since %s: %s (%s). %s", since, refusedBecause(s.Trouble, clock), last, tasks)}
	case s.LastContact.IsZero():
		return []string{"connecting: no contact yet. " + soon}
	case future:
		return []string{"connecting: " + last + ". " + soon}
	case !s.Connected && !notCurrent:
		return []string{"connecting (" + last + "). " + soon}
	case age > freshFor:
		// A call that gets no answer in time is recorded as trouble. Without any,
		// either the clock went forward since, by itself or because the Mac slept,
		// or the runner is stuck or cannot save. This cannot be told apart here.
		return []string{fmt.Sprintf("no contact is recorded for %s by this Mac's clock. If its clock was just changed or it just slept, "+
			"that means nothing: run factory runner status again in 30 seconds. If this lasts, look in factory runner logs", span(age))}
	case notCurrent: // its calls are accepted, and the last one is recent
		return []string{"connected, but its commands look out of date, so this Mac does not take them: " + notCurrentBecause(clock)}
	}
	lines := []string{"connected (" + last + ")"}
	if clock.off() >= clockShown {
		lines = append(lines, clockWarning(clock))
	}
	return lines
}

// disconnectedLine says that the control plane ended the enrollment.
func disconnectedLine(s Status) string {
	// "Revoked" covers both: the control plane does not say which it was.
	url := oneLine(s.Disconnected.URL, 200)
	if s.Awaiting {
		return fmt.Sprintf("this Mac was not approved: %s refused it on %s, because an operator rejected it, nobody approved it within a day, "+
			"or you enrolled again. To try again, get a new code and run the factory runner enroll command that comes with it. "+
			"To clear this message, run factory runner unenroll", url, s.Disconnected.At.Local().Format("2 Jan at 15:04"))
	}
	return fmt.Sprintf("%s disconnected this Mac on %s and stopped its tasks: %s was revoked, by the operator or because "+
		"you enrolled another Mac. To connect again, get a new code and run the factory runner enroll command that comes with it. "+
		"To clear this message, run factory runner unenroll",
		url, s.Disconnected.At.Local().Format("2 Jan at 15:04"), oneLine(s.RunnerID, 64))
}

// refusedBecause explains a refusal and how to end it. The control plane's own
// words are used only for a code this version does not know.
func refusedBecause(t *Trouble, clock *Clock) string {
	const again = "Run factory runner unenroll, then enroll with a new code"
	switch protocol.ErrorCode(t.Code) {
	case protocol.CodeClockSkew:
		return clockRefusal(clock)
	case protocol.CodeUnknownRunner:
		return "it does not know this Mac. " + again
	case protocol.CodeBadSignature:
		return "it does not accept this Mac's key. " + again
	case protocol.CodeRateLimited:
		return "this Mac asked too often. The runner tries again by itself"
	case protocol.CodeRepeatedRequest:
		return "it has had the same request before. The runner tries again by itself"
	case protocol.CodeInternal:
		return "it has a fault of its own. The runner tries again by itself; if this lasts, tell its operator"
	case protocol.CodeBadRequest, protocol.CodeTooLarge:
		return "it does not understand this runner. Update the runner, or ask its operator"
	}
	return fmt.Sprintf("%s (%s). Ask its operator", oneLine(t.Text, 200), oneLine(t.Code, 40))
}

// span is a length of time in words, rounded down.
func span(d time.Duration) string {
	d = max(d, 0)
	n, unit := int(d/time.Second), "second"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d/(24*time.Hour)), "day"
	case d >= 2*time.Hour:
		n, unit = int(d/time.Hour), "hour"
	case d >= 2*time.Minute:
		n, unit = int(d/time.Minute), "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// clockTime is a time of day, with the date unless it is today.
func clockTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("2 Jan 15:04")
}
