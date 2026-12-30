// Package msb runs microVMs with microsandbox. Nothing outside this package
// knows which tool is used.
package msb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/image"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
)

// Version is the pinned microsandbox release.
const Version = "0.8.7"

// Provider implements sandbox.Provider.
type Provider struct{}

// Setup keeps everything microsandbox stores inside the runner's folder and
// installs the pinned runtime if it is missing.
func Setup(ctx context.Context, dir config.Dir) (*Provider, error) {
	if err := os.Setenv("MSB_HOME", dir.Path("vms")); err != nil {
		return nil, err
	}
	opts, err := runtimeOptions(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	if _, err := m.EnsureRuntime(ctx, m.RuntimeConfig{}, opts); err != nil {
		return nil, fmt.Errorf("install microsandbox runtime: %w", err)
	}
	return &Provider{}, nil
}

// shutdownWait is how long a guest has to shut down before it is killed. A
// clean shutdown writes the guest's cached data to the task volume; killing the
// machine loses it, and with it the task's uncommitted work and conversation.
const shutdownWait = 30 * time.Second

var githubHosts = []string{"github.com", "api.github.com", "codeload.github.com"}

// network translates the allowlist. Everything else is denied in both
// directions, including the Mac, private networks and metadata addresses. A
// site's own rule also lets its name be looked up; there is no rule for DNS in
// general, because a lookup of any name could carry data to that name's owner.
func network(n sandbox.Network) *m.NetworkConfig {
	c := &m.NetworkConfig{
		DefaultEgress:  m.PolicyActionDeny,
		DefaultIngress: m.PolicyActionDeny,
		TLS:            &m.TLSConfig{Bypass: n.Bypass()},
		// Strict mode refuses named sites it cannot inspect, which would
		// force the filter to read Anthropic traffic. factory runner verify checks
		// that the allowlist still holds without it.
		DisableStrict: true,
	}
	for _, h := range n.Hosts {
		c.Rules = append(c.Rules, m.PolicyRule{
			Action: m.PolicyActionAllow, Direction: m.PolicyDirectionEgress,
			Destination: h.Name, Protocol: m.PolicyProtocolTCP, Port: "443",
		})
	}
	return c
}

// Create boots a microVM from the factory image. No host folder is shared.
func (p *Provider) Create(ctx context.Context, s sandbox.Spec) (sandbox.VM, error) {
	opts := []m.SandboxOption{
		m.WithImage(image.Tag),
		m.WithPullPolicy(m.PullPolicyNever),
		m.WithCPUs(uint8(s.CPUs)),
		m.WithMemory(uint32(s.MemoryMiB)),
		m.WithNetwork(network(s.Network)),
		m.WithMaxDuration(config.MaxRunLength + time.Hour),
		m.WithReplace(),
	}
	if s.Volume != "" {
		exists, err := volumeExists(ctx, s.Volume)
		if err != nil {
			return nil, fmt.Errorf("look for the task disk: %w", err)
		}
		opts = append(opts, m.WithMounts(map[string]m.MountConfig{
			sandbox.TaskMount: taskDisk(s.Volume, s.DiskMiB, exists),
		}))
	}
	if s.GitHubToken != "" {
		headers := true
		opts = append(opts, m.WithSecrets(m.Secret.Env("GH_TOKEN", s.GitHubToken, m.SecretEnvOptions{
			Allow:        githubHosts,
			Substitution: m.SecretSubstitution{Headers: &headers, HeaderFields: []string{"authorization"}},
		})))
	}
	sb, err := m.CreateSandbox(ctx, s.Name, opts...)
	if err != nil {
		return nil, err
	}
	return &vm{sb}, nil
}

// taskDisk mounts a task's volume. A new one gets size, by default
// config.TaskDiskMiB. An existing one keeps the size it was made with, because
// microsandbox refuses it if another is asked for, and an earlier release made
// larger ones.
func taskDisk(name string, size int, exists bool) m.MountConfig {
	if exists {
		return m.Mount.Named(name, m.MountOptions{})
	}
	if size == 0 {
		size = config.TaskDiskMiB
	}
	return m.Mount.NamedWith(name, m.MountOptions{}, m.NamedVolumeOptions{
		Mode: m.NamedVolumeEnsureExists, Kind: m.VolumeKindDisk, SizeMiB: uint32(size),
	})
}

func volumeExists(ctx context.Context, name string) (bool, error) {
	v, err := m.VolumeLocal()
	if err != nil {
		return false, err
	}
	_, err = v.Get(ctx, name)
	if m.IsKind(err, m.ErrVolumeNotFound) {
		return false, nil
	}
	return err == nil, err
}

// RemoveVolume deletes a task volume.
func (p *Provider) RemoveVolume(ctx context.Context, name string) error {
	v, err := m.VolumeLocal()
	if err != nil {
		return err
	}
	if err := v.Remove(ctx, name); err != nil && !m.IsKind(err, m.ErrVolumeNotFound) {
		return err
	}
	return nil
}

// Cleanup removes microVMs left by an earlier runner process.
func (p *Provider) Cleanup(ctx context.Context, prefix string) error {
	var errs []error
	var cursor []m.SandboxListOption
	for {
		page, err := m.ListSandboxesWith(ctx, cursor...)
		if err != nil {
			return err
		}
		for _, sb := range page.Sandboxes {
			if strings.HasPrefix(sb.Name(), prefix) {
				errs = append(errs, sb.Destroy(ctx, m.WithDestroyTimeout(shutdownWait)))
			}
		}
		if page.NextCursor == nil {
			return errors.Join(errs...)
		}
		cursor = []m.SandboxListOption{m.WithListCursor(*page.NextCursor)}
	}
}

// vm is one running microsandbox machine.
type vm struct{ sb *m.Sandbox }

// Exec runs a process over microsandbox's own channel; no port is involved.
func (v *vm) Exec(ctx context.Context, e sandbox.ExecSpec) (int, error) {
	opts := []m.ExecOption{m.WithExecUser(e.User), m.WithExecEnv(e.Env)}
	if e.Dir != "" {
		opts = append(opts, m.WithExecCwd(e.Dir))
	}
	if len(e.Stdin) > 0 {
		opts = append(opts, m.WithExecStdinBytes(e.Stdin))
	}
	if e.Typed != nil {
		opts = append(opts, m.WithExecTTY(true), m.WithExecStdinPipe())
	}
	h, err := v.sb.ExecStream(ctx, e.Argv[0], e.Argv[1:], opts...)
	if err != nil {
		return -1, err
	}
	defer h.Close()

	// Receiving carries on after ctx ends, long enough to kill the process.
	recv, stopRecv := context.WithCancel(context.Background())
	defer stopRecv()
	done := make(chan struct{})
	defer close(done)
	if e.Typed != nil {
		keys := h.TakeStdin()
		go func() {
			defer keys.Close()
			for {
				select {
				case b := <-e.Typed:
					if _, err := keys.Write(b); err != nil {
						return // the process ended, or its microVM did
					}
				case <-done:
					return
				}
			}
		}()
	}
	go func() {
		interrupt := e.Interrupt
		for {
			select {
			case <-interrupt:
				h.Signal(recv, int(syscall.SIGINT))
				interrupt = nil
			case <-ctx.Done():
				h.Kill(recv)
				select {
				case <-time.After(15 * time.Second):
					stopRecv()
				case <-done:
				}
				return
			case <-done:
				return
			}
		}
	}()

	code := -1
	for {
		ev, err := h.Recv(recv)
		if err != nil {
			return code, errors.Join(ctx.Err(), err)
		}
		switch ev.Kind {
		case m.ExecEventStdout:
			write(e.Stdout, ev.Data)
		case m.ExecEventStderr:
			write(e.Stderr, ev.Data)
		case m.ExecEventExited:
			code = ev.ExitCode
		case m.ExecEventFailed:
			return code, fmt.Errorf("could not start %s: %v", e.Argv[0], ev.Failure)
		case m.ExecEventDone:
			return code, ctx.Err()
		}
	}
}

func write(w io.Writer, b []byte) {
	if w != nil {
		w.Write(b)
	}
}

// readWait is how long copying one guest file may take. It leaves most of the
// minute that a finished task has for copying its conversation and stopping.
const readWait = 20 * time.Second

// ReadFile copies one guest file, refusing anything larger than max. The size
// the guest reports proves nothing: a file can grow, and some report none. So
// the limit also holds while reading. Some files never end, hence readWait.
func (v *vm) ReadFile(ctx context.Context, path string, max int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, readWait)
	defer cancel()
	st, err := v.sb.FS().Stat(ctx, path)
	if err != nil {
		return nil, err
	}
	if st.Kind != m.FsEntryKindFile {
		return nil, fmt.Errorf("%s is not an ordinary file", path)
	}
	tooLarge := fmt.Errorf("%s is larger than %d bytes", path, max)
	if st.Size > max {
		return nil, tooLarge
	}
	r, err := v.sb.FS().ReadStream(ctx, path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var b []byte
	for {
		chunk, err := r.Recv(ctx)
		if err != nil {
			return nil, err
		}
		if chunk == nil {
			return b, nil
		}
		if int64(len(b)+len(chunk)) > max {
			return nil, tooLarge
		}
		b = append(b, chunk...)
	}
}

// WriteFile writes a guest file as root.
func (v *vm) WriteFile(ctx context.Context, path string, data []byte) error {
	return v.sb.FS().Write(ctx, path, data)
}

// Stop shuts the machine down and removes it. The task volume stays.
func (v *vm) Stop(ctx context.Context) error {
	err := v.sb.Destroy(ctx, m.WithDestroyTimeout(shutdownWait))
	return errors.Join(err, v.sb.Close())
}

// Attach connects the developer's terminal to a process, for sign-in.
func (p *Provider) Attach(ctx context.Context, s sandbox.VM, user string, env map[string]string, argv ...string) (int, error) {
	v, ok := s.(*vm)
	if !ok {
		return -1, errors.New("not a microsandbox machine")
	}
	return v.sb.AttachWith(ctx, argv[0], argv[1:], m.WithAttachUser(user), m.WithAttachEnv(env))
}
