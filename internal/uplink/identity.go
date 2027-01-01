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
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// keyName is the device private key in the secrets folder. It never leaves the Mac.
const keyName = "device-key"

// pendingName is an enrollment that has had no answer yet, also in the secrets
// folder.
const pendingName = "pending-enrollment"

// Identity is what enrollment gave this Mac.
type Identity struct {
	URL        string `json:"url"`
	RunnerID   string `json:"runner_id"`
	Owner      string `json:"owner"`
	ControlKey []byte `json:"control_key"` // verifies commands
	// Machine is a hash of the hardware id of the Mac that enrolled, or empty if
	// it could not be read.
	Machine string `json:"machine,omitempty"`
}

// Copied reports whether this folder was enrolled on another Mac. Two Macs must
// not use one identity. If the hardware id cannot be read, it is not known to be
// a copy.
func (id *Identity) Copied() bool { return id.Machine != "" && otherMachine(id.Machine, machineHash()) }

// same reports whether both are one enrollment, reached at one address.
func (id *Identity) same(other *Identity) bool {
	return id.RunnerID == other.RunnerID && id.URL == other.URL
}

// MayBeCopied reports that Copied cannot tell, because a hardware id could not
// be read when this folder was enrolled or cannot be now.
func (id *Identity) MayBeCopied() bool { return id.Machine == "" || machineHash() == "" }

// otherMachine compares two results of machineHash, either of which may be
// unknown.
func otherMachine(a, b string) bool { return a != "" && b != "" && a != b }

// Why a runner that is enrolled does not connect.
const (
	CopiedProblem    = "this folder was copied from another Mac: run factory runner unenroll, then enroll"
	DuplicateProblem = "another runner took over this Mac's connection: its folder was probably copied. " +
		"Stop the other one and restart this one, or run factory runner unenroll, then enroll"
)

