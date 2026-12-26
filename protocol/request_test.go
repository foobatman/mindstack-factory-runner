package protocol

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"testing"
	"time"
)

func TestVerifyRequest(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Now()
	body := []byte(`{"a":1}`)
	signed := func() *http.Request {
		r, _ := http.NewRequest("POST", "http://x"+PathSync, bytes.NewReader(body))
		if err := SignRequest(r, body, "r1", key, now); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if _, err := VerifyRequest(signed(), body, &key.PublicKey, now); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*http.Request)
		body   []byte
		key    *ecdsa.PublicKey
		at     time.Time
	}{
		{name: "other body", body: []byte(`{"a":2}`)},
		{name: "other path", change: func(r *http.Request) { r.URL.Path = PathEvents }},
		{name: "other method", change: func(r *http.Request) { r.Method = "PUT" }},
		{name: "other runner", change: func(r *http.Request) { r.Header.Set(HeaderRunner, "r2") }},
		{name: "other nonce", change: func(r *http.Request) { r.Header.Set(HeaderNonce, "00000000000000000000000000000000") }},
		{name: "other key", key: &other.PublicKey},
		{name: "too old", at: now.Add(MaxClockSkew + time.Minute)},
		{name: "from the future", at: now.Add(-MaxClockSkew - time.Minute)},
		{name: "unsigned", change: func(r *http.Request) { r.Header = http.Header{} }},
	}
	for _, tc := range tests {
		r := signed()
		if tc.change != nil {
			tc.change(r)
		}
		b, k, at := body, &key.PublicKey, now
		if tc.body != nil {
			b = tc.body
		}
		if tc.key != nil {
			k = tc.key
		}
		if !tc.at.IsZero() {
			at = tc.at
		}
		if _, err := VerifyRequest(r, b, k, at); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
}
