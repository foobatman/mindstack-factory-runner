package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/redact"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

const (
	vmPrefix = "mf-"
	// ClaudeToken and GitHubToken are the names of the stored secrets.
	ClaudeToken = "claude-token"
	// GitHubToken is used when a command brings no token of its own and the
	// repository has none either: see TokenFor.
	GitHubToken = "github-token"

	maxLine       = 4 << 20
	maxTraceBytes = 200 << 20
	// maxProgress is how many progress events one turn may report. Real turns
	// stay far below it, but any program in the guest can print more.
	maxProgress  = 2000
	maxEventText = 8000
	// maxDetail is how much of a command or path an event tells.
	maxDetail   = 200
	maxToolName = 100
	// maxPullRequests is how many addresses of pull requests one turn may report.
	// They do not count as progress, so that a long turn's is not left out.
	maxPullRequests = 20
	// maxStderr is how much of a turn's error output is kept, from its end, and
	// maxStderrText how much of it an error quotes.
	maxStderr     = 1 << 20
	maxStderrText = 4096
)

func vmName(id string) string     { return vmPrefix + id }
func volumeName(id string) string { return vmPrefix + "vol-" + id }

// execute holds one slot: it boots a microVM, runs turns while there is input,
// keeps the machine for a while if Claude asks something, then shuts it down.
func (m *Manager) execute(ctx context.Context, id string, r *run) {
	defer m.wg.Done()
	var vm sandbox.VM
	defer func() {
		if vm != nil {
			c, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			m.saveTranscripts(c, id, vm)
			if err := vm.Stop(c); err != nil {
				m.Log.Warn("stopping microVM", "task", id, "error", err)
			}
		}
		r.cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.active, id)
		if t := m.tasks[id]; t != nil {
			// Input that arrived while the machine was shutting down.
			late := t.State == Idle || t.State == Waiting || t.State == Stopped
			switch more := t.Question == nil && len(t.Pending) > 0; {
			case more && (late || t.State == Running):
				m.queueLocked(t)
			case t.State == Running: // cut short just after its last input was done
				t.State = Idle
			}
			m.saveLocked(t)
		}
		m.scheduleLocked()
	}()

	// A stop or a pause must also interrupt booting.
	boot, cancelBoot := context.WithCancel(ctx)
	defer cancelBoot()
	go func() {
		select {
		case <-r.interupt:
			cancelBoot()
		case <-boot.Done():
		}
	}()

	m.mu.Lock()
	t := *m.tasks[id]
	github := m.githubToken[id]
	m.mu.Unlock()

	notice := func(code protocol.Code, text string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if t := m.tasks[id]; t != nil && !r.stopped {
			m.emitLocked(t, protocol.Event{Type: protocol.EventNotice, Code: code, Text: text})
			m.saveLocked(t)
		}
	}
	fail := func(code protocol.Code, err error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if t := m.tasks[id]; t != nil && !r.stopped && !r.paused && ctx.Err() == nil {
			m.failLocked(t, code, err.Error())
		}
	}

	token, err := m.Dir.Secret(ClaudeToken)
	if err == nil && token == "" {
		err = errors.New("no Claude sign-in on the Mac: sign in with the Factory Runner app on it, or run factory runner login, then send the task a message to retry")
	}
	if err != nil {
		fail(protocol.FailSignIn, err)
		return
	}
	// The approval may have been taken back since the task started, and with it the
	// repository's own token: the general one must not take its place.
	cfg, err := m.Dir.Load()
	if err == nil && t.Repo != "" && !cfg.RepoApproved(t.Repo) {
		err = fmt.Errorf("repo %s is no longer approved on the Mac: run factory runner repo add %s on it, then send the task a message to retry", t.Repo, t.Repo)
	}
	if err != nil {
		fail(protocol.FailRepoNotApproved, err)
		return
	}
	network := sandbox.ChatNetwork()
	if t.Repo == "" {
		github = "" // whatever a command brought: it is of no use, and can only leak
	} else if network, err = sandbox.NetworkFor(t.Profile); err != nil {
		fail(protocol.FailMachine, err)
		return
	} else if github == "" {
		if github, err = TokenFor(m.Dir, t.Repo); err != nil {
			fail(protocol.FailMachine, err)
			return
		}
	}
	notice(protocol.NoticeMachineStarting, "starting a microVM")
	vm, err = m.Provider.Create(boot, sandbox.Spec{
		Name: vmName(id), Volume: volumeName(id), CPUs: config.TaskCPUs, MemoryMiB: config.TaskMemoryMiB,
		Network: network, GitHubToken: github,
	})
	if err != nil {
		vm = nil
		fail(protocol.FailMachine, fmt.Errorf("start microVM: %w", err))
		return
	}
	var out strings.Builder
	code, err := vm.Exec(boot, sandbox.ExecSpec{Argv: []string{"/bin/bash", "-c", claude.PrepareScript}, User: "root", Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		fail(protocol.FailMachine, fmt.Errorf("prepare microVM: exit %d %v %s", code, err, out.String()))
		return
	}
	notice(protocol.NoticeMachineReady, "the microVM is ready")

	red := redact.New(token, github)
	for {
		m.mu.Lock()
		t := m.tasks[id]
		if t == nil || r.stopped || ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		// While a question is open nothing else is sent: a prompt on resume
		// would drop the paused call. Other follow-ups wait for the answer.
		if t.Question != nil || len(t.Pending) == 0 {
			if t.Question == nil {
				t.State = Idle
				m.mu.Unlock()
				return
			}
			t.State = Waiting
			m.saveLocked(t)
			m.mu.Unlock()
			// Keep the machine briefly in case the answer is quick.
			select {
			case <-r.wake:
				continue
			case <-time.After(m.QuestionHold):
				return
			case <-ctx.Done():
				return
			}
		}
		// The run ends here and the task goes back to the queue.
		if r.paused || m.pausedLocked(t) {
			m.mu.Unlock()
			return
		}
		in := t.Pending[0]
		t.Pending = t.Pending[1:]
		t.Current = &in // saved until the result is, in case the runner dies
		t.State = Running
		t.Attempt++
		snapshot := *t
		m.emitLocked(t, protocol.Event{Type: protocol.EventStarted, Code: in.reason(t)})
		m.saveLocked(t)
		m.mu.Unlock()

		turn, err := m.turn(ctx, r, vm, snapshot, in, token, red)

		m.noteSignIn(token, turn.Outcome)
		if !m.finishTurn(ctx, r, id, in, turn, err) {
			return
		}
	}
}

