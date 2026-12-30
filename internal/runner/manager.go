package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/redact"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Options configure a Manager.
type Options struct {
	Dir      config.Dir
	Provider sandbox.Provider
	Log      *slog.Logger
	// Memory reports total and available MiB.
	Memory func() (uint64, uint64, error)
	CPUs   int // cores the Mac has
	// FreeDisk reports the free space for task disks, in MiB.
	FreeDisk     func() (uint64, error)
	QuestionHold time.Duration
	ExitGrace    time.Duration
	RunLength    time.Duration
	// Asked, if set, is called when a task starts waiting for its owner. It
	// takes no arguments on purpose: the question comes from the guest and
	// must not reach a script or a shell. It must not block.
	Asked func()
	// Approved, if set, is called when the control plane has approved a
	// repository that was not approved before. Like Asked, it takes no arguments
	// and must not block.
	Approved func()
}

// Manager owns the tasks on this machine.
type Manager struct {
	Options

	mu          sync.Mutex
	tasks       map[string]*Task
	active      map[string]*run
	paused      time.Time // Claude usage limit
	leaseEnd    time.Time // the control plane's tasks may run until then
	draining    bool      // by the owner: no task starts
	remoteDrain bool      // by the control plane: none of its own starts
	ctx         context.Context
	wg          sync.WaitGroup
	githubToken map[string]string // per task, from the control plane
	lowDisk     map[string]bool   // tasks told that they wait for disk space
}

// run is the live side of a task that holds a slot.
type run struct {
	cancel   context.CancelFunc
	interupt chan struct{}
	once     sync.Once
	stopped  bool          // by its owner: nothing more to do
	paused   bool          // the lease ran out: the input goes round again
	wake     chan struct{} // an answer or follow-up arrived
}

// interrupt ends the turn under way, or booting.
func (r *run) interrupt() { r.once.Do(func() { close(r.interupt) }) }

// New loads saved tasks. Tasks that were running when the runner last exited
// go back to the queue and resume from their saved conversation.
func New(ctx context.Context, o Options) (*Manager, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Memory == nil {
		o.Memory = config.Memory
	}
	if o.CPUs == 0 {
		o.CPUs = runtime.NumCPU()
	}
	if o.FreeDisk == nil {
		o.FreeDisk = o.Dir.FreeDiskMiB
	}
	if o.QuestionHold == 0 {
		o.QuestionHold = config.QuestionHold
	}
	if o.ExitGrace == 0 {
		o.ExitGrace = config.ExitGrace
	}
	if o.RunLength == 0 {
		o.RunLength = config.DefaultRunLength
	}
	o.RunLength = min(o.RunLength, config.MaxRunLength)
	m := &Manager{Options: o, ctx: ctx, tasks: map[string]*Task{}, active: map[string]*run{}, githubToken: map[string]string{}, lowDisk: map[string]bool{}}
	entries, err := os.ReadDir(o.Dir.Path("tasks"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		var t Task
		if err := config.ReadJSON(o.Dir.Path("tasks", e.Name()), &t); err != nil || !protocol.ValidTaskID(t.ID) {
			o.Log.Warn("skipping task file", "file", e.Name(), "error", err)
			continue
		}
		cutShort := t.State == Running || t.Current != nil
		if t.State == Running {
			t.State = Queued
		}
		// The runner died during a turn, so its input goes round again.
		if t.Current != nil {
			t.Current.Killed = t.Current.Begun
			t.Pending = append([]Input{*t.Current}, t.Pending...)
			t.Current = nil
		}
		// The log is written before the task is saved, so it may be ahead.
		// An event number must not be used twice.
		t.Events = max(t.Events, m.lastEvent(t.ID))
		m.tasks[t.ID] = &t
		if cutShort {
			m.emitLocked(&t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnRunnerStopped,
				Text: "the runner on the Mac stopped in the middle of this task. It runs again, and the task goes on"})
			m.saveLocked(&t)
		}
	}
	if err := o.Provider.Cleanup(ctx, vmPrefix); err != nil {
		o.Log.Warn("could not remove old microVMs", "error", err)
	}
	return m, nil
}

// Handle applies one command from this Mac. The caller has already
// authenticated it.
func (m *Manager) Handle(c *protocol.Command) error { return m.handle(c, false) }

