package uplink

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Whoever answers in place of the control plane must not get the code: it could
// be used at the real one.
func TestNoCodeForAnotherServer(t *testing.T) {
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	say := func(key func(*server) *ecdsa.PrivateKey, address func(*http.Request) string) func(*server) http.HandlerFunc {
		return func(s *server) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				var in protocol.HelloRequest
				json.NewDecoder(r.Body).Decode(&in)
				if !protocol.ValidNonce(in.Nonce) {
					t.Errorf("nonce %q", in.Nonce)
				}
				json.NewEncoder(w).Encode(proof(key(s), address(r), in.Nonce))
			}
		}
	}
	here := func(r *http.Request) string { return "http://" + r.Host }
	for name, c := range map[string]struct {
		hello func(*server) http.HandlerFunc
		want  string
	}{
		"another key": {say(func(*server) *ecdsa.PrivateKey { return other }, here), "not the control plane"},
		"another address": {say(func(s *server) *ecdsa.PrivateKey { return s.key },
			func(*http.Request) string { return "https://real.example.com\x1b[2J" }), "https://real.example.com"},
		"an old answer": {func(s *server) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(proof(s.key, here(r), strings.Repeat("0", 32)))
			}
		}, "not the control plane"},
		"an older control plane": {func(*server) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) { refuse(w, protocol.CodeBadRequest) }
		}, "update the control plane"},
		"something else": {func(*server) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }
		}, "code was not sent"},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir, url := unenrolled(t)
			s.hello = c.hello(s)
			_, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "code was not sent") {
				t.Errorf("error %v", err)
			}
			if err != nil && strings.ContainsRune(err.Error(), '\x1b') {
				t.Errorf("control characters: %q", err)
			}
			if len(s.requests()) != 0 {
				t.Error("the code was sent")
			}
			if id, err := Load(dir); id != nil || err != nil {
				t.Errorf("saved %v, %v", id, err)
			}
			if _, err := os.Stat(dir.Path("secrets", pendingName)); err == nil {
				t.Error("a key was saved")
			}
		})
	}
}

func TestEveryChallengeIsNew(t *testing.T) {
	s, dir, url := unenrolled(t)
	seen := map[string]bool{}
	s.hello = func(w http.ResponseWriter, r *http.Request) {
		var in protocol.HelloRequest
		json.NewDecoder(r.Body).Decode(&in)
		seen[in.Nonce] = true
		http.NotFound(w, r)
	}
	for range 3 {
		Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
	}
	if len(seen) != 3 {
		t.Errorf("%d different nonces in 3 calls", len(seen))
	}
}