// finishTurn records the result and reports whether to keep the microVM.
func (m *Manager) finishTurn(ctx context.Context, r *run, id string, in Input, turn *claude.Turn, err error) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[id]
	if t == nil {
		return false
	}
	defer m.saveLocked(t)
	t.Current = nil // every path below records what became of it
	if turn.SessionID != "" {
		t.SessionID = turn.SessionID
	}
	killed := turn.Outcome == "" // noted now, because an error becomes an outcome below
	requeue := func() { t.Pending = append([]Input{in.resume(turn, killed)}, t.Pending...) }
	if r.stopped {
		return false
	}
	// The runner is shutting down. A turn that got to its result all the same is
	// recorded below: running it again would repeat it, or send a prompt over
	// the question it has just asked. The caller starts nothing more.
	if finished := err == nil && (turn.Outcome == claude.Done || turn.Outcome == claude.Asked); m.ctx.Err() != nil && !finished {
		requeue()
		m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnRunnerStopped,
			Text: "the runner on the Mac is stopping. The task goes on when it runs again"})
		m.queueLocked(t)
		return false
	}
	total := t.CostBefore + turn.CostUSD
	cost := max(0, total-t.CostUSD)
	t.CostUSD = max(t.CostUSD, total)
	// Interrupted for want of a lease, which is not the task's fault. A turn that
	// got to its result all the same is not run again.
	if r.paused && (err != nil || turn.Outcome == claude.Failed) {
		requeue()
		m.queueLocked(t)
		return false
	}
	// Left over from a runner that died. Nothing was run, so it is no attempt.
	// The input is not an answer any more, so this happens once.
	if errors.Is(err, errAnswerTaken) {
		requeue()
		return true
	}
	// Nothing was run, so it is no attempt. A new conversation is begun, so this
	// happens once. An answer is of no use without its question, so that fails.
	if errors.Is(err, errConversationLost) && in.QuestionID == "" {
		t.SessionID, in.Begun, in.Killed = "", false, false
		t.CostBefore = t.CostUSD
		t.Pending = append([]Input{in}, t.Pending...)
		text := "Claude's conversation was not saved when it was cut off, so this request starts again in a new one"
		if !t.First {
			text = "Claude's conversation was lost, so Claude no longer remembers what was said earlier in this task. " +
				"It goes on in a new one with this message only, and is told to check the work that is there"
		}
		m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnConversationLost, Text: text})
		return true
	}
	if turn.Denials > 0 {
		m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnActionsRefused, Text: fmt.Sprintf("%d actions were refused", turn.Denials)})
	}
	if err != nil {
		turn.Outcome, turn.Text = claude.Failed, err.Error()
	}
	switch turn.Outcome {
	case claude.Done:
		t.Attempts, t.First = 0, false
		m.emitLocked(t, protocol.Event{Type: protocol.EventResult, Text: turn.Text, CostUSD: cost})
		return true
	case claude.Asked:
		t.Attempts, t.First = 0, false
		t.Question = &Question{ID: turn.QuestionID, Questions: turn.Questions, Asked: time.Now()}
		m.emitLocked(t, protocol.Event{Type: protocol.EventQuestion, QuestionID: turn.QuestionID, Questions: turn.Questions})
		if m.Asked != nil {
			m.Asked()
		}
		// Messages sent during the run wait until the question is answered.
		t.State = Waiting
		if r.paused { // this run can take no more turns
			return false
		}
		return m.waitLocked(ctx, r, t)
	case claude.UsageLimit:
		m.paused = turn.LimitReset
		if m.paused.IsZero() {
			m.paused = time.Now().Add(30 * time.Minute)
		}
		requeue()
		m.queueLocked(t)
		m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnUsageLimit, Text: "Claude usage limit reached; paused until " + m.paused.Format(time.Kitchen)})
		return false
	case claude.AuthError:
		requeue()
		m.failLocked(t, protocol.FailSignIn, "the Mac's Claude sign-in was refused, maybe because it has expired: sign in again with the Factory Runner app on it, or run factory runner login, then send the task a message to retry")
		return false
	default:
		t.Attempts++
		requeue()
		if t.Attempts < config.MaxAttempts {
			m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnRetrying, Text: "attempt failed, retrying: " + turn.Text})
			m.queueLocked(t)
		} else {
			t.Pending, t.First = nil, false
			m.failLocked(t, protocol.FailClaude, turn.Text)
		}
		return false
	}
}

