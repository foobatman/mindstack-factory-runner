package protocol

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
)

// HelloRequest asks a control plane to prove who it is, before a runner sends it
// a one-time code. It is not signed: the runner is nobody yet.
type HelloRequest struct {
	Nonce string `json:"nonce"` // see ValidNonce; new for every request
}

// HelloResponse is the proof. The address is signed too, so that a server at
// another one cannot pass the question on and give the answer as its own.
type HelloResponse struct {
	ControlKey []byte `json:"control_key"` // PKIX DER
	Address    string `json:"address"`     // where runners reach this control plane
	Signature  []byte `json:"signature"`   // ASN.1 DER, of HelloDigest
}

var nonceRe = regexp.MustCompile(`\A[0-9a-f]{32}\z`)

// ValidNonce reports whether a HelloRequest's nonce has the right form.
func ValidNonce(nonce string) bool { return nonceRe.MatchString(nonce) }

// HelloDigest is what the signature covers. The first line keeps it from passing
// as a command's, which the same key signs.
func HelloDigest(address, nonce string) []byte {
	sum := sha256.Sum256([]byte("factory-identity-v1\n" + address + "\n" + nonce))
	return sum[:]
}

// KeyPin names a public key for programs to compare: its whole SHA-256, in a
// form that can be copied into a command line. Fingerprint is the one for people.
func KeyPin(der []byte) string {
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ErrOtherAddress means that the control plane is the right one but says that
// it is reached at another address.
var ErrOtherAddress = errors.New("the control plane is reached at another address")

// ErrOtherKey means that another control plane answered, or something that is none.
var ErrOtherKey = errors.New("the control plane has another key than the expected one")

// Verify checks that the answer comes from the control plane with the key that
// pin names, and was given for this address and nonce.
func (r *HelloResponse) Verify(pin, address, nonce string) error {
	if subtle.ConstantTimeCompare([]byte(KeyPin(r.ControlKey)), []byte(pin)) != 1 {
		return ErrOtherKey
	}
	key, err := ParsePublicKey(r.ControlKey)
	if err != nil {
		return fmt.Errorf("control plane key: %w", err)
	}
	if !ecdsa.VerifyASN1(key, HelloDigest(r.Address, nonce), r.Signature) {
		return errors.New("the control plane did not prove that it has its key")
	}
	if r.Address != address {
		return ErrOtherAddress
	}
	return nil
}
