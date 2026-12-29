package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

func TestAgentPlist(t *testing.T) {
	plist := agentPlist("/Users/a&b/<x>/factory-runner", "/tmp/a&b", "/logs/crash.log")
	for _, want := range []string{"<string>/Users/a&amp;b/&lt;x&gt;/factory-runner</string><string>start</string><string>-wait</string>",
		"<key>FACTORY_HOME</key><string>/tmp/a&amp;b</string>", "<integer>90</integer>", "<string>/logs/crash.log</string>"} {
		if !strings.Contains(plist, want) {
			t.Errorf("missing %q in\n%s", want, plist)
		}
	}
	for d := xml.NewDecoder(strings.NewReader(plist)); ; {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(agentPlist("/x", "", "/y"), "FACTORY_HOME") {
		t.Error("sets an empty FACTORY_HOME")
	}
}

func TestSetupSkipsTheCodeOnceEnrolled(t *testing.T) {
	ctx := context.Background()
	dir, cp := freshMac(t)
	c, _ := typing("y\n")
	if err := connectFirst(ctx, dir, cp.url, cp.pin(), "CODE", false, c); err != nil || !isEnrolled(t, dir) {
		t.Fatalf("the first time: %v", err)
	}
	c, out := typing("")
	if err := connectFirst(ctx, dir, cp.url, cp.pin(), "USED", false, c); err != nil || !strings.Contains(out.String(), "Already connected") {
		t.Errorf("again: %v: %s", err, out)
	}
	err := connectFirst(ctx, dir, "https://other.example.com", cp.pin(), "CODE", false, c)
	if err == nil || !strings.Contains(err.Error(), "unenroll") {
		t.Errorf("another control plane: %v", err)
	}
	if cp.called() != protocol.PathEnroll {
		t.Errorf("sent %s", cp.called())
	}
}

func TestSetupArguments(t *testing.T) {
	dir, cp := freshMac(t)
	c, _ := typing("")
	if err := run(context.Background(), []string{"setup", "-url", cp.url, "-key", cp.pin()}, c); err == nil || !strings.Contains(err.Error(), "the code is missing") {
		t.Errorf("no code: %v", err)
	}
	nobody := console{in: strings.NewReader("y\n"), out: &bytes.Buffer{}}
	if err := run(context.Background(), []string{"setup", "-url", cp.url, "-key", cp.pin(), "-yes", "CODE"}, nobody); err == nil || !strings.Contains(err.Error(), "in a terminal") {
		t.Errorf("no terminal: %v", err)
	}
	if cp.called() != "" || isEnrolled(t, dir) {
		t.Errorf("sent %s", cp.called())
	}
}

func TestRepositoriesAreNotMissingOnceEnrolled(t *testing.T) {
	dir, cp := freshMac(t)
	check := func(when string, want bool) {
		t.Helper()
		if got, err := needsRepository(dir); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", when, got, err, want)
		}
	}
	check("with repositories", false)
	if err := dir.Save(config.Config{}); err != nil {
		t.Fatal(err)
	}
	check("with none", true)
	connect(t, dir, cp)
	check("enrolled", false)
}

func TestUpdateLeavesOtherCopiesAlone(t *testing.T) {
	dir, _ := freshMac(t)
	if err := update(context.Background(), dir, io.Discard); err == nil || !strings.Contains(err.Error(), "not put there by the installer") {
		t.Errorf("%v", err)
	}
}

func TestFetchInstaller(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "script")
	}))
	defer web.Close()
	if b, err := fetchInstaller(context.Background(), web.URL+"/ok"); err != nil || string(b) != "script" {
		t.Errorf("%q %v", b, err)
	}
	if _, err := fetchInstaller(context.Background(), web.URL+"/gone"); err == nil {
		t.Error("accepted an error page")
	}
}
