// The command line: which commands there are and how their arguments are read.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox/msb"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// action does a command's work. args are its arguments without the options.
type action func(ctx context.Context, dir config.Dir, args []string, c console) error

// command is one subcommand.
type command struct {
	name  string // one or two words
	args  string // for the usage line, options first
	about string
	takes int  // how many arguments it needs, options not counted
	text  bool // the last one is free text
	// optional means that the last argument may be left out.
	optional bool
	// options defines its options and returns what to do once they are read.
	options func(*flag.FlagSet) action
}

// plainly is for a command without options.
func plainly(do action) func(*flag.FlagSet) action {
	return func(*flag.FlagSet) action { return do }
}

var commands = []command{
	{name: "setup", args: "[-url URL -key KEY] [-yes] [code]", takes: 1, optional: true,
		about: "Does the steps of the one-time setup that are still missing. With a code it connects this Mac first.",
		options: func(f *flag.FlagSet) action {
			address := f.String("url", "", "control plane address, from the command that came with the code")
			key := f.String("key", "", "the control plane's key, from the command that came with the code")
			yes := f.Bool("yes", false, "connect without asking")
			return func(ctx context.Context, dir config.Dir, args []string, c console) error {
				code := ""
				if len(args) > 0 {
					code = args[0]
				} else if *address != "" || *key != "" {
					return errors.New("the code is missing: run the whole command that you were sent")
				}
				return setup(ctx, dir, *address, *key, code, *yes, c)
			}
		}},
	{name: "background on", about: "Keeps the runner running in the background, from login.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error {
			return backgroundOn(ctx, dir, c.out)
		})},
	{name: "background off", about: "Stops the background runner, and does not start it at login.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error {
			return backgroundOff(ctx, dir, c.out)
		})},
	{name: "update", about: "Installs the newest version and restarts the background runner.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error { return update(ctx, dir, c.out) })},
	{name: "app setup", args: "[-connect]", about: "Setup for the Mac app: it talks in lines of JSON. In a terminal, use setup.",
		options: func(f *flag.FlagSet) action {
			connect := f.Bool("connect", false, "connect to a control plane also if this Mac can do without")
			return func(ctx context.Context, dir config.Dir, _ []string, c console) error {
				return appSetup(ctx, dir, *connect, realParts(dir), c.in, c.out)
			}
		}},
	{name: "app login", about: "Signs in to Claude again for the Mac app, in lines of JSON. In a terminal, use login.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error {
			return appSignIn(ctx, dir, realParts(dir), c.in, c.out)
		})},
	{name: "app address", about: "Changes the control plane's address for the Mac app, in lines of JSON. In a terminal, use move.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error {
			return appAddress(ctx, dir, c.in, c.out)
		})},
	{name: "app status", about: "Status for the Mac app, in JSON. In a terminal, use status.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			s, err := appStatus(ctx, dir, exe, realParts(dir).hasImage)
			if err != nil {
				return err
			}
			return json.NewEncoder(c.out).Encode(s)
		})},
	{name: "app stop", about: "Stops the runner for the Mac app, also one that is open in a terminal.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, c console) error {
			return errors.Join(backgroundOff(ctx, dir, c.out), stopRunner(ctx, dir))
		})},
	{name: "app update", args: "[-check]", about: "Fetches the newest installer for the Mac app. In a terminal, use update.",
		options: func(f *flag.FlagSet) action {
			check := f.Bool("check", false, "only say which version is the newest")
			return func(ctx context.Context, dir config.Dir, _ []string, c console) error {
				u, err := updateApp(ctx, dir, *check)
				if err != nil {
					return err
				}
				return json.NewEncoder(c.out).Encode(u)
			}
		}},
	{name: "image build", about: "Builds the microVM image (about 4 minutes).",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, _ console) error {
			p, err := msb.Setup(ctx, dir)
			if err != nil {
				return err
			}
			return p.BuildImage(ctx, dir, os.Stdout)
		})},
	{name: "login", about: "Signs in to Claude and saves the token on this Mac.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, _ console) error { return login(ctx, dir) })},
	{name: "logout", about: "Deletes the saved Claude sign-in from this Mac.",
		options: plainly(func(_ context.Context, dir config.Dir, _ []string, _ console) error { return logout(dir) })},
	{name: "repo add", args: "<owner/name>", takes: 1, about: "Approves a repository for tasks.",
		options: plainly(func(_ context.Context, dir config.Dir, args []string, c console) error {
			return addRepo(dir, args[0], c.out)
		})},
	{name: "repo remove", args: "<owner/name>", takes: 1, about: "Takes an approval back.",
		options: plainly(func(_ context.Context, dir config.Dir, args []string, _ console) error {
			return removeRepo(dir, args[0])
		})},
	{name: "repo list", about: "Lists the approved repositories.",
		options: plainly(func(_ context.Context, dir config.Dir, _ []string, c console) error { return listRepos(dir, c.out) })},
	{name: "github-token", args: "[-repo owner/name]", about: "Asks for a GitHub token and saves it on this Mac.",
		options: func(f *flag.FlagSet) action {
			repo := f.String("repo", "", "use the token for this repository only, instead of the general one")
			return func(_ context.Context, dir config.Dir, _ []string, c console) error {
				return saveToken(dir, *repo, c.out)
			}
		}},
	{name: "enroll", args: "[-url URL -key KEY] [-yes] <code>", takes: 1, about: "Connects this Mac to a control plane. It asks first.",
		options: func(f *flag.FlagSet) action {
			address := f.String("url", "", "control plane address, from the command that came with the code")
			key := f.String("key", "", "the control plane's key, from the command that came with the code")
			yes := f.Bool("yes", false, "connect without asking")
			return func(ctx context.Context, dir config.Dir, args []string, c console) error {
				return enroll(ctx, dir, *address, *key, args[0], *yes, c)
			}
		}},
	{name: "move", args: "<address>", takes: 1, about: "Reaches the same control plane at a new address. Tasks go on.",
		options: plainly(func(ctx context.Context, dir config.Dir, args []string, c console) error {
			return moveTo(ctx, dir, args[0], c)
		})},
	{name: "unenroll", args: "[-yes]", about: "Disconnects this Mac from the control plane. It asks first.",
		options: func(f *flag.FlagSet) action {
			yes := f.Bool("yes", false, "disconnect without asking")
			return func(ctx context.Context, dir config.Dir, _ []string, c console) error {
				return unenroll(ctx, dir, *yes, c)
			}
		}},
	{name: "verify", args: "[-repo owner/name]", about: "Checks the isolation in a microVM.",
		options: func(f *flag.FlagSet) action {
			private := f.String("repo", "", "a private repo your saved GitHub token can read")
			return func(ctx context.Context, dir config.Dir, _ []string, c console) error {
				return verify(ctx, dir, *private, c.out)
			}
		}},
	{name: "doctor", about: "Checks what this Mac still needs. It changes nothing.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, _ console) error { return doctor(ctx, dir) })},
	{name: "start", args: "[-wait]", about: "Runs the runner; leave it open in its own terminal.",
		options: func(f *flag.FlagSet) action {
			wait := f.Bool("wait", false, "wait for setup to finish instead of exiting")
			return func(ctx context.Context, dir config.Dir, _ []string, _ console) error { return serve(ctx, dir, *wait) }
		}},
	{name: "status", about: "Says whether the runner is up and connected, what is missing, and its tasks.",
		options: plainly(func(ctx context.Context, dir config.Dir, _ []string, _ console) error { return status(ctx, dir) })},
	{name: "logs", args: "[-f]", about: "Prints the end of the runner's log.",
		options: func(f *flag.FlagSet) action {
			follow := f.Bool("f", false, "keep printing new lines")
			return func(ctx context.Context, dir config.Dir, _ []string, _ console) error { return logs(ctx, dir, *follow) }
		}},
	{name: "task start", args: `[-profile node|python|go] <owner/name> "<what to do>"`, takes: 2, text: true,
		about: "Gives Claude a new task.",
		options: func(f *flag.FlagSet) action {
			profile := f.String("profile", "", "package registry to allow: node, python or go")
			return func(ctx context.Context, dir config.Dir, args []string, c console) error {
				return startTask(ctx, dir, args[0], args[1], *profile, c.out)
			}
		}},
	{name: "task watch", args: "[-json] <id>", takes: 1, about: "Follows a task's events.",
		options: func(f *flag.FlagSet) action {
			asJSON := f.Bool("json", false, "print each event as one line of JSON, and nothing else")
			return func(ctx context.Context, dir config.Dir, args []string, c console) error {
				return watch(ctx, dir, args[0], *asJSON, c.out)
			}
		}},
	{name: "task raw", args: "[-turn N] [-errors] <id>", takes: 1,
		about: "Prints what Claude Code wrote in a turn of a task, to look for a fault. It holds your code.",
		options: func(f *flag.FlagSet) action {
			turn := f.Int("turn", 0, "which turn, as in the events (default the last)")
			stderr := f.Bool("errors", false, "print its error output instead")
			return func(_ context.Context, dir config.Dir, args []string, c console) error {
				return printRaw(dir, args[0], *turn, *stderr, c.out)
			}
		}},
	{name: "task send", args: `<id> "<text>"`, takes: 2, text: true, about: "Sends a follow-up to a task.",
		options: plainly(sends(func(args []string) *protocol.Command {
			return &protocol.Command{Type: protocol.Message, TaskID: args[0], Prompt: args[1]}
		}))},
	{name: "task answer", args: "<id>", takes: 1, about: "Asks you Claude's open questions and sends the answers.",
		options: plainly(func(ctx context.Context, dir config.Dir, args []string, _ console) error {
			return answer(ctx, dir, args[0])
		})},
	{name: "task stop", args: "<id>", takes: 1, about: "Stops a task.",
		options: plainly(sends(func(args []string) *protocol.Command {
			return &protocol.Command{Type: protocol.Stop, TaskID: args[0], Reason: "stopped on the Mac"}
		}))},
	{name: "task list", about: "Lists the tasks on this Mac.",
		options: plainly(func(_ context.Context, dir config.Dir, _ []string, c console) error { return listTasks(dir, c.out) })},
	{name: "task delete", args: "<id>", takes: 1, about: "Deletes a task's clone and database. Its traces stay.",
		options: plainly(sends(func(args []string) *protocol.Command {
			return &protocol.Command{Type: protocol.DeleteTask, TaskID: args[0]}
		}))},
	{name: "version", about: "Prints the version."}, // needs no folder: see run
}

// sends is for a command that only passes something on to the running runner.
func sends(what func(args []string) *protocol.Command) action {
	return func(ctx context.Context, dir config.Dir, args []string, _ console) error {
		return send(ctx, dir, what(args))
	}
}

func (d command) usage() string {
	return strings.TrimSpace("usage: factory runner " + d.name + " " + d.args)
}

// run runs one command line. It reads all of it before it opens the runner's
// folder, so asking for help or mistyping something never does anything.
func run(ctx context.Context, args []string, c console) error {
	if len(args) == 0 || args[0] == "help" || isHelp(args[0]) {
		fmt.Fprint(c.out, usage)
		return nil
	}
	i := slices.IndexFunc(commands, func(d command) bool {
		words := strings.Fields(d.name)
		return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
	})
	if i < 0 {
		return group(args, c)
	}
	d := commands[i]
	flags := flag.NewFlagSet(d.name, flag.ContinueOnError)
	var do action
	if d.options != nil {
		do = d.options(flags)
	}
	rest, help, err := parse(flags, args[len(strings.Fields(d.name)):])
	switch {
	case help:
		fmt.Fprintf(c.out, "%s\n\n%s\n", d.usage(), d.about)
		if strings.HasPrefix(d.args, "[") {
			fmt.Fprintln(c.out, "\nOptions, before or after the other arguments:")
			flags.SetOutput(c.out)
			flags.PrintDefaults()
		}
		if d.text {
			fmt.Fprintln(c.out, "\nText may begin with a dash. Put -- before it if it is just the name of an option, such as -h.")
		}
		return nil
	case err != nil:
		return fmt.Errorf("%w\n%s", err, d.usage())
	case len(rest) != d.takes && !(d.optional && len(rest) == d.takes-1):
		return errors.New(d.usage())
	case do == nil:
		fmt.Fprintln(c.out, version)
		return nil
	}
	dir, err := config.Open()
	if err != nil {
		return err
	}
	return do(ctx, dir, rest, c)
}

// group answers for the first word of a two-word command on its own.
func group(args []string, c console) error {
	var lines []string
	for _, d := range commands {
		if strings.HasPrefix(d.name, args[0]+" ") {
			lines = append(lines, strings.TrimSpace("  factory runner "+d.name+" "+d.args))
		}
	}
	list := "usage:\n  " + strings.Join(lines, "\n  ")
	switch {
	case len(lines) == 0:
		return fmt.Errorf("unknown command %q; run factory runner help", args[0])
	case len(args) > 1 && isHelp(args[1]):
		fmt.Fprintln(c.out, list)
		return nil
	}
	return errors.New(list)
}

func isHelp(arg string) bool { return slices.Contains([]string{"-h", "--h", "-help", "--help"}, arg) }

// parse reads options wherever they are and returns the other arguments. help
// means that help was asked for; then nothing may be done.
//
// Free text comes after another argument and may begin with a dash. So once
// there has been an argument, only something that is exactly an option of this
// command is read as one: an unknown name or anything with a space in it is
// text. (Where no text is expected, that gives one argument too many.) After
// "--" everything is text.
func parse(flags *flag.FlagSet, args []string) (rest []string, help bool, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(rest, args[i+1:]...), false, nil
		}
		if isHelp(arg) {
			return nil, true, nil
		}
		name, value, inline := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		option := flags.Lookup(name)
		switch {
		case len(arg) < 2 || arg[0] != '-':
			rest = append(rest, arg)
			continue
		case len(rest) > 0 && (option == nil || strings.ContainsAny(arg, " \t\r\n")):
			rest = append(rest, arg)
			continue
		case option == nil:
			return nil, false, fmt.Errorf("there is no option %s", arg)
		}
		if b, ok := option.Value.(interface{ IsBoolFlag() bool }); !inline && ok && b.IsBoolFlag() {
			value = "true"
		} else if !inline {
			if i++; i == len(args) {
				return nil, false, fmt.Errorf("%s needs a value", arg)
			}
			if value = args[i]; isHelp(value) {
				return nil, true, nil
			}
		}
		if err := flags.Set(name, value); err != nil {
			return nil, false, fmt.Errorf("%q is not a value for -%s", value, name)
		}
	}
	return rest, false, nil
}
