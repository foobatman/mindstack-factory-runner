package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// every is each command with arguments that would make it act.
var every = [][]string{
	{"start"}, {"start", "-wait"}, {"setup"}, {"status"}, {"logs"}, {"logs", "-f"}, {"login"}, {"logout"}, {"github-token"},
	{"app", "setup"}, {"app", "address"}, {"app", "status"}, {"app", "update"}, {"image", "build"}, {"verify"}, {"verify", "-repo", "o/r"}, {"doctor"}, {"version"},
	{"repo", "add", "o/r"}, {"repo", "remove", "o/r"}, {"repo", "list"},
	{"enroll", "-yes", "CODE"}, {"unenroll", "-yes"}, {"move", "https://factory.example.com"},
	{"task", "start", "o/r", "fix it"}, {"task", "start", "-profile", "node", "o/r", "fix it"}, {"task", "watch", "t1"},
	{"task", "send", "t1", "more"}, {"task", "answer", "t1"}, {"task", "stop", "t1"}, {"task", "list"}, {"task", "delete", "t1"},
}

func TestHelpNeverActs(t *testing.T) {
	stopped, cancel := context.WithCancel(context.Background())
	cancel() // so that a command that does act ends at once
	for _, args := range every {
		words := 1
		if slices.Contains([]string{"app", "image", "repo", "task"}, args[0]) {
			words = 2
		}
		for _, help := range []string{"-h", "--help", "-help"} {
			for _, at := range []int{words, len(args)} {
				line := slices.Insert(slices.Clone(args), at, help)
				home := filepath.Join(t.TempDir(), "home")
				t.Setenv("FACTORY_HOME", home)
				c, out := typing("y\ny\n")
				if err := run(stopped, line, c); err != nil {
					t.Errorf("%v: %v", line, err)
				}
				want := "usage: factory runner " + strings.Join(args[:words], " ")
				if !strings.HasPrefix(out.String(), want) {
					t.Errorf("%v: no %q in %q", line, want, out)
				}
				// Every command opens the folder before it does anything.
				if _, err := os.Stat(home); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%v: touched the runner's folder", line)
				}
			}
		}
	}
	for _, group := range []string{"app", "task", "repo", "image"} {
		c, out := typing("")
		if err := run(stopped, []string{group, "-h"}, c); err != nil {
			t.Errorf("%s: %v", group, err)
		}
		has(t, out.String(), "factory runner "+group+" ")
	}
}

func TestEveryCommandIsInTheUsage(t *testing.T) {
	for _, args := range every {
		words := args[0]
		if slices.Contains([]string{"app", "image", "repo", "task"}, args[0]) {
			words += " " + args[1]
		}
		has(t, usage, "factory runner "+words)
	}
}

func TestWrongArgumentsDoNothing(t *testing.T) {
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	for _, line := range [][]string{
		{"start", "now"}, {"logout", "please"}, {"login", "-x"}, {"doctor", "x"}, {"unenroll", "r1"}, {"enroll"}, {"enroll", "A", "-yse"},
		{"task"}, {"task", "start", "o/r"}, {"task", "start", "o/r", "fix", "it"}, {"task", "start", "-profil", "node", "o/r", "x"},
		{"task", "start", "o/r", "x", "-profile"}, {"task", "delete", "t1", "t2"}, {"task", "delete"}, {"task", "stop", "t1", "-now"},
		{"image"}, {"image", "delete"}, {"repo", "add"}, {"nothing"}, {"logs", "-f=maybe"},
	} {
		home := filepath.Join(t.TempDir(), "home")
		t.Setenv("FACTORY_HOME", home)
		c, _ := typing("y\n")
		if err := run(stopped, line, c); err == nil {
			t.Errorf("%v: no error", line)
		}
		if _, err := os.Stat(home); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%v: touched the runner's folder", line)
		}
	}
}

// sentBy runs a command line against a stand-in for the running runner and
// returns the command that arrived there.
func sentBy(t *testing.T, line []string) *protocol.Command {
	t.Helper()
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan *protocol.Command, 1)
	go func() {
		defer close(got)
		for ctx.Err() == nil {
			files, _ := filepath.Glob(dir.Path("spool", "*.cmd"))
			if len(files) == 0 {
				time.Sleep(time.Millisecond)
				continue
			}
			var c protocol.Command
			if err := config.ReadJSON(files[0], &c); err != nil {
				t.Error(err)
			}
			config.WriteJSON(strings.TrimSuffix(files[0], ".cmd")+".reply", reply{})
			got <- &c
			return
		}
	}()
	var out bytes.Buffer
	if err := run(ctx, line, console{in: strings.NewReader(""), out: &out}); err != nil {
		t.Errorf("%v: %v", line, err)
		cancel()
	}
	c := <-got
	if c == nil {
		t.Fatalf("%v: nothing was sent", line)
	}
	return c
}

func TestTaskTextAndOptions(t *testing.T) {
	for _, c := range []struct {
		line            []string
		profile, prompt string
	}{
		{[]string{"-profile", "node", "o/r", "fix"}, "node", "fix"},
		{[]string{"o/r", "fix", "-profile", "node"}, "node", "fix"},
		{[]string{"o/r", "--profile=node", "fix"}, "node", "fix"},
		{[]string{"o/r", "- one\n- two"}, "", "- one\n- two"},
		{[]string{"o/r", "-x is broken"}, "", "-x is broken"},
		{[]string{"o/r", "-profile is broken"}, "", "-profile is broken"},
		{[]string{"o/r", "-profile=node is broken", "-profile", "go"}, "go", "-profile=node is broken"},
		{[]string{"o/r", "--verbose"}, "", "--verbose"},
		{[]string{"o/r", "--", "-h"}, "", "-h"},
		{[]string{"-profile", "go", "--", "o/r", "-profile"}, "go", "-profile"},
		{[]string{"o/r", "-"}, "", "-"},
	} {
		got := sentBy(t, append([]string{"task", "start"}, c.line...))
		if got.Type != protocol.Start || got.Repo != "o/r" || got.Profile != c.profile || got.Prompt != c.prompt {
			t.Errorf("%q: %+v", c.line, got)
		}
	}
	for _, c := range []struct{ line, prompt string }{{"t1|-f also", "-f also"}, {"t1|--|--help", "--help"}, {"t1|plain", "plain"}} {
		got := sentBy(t, append([]string{"task", "send"}, strings.Split(c.line, "|")...))
		if got.Type != protocol.Message || got.TaskID != "t1" || got.Prompt != c.prompt {
			t.Errorf("%s: %+v", c.line, got)
		}
	}
}

func TestLogsOptionAfterwards(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	for _, line := range [][]string{{"logs", "-f"}, {"logs", "--f"}, {"logs"}} {
		c, _ := typing("")
		if err := run(context.Background(), line, c); err == nil || !strings.Contains(err.Error(), "no log yet") {
			t.Errorf("%v: %v", line, err)
		}
	}
}
