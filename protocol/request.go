package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Headers that authenticate a runner's request.
const (
	HeaderRunner    = "Factory-Runner"
	HeaderTime      = "Factory-Time"
	HeaderNonce     = "Factory-Nonce"
	HeaderSignature = "Factory-Signature"
)

// MaxClockSkew is how far a request's time may differ from the server's.
const MaxClockSkew = 5 * time.Minute

// What VerifyRequest refuses a request for. Both are an *Error, ready to send.
var (
	ErrBadSignature = &Error{Code: CodeBadSignature, Message: "the request signature is missing or wrong"}
	ErrClockSkew    = &Error{Code: CodeClockSkew, Message: "the request time is too far from this server's clock"}
)

// requestDigest covers everything that changes what a request does, so a
// captured signature cannot be moved to another path or body. The first line
// keeps a signature made for anything else from passing as a request's.
func requestDigest(method, path, runnerID, unix, nonce string, body []byte) []byte {
	b := sha256.Sum256(body)
	s := sha256.Sum256(fmt.Appendf(nil, "factory-request-v1\n%s\n%s\n%s\n%s\n%s\n%s", method, path, runnerID, unix, nonce, hex.EncodeToString(b[:])))
	return s[:]
}

// SignRequest adds the runner's signature to a request with the given body. The
// runner id is empty when enrolling.
func SignRequest(r *http.Request, body []byte, runnerID string, key *ecdsa.PrivateKey, now time.Time) error {
	n := make([]byte, 16)
	if _, err := rand.Read(n); err != nil {
		return err
	}
	unix, nonce := strconv.FormatInt(now.Unix(), 10), hex.EncodeToString(n)
	sig, err := ecdsa.SignASN1(rand.Reader, key, requestDigest(r.Method, r.URL.Path, runnerID, unix, nonce, body))
	if err != nil {
		return err
	}
	r.Header.Set(HeaderRunner, runnerID)
	r.Header.Set(HeaderTime, unix)
	r.Header.Set(HeaderNonce, nonce)
	r.Header.Set(HeaderSignature, base64.StdEncoding.EncodeToString(sig))
	return nil
}

// VerifyRequest checks a signature and the request's age, and returns the nonce.
// It fails with ErrBadSignature or ErrClockSkew, the second only if the request
// is properly signed.
// The caller must refuse a nonce it has seen within MaxClockSkew of now.
func VerifyRequest(r *http.Request, body []byte, key *ecdsa.PublicKey, now time.Time) (string, error) {
	unix, nonce := r.Header.Get(HeaderTime), r.Header.Get(HeaderNonce)
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get(HeaderSignature))
	if err != nil || len(nonce) != 32 ||
		!ecdsa.VerifyASN1(key, requestDigest(r.Method, r.URL.Path, r.Header.Get(HeaderRunner), unix, nonce, body), sig) {
		return "", ErrBadSignature
	}
	sec, err := strconv.ParseInt(unix, 10, 64)
	if err != nil {
		return "", ErrBadSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > MaxClockSkew || d < -MaxClockSkew {
		return "", ErrClockSkew
	}
	return nonce, nil
}

// MarshalPublicKey encodes a public key for enrollment.
func MarshalPublicKey(k *ecdsa.PublicKey) ([]byte, error) { return x509.MarshalPKIXPublicKey(k) }

// ParsePublicKey decodes a public key and accepts only ECDSA P-256.
func ParsePublicKey(der []byte) (*ecdsa.PublicKey, error) {
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	e, ok := k.(*ecdsa.PublicKey)
	if !ok || e.Curve != elliptic.P256() {
		return nil, errors.New("key is not ECDSA P-256")
	}
	return e, nil
}
