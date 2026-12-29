package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// OpenRaw opens what Claude Code wrote in one turn of a task, for people who look
// for a fault: its raw output, or its error output. Turn 0 is the last one. The files
// outlive the task.
func OpenRaw(dir config.Dir, id string, turn int, stderr bool) (*os.File, error) {
	none := fmt.Errorf("there is no output of Claude for task %q on this Mac", id)
	if !protocol.ValidTaskID(id) { // it becomes part of a path
		return nil, none
	}
	entries, err := os.ReadDir(dir.Path("traces", id))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	last := 0
	for _, e := range entries {
		var n int
		if _, err := fmt.Sscanf(e.Name(), "stream-%d.jsonl", &n); err == nil {
			last = max(last, n)
		}
	}
	switch {
	case last == 0:
		return nil, none
	case turn == 0:
		turn = last
	}
	f, err := os.Open(dir.Path("traces", id, streamName(turn)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("task %s has no turn %d here; its last is %d", id, turn, last)
	}
	if err != nil || !stderr {
		return f, err
	}
	f.Close()
	f, err = os.Open(dir.Path("traces", id, stderrName(turn)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("Claude wrote no errors in turn %d of task %s", turn, id)
	}
	return f, err
}
