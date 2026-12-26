//go:build darwin

// Command trial is a throwaway: can a Go program built without an Apple
// Developer account keep a signing key in the Secure Enclave?
package main

/*
#include <stdint.h>
int32_t sekey_create(uint8_t *out, int32_t cap);
int32_t sekey_public(const uint8_t *blob, int32_t n, uint8_t *out, int32_t cap);
int32_t sekey_sign(const uint8_t *blob, int32_t n, const uint8_t *msg, int32_t msgLen, uint8_t *out, int32_t cap);
*/
import "C"

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"
)

// build tells one build from another, to see whether a key outlives an upgrade.
var build = "1"

func ptr(b []byte) *C.uint8_t { return (*C.uint8_t)(unsafe.Pointer(&b[0])) }

func create(path string) error {
	out := make([]byte, 4096)
	n := C.sekey_create(ptr(out), C.int32_t(len(out)))
	if n <= 0 {
		return errors.New("could not create a key")
	}
	return os.WriteFile(path, out[:n], 0o600)
}

// check loads the key, signs, and verifies with Go's own crypto.
func check(path string) error {
	blob, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	pub := make([]byte, 512)
	n := C.sekey_public(ptr(blob), C.int32_t(len(blob)), ptr(pub), C.int32_t(len(pub)))
	if n <= 0 {
		return errors.New("could not load the key")
	}
	key, err := x509.ParsePKIXPublicKey(pub[:n])
	if err != nil {
		return err
	}
	msg := []byte("factory-request-v1\ntrial " + time.Now().String())
	sig := make([]byte, 128)
	start := time.Now()
	s := C.sekey_sign(ptr(blob), C.int32_t(len(blob)), ptr(msg), C.int32_t(len(msg)), ptr(sig), C.int32_t(len(sig)))
	if s <= 0 {
		return errors.New("could not sign")
	}
	took := time.Since(start)
	sum := sha256.Sum256(msg)
	if ec, ok := key.(*ecdsa.PublicKey); !ok || !ecdsa.VerifyASN1(ec, sum[:], sig[:s]) {
		return errors.New("Go does not accept the signature")
	}
	fmt.Printf("ok: build %s, blob %d bytes, signed in %s\n", build, len(blob), took.Round(time.Millisecond))
	return nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Println("usage: trial create|check|loop <blob file>")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "create":
		err = create(os.Args[2])
	case "check":
		err = check(os.Args[2])
	case "loop": // two minutes, to lock the screen during
		for range 24 {
			fmt.Print(time.Now().Format(time.TimeOnly), " ")
			if e := check(os.Args[2]); e != nil {
				fmt.Println("FAILED:", e)
				err = e
			}
			time.Sleep(5 * time.Second)
		}
	default:
		err = errors.New("unknown command")
	}
	if err != nil {
		fmt.Println("FAILED:", err)
		os.Exit(1)
	}
}