// waitLocked holds the microVM for QuestionHold. It releases the lock while
// waiting and reports whether an answer arrived in time.
func (m *Manager) waitLocked(ctx context.Context, r *run, t *Task) bool {
	deadline := time.After(m.QuestionHold)
	m.saveLocked(t)
	for t.Question != nil && !r.stopped {
		m.mu.Unlock()
		var expired bool
		select {
		case <-r.wake:
		case <-deadline:
			expired = true
		case <-ctx.Done():
			expired = true
		}
		m.mu.Lock()
		if expired {
			break
		}
	}
	return t.Question == nil && !r.stopped && ctx.Err() == nil
}

// errAnswerTaken means Claude had already taken the answer it was sent.
var errAnswerTaken = errors.New("Claude has already taken this answer")

// errConversationLost means there was no conversation to resume.
var errConversationLost = errors.New("Claude's conversation was not saved, so it cannot be resumed")

// begun saves that Claude has begun on the input under way, and in which
// conversation: after a crash nothing else says so.
func (m *Manager) begun(id string, r *run, session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[id]
	if t == nil || t.Current == nil || t.Current.QuestionID != "" || r.stopped {
		return
	}
	in := *t.Current // a copy, because others may hold the old one
	in.Begun = true
	t.Current = &in
	if session != "" {
		t.SessionID = session
	}
	m.saveLocked(t)
}

