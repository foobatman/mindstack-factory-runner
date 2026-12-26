// Command factory-runner is the runner: it runs Claude Code in disposable
// microVMs on this Mac. Tasks come from these commands, or from a control plane
// the Mac is enrolled with.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// version is set at build time by "make build VERSION=...".
var version = "dev"

const usage = `factory runner: run Claude Code tasks in disposable microVMs

Set up, once:
  factory runner setup                    does all of the steps below that are still missing
  factory runner image build              build the microVM image (10 to 20 minutes)
  factory runner login                    sign in to Claude (factory runner logout deletes the sign-in)
  factory runner repo add <owner/name>    approve a repository; see also:
                                          factory runner repo list, factory runner repo remove
  factory runner github-token             save a token for private repos and pull requests
  factory runner enroll [-url URL] <code> connect this Mac to a control plane; it asks first (-yes: does not)
  factory runner unenroll                 disconnect it; it asks first (-yes: does not)
  factory runner verify                   check the isolation
  factory runner doctor                   check this Mac
  factory runner version                  print the version

Run:
  factory runner start                    the runner; leave it open in its own terminal
  brew services start factory-runner
                                          or keep it in the background (Homebrew install)
  factory runner status                   whether it is running and connected, and its tasks
  factory runner logs [-f]                what it has been doing

In another terminal:
  factory runner task start [-profile node|python|go] <owner/name> "<what to do>"
  factory runner task watch <id>          follow progress
  factory runner task send <id> "<text>"  follow up
  factory runner task answer <id>         answer Claude's questions
  factory runner task stop <id>
  factory runner task list
  factory runner task delete <id>         remove the clone and database; traces stay

-h after any command explains it and does nothing else. Options may come before
or after the other arguments. Text may begin with a dash; put -- before text that
is just the name of an option.
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], terminal()); err != nil {
		fmt.Fprintln(os.Stderr, "factory runner:", err)
		os.Exit(1)
	}
}

func logout(dir config.Dir) error {
	err := os.Remove(dir.Path("secrets", runner.ClaudeToken))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// addRepo approves a repository. The runner refuses tasks for any other,
// whoever sends them.
func addRepo(dir config.Dir, name string) error {
	if !protocol.ValidRepo(name) {
		return fmt.Errorf("%q is not an owner/name", name)
	}
	cfg, err := dir.Load()
	if err != nil || cfg.RepoApproved(name) {
		return err
	}
	cfg.Repos = append(cfg.Repos, name)
	return dir.Save(cfg)
}

func removeRepo(dir config.Dir, name string) error {
	cfg, err := dir.Load()
	if err != nil {
		return err
	}
	cfg.Repos = slices.DeleteFunc(cfg.Repos, func(r string) bool { return strings.EqualFold(r, name) })
	return dir.Save(cfg)
}

func listRepos(dir config.Dir, out io.Writer) error {
	cfg, err := dir.Load()
	for _, r := range cfg.Repos {
		fmt.Fprintln(out, r)
	}
	return err
}

var errNothingEntered = errors.New("nothing was entered")

// saveSecret reads a secret without echoing it.
func saveSecret(dir config.Dir, name, prompt string) error {
	fmt.Print(prompt + ": ")
	stty := func(arg string) {
		c := exec.Command("stty", arg)
		c.Stdin = os.Stdin
		c.Run()
	}
	stty("-echo")
	defer fmt.Println()
	defer stty("echo")
	s, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if s = strings.TrimSpace(s); s == "" {
		return errors.Join(errNothingEntered, err)
	}
	return dir.SetSecret(name, s)
}

// serve runs the task manager, reads commands from the spool folder and, when
// enrolled, syncs with the control plane. It opens no port.
func serve(ctx context.Context, dir config.Dir, wait bool) error {
	logFile, err := openLog(dir.Path("logs", "runner.log"), maxLog)
	if err != nil {
		return err
	}
	defer logFile.Close()
	// A background service writes only the capped log; a terminal sees it too.
	var out io.Writer = logFile
	if !wait {
		out = io.MultiWriter(os.Stderr, logFile)
	}
	log := slog.New(slog.NewTextHandler(out, nil))
	lock, provider, err := ready(ctx, dir, wait, log)
	if err != nil {
		if wait && ctx.Err() != nil {
			return nil // stopped while waiting
		}
		return err
	}
	defer lock.Close()
	uplink.Starting(dir)
	if err := os.WriteFile(dir.Path("logs", "runner.version"), []byte(version+"\n"), 0o600); err != nil {
		return err
	}
	mgr, err := runner.New(ctx, runner.Options{Dir: dir, Provider: provider, Log: log, Asked: notifyQuestion(log)})
	if err != nil {
		return err
	}
	log.Info("runner ready")
	linked := make(chan struct{})
	go func() {
		defer close(linked)
		uplink.Run(ctx, uplink.Options{Dir: dir, Tasks: mgr, Log: log, Version: version, Alert: notifyAlert(log), SignedIn: func() bool {
			token, err := dir.Secret(runner.ClaudeToken)
			return err == nil && token != ""
		}})
	}()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		readSpool(dir, mgr, log)
		mgr.Tick()
		select {
		case <-ctx.Done():
			log.Info("shutting down microVMs")
			<-linked
			mgr.Wait()
			return nil
		case <-tick.C:
		}
	}
}

// reply is the runner's verdict on a spooled command.
type reply struct {
	Error string `json:"error,omitempty"`
}

// readSpool handles waiting command files in order and writes a reply for each.
// The control plane's commands arrive through the uplink package instead.
func readSpool(dir config.Dir, mgr *runner.Manager, log *slog.Logger) {
	entries, err := os.ReadDir(dir.Path("spool")) // sorted by name, so by time
	if err != nil {
		log.Error("reading commands", "error", err)
		return
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".cmd")
		if !ok {
			continue
		}
		var r reply
		b, err := os.ReadFile(dir.Path("spool", e.Name()))
		if err == nil {
			var c *protocol.Command
			if c, err = protocol.Decode(b); err == nil {
				err = mgr.Handle(c)
				log.Info("command", "type", c.Type, "task", c.TaskID, "error", err)
			}
		}
		if err != nil {
			r.Error = err.Error()
		}
		os.Remove(dir.Path("spool", e.Name()))
		config.WriteJSON(dir.Path("spool", id+".reply"), r)
	}
}

// send hands a command to the running runner and waits for its verdict.
func send(ctx context.Context, dir config.Dir, c *protocol.Command) error {
	c.ID = fmt.Sprintf("%020d-%s", time.Now().UnixNano(), randomHex(4))
	path := dir.Path("spool", c.ID+".cmd")
	if err := config.WriteJSON(path, c); err != nil {
		return err
	}
	replyPath := dir.Path("spool", c.ID+".reply")
	deadline := time.After(10 * time.Second)
	for {
		var r reply
		if err := config.ReadJSON(replyPath, &r); err == nil {
			os.Remove(replyPath)
			if r.Error != "" {
				return errors.New(r.Error)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			os.Remove(path)
			return ctx.Err()
		case <-deadline:
			os.Remove(path)
			return errors.New("the runner did not respond: is factory runner start open?")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = slugRe.ReplaceAllString(strings.ToLower(s), "-")
	return strings.Trim(s[:min(len(s), 32)], "-")
}

// loadTask reads a task record. The id is validated first because it becomes
// part of a file path.
func loadTask(dir config.Dir, id string) (runner.Task, error) {
	var t runner.Task
	if !protocol.ValidTaskID(id) {
		return t, fmt.Errorf("invalid task id %q", id)
	}
	err := config.ReadJSON(dir.Path("tasks", id+".json"), &t)
	if errors.Is(err, fs.ErrNotExist) {
		return t, fmt.Errorf("no task %q", id)
	}
	return t, err
}

// startTask has the running runner start a task.
func startTask(ctx context.Context, dir config.Dir, repo, prompt, profile string, out io.Writer) error {
	id := "t-" + randomHex(3)
	c := &protocol.Command{Type: protocol.Start, TaskID: id, Repo: repo, Profile: profile, Prompt: prompt,
		Branch: strings.TrimSuffix("factory/"+id+"-"+slug(prompt), "-")}
	if err := send(ctx, dir, c); err != nil {
		return err
	}
	fmt.Fprintln(out, "started", id, "— follow it with: factory runner task watch", id)
	return nil
}

func listTasks(dir config.Dir, out io.Writer) error {
	entries, err := os.ReadDir(dir.Path("tasks"))
	if err != nil {
		return err
	}
	running := runnerRunning(dir)
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			if t, err := loadTask(dir, id); err == nil {
				t.Paused = t.Paused && running // or it is what a stopped runner left behind
				line := taskLine(t)
				switch {
				case t.State == runner.Waiting:
					line += "Claude needs an answer: run factory runner task answer " + t.ID
				case paused(t):
					line += "no contact with the control plane; it goes on by itself once they are connected again"
				}
				fmt.Fprintln(out, line)
			}
		}
	}
	return nil
}

// taskLine is one row of the task list. The note can carry text from the
// guest, so it must not drive the terminal or look like more rows.
func taskLine(t runner.Task) string {
	note := ""
	if t.State == runner.Failed { // it stays in the record when the task goes on
		note = strings.NewReplacer("\n", " ", "\t", " ").Replace(plain(t.Note))
	}
	state := string(t.State)
	if paused(t) {
		state = "paused"
	}
	return fmt.Sprintf("%s  %-8s %s  %s", t.ID, state, t.Repo, note)
}

// paused reports whether a task waits for contact with the control plane.
func paused(t runner.Task) bool { return t.Paused && t.State == runner.Queued }

// plain strips control characters, so text from Claude cannot drive the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 32 && r != '\n' && r != '\t') || (r >= 127 && r < 160) {
			return -1
		}
		return r
	}, s)
}

// watch prints a task's events until interrupted.
func watch(ctx context.Context, dir config.Dir, id string) error {
	if _, err := loadTask(dir, id); err != nil {
		return err
	}
	w := watcher{id: id, out: os.Stdout}
	for {
		f, err := os.Open(dir.Path("traces", id, "events.jsonl"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err == nil {
			d := json.NewDecoder(f)
			for {
				var e protocol.Event
				if d.Decode(&e) != nil {
					break
				}
				w.show(e)
			}
			f.Close()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

// watcher prints a task's events, each once.
type watcher struct {
	id      string
	out     io.Writer
	last    int
	started bool
	above   string // the last progress text of this turn
}

func (w *watcher) show(e protocol.Event) {
	if e.N <= w.last {
		return
	}
	w.last = e.N
	kind, text := string(e.Type), plain(e.Text)
	switch e.Type {
	case protocol.EventStarted:
		// Every turn starts, also after an answer or a pause.
		if w.started {
			kind = "continued"
		}
		w.started, w.above = true, ""
	case protocol.EventProgress:
		w.above = text
	case protocol.EventResult: // most often Claude's last words, which were progress too
		if text != "" && text == w.above {
			text = "(the text above)"
		}
	}
	fmt.Fprintf(w.out, "%s %-9s %s\n", e.Time.Local().Format(time.TimeOnly), kind, text)
	if e.Type == protocol.EventQuestion {
		printQuestions(w.out, e.Questions)
		fmt.Fprintln(w.out, "answer with: factory runner task answer", w.id)
	}
}

func printQuestions(out io.Writer, qs []protocol.Question) {
	for _, q := range qs {
		fmt.Fprintln(out, "\n"+plain(q.Question))
		for i, o := range q.Options {
			fmt.Fprintf(out, "  %d. %s  %s\n", i+1, plain(o.Label), plain(o.Description))
		}
	}
}

// answer asks each open question at the terminal and sends the replies together,
// because the runner accepts one complete round only.
func answer(ctx context.Context, dir config.Dir, id string) error {
	t, err := loadTask(dir, id)
	if err != nil {
		return err
	}
	if t.Question == nil {
		return errors.New("no question is open")
	}
	answers, err := askRound(os.Stdin, os.Stdout, t.Question.Questions)
	if err != nil {
		return err
	}
	return send(ctx, dir, &protocol.Command{Type: protocol.Answer, TaskID: id, QuestionID: t.Question.ID, Answers: answers})
}

// askRound asks each question of a round and returns the answers by question ID.
func askRound(r io.Reader, out io.Writer, questions []protocol.Question) (map[string][]string, error) {
	in := bufio.NewReader(r)
	answers := map[string][]string{}
	for _, q := range questions {
		printQuestions(out, []protocol.Question{q})
		prompt := "number, or your own answer: "
		if q.MultiSelect {
			prompt = "you can choose several: numbers such as 1,3, or your own answer: "
		}
		for answers[q.ID] == nil {
			fmt.Fprint(out, prompt)
			typed, readErr := in.ReadString('\n')
			if typed = strings.TrimSpace(typed); typed == "" {
				return nil, errors.Join(errors.New("no answer"), readErr)
			}
			a, err := readAnswer(q, typed)
			if err != nil {
				if readErr != nil { // nobody is there to try again
					return nil, err
				}
				fmt.Fprintln(out, err)
				continue
			}
			answers[q.ID] = a
		}
	}
	return answers, nil
}

// readAnswer turns what was typed into the labels of the options it names, or
// leaves it as the owner's own words. Nothing but numbers is meant as a choice,
// so if it names none it is refused rather than sent as text. A label comes
// before a number, because it may look like one: "8080", or "10,000".
func readAnswer(q protocol.Question, typed string) ([]string, error) {
	labelled := func(s string) int {
		return slices.IndexFunc(q.Options, func(o protocol.Option) bool { return strings.TrimSpace(plain(o.Label)) == s })
	}
	typed = strings.TrimSpace(typed)
	if i := labelled(typed); i >= 0 {
		return []string{q.Options[i].Label}, nil
	}
	if len(q.Options) == 0 || strings.Trim(typed, "0123456789, \t") != "" {
		return []string{typed}, nil
	}
	var labels []string
	for _, p := range strings.FieldsFunc(typed, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		i := labelled(p)
		if i < 0 {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > len(q.Options) {
				return nil, fmt.Errorf("there is no option %s; to answer with a number of your own, add a word to it", p)
			}
			i = n - 1
		}
		if l := q.Options[i].Label; !slices.Contains(labels, l) {
			labels = append(labels, l)
		}
	}
	switch {
	case len(labels) == 0:
		return nil, errors.New("that names no option")
	case len(labels) > 1 && !q.MultiSelect:
		return nil, errors.New("this question takes one choice")
	}
	return labels, nil
}
