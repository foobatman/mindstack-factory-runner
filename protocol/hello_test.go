package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
)

func TestHelloProvesKeyAndAddress(t *testing.T) {
	const address, nonce = "https://factory.example.com", "0123456789abcdef0123456789abcdef"
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := MarshalPublicKey(&key.PublicKey)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	otherDER, _ := MarshalPublicKey(&other.PublicKey)
	pin := KeyPin(der)
	answer := func(key *ecdsa.PrivateKey, der []byte, digest []byte) HelloResponse {
		sig, err := ecdsa.SignASN1(rand.Reader, key, digest)
		if err != nil {
			t.Fatal(err)
		}
		return HelloResponse{ControlKey: der, Address: address, Signature: sig}
	}
	good := answer(key, der, HelloDigest(address, nonce))
	if err := good.Verify(pin, address, nonce); err != nil {
		t.Fatal(err)
	}

	changed := good
	changed.Signature = append([]byte{}, good.Signature...)
	changed.Signature[len(changed.Signature)-1] ^= 1
	relayed := answer(key, der, HelloDigest("https://real.example.com", nonce))
	relayed.Address = "https://real.example.com"
	lying := relayed
	lying.Address = address
	for name, r := range map[string]HelloResponse{
		"another key":                            answer(other, otherDER, HelloDigest(address, nonce)),
		"the right key without its signature":    answer(other, der, HelloDigest(address, nonce)),
		"an answer for another nonce":            answer(key, der, HelloDigest(address, strings.Repeat("0", 32))),
		"passed on from another address":         relayed,
		"passed on, with the address changed":    lying,
		"a changed signature":                    changed,
		"a signature that was made of a command": answer(key, der, CommandDigest([]byte(address+"\n"+nonce))),
		"no key":                                 {Address: address, Signature: good.Signature},
	} {
		if r.Verify(pin, address, nonce) == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if good.Verify("", address, nonce) == nil {
		t.Error("accepted without a pin")
	}
}

func TestHelloForms(t *testing.T) {
	// The other repository computes these too.
	if got := KeyPin([]byte("abc")); got != "ungWv48Bz-pBQUDeXa4iI7ADYaOWF3qctBD_YfIAFa0" {
		t.Error(got)
	}
	// SHA-256 of "factory-identity-v1\na\nb"
	if got := hex.EncodeToString(HelloDigest("a", "b")); got != "3cc5a302c8a454d1cd942f70ee691d7f8af10f3ad4f24a38c5b786713d0c86c6" {
		t.Error(got)
	}
	for nonce, want := range map[string]bool{
		strings.Repeat("0a", 16): true, "": false, strings.Repeat("0", 31): false, strings.Repeat("0", 33): false,
		strings.Repeat("g", 32): false, strings.Repeat("0", 31) + "\n": false,
	} {
		if ValidNonce(nonce) != want {
			t.Errorf("%q: want %v", nonce, want)
		}
	}
}