// turn runs one claude -p process.
func (m *Manager) turn(ctx context.Context, r *run, vm sandbox.VM, t Task, in Input, token string, red *redact.Redactor) (*claude.Turn, error) {
	turn := &claude.Turn{}
	if in.QuestionID != "" {
		b, err := json.Marshal(in.Answers)
		if err != nil {
			return turn, err
		}
		// Root-owned, so Claude cannot write its own answer.
		if err := vm.WriteFile(ctx, path.Join(claude.AnswerDir, in.QuestionID+".json"), b); err != nil {
			return turn, fmt.Errorf("write answer: %w", err)
		}
	}
	var stdin []byte
	switch {
	case in.answer(): // a resume with no prompt completes the paused tool call
	case in.Begun && t.SessionID != "":
		request := ""
		if in.Killed {
			request = claude.Prompt(in.Text, in.Context)
		}
		stdin = []byte(claude.ResumePrompt(request))
	case t.SessionID == "":
		prompt := claude.FirstPrompt(t.Repo, t.Branch, in.Text, in.Context)
		if !t.First && t.Attempt > 1 { // before the first turn there was nothing to lose
			prompt = claude.LostPrompt(prompt)
		}
		stdin = []byte(prompt)
	default:
		stdin = []byte(claude.Prompt(in.Text, in.Context))
	}

	trace, err := m.openTrace(t.ID, streamName(t.Attempt))
	if err != nil {
		return turn, err
	}
	defer trace.Close()

	runCtx, cancel := context.WithTimeout(ctx, m.RunLength)
	defer cancel()
	interrupt := make(chan struct{})
	finished := make(chan struct{})
	defer close(finished)
	pr, pw := io.Pipe()
	read := make(chan struct{})
	gotResult := make(chan struct{})
	leaked := false
	go func() {
		defer close(read)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		size, seen := 0, false
		var shown steps
		for sc.Scan() {
			raw := sc.Text()
			leaked = leaked || red.Leaked(raw)
			clean := red.String(raw)
			if size += len(clean); size <= maxTraceBytes {
				fmt.Fprintln(trace, clean)
			}
			before := turn.Begun
			did := turn.Parse([]byte(raw))
			if turn.Begun && !before {
				m.begun(t.ID, r, turn.SessionID)
			}
			if len(did) > 0 {
				m.mu.Lock()
				if live := m.tasks[t.ID]; live != nil && !r.stopped {
					for _, s := range did {
						m.reportLocked(live, &shown, s, red)
					}
				}
				m.mu.Unlock()
			}
			if turn.Outcome != "" && !seen {
				seen = true
				close(gotResult)
			}
		}
		io.Copy(io.Discard, pr) // an oversized line must not block the guest
	}()
	// Interrupt on stop, or if the process lingers after its result (a
	// background server can keep it open).
	go func() {
		select {
		case <-r.interupt:
			close(interrupt)
			select {
			case <-time.After(config.StopGrace):
				cancel()
			case <-finished:
			}
		case <-gotResult:
			select {
			case <-time.After(m.ExitGrace):
				cancel()
			case <-finished:
			}
		case <-finished:
		}
	}()

	var stderr tail
	code, execErr := vm.Exec(runCtx, sandbox.ExecSpec{
		Argv: claude.Args(t.SessionID), User: claude.User, Dir: claude.WorkDir, Env: claude.Env(token),
		Stdin: stdin, Stdout: pw, Stderr: &stderr, Interrupt: interrupt,
	})
	pw.Close()
	<-read
	errText := lastOf(stderr.masked(red), maxStderr)
	m.saveStderr(t, errText)
	errText = lastOf(errText, maxStderrText)
	turn.Text = red.String(turn.Text)
	for i := range turn.Questions {
		// Every string in a question comes from the guest.
		clean := func(s *string) {
			leaked = leaked || red.Leaked(*s)
			*s = red.String(*s)
		}
		q := &turn.Questions[i]
		clean(&q.Question)
		clean(&q.Header)
		q.Header = cut(q.Header, maxHeaderBytes)
		for j := range q.Options {
			clean(&q.Options[j].Label)
			clean(&q.Options[j].Description)
		}
	}
	if leaked {
		m.mu.Lock()
		if live := m.tasks[t.ID]; live != nil {
			m.emitLocked(live, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnTokenSeen, Text: "A sign-in token appeared in Claude's output. Stop the runner on the Mac and follow the leaked sign-in steps in its README."})
		}
		m.mu.Unlock()
	}
	// This comes with a failed result, which does not give the reason.
	if t.SessionID != "" && !turn.Begun && turn.Outcome != claude.Done && claude.ConversationLost(errText) {
		return turn, errConversationLost
	}
	if turn.Outcome != "" {
		return turn, nil
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return turn, fmt.Errorf("run passed its %s limit", m.RunLength)
	}
	if in.answer() && claude.AnswerTaken(errText) {
		turn.Begun = true
		return turn, errAnswerTaken
	}
	return turn, fmt.Errorf("claude ended without a result (exit %d, %v): %s", code, execErr, errText)
}

