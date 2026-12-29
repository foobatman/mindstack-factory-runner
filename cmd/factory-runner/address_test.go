package main

import (
	"context"
	"strings"
	"testing"
)

// builtFor makes this a build with a control plane built in.
func builtFor(t *testing.T, url, pin string) {
	t.Helper()
	oldURL, oldPin := builtinURL, builtinPin
	builtinURL, builtinPin = url, pin
	t.Cleanup(func() { builtinURL, builtinPin = oldURL, oldPin })
}

func TestControlPlaneAddress(t *testing.T) {
	const home, other = "https://factory.example.com", "https://other.example.com"
	pin, pin2 := strings.Repeat("a", 43), strings.Repeat("b", 43)
	for name, c := range map[string]struct {
		builtURL, builtPin, url, key string
		wantURL, wantPin             string // empty: an error
		warns                        bool
	}{
		"nothing known":                  {},
		"no key":                         {url: home},
		"no address":                     {key: pin},
		"given":                          {url: home + "/", key: pin, wantURL: home, wantPin: pin, warns: true},
		"a short fingerprint":            {url: home, key: "ab12:cd34"},
		"built in":                       {builtURL: home, builtPin: pin, wantURL: home, wantPin: pin},
		"built in, its address given":    {builtURL: home, builtPin: pin, url: home + "/", wantURL: home, wantPin: pin},
		"built in, both given":           {builtURL: home, builtPin: pin, url: home, key: pin, wantURL: home, wantPin: pin},
		"built in, another one":          {builtURL: home, builtPin: pin, url: other, key: pin2, wantURL: other, wantPin: pin2, warns: true},
		"built in, another key":          {builtURL: home, builtPin: pin, url: home, key: pin2, wantURL: home, wantPin: pin2, warns: true},
		"built in, another without key":  {builtURL: home, builtPin: pin, url: other},
		"built in, another key only":     {builtURL: home, builtPin: pin, key: pin2},
		"built with an address, no key":  {builtURL: home},
		"built with an address, bad key": {builtURL: home, builtPin: "x"},
		"plain http":                     {url: "http://factory.example.com", key: pin},
	} {
		t.Run(name, func(t *testing.T) {
			builtFor(t, c.builtURL, c.builtPin)
			url, got, warning, err := controlPlane(c.url, c.key)
			if (err != nil) != (c.wantURL == "") || url != c.wantURL || got != c.wantPin || (warning != "") != c.warns {
				t.Errorf("%q %q, warning %q, error %v", url, got, warning, err)
			}
		})
	}
}

func TestEnrollWarnsAboutAnotherControlPlane(t *testing.T) {
	_, cp := freshMac(t)
	builtFor(t, "https://factory.example.com", strings.Repeat("a", 43))
	c, out := typing("n\n")
	run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, c)
	has(t, out.String(), "not the control plane this program was built for, https://factory.example.com", "Connect? [y/N]")
}

func TestEnrollWithTheBuiltInControlPlane(t *testing.T) {
	dir, cp := freshMac(t)
	builtFor(t, cp.url, cp.pin())
	c, out := typing("y\n")
	if err := run(context.Background(), []string{"enroll", "CODE"}, c); err != nil || !isEnrolled(t, dir) {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "built for") {
		t.Errorf("a warning: %s", out)
	}
	if strings.Contains(out.String(), trustTheMessage) {
		t.Errorf("nothing came from a message: %s", out)
	}
}
