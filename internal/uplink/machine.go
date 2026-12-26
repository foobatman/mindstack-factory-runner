package uplink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// hardwareID reads this computer's own id. Tests replace it.
var hardwareID = func() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
		return platformUUID(string(out)), err
	case "linux":
		b, err := os.ReadFile("/etc/machine-id")
		return string(b), err
	}
	return "", errors.New("not supported")
}

var platformUUIDRe = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([^"]+)"`)

// platformUUID finds the hardware id in ioreg's output.
func platformUUID(ioreg string) string {
	if m := platformUUIDRe.FindStringSubmatch(ioreg); m != nil {
		return m[1]
	}
	return ""
}

// machineHash identifies this computer without saying which it is, or is empty
// if its id cannot be read.
func machineHash() string {
	id, err := hardwareID()
	if id = strings.TrimSpace(id); err != nil || id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("factory-machine-v1\n" + id))
	return hex.EncodeToString(sum[:])
}
