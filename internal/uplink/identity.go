// Package uplink is the runner's link to the control plane. The runner makes
// every connection; nothing connects to the Mac.
//
// The control plane is trusted to choose work, not to widen what a task may do:
// commands are checked by protocol.Verifier and then by the task manager.
package uplink

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// keyName is the device private key in the secrets folder. It never leaves the Mac.
const keyName = "device-key"

// Identity is what enrollment gave this Mac.
type Identity struct {
	URL        string `json:"url"`
	RunnerID   string `json:"runner_id"`
	Owner      string `json:"owner"`
	ControlKey []byte `json:"control_key"` // verifies commands
}

func identityPath(dir config.Dir) string { return dir.Path("config", "control-plane.json") }

// Load returns this Mac's identity, or nil if it is not enrolled.
func Load(dir config.Dir) (*Identity, error) {
	var id Identity
	err := config.ReadJSON(identityPath(dir), &id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// Remove forgets the control plane and deletes the device key.
func Remove(dir config.Dir) error {
	for _, p := range []string{identityPath(dir), statePath(dir), dir.Path("secrets", keyName)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// CheckURL accepts an https address, or plain http to this computer only, so
// that commands, events and the enrollment code never cross a network unencrypted.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", fmt.Errorf("%q is not a control plane address such as https://factory.example.com", raw)
	}
	ip := net.ParseIP(u.Hostname())
	local := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", errors.New("the control plane address must use https (http is allowed for this computer only)")
	}
	return u.Scheme + "://" + u.Host, nil
}

// httpClient never follows redirects: a signed request goes only where the
// runner was enrolled.
func httpClient() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Enroll exchanges a one-time code for an identity and saves it. It makes a new
// device key each time.
func Enroll(ctx context.Context, dir config.Dir, address, code, version string) (*Identity, error) {
	base, err := CheckURL(address)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	public, err := protocol.MarshalPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	name, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(protocol.EnrollRequest{Code: strings.TrimSpace(code), PublicKey: public, Name: name, Version: version})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+protocol.PathEnroll, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var out protocol.EnrollResponse
	if err := do(httpClient(), req, &out); err != nil {
		return nil, err
	}
	if _, err := protocol.ParsePublicKey(out.ControlKey); err != nil {
		return nil, fmt.Errorf("control plane key: %w", err)
	}
	if out.RunnerID == "" {
		return nil, errors.New("the control plane sent no runner id")
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	id := &Identity{URL: base, RunnerID: out.RunnerID, Owner: out.Owner, ControlKey: out.ControlKey}
	if err := dir.SetSecret(keyName, base64.StdEncoding.EncodeToString(der)); err != nil {
		return nil, err
	}
	return id, config.WriteJSON(identityPath(dir), id)
}

func deviceKey(dir config.Dir) (*ecdsa.PrivateKey, error) {
	s, err := dir.Secret(keyName)
	if err != nil {
		return nil, err
	}
	der, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(der) == 0 {
		return nil, errors.New("the device key is missing or damaged: enroll again")
	}
	return x509.ParseECPrivateKey(der)
}

// statusError is an answer other than 200.
type statusError struct {
	code int
	text string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("control plane answered %d: %s", e.code, e.text)
}

// do sends a request and decodes a capped JSON reply.
func do(c *http.Client, req *http.Request, out any) error {
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, protocol.MaxBodyBytes+1))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		// The text is printed and logged, so keep it short and on one line.
		text := strings.Map(func(r rune) rune {
			if r < 32 || (r >= 127 && r < 160) {
				return ' '
			}
			return r
		}, string(b[:min(len(b), 200)]))
		return &statusError{res.StatusCode, strings.TrimSpace(text)}
	}
	if len(b) > protocol.MaxBodyBytes {
		return errors.New("control plane reply is too large")
	}
	return json.Unmarshal(b, out)
}
