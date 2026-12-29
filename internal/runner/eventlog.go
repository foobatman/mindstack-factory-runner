package runner

// A task's event log, traces/<task>/events.jsonl: one event per line. The
// runner may die while writing it, so a line that cannot be read is passed over
// and never stands in the way of the lines after it.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"unicode/utf8"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

const (
	maxHeaderBytes = 200
	// maxQuestionBytes leaves room in protocol.MaxEventBytes for the rest of
	// a question event.
	maxQuestionBytes = protocol.MaxEventBytes - 1024
)

func (m *Manager) appendEvent(e protocol.Event) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := m.openTrace(e.TaskID, "events.jsonl")
	if err != nil {
		return err
	}
	defer f.Close()
	// Never write onto the end of a partial line.
	if partial(f.Name()) {
		line = append([]byte{'\n'}, line...)
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// partial reports whether the file ends part way through a line.
func partial(name string) bool {
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return false
	}
	last := make([]byte, 1)
	_, err = f.ReadAt(last, info.Size()-1)
	return err == nil && last[0] != '\n'
}

// ReadEvents calls next for each readable event of a task until it returns
// false. A task with no log has no events.
func ReadEvents(dir config.Dir, id string, next func(protocol.Event) bool) error {
	f, err := os.Open(dir.Path("traces", id, "events.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		var e protocol.Event
		if json.Unmarshal(line, &e) == nil && !next(e) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// lastEvent is the highest event number in a task's log.
func (m *Manager) lastEvent(id string) (n int) {
	err := ReadEvents(m.Dir, id, func(e protocol.Event) bool {
		n = max(n, e.N)
		return true
	})
	if err != nil {
		m.Log.Error("event log", "task", id, "error", err)
	}
	return n
}

// shorten returns a round of questions small enough to send, with the same
// number of questions and options. It depends only on the round, so the runner
// can tell which option a shortened label stands for.
func shorten(q []protocol.Question) []protocol.Question {
	out := q
	for limit := 4096; limit >= 16; limit /= 2 {
		if b, err := json.Marshal(out); err != nil || len(b) <= maxQuestionBytes {
			break
		}
		out = slices.Clone(q)
		for i := range out {
			x := &out[i]
			x.Header = cut(x.Header, limit)
			// Numbered, so that two long texts with the same start stay distinct,
			// for people and, for labels, for matching the answer.
			if len(x.Question) > limit {
				x.Question = fmt.Sprintf("%s… [%d]", cut(x.Question, limit), i+1)
			}
			x.Options = slices.Clone(x.Options)
			for j := range x.Options {
				o := &x.Options[j]
				if len(o.Label) > limit {
					o.Label = fmt.Sprintf("%s… [%d]", cut(o.Label, limit), j+1)
				}
				o.Description = cut(o.Description, limit)
			}
		}
	}
	return out
}

// cut returns at most n bytes of s without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
