package msb

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
	"syscall"
	"time"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/image"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
)

// BuildImage provisions the factory image without Docker: it sets up an Ubuntu
// microVM, exports its filesystem and loads that as a local image. This machine
// has public network access and holds no secrets.
func (p *Provider) BuildImage(ctx context.Context, dir config.Dir, out io.Writer) error {
	// Two builds would share one machine name, and the second would remove the
	// first one's machine halfway through.
	lock, err := os.OpenFile(dir.Path("logs", "build.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("an image build is already running")
	}
	// The name must not start with "mf-": a starting runner removes those.
	sb, err := m.CreateSandbox(ctx, "factory-build",
		m.WithImage(image.Base),
		m.WithCPUs(4), m.WithMemory(4096), m.WithOCIUpperSize(16*1024),
		m.WithNetwork(m.NetworkPolicy.FromProfiles(m.NetworkProfilePublic)),
		m.WithMaxDuration(2*time.Hour),
		m.WithReplace())
	if err != nil {
		return err
	}
	v := &vm{sb}
	defer v.Stop(context.Background())

	// okExit is the highest exit status that still counts as success.
	runUpTo := func(okExit int, stdout io.Writer, argv ...string) error {
		code, err := v.Exec(ctx, sandbox.ExecSpec{Argv: argv, User: "root", Stdout: stdout, Stderr: out,
			Env: map[string]string{
				"CLAUDE_CODE_VERSION": image.ClaudeCodeVersion,
				"PLAYWRIGHT_VERSION":  image.PlaywrightVersion,
				"HOME":                "/root",
				"PATH":                "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
			}})
		if err != nil || code < 0 || code > okExit {
			return fmt.Errorf("%v failed: exit %d %v", argv, code, err)
		}
		return nil
	}
	run := func(stdout io.Writer, argv ...string) error { return runUpTo(0, stdout, argv...) }
	for name, data := range image.Files {
		if err := run(out, "mkdir", "-p", path.Dir(name)); err != nil {
			return err
		}
		if err := v.WriteFile(ctx, name, data); err != nil {
			return err
		}
	}
	if err := v.WriteFile(ctx, "/root/provision.sh", image.Provision); err != nil {
		return err
	}
	if err := run(out, "bash", "/root/provision.sh"); err != nil {
		return err
	}

	layer, err := os.CreateTemp(dir.Path("vms"), "layer-*.tar")
	if err != nil {
		return err
	}
	defer os.Remove(layer.Name())
	defer layer.Close()
	fmt.Fprintln(out, "exporting the filesystem…")
	sum := sha256.New()
	w := &checked{w: io.MultiWriter(layer, sum)}
	// GNU tar exits 1 when something changed while it was read, which the
	// kernel's own directories always may. Real failures exit 2.
	if err := runUpTo(1, w, "tar", "-C", "/", "--one-file-system", "--numeric-owner", "--xattrs",
		"--exclude=./proc/*", "--exclude=./sys/*", "--exclude=./dev/*", "--exclude=./run/*",
		"--exclude=./tmp/*", "--exclude=./.msb", "--exclude=./root/provision.sh", "-cf", "-", "."); err != nil {
		return err
	}
	if w.err != nil {
		return fmt.Errorf("write image: %w", w.err)
	}

	archive := layer.Name() + ".image"
	defer os.Remove(archive)
	if err := writeArchive(archive, layer, "sha256:"+hex.EncodeToString(sum.Sum(nil))); err != nil {
		return err
	}
	fmt.Fprintln(out, "loading the image…")
	_, err = m.Image.Load(ctx, archive, image.Tag)
	return err
}

// checked remembers a write error, which Exec does not report.
type checked struct {
	w   io.Writer
	err error
}

// Write implements io.Writer and keeps the first error.
func (c *checked) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, err := c.w.Write(p)
	c.err = err
	return n, err
}

// writeArchive wraps one filesystem layer in the Docker archive format.
func writeArchive(dest string, layer *os.File, diffID string) error {
	cfg, err := json.Marshal(map[string]any{
		"architecture": runtime.GOARCH,
		"os":           "linux",
		"config": map[string]any{
			"Env": []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"},
			"Cmd": []string{"/bin/bash"},
		},
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{diffID}},
	})
	if err != nil {
		return err
	}
	manifest, err := json.Marshal([]map[string]any{{"Config": "config.json", "RepoTags": []string{image.Tag}, "Layers": []string{"layer.tar"}}})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	size, err := layer.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := layer.Seek(0, io.SeekStart); err != nil {
		return err
	}
	for _, e := range []struct {
		name string
		size int64
		r    io.Reader
	}{
		{"manifest.json", int64(len(manifest)), bytes.NewReader(manifest)},
		{"config.json", int64(len(cfg)), bytes.NewReader(cfg)},
		{"layer.tar", size, layer},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: e.size}); err != nil {
			return err
		}
		if _, err := io.Copy(tw, e.r); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return f.Close()
}

// HasImage reports whether the factory image is built.
func (p *Provider) HasImage(ctx context.Context) bool {
	_, err := m.Image.Get(ctx, image.Tag)
	return err == nil
}
