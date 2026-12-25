package protocol

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Envelope is a command as sent over the network. The signature covers the
// exact payload bytes. ECDSA P-256 with SHA-256 matches AWS KMS ECC_NIST_P256.
type Envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"` // ASN.1 DER
}

// Sign encodes and signs a command.
func Sign(c *Command, key *ecdsa.PrivateKey) (*Envelope, error) {
	p, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(p)
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		return nil, err
	}
	return &Envelope{Payload: p, Signature: sig}, nil
}

// MaxLifetime is the longest a command may stay valid.
const MaxLifetime = 5 * time.Minute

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
// number and command ID are all acceptable.
func (v *Verifier) Verify(e *Envelope) (*Command, error) {
	if v.Key == nil {
		return nil, errors.New("no control plane key configured")
	}
	sum := sha256.Sum256(e.Payload)
	if !ecdsa.VerifyASN1(v.Key, sum[:], e.Signature) {
		return nil, errors.New("bad signature")
	}
	c, err := Decode(e.Payload)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}
	switch {
	case c.RunnerID != v.RunnerID:
		return nil, fmt.Errorf("command is for runner %q", c.RunnerID)
	case !now.Before(c.Expires):
		return nil, errors.New("command expired")
	case c.Expires.Sub(now) > MaxLifetime+time.Minute:
		return nil, errors.New("command lifetime too long")
	case c.ID == "":
		return nil, errors.New("command has no id")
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
		return nil, errors.New("replayed or out-of-order command")
	}
	v.seen[c.ID] = c.Expires
	v.lastSeq = c.Seq
	return c, nil
}
