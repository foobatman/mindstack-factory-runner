package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"
)

func cmd(seq uint64, id string) *Command {
	return &Command{ID: id, RunnerID: "r1", Seq: seq, Expires: time.Now().Add(time.Minute),
		Type: Start, TaskID: "t1", Repo: "o/r", Branch: "factory/t1-x", Prompt: "do it"}
}

func TestVerify(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	v := &Verifier{RunnerID: "r1", Key: &key.PublicKey}
	sign := func(c *Command, k *ecdsa.PrivateKey) *Envelope {
		e, err := Sign(c, k)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	good := sign(cmd(5, "a"), key)
	if _, err := v.Verify(good); err != nil {
		t.Fatal(err)
	}
	expired := cmd(6, "b")
	expired.Expires = time.Now().Add(-time.Second)
	wrongRunner := cmd(7, "c")
	wrongRunner.RunnerID = "r2"
	longLived := cmd(8, "d")
	longLived.Expires = time.Now().Add(time.Hour)
	for name, e := range map[string]*Envelope{
		"replay":       good,
		"old sequence": sign(cmd(4, "e"), key),
		"same id":      sign(cmd(9, "a"), key),
		"wrong key":    sign(cmd(10, "f"), other),
		"expired":      sign(expired, key),
		"wrong runner": sign(wrongRunner, key),
		"long lived":   sign(longLived, key),
	} {
		if _, err := v.Verify(e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDecodeRejects(t *testing.T) {
	for name, s := range map[string]string{
		"unknown field": `{"type":"stop","task_id":"t1","shell":"rm -rf /"}`,
		"unknown type":  `{"type":"exec","task_id":"t1"}`,
		"bad task id":   `{"type":"stop","task_id":"../x"}`,
		"bad branch":    `{"type":"start","task_id":"t1","repo":"o/r","branch":"main","prompt":"p"}`,
		"bad repo":      `{"type":"start","task_id":"t1","repo":"../../etc","branch":"factory/x","prompt":"p"}`,
		"trailing":      `{"type":"stop","task_id":"t1"}{}`,
	} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
