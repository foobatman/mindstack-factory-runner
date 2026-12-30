package runner

// What the link to the control plane needs from the manager. Events wait in
// each task's event log until the control plane has saved them, so nothing is
// lost while the Mac is offline or the runner restarts.

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// maxBatchBytes keeps a batch of events well under protocol.MaxBodyBytes.
const maxBatchBytes = 1 << 20

// Repos lists the repositories that this Mac may work on, for its owner to choose from.
func (m *Manager) Repos() (repos []string) {
	cfg, err := m.Dir.Load()
	if err != nil {
		m.Log.Error("config", "error", err)
		return nil
	}
	repos = []string{}            // none, and not unknown
	for _, r := range cfg.Repos { // a person can edit the file
		if protocol.ValidRepo(r) && len(repos) < protocol.MaxRepos {
			repos = append(repos, r)
		}
	}
	return repos
}

// Report says how many more tasks this Mac can take, its limit, and which tasks
// of the enrollment runnerID it still holds.
func (m *Manager) Report(runnerID string) (free, limit int, live []protocol.LiveTask) {
	m.mu.Lock()
	defer m.mu.Unlock()
	queued := 0
	for _, t := range m.tasks {
		if t.State == Queued && m.active[t.ID] == nil {
			queued++
		}
		if t.Remote && t.RunnerID == runnerID && (m.active[t.ID] != nil || t.State == Queued || t.Sent < t.Events) {
			live = append(live, protocol.LiveTask{TaskID: t.ID, Attempt: t.Claim, Lease: t.Lease})
		}
	}
	sort.Slice(live, func(i, j int) bool { return live[i].TaskID < live[j].TaskID })

	cfg, err := m.Dir.Load()
	if err != nil {
		m.Log.Error("config", "error", err)
		return 0, 0, live
	}
	total, available, err := m.Memory()
	if err != nil {
		m.Log.Error("memory check", "error", err)
		return 0, 0, live
	}
	limit = cfg.Slots(total, m.CPUs)
	disk, err := m.FreeDisk()
	if err != nil {
		m.Log.Error("disk check", "error", err)
	}
	if err != nil || disk < config.DiskReserveMiB || m.draining || m.remoteDrain || time.Now().Before(m.paused) {
		return 0, limit, live
	}
	free = limit - len(m.active) - queued
	// The same rule as scheduleLocked: one task may always run.
	room := int(available / config.TaskMemoryMiB)
	if len(m.active)+queued == 0 {
		room = max(room, 1)
	} else {
		room -= queued
	}
	return max(0, min(free, room)), limit, live
}

// Renew records a completed sync that was sent at the given time: the control
// plane's tasks may run until length after it.
//
// The clock must be the monotonic one that time.Now carries: it stands still
// while the Mac sleeps, so waking up does not pause everything.
func (m *Manager) Renew(sent time.Time, length time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaseEnd = sent.Add(length)
	m.showPausedLocked()
	m.scheduleLocked()
}

// pausedLocked reports whether a task must wait because the control plane that
// sent it has not been heard from: it may have given the task to someone else.
// The caller holds m.mu.
func (m *Manager) pausedLocked(t *Task) bool { return t.Remote && !time.Now().Before(m.leaseEnd) }

// pauseLocked interrupts the turns of tasks whose lease has run out. Their input
// goes back to the queue: see finishTurn. A task that is waiting for its owner
// does nothing, so it is left alone. The caller holds m.mu.
func (m *Manager) pauseLocked() {
	for id, r := range m.active {
		t := m.tasks[id]
		if t == nil || t.State != Running || r.stopped || r.paused || !m.pausedLocked(t) {
			continue
		}
		r.paused = true
		r.interrupt()
		m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnLostContact,
			Text: "paused: the Mac lost touch with the control plane. The task goes on once they are connected again"})
		m.saveLocked(t)
	}
}

// showPausedLocked saves the queued tasks for which a pause has begun or ended:
// "status" and "task list" read it from the task files. The caller holds m.mu.
func (m *Manager) showPausedLocked() {
	for _, t := range m.tasks {
		if t.State == Queued && t.Paused != m.pausedLocked(t) {
			m.saveLocked(t)
		}
	}
}

// Unsent returns the next events the control plane of the enrollment runnerID
// has not saved, for one task at a time. It returns no events when there is
// nothing to send.
func (m *Manager) Unsent(runnerID string, skip map[string]bool) (string, []protocol.Event, error) {
	m.mu.Lock()
	var id string
	var sent, last int
	for _, t := range m.tasks {
		if t.Remote && t.RunnerID == runnerID && t.Sent < t.Events && !skip[t.ID] && (id == "" || t.ID < id) {
			id, sent, last = t.ID, t.Sent, t.Events
		}
	}
	m.mu.Unlock()
	if id == "" {
		return "", nil, nil
	}
	var events []protocol.Event
	var encodeErr error
	size := 0
	err := ReadEvents(m.Dir, id, func(e protocol.Event) bool {
		if e.N <= sent {
			return true
		}
		b, err := json.Marshal(e)
		if err != nil {
			encodeErr = err
			return false
		}
		if len(b) > protocol.MaxEventBytes {
			e = protocol.Event{V: e.V, N: e.N, Source: e.Source, Time: e.Time, TaskID: e.TaskID, Attempt: e.Attempt, Turn: e.Turn,
				Type: protocol.EventWarning, Code: protocol.WarnTooLarge,
				Text: fmt.Sprintf("a %s event was too large to send; it is in the trace folder on the Mac", e.Type)}
			b, _ = json.Marshal(e)
		}
		if size += len(b); size > maxBatchBytes && len(events) > 0 {
			return false
		}
		events = append(events, e)
		return len(events) < protocol.MaxEventsBatch
	})
	if err := errors.Join(err, encodeErr); err != nil {
		return id, nil, err
	}
	if len(events) == 0 {
		// The log lost what the count promised. Give up on it, or the task
		// would be reported as live for ever.
		m.Delivered(id, last)
	}
	return id, events, nil
}

// Delivered records that the control plane is done with events up to n.
func (m *Manager) Delivered(id string, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.tasks[id]; t != nil && n > t.Sent {
		t.Sent = min(n, t.Events)
		m.saveLocked(t)
	}
}

// StopRemote stops every task the enrollment runnerID sent. It is what a runner
// does when the control plane has revoked it.
func (m *Manager) StopRemote(runnerID, reason string) {
	m.stopRemote(reason, func(t *Task) bool { return t.RunnerID == runnerID })
}

// StopOthers stops the tasks of every enrollment but runnerID, which is empty if
// this Mac is not enrolled. Nobody can follow or answer them any more.
func (m *Manager) StopOthers(runnerID, reason string) {
	m.stopRemote(reason, func(t *Task) bool { return t.RunnerID != runnerID })
}

func (m *Manager) stopRemote(reason string, match func(*Task) bool) {
	m.mu.Lock()
	var stop []*protocol.Command
	for _, t := range m.tasks {
		if t.Remote && match(t) && (t.State == Queued || t.State == Running || t.State == Waiting) {
			stop = append(stop, &protocol.Command{Type: protocol.Stop, TaskID: t.ID, RunnerID: t.RunnerID, Reason: reason})
		}
	}
	m.mu.Unlock()
	for _, c := range stop {
		if err := m.HandleRemote(c); err != nil {
			m.Log.Warn("stopping task", "task", c.TaskID, "error", err)
		}
	}
}