// HandleRemote applies one command from the control plane, which the caller has
// verified. It cannot touch a task that was started on this Mac.
func (m *Manager) HandleRemote(c *protocol.Command) error { return m.handle(c, true) }

func (m *Manager) handle(c *protocol.Command, remote bool) error {
	if err := c.Validate(); err != nil {
		return &protocol.CommandError{Code: protocol.AckRefusedCommand, Err: err}
	}
	if c.Type == protocol.ApproveRepo {
		return m.approve(c, remote)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.scheduleLocked()

	t := m.tasks[c.TaskID]
	if t != nil {
		if remote && !t.Remote {
			return protocol.Refuse(protocol.AckNotYours, "task %q was started on the Mac itself, not by the control plane", t.ID)
		}
		if remote && t.RunnerID != c.RunnerID {
			return protocol.Refuse(protocol.AckNotYours, "task %q belongs to an earlier enrollment of the Mac", t.ID)
		}
		if c.ID != "" && slices.Contains(t.Applied, c.ID) {
			return nil
		}
		if remote && c.Lease != "" {
			t.Lease, t.Claim = c.Lease, c.Attempt
		}
	}
	if t == nil {
		return m.applyLocked(c, remote) // startLocked records the ID itself
	}
	// Recorded first, so that the save which persists the command's effect
	// also says it was applied.
	before := t.Applied
	t.record(c.ID)
	if err := m.applyLocked(c, remote); err != nil {
		t.Applied = before
		return err
	}
	return m.saveLocked(t)
}

// approve adds a repository to the ones this Mac may work on, for the control
// plane only: whoever is at this Mac has "repo add". It touches no task, so the
// one it names need not be here, and it is harmless to repeat.
func (m *Manager) approve(c *protocol.Command, remote bool) error {
	if !remote {
		return protocol.Refuse(protocol.AckRefusedCommand, "only the control plane approves a repository this way: use factory runner repo add %s", c.Repo)
	}
	added, err := m.Dir.ApproveRepo(c.Repo)
	if err != nil || !added {
		return err
	}
	m.Log.Info("the control plane approved a repository", "repo", c.Repo, "task", c.TaskID)
	if m.Approved != nil {
		m.Approved()
	}
	return nil
}

// record remembers a command ID, so the command is not applied again.
func (t *Task) record(id string) {
	if id == "" {
		return
	}
	// Clipped, so that the caller's copy of the old list stays as it was.
	t.Applied = append(slices.Clip(t.Applied), id)
	if n := len(t.Applied); n > keptCommands {
		t.Applied = t.Applied[n-keptCommands:]
	}
}

// keptCommands is how many command IDs a task remembers.
const keptCommands = 20

func (m *Manager) applyLocked(c *protocol.Command, remote bool) error {
	if c.Type == protocol.Drain {
		if remote {
			m.remoteDrain = true
		} else {
			m.draining = true
		}
		return nil
	}
	t := m.tasks[c.TaskID]
	if c.Type == protocol.Start {
		return m.startLocked(c, t, remote)
	}
	if t == nil {
		return protocol.Refuse(protocol.AckNoTask, "no task %q", c.TaskID)
	}
	r := m.active[t.ID]
	switch c.Type {
	case protocol.Message:
		// On this Mac a reply while a question is open counts as the answer.
		// The control plane answers with an answer command only: its message
		// may have been sent before the question was seen.
		if q := t.Question; q != nil && !remote {
			answers := map[string][]string{}
			for _, x := range q.Questions {
				answers[x.ID] = []string{c.Prompt}
			}
			return m.answerLocked(t, q.ID, answers)
		}
		t.Pending = append(t.Pending, Input{Text: c.Prompt, Context: c.Context})
		m.didLocked(t, protocol.Event{Type: protocol.EventMessage, Text: c.Prompt})
		if r == nil && t.State != Queued && t.Question == nil {
			t.Attempts = 0
			m.queueLocked(t)
		}
		wake(r)
	case protocol.Answer:
		return m.answerLocked(t, c.QuestionID, c.Answers)
	case protocol.Stop:
		t.State, t.Pending, t.Current, t.Question = Stopped, nil, nil, nil
		t.First = false
		delete(m.lowDisk, t.ID)
		m.emitLocked(t, protocol.Event{Type: protocol.EventStopped, Text: c.Reason})
		if r != nil {
			r.stopped = true
			r.interrupt()
			wake(r)
		}
	case protocol.DeleteTask:
		if r != nil {
			return errors.New("stop the task before deleting it")
		}
		if err := m.Provider.RemoveVolume(m.ctx, volumeName(t.ID)); err != nil {
			return err
		}
		delete(m.tasks, t.ID)
		delete(m.githubToken, t.ID)
		err := os.Remove(m.Dir.Path("tasks", t.ID+".json"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	case protocol.RefreshToken:
		// Applies to the next microVM; swapping it in a live one is not built yet.
		m.githubToken[t.ID] = c.GitHubToken
		return nil
	default:
		return fmt.Errorf("%s is not supported yet", c.Type)
	}
	return m.saveLocked(t)
}

// startLocked creates and queues a task after checking it against this Mac's
// own rules. The caller holds m.mu.
func (m *Manager) startLocked(c *protocol.Command, existing *Task, remote bool) error {
	cfg, err := m.Dir.Load()
	if err != nil {
		return err
	}
	switch {
	case existing != nil:
		return protocol.Refuse(protocol.AckTaskExists, "task %q already exists", c.TaskID)
	case m.draining, remote && m.remoteDrain:
		return protocol.Refuse(protocol.AckDraining, "runner is draining")
	case c.Repo != "" && !cfg.RepoApproved(c.Repo):
		return protocol.Refuse(protocol.AckRepoNotApproved, "repo %s is not approved on the Mac: run factory runner repo add %s on it, then start the task again", c.Repo, c.Repo)
	}
	if _, err := sandbox.NetworkFor(c.Profile); err != nil || c.Profile == "login" {
		return protocol.Refuse(protocol.AckBadProfile, "network profile %q is not allowed for tasks", c.Profile)
	}
	queued := 0
	for _, t := range m.tasks {
		if t.State == Queued {
			queued++
		}
	}
	if queued >= config.MaxQueued {
		return protocol.Refuse(protocol.AckQueueFull, "queue is full")
	}
	t := &Task{ID: c.TaskID, Repo: c.Repo, Branch: c.Branch, Profile: c.Profile, Created: time.Now(), First: true,
		Pending: []Input{{Text: c.Prompt, Context: c.Context}}}
	t.record(c.ID)
	// An earlier task with this ID may have left a log. Number on from it and
	// send none of it.
	t.Events = m.lastEvent(t.ID)
	t.Sent = t.Events
	if remote {
		t.Remote, t.RunnerID, t.Lease, t.Claim = true, c.RunnerID, c.Lease, c.Attempt
	}
	if c.GitHubToken != "" {
		m.githubToken[t.ID] = c.GitHubToken
	}
	m.tasks[t.ID] = t
	m.queueLocked(t)
	m.didLocked(t, protocol.Event{Type: protocol.EventCreated, Text: c.Prompt})
	m.emitLocked(t, protocol.Event{Type: protocol.EventQueued, Text: "waits for a place on the Mac"})
	return m.saveLocked(t)
}

// answerLocked accepts one complete round of answers, by question ID, once. The caller holds m.mu.
func (m *Manager) answerLocked(t *Task, id string, answers map[string][]string) error {
	q := t.Question
	if q == nil || q.ID != id {
		return protocol.Refuse(protocol.AckQuestionClosed, "that question is not open (already answered?)")
	}
	if len(answers) > len(q.Questions) {
		return protocol.Refuse(protocol.AckBadAnswer, "%d answers to %d questions", len(answers), len(q.Questions))
	}
	// An option may come back as it was sent in the event, which is shortened
	// if the round is large.
	sent := shorten(q.Questions)
	full := map[string][]string{}
	for i, x := range q.Questions {
		given := answers[x.ID]
		if len(given) == 0 {
			return protocol.Refuse(protocol.AckBadAnswer, "missing an answer to question %s", x.ID)
		}
		if len(given) > 1 && !x.MultiSelect {
			return protocol.Refuse(protocol.AckBadAnswer, "question %s takes one answer, not %d", x.ID, len(given))
		}
		for _, a := range given {
			if a == "" {
				return protocol.Refuse(protocol.AckBadAnswer, "an answer to question %s is empty", x.ID)
			}
			if redact.New().String(a) != a {
				return protocol.Refuse(protocol.AckSecretInAnswer, "the answer looks like a password or key; do not share secrets this way")
			}
			if j := slices.IndexFunc(sent[i].Options, func(o protocol.Option) bool { return o.Label == a }); j >= 0 {
				a = x.Options[j].Label
			}
			full[x.ID] = append(full[x.ID], a)
		}
	}
	t.Question = nil
	m.didLocked(t, protocol.Event{Type: protocol.EventAnswered, QuestionID: id, Text: protocol.AnswerText(q.Questions, full)})
	t.Pending = append([]Input{{QuestionID: id, Answers: claude.Answers(q.Questions, full)}}, t.Pending...)
	if r := m.active[t.ID]; r != nil {
		wake(r)
	} else {
		m.queueLocked(t)
	}
	return m.saveLocked(t)
}

// didLocked logs what a person did with a task of this Mac. For its own tasks the
// control plane does that. The caller holds m.mu.
func (m *Manager) didLocked(t *Task, e protocol.Event) {
	if !t.Remote {
		m.emitLocked(t, e)
	}
}

func wake(r *run) {
	if r == nil {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) queueLocked(t *Task) {
	t.State, t.Queued = Queued, time.Now()
}

// Tick pauses tasks whose lease has run out and starts queued work; call it
// periodically so that leases, memory and usage-limit pauses are rechecked.
func (m *Manager) Tick() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pauseLocked()
	m.showPausedLocked()
	m.scheduleLocked()
}

// scheduleLocked starts queued tasks while there are free slots and memory.
// The caller holds m.mu.
func (m *Manager) scheduleLocked() {
	if m.ctx.Err() != nil || m.draining || time.Now().Before(m.paused) {
		return
	}
	cfg, err := m.Dir.Load()
	if err != nil {
		m.Log.Error("config", "error", err)
		return
	}
	var queue []*Task
	for _, t := range m.tasks {
		// A task whose last run has not finished cleaning up is left alone.
		if t.State == Queued && m.active[t.ID] == nil && !m.pausedLocked(t) && !(t.Remote && m.remoteDrain) {
			queue = append(queue, t)
		}
	}
	if len(queue) == 0 {
		return
	}
	sort.Slice(queue, func(i, j int) bool {
		a, b := queue[i], queue[j]
		if a.priority() != b.priority() {
			return a.priority() < b.priority()
		}
		return a.Queued.Before(b.Queued)
	})
	total, free, err := m.Memory()
	if err != nil {
		m.Log.Error("memory check", "error", err)
		return
	}
	disk, err := m.FreeDisk()
	if err != nil {
		m.Log.Error("disk check", "error", err)
		return
	}
	if disk < config.DiskReserveMiB {
		m.holdForDiskLocked(queue)
		return
	}
	slots := cfg.Slots(total, m.CPUs)
	for _, t := range queue {
		// One task may always run; more need a full task's worth of free memory.
		if len(m.active) >= slots || (len(m.active) > 0 && free < config.TaskMemoryMiB) {
			return
		}
		delete(m.lowDisk, t.ID) // a later wait is told about again
		ctx, cancel := context.WithCancel(m.ctx)
		r := &run{cancel: cancel, interupt: make(chan struct{}), wake: make(chan struct{}, 1)}
		m.active[t.ID] = r
		t.State = Running
		m.wg.Add(1)
		go m.execute(ctx, t.ID, r)
		free -= min(free, config.TaskMemoryMiB)
	}
}

// holdForDiskLocked tells each held task, once, why it does not start. The
// caller holds m.mu.
func (m *Manager) holdForDiskLocked(queue []*Task) {
	for _, t := range queue {
		if m.lowDisk[t.ID] {
			continue
		}
		m.lowDisk[t.ID] = true
		m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnLowDisk,
			Text: fmt.Sprintf("waiting: the Mac has less than %d GB of free disk. The task starts once space is freed. \"factory runner task delete <id>\" removes a finished task's disk", config.DiskReserveMiB/1024)})
		m.saveLocked(t)
	}
}

// Tasks returns a copy of every task, newest first.
func (m *Manager) Tasks() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Task
	for _, t := range m.tasks {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Wait blocks until every running task has shut its microVM down.
func (m *Manager) Wait() { m.wg.Wait() }
