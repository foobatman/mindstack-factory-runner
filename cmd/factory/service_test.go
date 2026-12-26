package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
)

func TestOneRunnerAtATime(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	if runnerRunning(dir) {
		t.Fatal("running before anything started")
	}
	lock, err := lockRunner(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !runnerRunning(dir) {
		t.Error("a held lock is not seen as running")
	}
	if _, err := lockRunner(dir); !errors.Is(err, errRunning) {
		t.Errorf("second runner: %v", err)
	}
	lock.Close()
	if runnerRunning(dir) {
		t.Error("still running after the lock was released")
	}
}

func TestWaitingRunnerStaysOutOfSetup(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	during, err := lockSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer during.Close()
	_, _, err = tryReady(context.Background(), dir, true)
	if err == nil || !strings.Contains(err.Error(), "setup is running") {
		t.Fatalf("started during setup: %v", err)
	}
	if runnerRunning(dir) {
		t.Error("kept the runner lock")
	}
}

func TestLogIsCapped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner.log")
	l, err := openLog(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	line := []byte(strings.Repeat("x", 39) + "\n")
	for range 20 {
		if _, err := l.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{path, path + ".1"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Size() > 100 {
			t.Errorf("%s is %d bytes", p, st.Size())
		}
	}
}

func TestFromHomebrew(t *testing.T) {
	for path, want := range map[string]bool{
		"/opt/homebrew/Cellar/factory-runner/0.1.0-rc.7/bin/factory": true,
		"/opt/homebrew/Cellar/other/0.1.0/bin/factory":               false,
		"/Users/x/mindstack-factory-runner/factory":                  false,
	} {
		if got := fromHomebrew(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
}

// A note can quote the guest, so it stays on its row and sends no escapes.
func TestTaskLineIsSafe(t *testing.T) {
	line := taskLine(runner.Task{ID: "t1", State: runner.Failed, Repo: "o/r", Note: "bad\x1b[2J\nt2  done\r\u009b31m"})
	if strings.ContainsAny(line, "\x1b\n\r\u009b") {
		t.Errorf("%q", line)
	}
}
