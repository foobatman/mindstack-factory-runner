package runner

// What the link to the control plane needs from the manager. Events wait in
// each task's event log until the control plane has saved them, so nothing is
// lost while the Mac is offline or the runner restarts.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// maxBatchBytes keeps a batch of events well under protocol.MaxBodyBytes.
const maxBatchBytes = 1 << 20

// Report says how many more tasks this Mac can take, its limit, and which of
// the control plane's tasks it still holds.
func (m *Manager) Report() (free, limit int, live []protocol.LiveTask) {
	m.mu.Lock()
	defer m.mu.Unlock()
	queued := 0
	for _, t := range m.tasks {
		if t.State == Queued && m.active[t.ID] == nil {
			queued++
		}
		if t.Remote && (m.active[t.ID] != nil || t.State == Queued || t.Sent < t.Events) {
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
	limit = cfg.Slots(total)
	if m.draining || time.Now().Before(m.paused) {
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

// Unsent returns the next events the control plane has not saved, for one task
// at a time. It returns no events when there is nothing to send.
func (m *Manager) Unsent(skip map[string]bool) (string, []protocol.Event, error) {
	m.mu.Lock()
	var id string
	var sent, last int
	for _, t := range m.tasks {
		if t.Remote && t.Sent < t.Events && !skip[t.ID] && (id == "" || t.ID < id) {
			id, sent, last = t.ID, t.Sent, t.Events
		}
	}
	m.mu.Unlock()
	if id == "" {
		return "", nil, nil
	}
	f, err := os.Open(m.Dir.Path("traces", id, "events.jsonl"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return id, nil, err
	}
	var events []protocol.Event
	if err == nil {
		defer f.Close()
		size := 0
		d := json.NewDecoder(f)
		for len(events) < protocol.MaxEventsBatch {
			var e protocol.Event
			if d.Decode(&e) != nil {
				break
			}
			if e.N <= sent {
				continue
			}
			b, err := json.Marshal(e)
			if err != nil {
				return id, nil, err
			}
			if len(b) > protocol.MaxEventBytes {
				e = protocol.Event{N: e.N, Time: e.Time, TaskID: e.TaskID, Attempt: e.Attempt, Type: protocol.EventWarning,
					Text: fmt.Sprintf("a %s event was too large to send; it is in the trace folder on the Mac", e.Type)}
				b, _ = json.Marshal(e)
			}
			if size += len(b); size > maxBatchBytes && len(events) > 0 {
				break
			}
			events = append(events, e)
		}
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

// StopRemote stops every task the control plane sent. It is what a runner does
// when the control plane has revoked it.
func (m *Manager) StopRemote(reason string) {
	m.mu.Lock()
	var ids []string
	for _, t := range m.tasks {
		if t.Remote && (t.State == Queued || t.State == Running || t.State == Waiting) {
			ids = append(ids, t.ID)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		if err := m.HandleRemote(&protocol.Command{Type: protocol.Stop, TaskID: id, Reason: reason}); err != nil {
			m.Log.Warn("stopping task", "task", id, "error", err)
		}
	}
}
