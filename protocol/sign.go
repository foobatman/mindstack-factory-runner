package protocol

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Fingerprint is a short form of a public key for people to compare: the first
// 16 hex digits of its SHA-256, in groups of four.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := hex.EncodeToString(sum[:8])
	return strings.Join([]string{h[:4], h[4:8], h[8:12], h[12:]}, " ")
}

// Envelope is a command as sent over the network. The signature covers the
// digest from CommandDigest. ECDSA P-256 with SHA-256 matches AWS KMS ECC_NIST_P256.
type Envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"` // ASN.1 DER
}

// CommandDigest is what a command's signature covers. The first line keeps a
// signature made for anything else from passing as a command's.
func CommandDigest(payload []byte) []byte {
	sum := sha256.Sum256(append([]byte("factory-command-v1\n"), payload...))
	return sum[:]
}

// Sign encodes and signs a command.
func Sign(c *Command, key *ecdsa.PrivateKey) (*Envelope, error) {
	p, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	sig, err := ecdsa.SignASN1(rand.Reader, key, CommandDigest(p))
	if err != nil {
		return nil, err
	}
	return &Envelope{Payload: p, Signature: sig}, nil
}

// MaxLifetime is the longest a command may stay valid.
const MaxLifetime = 5 * time.Minute

// ErrNotCurrent marks a command refused only for its expiry: it is properly
// signed, addressed and numbered, but has expired or claims to be valid for too
// long. A late delivery or a wrong clock does that, so it is worth being sent
// again.
var ErrNotCurrent = errors.New("command is not current; check that the clocks agree")

// Verifier checks envelopes addressed to one runner and rejects replays.
type Verifier struct {
	RunnerID string
	Key      *ecdsa.PublicKey
	Now      func() time.Time

	mu      sync.Mutex
	lastSeq uint64
	seen    map[string]time.Time
}

// LastSeq is the highest sequence number accepted. Persist it across restarts.
func (v *Verifier) LastSeq() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.lastSeq
}

// SetLastSeq restores the persisted sequence number.
func (v *Verifier) SetLastSeq(n uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastSeq = n
}

// Verify returns the command if the signature, runner ID, expiry, sequence
// number and command ID are all acceptable. A refusal carries its AckCode: see
// CodeOf.
func (v *Verifier) Verify(e *Envelope) (*Command, error) {
	if v.Key == nil {
		return nil, errors.New("no control plane key configured")
	}
	if !ecdsa.VerifyASN1(v.Key, CommandDigest(e.Payload), e.Signature) {
		return nil, Refuse(AckRefusedCommand, "bad signature")
	}
	c, err := Decode(e.Payload)
	if err != nil {
		return nil, &CommandError{Code: AckRefusedCommand, Err: err}
	}
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}
	switch {
	case c.RunnerID != v.RunnerID:
		return nil, Refuse(AckRefusedCommand, "command is for runner %q", c.RunnerID)
	case c.ID == "":
		return nil, Refuse(AckRefusedCommand, "command has no id")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil {
		v.seen = map[string]time.Time{}
	}
	for id, exp := range v.seen {
		if now.After(exp) {
			delete(v.seen, id)
		}
	}
	if _, ok := v.seen[c.ID]; ok || c.Seq <= v.lastSeq {
		return nil, Refuse(AckReplayed, "replayed or out-of-order command")
	}
	// Last, so that ErrNotCurrent means nothing else was wrong.
	switch {
	case !now.Before(c.Expires):
		return nil, fmt.Errorf("command expired: %w", ErrNotCurrent)
	case c.Expires.Sub(now) > MaxLifetime+time.Minute:
		return nil, fmt.Errorf("command lifetime too long: %w", ErrNotCurrent)
	}
	v.seen[c.ID] = c.Expires
	v.lastSeq = c.Seq
	return c, nil
}