// steps counts what one turn has reported.
type steps struct{ progress, pullRequests int }

// reportLocked logs what Claude did, up to a limit. The caller holds m.mu.
func (m *Manager) reportLocked(t *Task, n *steps, s claude.Step, red *redact.Redactor) {
	if s.PullRequest != "" {
		// Any program in the guest can name one, so only the task's own repository
		// counts, and nothing is decided by it.
		if protocol.ValidPullRequest(s.PullRequest, t.Repo) && n.pullRequests < maxPullRequests {
			n.pullRequests++
			m.emitLocked(t, protocol.Event{Type: protocol.EventPullRequest, URL: s.PullRequest})
		}
		return
	}
	if n.progress++; n.progress > maxProgress {
		if n.progress == maxProgress+1 {
			m.emitLocked(t, protocol.Event{Type: protocol.EventWarning, Code: protocol.WarnProgressCut,
				Text: fmt.Sprintf("this turn has reported %d steps; the rest of its progress is kept on the Mac only", maxProgress)})
		}
		return
	}
	e := protocol.Event{Type: protocol.EventClaude, Text: red.String(s.Text)}
	if s.Tool != nil {
		// Masked before they are cut: half a token fits no pattern.
		e = protocol.Event{Type: protocol.EventTool, Tool: &protocol.Tool{
			Name: shortened(red.String(s.Tool.Name), maxToolName), Detail: shortened(red.String(s.Tool.Detail), maxDetail)}}
		if s.Failed {
			e.Code = protocol.ToolFailed
		}
	}
	m.emitLocked(t, e)
}

func shortened(s string, n int) string {
	if len(s) > n {
		return cut(s, n) + "…"
	}
	return s
}

// saveStderr keeps a turn's error output beside its raw output, for people.
func (m *Manager) saveStderr(t Task, text string) {
	if text == "" {
		return
	}
	f, err := m.openTrace(t.ID, stderrName(t.Attempt))
	if err != nil {
		m.Log.Error("saving error output", "task", t.ID, "error", err)
		return
	}
	defer f.Close()
	io.WriteString(f, text)
}

func stderrName(turn int) string { return fmt.Sprintf("stderr-%03d.log", turn) }
func streamName(turn int) string { return fmt.Sprintf("stream-%03d.jsonl", turn) }

