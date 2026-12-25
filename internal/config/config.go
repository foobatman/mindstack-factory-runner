// Package config owns the runner's folder, ~/.mindstack-factory.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Limits built into the release. Neither the config file nor the control plane
// can raise them.
const (
	MaxTasksLargeMac = 8 // 32 GB or more
	MaxTasksSmallMac = 4
	TaskMemoryMiB    = 4096
	TaskCPUs         = 2
	TaskDiskMiB      = 40 * 1024
	MaxRunLength     = 2 * time.Hour
	DefaultRunLength = time.Hour
	QuestionHold     = 5 * time.Minute
	ExitGrace        = 30 * time.Second
	StopGrace        = 10 * time.Second
	MaxAttempts      = 2
	MaxQueued        = 50
)

// MaxTasks is the slot limit for a Mac with the given memory.
func MaxTasks(totalMiB uint64) int {
	if totalMiB >= 32*1024 {
		return MaxTasksLargeMac
	}
	return MaxTasksSmallMac
}

// Config is the developer-editable part of the runner's settings.
type Config struct {
	Repos     []string `json:"repos"`      // approved owner/name
	TaskLimit int      `json:"task_limit"` // 0 means the release maximum
}

// Slots is the effective running-task limit.
func (c Config) Slots(totalMiB uint64) int {
	max := MaxTasks(totalMiB)
	if c.TaskLimit > 0 && c.TaskLimit < max {
		return c.TaskLimit
	}
	return max
}

// RepoApproved reports whether the developer approved repo during setup.
func (c Config) RepoApproved(repo string) bool {
	return slices.ContainsFunc(c.Repos, func(r string) bool { return strings.EqualFold(r, repo) })
}

// Dir is the runner's folder.
type Dir string

// Open creates the folder tree with owner-only permissions. FACTORY_HOME
// overrides the location, for tests.
func Open() (Dir, error) {
	root := os.Getenv("FACTORY_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".mindstack-factory")
	}
	d := Dir(root)
	for _, sub := range []string{"", "config", "traces", "logs", "vms", "secrets", "tasks", "spool"} {
		p := filepath.Join(root, sub)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return "", err
		}
		if err := os.Chmod(p, 0o700); err != nil {
			return "", err
		}
	}
	return d, nil
}

// Path joins parts under the runner's folder.
func (d Dir) Path(parts ...string) string {
	return filepath.Join(append([]string{string(d)}, parts...)...)
}

// Load reads the config; a missing file is an empty config.
func (d Dir) Load() (Config, error) {
	var c Config
	err := ReadJSON(d.Path("config", "config.json"), &c)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	return c, err
}

// Save writes the config.
func (d Dir) Save(c Config) error { return WriteJSON(d.Path("config", "config.json"), c) }

// Secret reads a stored secret. A missing secret is an empty string.
func (d Dir) Secret(name string) (string, error) {
	b, err := os.ReadFile(d.Path("secrets", name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

// SetSecret stores a secret readable only by the developer.
func (d Dir) SetSecret(name, value string) error {
	return writeFile(d.Path("secrets", name), []byte(value+"\n"))
}

// ReadJSON decodes a JSON file.
func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// WriteJSON replaces a JSON file atomically.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(b, '\n'))
}

// writeFile writes through a temporary file, so readers never see a partial one.
// The file is readable only by its owner.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