// Problem says why this Mac will not connect although it is enrolled, or
// nothing.
func Problem(dir config.Dir, id *Identity) string {
	if id.Copied() {
		return CopiedProblem
	}
	var s state
	if config.ReadJSON(statePath(dir), &s) == nil && s.RunnerID == id.RunnerID && s.Duplicate {
		return DuplicateProblem
	}
	return ""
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

// Remove forgets the control plane, deletes the device key and clears what
// "status" says about an earlier disconnection.
func Remove(dir config.Dir) error {
	if err := forget(dir); err != nil {
		return err
	}
	return remove(statusPath(dir), unenrollingPath(dir))
}

// forget ends the enrollment but keeps what "status" says about it. The other
// files are of no use without the identity, but the identity is of no use without
// them either, so they stay if it does.
func forget(dir config.Dir) error {
	if err := remove(identityPath(dir)); err != nil {
		return err
	}
	return remove(statePath(dir), dir.Path("secrets", keyName))
}

// remove deletes files that may be missing. One that cannot be deleted does not
// keep the others.
func remove(paths ...string) error {
	var errs []error
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// unenrollNote says that the owner is disconnecting this Mac. A running runner
// may hear that it was revoked before unenroll has its answer, and must not
// report that as news.
type unenrollNote struct {
	RunnerID string    `json:"runner_id"`
	At       time.Time `json:"at"`
}

func unenrollingPath(dir config.Dir) string {
	return dir.Path("config", "control-plane-unenrolling.json")
}

// unenrolling reports whether the owner is disconnecting this enrollment now. A
// note that an interrupted unenroll left behind soon stops counting.
func unenrolling(dir config.Dir, runnerID string) bool {
	var n unenrollNote
	if config.ReadJSON(unenrollingPath(dir), &n) != nil {
		return false
	}
	age := time.Since(n.At)
	return n.RunnerID == runnerID && age > -time.Minute && age < time.Minute
}

// CheckURL accepts an https address, or plain http to this computer only, so
// that commands, events and the enrollment code never cross a network unencrypted.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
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

// pending is an enrollment under way. The server may have accepted it although
// the reply was lost, and then it knows this key: only the same key with the same
// code gets the reply again.
type pending struct {
	URL     string `json:"url"`
	Code    string `json:"code"` // a hash: the code itself is not kept
	Machine string `json:"machine,omitempty"`
	Key     []byte `json:"key"`
}

// pendingKey returns the key to enroll with. It is saved before it is used, and
// replaces that of any other enrollment.
func pendingKey(dir config.Dir, base, code string) (*ecdsa.PrivateKey, error) {
	// People type a code with or without its hyphens, in either case.
	sum := sha256.Sum256([]byte("factory-code-v1\n" + strings.ToUpper(strings.ReplaceAll(code, "-", ""))))
	want := pending{URL: base, Code: hex.EncodeToString(sum[:]), Machine: machineHash()}
	saved, err := dir.Secret(pendingName)
	if err != nil {
		return nil, err
	}
	var p pending
	if json.Unmarshal([]byte(saved), &p) == nil && p.URL == want.URL && p.Code == want.Code && !otherMachine(p.Machine, want.Machine) {
		if key, err := x509.ParseECPrivateKey(p.Key); err == nil {
			return key, nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	if want.Key, err = x509.MarshalECPrivateKey(key); err != nil {
		return nil, err
	}
	b, err := json.Marshal(want)
	if err != nil {
		return nil, err
	}
	return key, dir.SetSecret(pendingName, string(b))
}

func discardPending(dir config.Dir) error {
	err := os.Remove(dir.Path("secrets", pendingName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Enrollment is the result of enrolling.
type Enrollment struct {
	*Identity
	// Replaced is the name of the Mac this one took the place of, or will once
	// it is approved, if any.
	Replaced string
	// Awaiting means that an operator has to approve this Mac first.
	Awaiting bool
}

var runnerIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// challenge has the server at base prove that it is the control plane whose key
// pin names, and returns that key. Nothing secret is sent.
func challenge(ctx context.Context, base, pin string) ([]byte, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	nonce := hex.EncodeToString(random)
	body, err := json.Marshal(protocol.HelloRequest{Nonce: nonce})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+protocol.PathHello, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var out protocol.HelloResponse
	_, err = do(httpClient(), req, &out)
	if refusal(err) == protocol.CodeBadRequest { // it knows no such call
		return nil, fmt.Errorf("%s cannot prove who it is: update the control plane first", base)
	}
	if err != nil && refusal(err) == "" {
		return nil, fmt.Errorf("%s cannot be reached: %s", base, reason(err))
	}
	if err != nil {
		return nil, err
	}
	switch err := out.Verify(pin, base, nonce); {
	case errors.Is(err, protocol.ErrOtherAddress):
		return nil, fmt.Errorf("the control plane says that it is reached at %s, not at %s", oneLine(out.Address, 200), base)
	case err != nil:
		return nil, fmt.Errorf("the server at %s is not the control plane you want to connect to: %w", base, err)
	}
	return out.ControlKey, nil
}

// Enroll exchanges a one-time code for an identity and saves it. The code is only
// sent to a server that has the key pin names: see protocol.KeyPin. If the reply is
// lost, calling it again with the same code and address completes the enrollment.
func Enroll(ctx context.Context, dir config.Dir, address, pin, code, version string) (*Enrollment, error) {
	base, err := CheckURL(address)
	if err != nil {
		return nil, err
	}
	control, err := challenge(ctx, base, pin)
	if err != nil {
		return nil, fmt.Errorf("%w (the code was not sent)", err)
	}
	code = strings.TrimSpace(code)
	key, err := pendingKey(dir, base, code)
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
	in := protocol.EnrollRequest{Code: code, PublicKey: public, Name: name, Version: version, Protocol: protocol.Version,
		ControlPin: protocol.KeyPin(control)}
	var out protocol.EnrollResponse
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if clock, err := post(ctx, httpClient(), base, "", key, protocol.PathEnroll, in, &out); err != nil {
		if c := refusal(err); c == protocol.CodeBadCode || c == protocol.CodeRevoked {
			err = errors.Join(err, discardPending(dir))
		} else if c == protocol.CodeClockSkew {
			err = fmt.Errorf("%s: %w", clockRefusal(clock), err)
		} else if c == "" {
			err = fmt.Errorf("%w (the reply may only have been lost: try again with the same code)", err)
		}
		return nil, err
	}
	if !bytes.Equal(out.ControlKey, control) {
		return nil, errors.New("the control plane answered with another key than the one it proved to have")
	}
	if !runnerIDRe.MatchString(out.RunnerID) {
		return nil, errors.New("the control plane sent no usable runner id")
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	id := &Identity{URL: base, RunnerID: out.RunnerID, Owner: oneLine(out.Owner, 200), ControlKey: control, Machine: machineHash()}
	if err := dir.SetSecret(keyName, base64.StdEncoding.EncodeToString(der)); err != nil {
		return nil, err
	}
	if err := remove(statusPath(dir)); err != nil { // it is about an earlier enrollment
		return nil, err
	}
	if out.AwaitingApproval { // the link writes it too, so an error does not matter
		config.WriteJSON(statusPath(dir), Status{RunnerID: id.RunnerID, Awaiting: true})
	}
	if err := config.WriteJSON(identityPath(dir), id); err != nil {
		return nil, err
	}
	return &Enrollment{Identity: id, Replaced: oneLine(out.Replaced, 200), Awaiting: out.AwaitingApproval}, discardPending(dir)
}

// Revoke tells the control plane to stop trusting this Mac. It must not be used
// on a copied folder: it would cut off the Mac the folder came from. A runner
// that was revoked already is a success.
func Revoke(ctx context.Context, dir config.Dir, id *Identity) error {
	key, err := deviceKey(dir)
	if err != nil {
		return err
	}
	return revoke(ctx, dir, id, key)
}

func revoke(ctx context.Context, dir config.Dir, id *Identity, key *ecdsa.PrivateKey) error {
	// Without the note the owner may be told what they know. That is no reason
	// not to disconnect.
	config.WriteJSON(unenrollingPath(dir), unenrollNote{RunnerID: id.RunnerID, At: time.Now()})
	called, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out struct{}
	_, err := post(called, httpClient(), id.URL, id.RunnerID, key, protocol.PathUnenroll, struct{}{}, &out)
	if ctx.Err() != nil { // the owner changed their mind
		return errors.Join(err, remove(unenrollingPath(dir)))
	}
	if refusal(err) == protocol.CodeRevoked {
		return nil
	}
	return err
}

// Fingerprint is that of this Mac's own key, for its owner to read to the
// operator who approves it.
func Fingerprint(dir config.Dir) (string, error) {
	key, err := deviceKey(dir)
	if err != nil {
		return "", err
	}
	public, err := protocol.MarshalPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	return protocol.Fingerprint(public), nil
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
	status  int
	refused *protocol.Error // nil if something else answered, such as a proxy
	text    string
}

func (e *statusError) Error() string {
	if e.refused != nil {
		return "the control plane refused: " + e.refused.Error()
	}
	return fmt.Sprintf("the control plane address answered %d: %s", e.status, e.text)
}

// refusal is the code the control plane refused a request with, or empty.
func refusal(err error) protocol.ErrorCode {
	var e *statusError
	if errors.As(err, &e) && e.refused != nil {
		return e.refused.Code
	}
	return ""
}

// oneLine makes text from the server fit to print and log: short, on one line
// and without control characters.
func oneLine(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || (r >= 127 && r < 160) {
			return ' '
		}
		return r
	}, s[:min(len(s), n)])
	return strings.TrimSpace(strings.ToValidUTF8(s, ""))
}

// post sends one signed request and decodes the reply. The Clock is nil if the
// control plane did not answer or its reply does not tell.
func post(ctx context.Context, c *http.Client, base, runnerID string, key *ecdsa.PrivateKey, path string, in, out any) (*Clock, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := protocol.SignRequest(req, body, runnerID, key, time.Now()); err != nil {
		return nil, err
	}
	return do(c, req, out)
}

// do sends a request and decodes a capped JSON reply.
func do(c *http.Client, req *http.Request, out any) (*Clock, error) {
	start := time.Now()
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	received := time.Now()
	var clock *Clock
	if ahead, ok := clockAhead(res.Header.Get("Date"), received, received.Round(0).Sub(start.Round(0)), received.Sub(start)); ok {
		clock = &Clock{Ahead: int(ahead / time.Second), At: received}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, protocol.MaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		var refused protocol.Error
		if json.Unmarshal(b, &refused) == nil && refused.Code != "" {
			refused.Code = protocol.ErrorCode(oneLine(string(refused.Code), 40))
			refused.Message = oneLine(refused.Message, 300)
			return clock, &statusError{status: res.StatusCode, refused: &refused}
		}
		return nil, &statusError{status: res.StatusCode, text: oneLine(string(b), 200)}
	}
	if len(b) > protocol.MaxBodyBytes {
		return nil, errors.New("control plane reply is too large")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return nil, err
	}
	return clock, nil
}