// tail keeps the last part of what is written to it.
type tail struct {
	kept    []byte
	trimmed bool
}

// Write implements io.Writer.
func (t *tail) Write(p []byte) (int, error) {
	t.kept = append(t.kept, p...)
	if n := len(t.kept); n > 2*maxStderr { // seldom, as it copies
		t.kept, t.trimmed = append([]byte(nil), t.kept[n-maxStderr:]...), true
	}
	return len(p), nil
}

// masked returns what was kept without its secrets. Where it was trimmed, it can
// begin with the rest of one, which fits no pattern: its first part is left out.
func (t *tail) masked(red *redact.Redactor) string {
	const longest = 4096 // bytes of a secret, such as a private key
	s := red.String(string(t.kept))
	if t.trimmed {
		s = s[min(len(s), longest):]
	}
	return s
}

// lastOf returns the last n bytes of s, without half a character.
func lastOf(s string, n int) string {
	return strings.ToValidUTF8(s[max(0, len(s)-n):], "")
}

// saveTranscripts copies Claude's conversation out for the trace folder. The
// runner chooses every file name; guest names are never used as paths.
func (m *Manager) saveTranscripts(ctx context.Context, id string, vm sandbox.VM) {
	m.mu.Lock()
	var session string
	if t := m.tasks[id]; t != nil {
		session = t.SessionID
	}
	m.mu.Unlock()
	if session == "" {
		return
	}
	// The project folder name is derived from the working folder.
	p := path.Join(claude.ProjectsDir, strings.ReplaceAll(claude.WorkDir, "/", "-"), session+".jsonl")
	b, err := vm.ReadFile(ctx, p, maxTraceBytes)
	if err != nil {
		m.Log.Warn("no transcript", "task", id, "error", err)
		return
	}
	token, _ := m.Dir.Secret(ClaudeToken)
	f, err := m.openTrace(id, "conversation.jsonl")
	if err != nil {
		return
	}
	defer f.Close()
	if f.Truncate(0) == nil {
		io.WriteString(f, redact.New(token).String(string(b)))
	}
}

func (m *Manager) openTrace(id, name string) (*os.File, error) {
	dir := m.Dir.Path("traces", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(dir+"/"+name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func (m *Manager) failLocked(t *Task, code protocol.Code, why string) {
	t.State, t.Note = Failed, why
	m.emitLocked(t, protocol.Event{Type: protocol.EventFailed, Code: code, Text: why})
	m.saveLocked(t)
}

// emitLocked appends to the task's event log. For a task from the control plane
// the log is also the outbox: see Unsent.
func (m *Manager) emitLocked(t *Task, e protocol.Event) {
	t.Events++
	e.V, e.Source = protocol.EventVersion, protocol.SourceRunner
	e.N, e.Time, e.TaskID, e.Attempt, e.Turn = t.Events, time.Now().UTC(), t.ID, t.Attempt, t.Attempt
	if t.Remote {
		e.Attempt = t.Claim
	}
	e.Text = shortened(redact.New().String(e.Text), maxEventText)
	e.Questions = shorten(e.Questions)
	if err := m.appendEvent(e); err != nil {
		m.Log.Error("event log", "error", err)
	}
	// What Claude says and does stays out of the runner's own log.
	if e.Type != protocol.EventClaude && e.Type != protocol.EventTool {
		m.Log.Info("task event", "task", t.ID, "type", e.Type, "code", e.Code, "turn", e.Turn, "n", e.N)
	}
}

// saveLocked persists a task, unless it has been deleted. The caller holds m.mu.
func (m *Manager) saveLocked(t *Task) error {
	if m.tasks[t.ID] != t {
		return nil
	}
	t.Paused = t.State == Queued && m.pausedLocked(t)
	err := config.WriteJSON(m.Dir.Path("tasks", t.ID+".json"), t)
	if err != nil {
		m.Log.Error("saving task", "task", t.ID, "error", err)
	}
	return err
}
