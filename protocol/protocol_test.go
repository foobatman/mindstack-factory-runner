package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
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

func TestATaskNeedsNoRepository(t *testing.T) {
	if _, err := Decode([]byte(`{"type":"start","task_id":"t1","prompt":"p"}`)); err != nil {
		t.Error(err)
	}
}

func TestDecodeRejects(t *testing.T) {
	for name, s := range map[string]string{
		"unknown field":        `{"type":"stop","task_id":"t1","shell":"rm -rf /"}`,
		"unknown type":         `{"type":"exec","task_id":"t1"}`,
		"bad task id":          `{"type":"stop","task_id":"../x"}`,
		"bad branch":           `{"type":"start","task_id":"t1","repo":"o/r","branch":"main","prompt":"p"}`,
		"bad repo":             `{"type":"start","task_id":"t1","repo":"../../etc","branch":"factory/x","prompt":"p"}`,
		"repo without branch":  `{"type":"start","task_id":"t1","repo":"o/r","prompt":"p"}`,
		"branch without repo":  `{"type":"start","task_id":"t1","branch":"factory/x","prompt":"p"}`,
		"profile without repo": `{"type":"start","task_id":"t1","network_profile":"node","prompt":"p"}`,
		"token without repo":   `{"type":"start","task_id":"t1","github_token":"t","prompt":"p"}`,
		"trailing":             `{"type":"stop","task_id":"t1"}{}`,

		"approval of no repo":     `{"type":"approve_repo","task_id":"t1"}`,
		"approval of a bad repo":  `{"type":"approve_repo","task_id":"t1","repo":"../../etc"}`,
		"approval of every repo":  `{"type":"approve_repo","task_id":"t1","repo":"o/*"}`,
		"approval without a task": `{"type":"approve_repo","repo":"o/r"}`,
	} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDecodeApproval(t *testing.T) {
	c, err := Decode([]byte(`{"type":"approve_repo","task_id":"t1","repo":"o/r","attempt":1,"lease":"l"}`))
	if err != nil || c.Type != ApproveRepo || c.Repo != "o/r" {
		t.Errorf("%+v %v", c, err)
	}
}

func TestOnlyExpiryIsNotCurrent(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	v := &Verifier{RunnerID: "r1", Key: &key.PublicKey}
	v.SetLastSeq(5)
	at := func(seq uint64, expires time.Duration) *Command {
		c := cmd(seq, "x")
		c.Expires = time.Now().Add(expires)
		return c
	}
	wrongRunner := at(6, -time.Second)
	wrongRunner.RunnerID = "r2"
	for name, c := range map[string]struct {
		command    *Command
		notCurrent bool
	}{
		"expired":               {at(6, -time.Second), true},
		"long lived":            {at(6, time.Hour), true},
		"expired and replayed":  {at(5, -time.Second), false},
		"expired, wrong runner": {wrongRunner, false},
	} {
		e, err := Sign(c.command, key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.Verify(e); err == nil || errors.Is(err, ErrNotCurrent) != c.notCurrent {
			t.Errorf("%s: %v", name, err)
		}
	}
	if v.LastSeq() != 5 {
		t.Errorf("a refused command moved the sequence to %d", v.LastSeq())
	}
}

func TestRefusalsHaveCodes(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	v := &Verifier{RunnerID: "r1", Key: &key.PublicKey}
	v.SetLastSeq(5)
	wrongRunner := cmd(6, "a")
	wrongRunner.RunnerID = "r2"
	malformed := cmd(6, "b")
	malformed.Repo = "../etc"
	noID := cmd(6, "")
	for name, c := range map[string]struct {
		command *Command
		key     *ecdsa.PrivateKey
		want    AckCode
	}{
		"bad signature": {cmd(6, "c"), other, AckRefusedCommand},
		"wrong runner":  {wrongRunner, key, AckRefusedCommand},
		"malformed":     {malformed, key, AckRefusedCommand},
		"no id":         {noID, key, AckRefusedCommand},
		"replayed":      {cmd(5, "d"), key, AckReplayed},
	} {
		e, err := Sign(c.command, c.key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.Verify(e); CodeOf(err) != c.want {
			t.Errorf("%s: %q, want %q (%v)", name, CodeOf(err), c.want, err)
		}
	}
}

// A signature made for something else with the same key must not pass as a command.
func TestCommandSignatureIsLabelled(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	v := &Verifier{RunnerID: "r1", Key: &key.PublicKey}
	payload, _ := json.Marshal(cmd(1, "a"))
	for label, ok := range map[string]bool{"": false, "factory-request-v1\n": false, "factory-command-v1\n": true} {
		sum := sha256.Sum256(append([]byte(label), payload...))
		sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.Verify(&Envelope{Payload: payload, Signature: sig}); (err == nil) != ok {
			t.Errorf("label %q: %v", label, err)
		}
	}
}

func TestAnswerLimits(t *testing.T) {
	list := func(n int) []string { return slices.Repeat([]string{"a"}, n) }
	for name, c := range map[string]struct {
		answers map[string][]string
		ok      bool
	}{
		"one":            {map[string][]string{"1": {"a"}}, true},
		"every choice":   {map[string][]string{"1": list(MaxOptions + 1)}, true},
		"four questions": {map[string][]string{"1": {"a"}, "2": {"a"}, "3": {"a"}, "4": {"a"}}, true},
		"none":           {nil, false},
		"empty list":     {map[string][]string{"1": {}}, false},
		"too many":       {map[string][]string{"1": list(MaxOptions + 2)}, false},
		"five questions": {map[string][]string{"1": {"a"}, "2": {"a"}, "3": {"a"}, "4": {"a"}, "5": {"a"}}, false},
	} {
		err := (&Command{Type: Answer, TaskID: "t1", QuestionID: "q", Answers: c.answers}).Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
