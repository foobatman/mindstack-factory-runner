// Package sandbox is the boundary around the microVM tool. Only its
// implementations know which tool runs the machines.
package sandbox

import (
	"context"
	"io"
)

// Spec describes one microVM.
type Spec struct {
	Name        string
	Volume      string // named task volume, mounted at TaskMount; empty for none
	CPUs        int
	DiskMiB     int // size of a new task volume; 0 for the release's size
	MemoryMiB   int
	Network     Network
	GitHubToken string // never enters the guest; a placeholder does
}

// TaskMount is where the task volume appears in the guest.
const TaskMount = "/task"

// ExecSpec is one process to run in the guest.
type ExecSpec struct {
	Argv      []string
	User      string
	Dir       string
	Env       map[string]string
	Stdin     []byte
	Stdout    io.Writer
	Stderr    io.Writer
	Interrupt <-chan struct{} // closing it sends SIGINT
	// Typed gives the process a terminal, and types at it what is sent. Everything
	// it prints then goes to Stdout. It must not be used with Stdin.
	Typed <-chan []byte
}

// VM is a running microVM.
type VM interface {
	Exec(ctx context.Context, e ExecSpec) (exitCode int, err error)
	ReadFile(ctx context.Context, path string, max int64) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte) error
	// Stop shuts the machine down and discards its system disk.
	Stop(ctx context.Context) error
}

// Provider creates and removes microVMs.
type Provider interface {
	Create(ctx context.Context, s Spec) (VM, error)
	RemoveVolume(ctx context.Context, name string) error
	// Cleanup removes machines left behind by an earlier runner process.
	Cleanup(ctx context.Context, prefix string) error
}
