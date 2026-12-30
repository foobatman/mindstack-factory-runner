package sandbox

import (
	"fmt"
	"slices"
)

// Host is one site the guest may reach over HTTPS.
type Host struct {
	Name string // exact name, or "*.suffix"
	// Inspect means the filter terminates TLS. It is off for Anthropic so
	// the filter never reads the Claude token or conversations.
	Inspect bool
}

// Network is a deny-by-default allowlist.
type Network struct{ Hosts []Host }

func inspect(names ...string) (h []Host) {
	for _, n := range names {
		h = append(h, Host{n, true})
	}
	return h
}

func direct(names ...string) (h []Host) {
	for _, n := range names {
		h = append(h, Host{n, false})
	}
	return h
}

// The highest set of sites this release permits.
var (
	anthropicHosts = direct("api.anthropic.com", "platform.claude.com")
	baseHosts      = append(slices.Clone(anthropicHosts), inspect("github.com", "api.github.com", "codeload.github.com",
		"objects.githubusercontent.com", "raw.githubusercontent.com",
		"release-assets.githubusercontent.com")...)
	profiles = map[string][]Host{
		"":       nil,
		"base":   nil,
		"login":  direct("claude.ai", "claude.com", "sso.claude.com"),
		"node":   inspect("registry.npmjs.org", "registry.yarnpkg.com"),
		"python": inspect("pypi.org", "files.pythonhosted.org"),
		"go":     inspect("proxy.golang.org", "sum.golang.org"),
	}
)

// ChatNetwork is for a task without a repository: Claude itself, and no other site.
func ChatNetwork() Network { return Network{Hosts: slices.Clone(anthropicHosts)} }

// NetworkFor returns the base allowlist plus a named profile.
func NetworkFor(profile string) (Network, error) {
	extra, ok := profiles[profile]
	if !ok {
		return Network{}, fmt.Errorf("unknown network profile %q", profile)
	}
	return Network{Hosts: append(slices.Clone(baseHosts), extra...)}, nil
}

// Bypass lists the hosts whose TLS is not inspected.
func (n Network) Bypass() (names []string) {
	for _, h := range n.Hosts {
		if !h.Inspect {
			names = append(names, h.Name)
		}
	}
	return names
}
