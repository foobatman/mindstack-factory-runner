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
	"flag"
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
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox/msb"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// version is set at build time by "make build VERSION=...".
var version = "dev"

const usage = `factory runner: run Claude Code tasks in disposable microVMs

Set up, once:
  factory runner setup                    does all of the steps below that are still missing
  factory runner image build              build the microVM image (10 to 20 minutes)
  factory runner login                    sign in to Claude
  factory runner repo add <owner/name>    approve a repository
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
  factory runner status                   whether it is running, and its tasks
  factory runner logs [-f]                what it has been doing

In another terminal:
  factory runner task start [-profile node|python|go] <owner/name> "<what to do>"
  factory runner task watch <id>          follow progress
  factory runner task send <id> "<text>"  follow up
  factory runner task answer <id>         answer Claude's questions
  factory runner task stop <id>
  factory runner task list
  factory runner task delete <id>         remove the clone and database; traces stay
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := dispatch(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "factory runner:", err)
		os.Exit(1)
	}
}

// dispatch runs one subcommand. With no arguments it prints the usage text.
func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "version" {
		fmt.Println(version)
		return nil
	}
	dir, err := config.Open()
	if err != nil {
		return err
	}
	rest := args[1:]
	switch args[0] {
	case "start":
		flags := flag.NewFlagSet("start", flag.ContinueOnError)
		wait := flags.Bool("wait", false, "wait for setup to finish instead of exiting")
		if err := flags.Parse(rest); err != nil {
			return err
		}
		return serve(ctx, dir, *wait)
	case "setup":
		return setup(ctx, dir)
	case "status":
		return status(ctx, dir)
	case "logs":
		return logs(ctx, dir, rest)
	case "task":
		return task(ctx, dir, rest)
	case "repo":
		return repo(dir, rest)
	case "enroll":
		return enroll(ctx, dir, rest, terminal())
	case "unenroll":
		return unenroll(ctx, dir, rest, terminal())
	case "github-token":
		return saveSecret(dir, runner.GitHubToken, "Paste a fine-grained GitHub token limited to the repo (Contents and Pull requests: read and write)")
	case "logout":
		err := os.Remove(dir.Path("secrets", runner.ClaudeToken))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	case "login":
		return login(ctx, dir)
	case "image":
		if len(rest) != 1 || rest[0] != "build" {
			return errors.New("usage: factory runner image build")
		}
		p, err := msb.Setup(ctx, dir)
		if err != nil {
			return err
		}
		return p.BuildImage(ctx, dir, os.Stdout)
	case "verify":
		return verify(ctx, dir, rest)
	case "doctor":
		return doctor(ctx, dir)
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q; run factory runner help", args[0])
}

// repo edits the list of repositories the developer has approved. The runner
// refuses tasks for any other repository, whoever sends them.
func repo(dir config.Dir, args []string) error {
	cfg, err := dir.Load()
	if err != nil {
		return err
	}
	switch {
	case len(args) == 2 && args[0] == "add" && protocol.ValidRepo(args[1]):
		if !cfg.RepoApproved(args[1]) {
			cfg.Repos = append(cfg.Repos, args[1])
		}
	case len(args) == 2 && args[0] == "remove":
		cfg.Repos = slices.DeleteFunc(cfg.Repos, func(r string) bool { return strings.EqualFold(r, args[1]) })
	case len(args) == 1 && args[0] == "list":
		for _, r := range cfg.Repos {
			fmt.Println(r)
		}
		return nil
	default:
		return errors.New("usage: factory runner repo add|remove <owner/name>, or factory runner repo list")
	}
	return dir.Save(cfg)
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

// task implements "factory runner task ...". Commands that change something go through
// the running runner; list and watch only read its files.
func task(ctx context.Context, dir config.Dir, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: factory runner task start|watch|send|answer|stop|list|delete")
	}
	verb, args := args[0], args[1:]
	switch {
	case verb == "start":
		flags := flag.NewFlagSet("start", flag.ContinueOnError)
		profile := flags.String("profile", "", "package registry to allow: node, python or go")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() != 2 {
			return errors.New(`usage: factory runner task start [-profile node] <owner/name> "<what to do>"`)
		}
		id := "t-" + randomHex(3)
		c := &protocol.Command{Type: protocol.Start, TaskID: id, Repo: flags.Arg(0), Profile: *profile, Prompt: flags.Arg(1),
			Branch: strings.TrimSuffix("factory/"+id+"-"+slug(flags.Arg(1)), "-")}
		if err := send(ctx, dir, c); err != nil {
			return err
		}
		fmt.Println("started", id, "— follow it with: factory runner task watch", id)
		return nil
	case verb == "list":
		entries, err := os.ReadDir(dir.Path("tasks"))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
				if t, err := loadTask(dir, id); err == nil {
					fmt.Println(taskLine(t))
				}
			}
		}
		return nil
	case verb == "watch" && len(args) == 1:
		return watch(ctx, dir, args[0])
	case verb == "send" && len(args) == 2:
		return send(ctx, dir, &protocol.Command{Type: protocol.Message, TaskID: args[0], Prompt: args[1]})
	case verb == "answer" && len(args) == 1:
		return answer(ctx, dir, args[0])
	case verb == "stop" && len(args) == 1:
		return send(ctx, dir, &protocol.Command{Type: protocol.Stop, TaskID: args[0], Reason: "stopped by you"})
	case verb == "delete" && len(args) == 1:
		return send(ctx, dir, &protocol.Command{Type: protocol.DeleteTask, TaskID: args[0]})
	}
	return errors.New("usage: factory runner task start|watch|send|answer|stop|list|delete")
}

// taskLine is one row of the task list. The note can carry text from the
// guest, so it must not drive the terminal or look like more rows.
func taskLine(t runner.Task) string {
	note := strings.NewReplacer("\n", " ", "\t", " ").Replace(plain(t.Note))
	return fmt.Sprintf("%s  %-8s %s  %s", t.ID, t.State, t.Repo, note)
}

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
	last := 0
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
				if e.N <= last {
					continue
				}
				last = e.N
				fmt.Printf("%s %-9s %s\n", e.Time.Local().Format(time.TimeOnly), e.Type, plain(e.Text))
				if e.Type == protocol.EventQuestion {
					printQuestions(os.Stdout, e.Questions)
					fmt.Println("answer with: factory runner task answer", id)
				}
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
