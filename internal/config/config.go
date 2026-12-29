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
	"syscall"
	"time"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Limits built into the release. Neither the config file nor the control plane
// can raise them.
const (
	MaxTasksLargeMac = 8 // 32 GB or more
	MaxTasksSmallMac = 4
	TaskMemoryMiB    = 4096
	TaskCPUs         = 2
	TaskDiskMiB      = 40 * 1024
	// What tasks always leave the Mac: see MaxTasks and FreeDiskMiB.
	MemoryReserveMiB = 8 * 1024
	CPUReserve       = 2
	DiskReserveMiB   = 20 * 1024
	MaxRunLength     = 2 * time.Hour
	DefaultRunLength = time.Hour
	QuestionHold     = 5 * time.Minute
	ExitGrace        = 30 * time.Second
	StopGrace        = 10 * time.Second
	MaxAttempts      = 2
	MaxQueued        = 50
)

// MaxTasks is the slot limit for a Mac with the given memory and cores. Running
// tasks' limits together leave it MemoryReserveMiB and CPUReserve, because a
// microVM takes its memory as it goes, long after it has started. One task may
// always run, so that a small Mac is of some use.
func MaxTasks(totalMiB uint64, cpus int) int {
	release := MaxTasksSmallMac
	if totalMiB >= 32*1024 {
		release = MaxTasksLargeMac
	}
	memory := int((max(totalMiB, MemoryReserveMiB) - MemoryReserveMiB) / TaskMemoryMiB)
	return max(1, min(release, memory, (cpus-CPUReserve)/TaskCPUs))
}

// Config is the developer-editable part of the runner's settings.
type Config struct {
	Repos     []string `json:"repos"`      // approved owner/name
	TaskLimit int      `json:"task_limit"` // 0 means the release maximum
}

// Slots is the effective running-task limit.
func (c Config) Slots(totalMiB uint64, cpus int) int {
	max := MaxTasks(totalMiB, cpus)
	if c.TaskLimit > 0 && c.TaskLimit < max {
		return c.TaskLimit
	}
	return max
}

// RepoApproved reports whether repo was approved, on this Mac or at the control plane.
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

// ApproveRepo lets the runner work on a repository. The runner refuses tasks for
// any other, whoever sends them. added is false if it was approved already.
func (d Dir) ApproveRepo(name string) (added bool, err error) {
	if !protocol.ValidRepo(name) {
		return false, fmt.Errorf("%q is not an owner/name", name)
	}
	err = d.change(func(c *Config) {
		if added = !c.RepoApproved(name); added {
			c.Repos = append(c.Repos, name)
		}
	})
	return added && err == nil, err
}

// RemoveRepo takes an approval back.
func (d Dir) RemoveRepo(name string) error {
	return d.change(func(c *Config) {
		c.Repos = slices.DeleteFunc(c.Repos, func(r string) bool { return strings.EqualFold(r, name) })
	})
}

// change edits the config. The lock keeps another command, or the runner, from
// saving an older copy over the change. It ends when the file is closed, also if
// the process dies.
func (d Dir) change(f func(*Config)) error {
	l, err := os.OpenFile(d.Path("config", "config.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer l.Close()
	for err = syscall.EINTR; errors.Is(err, syscall.EINTR); {
		err = syscall.Flock(int(l.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		return err
	}
	c, err := d.Load()
	if err != nil {
		return err
	}
	f(&c)
	return d.Save(c)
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
