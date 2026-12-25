// Package image holds the files baked into the microVM image.
package image

import _ "embed"

// Tag is the local name of the built image. Change it when the files change.
const Tag = "mindstack/factory:v3"

// Base is the Ubuntu 24.04 image index, pinned by digest (ARM and Intel).
const Base = "docker.io/library/ubuntu@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09"

// Versions pinned by this release.
const (
	ClaudeCodeVersion = "2.1.358"
	PlaywrightVersion = "1.66.1"
)

//go:embed provision.sh
var Provision []byte

// Files are copied into the image at these paths, owned by root.
var Files = map[string][]byte{
	"/opt/factory/guest.py":                  Guest,
	"/opt/factory/mcp.json":                  MCPConfig,
	"/etc/claude-code/managed-settings.json": ManagedSettings,
	"/etc/claude-code/CLAUDE.md":             Instructions,
}

//go:embed guest.py
var Guest []byte

//go:embed mcp.json
var MCPConfig []byte

//go:embed managed-settings.json
var ManagedSettings []byte

//go:embed instructions.md
var Instructions []byte
