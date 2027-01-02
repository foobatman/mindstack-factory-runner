package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// moves has the control plane answer at another address from now on.
func moves(t *testing.T, cp *fakeControlPlane) (url string) {
	t.Helper()
	web := httptest.NewServer(cp)
	t.Cleanup(web.Close)
	cp.url = web.URL
	return web.URL
}

// another is a control plane that knows nothing of this Mac.
func another(t *testing.T) *fakeControlPlane {
	t.Helper()
	_, cp := freshMac(t)
	return cp
}

// said runs "app address" and returns what it told the app.
func said(t *testing.T, run func(io.Writer) error) (all []appMessage, err error) {
	t.Helper()
	var out bytes.Buffer
	err = run(&out)
	for lines := bufio.NewScanner(&out); lines.Scan(); {
		var m appMessage
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			t.Fatalf("%s: %v", lines.Text(), err)
		}
		all = append(all, m)
	}
	return all, err
}

func outline(all []appMessage) string {
	var s []string
	for _, m := range all {
		switch {
		case m.Ask != "":
			s = append(s, m.Ask)
		case m.Problem != "":
			s = append(s, "problem")
		case m.Finished:
			s = append(s, "finished")
		}
	}
	return strings.Join(s, " ")
}

func TestAppAddress(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	old := cp.url
	url := moves(t, cp)
	// First without "http://", which makes it https, and then the one that it has.
	typed := strings.TrimPrefix(url, "http://") + "\n" + old + "\n" + url + "/\n"
	all, err := said(t, func(out io.Writer) error {
		return appAddress(context.Background(), dir, typedAt(t, typed), out)
	})
	if got := outline(all); err != nil || got != "address problem address problem address finished" {
		t.Fatalf("%v: %s %+v", err, got, all)
	}
	if all[1].Text != old {
		t.Errorf("shows %q first", all[1].Text)
	}
	if id, _ := uplink.Load(dir); id.URL != url {
		t.Errorf("saved %s", id.URL)
	}
	if cp.called() != protocol.PathEnroll {
		t.Errorf("sent %s", cp.called())
	}
	has(t, all[len(all)-1].Text, url)
}

// What the person is asked, and that the old one goes only after the new one took the code.
func TestAppSwitch(t *testing.T) {
	next := another(t)
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	saveTask(t, dir, runner.Task{ID: "is-running", State: runner.Running, Remote: true, RunnerID: "r1"})
	next.broken = true
	in, typing := io.Pipe()
	t.Cleanup(func() { typing.Close() })
	out, say := io.Pipe()
	ended := make(chan error, 1)
	go func() { ended <- appAddress(context.Background(), dir, in, say); say.Close() }()
	lines := bufio.NewScanner(out)
	hear := func() (m appMessage) {
		for lines.Scan() {
			m = appMessage{}
			json.Unmarshal(lines.Bytes(), &m)
			if m.Step == "" {
				return m
			}
		}
		t.Fatal("nothing more is said")
		return m
	}
	answer := func(s string) { io.WriteString(typing, strings.TrimSpace(s)+"\n") }

	hear()
	answer(next.url)
	if m := hear(); m.Ask != "connect" || !strings.Contains(m.Text, next.url) {
		t.Fatalf("for another control plane it says %+v", m)
	}
	answer(entered(next))
	m := hear()
	has(t, m.Text, "Connect this Mac", next.url, "leaves", cp.url, "1 task")
	answer("yes")
	if m := hear(); m.Problem == "" || cp.called() != protocol.PathEnroll {
		t.Fatalf("with a broken one: %+v, the old one was told %s", m, cp.called())
	}
	if id, _ := uplink.Load(dir); id.URL != cp.url {
		t.Fatalf("it left: %+v", id)
	}
	next.mu.Lock()
	next.broken = false
	next.mu.Unlock()
	if m := hear(); m.Ask != "connect" {
		t.Fatalf("does not ask again: %+v", m)
	}
	answer(entered(next))
	hear()
	answer("yes")
	if m := hear(); !m.Finished || !strings.Contains(m.Text, next.url) {
		t.Errorf("ends with %+v", m)
	}
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if id, _ := uplink.Load(dir); id.URL != next.url || cp.called() != protocol.PathEnroll+" "+protocol.PathUnenroll {
		t.Errorf("saved %+v, the old one was told %s", id, cp.called())
	}
}

func TestAppSwitchSaysThatTheOldOneWasNotTold(t *testing.T) {
	next := another(t)
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	cp.broken = true
	all, err := said(t, func(out io.Writer) error {
		return appAddress(context.Background(), dir, typedAt(t, next.url+"\n"+entered(next)+"yes\n"), out)
	})
	if err != nil || outline(all) != "address connect confirm finished" {
		t.Fatalf("%v %+v", err, all)
	}
	has(t, all[len(all)-1].Text, cp.url, "could not be told")
}

func TestAppAddressNeedsAConnection(t *testing.T) {
	dir, _ := freshMac(t)
	all, err := said(t, func(out io.Writer) error { return appAddress(context.Background(), dir, blocked(t), out) })
	if err == nil || outline(all) != "problem" {
		t.Errorf("%v %+v", err, all)
	}
}

func TestMoveCommand(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	url := moves(t, cp)
	c, out := typing("")
	if err := run(context.Background(), []string{"move", url}, c); err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), url)
	if id, _ := uplink.Load(dir); id.URL != url {
		t.Errorf("saved %s", id.URL)
	}
	stranger := httptest.NewServer(http.NotFoundHandler())
	defer stranger.Close()
	if err := run(context.Background(), []string{"move", stranger.URL}, c); err == nil {
		t.Error("moved to a server that is no control plane")
	}
}

func TestMoveCommandForAnotherControlPlane(t *testing.T) {
	next := another(t)
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	c, _ := typing("")
	err := run(context.Background(), []string{"move", next.url}, c)
	if err == nil {
		t.Fatal("no error")
	}
	has(t, err.Error(), next.url, "factory runner unenroll")
	if id, _ := uplink.Load(dir); id.URL != cp.url {
		t.Errorf("saved %s", id.URL)
	}
}
