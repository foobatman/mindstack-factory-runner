// Package eventlog prints task events, for the runner and the control plane alike.
package eventlog

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// Printer prints the events of one task in order.
type Printer struct {
	Out io.Writer
	// JSON prints each event as one line of JSON, and nothing else.
	JSON bool
	// FromRunner, if set, marks a runner's own words about a task.
	FromRunner func(string) string

	above string // what Claude last wrote in this turn
}

// margin is how far the text of an event is from the left: a time and the longest
// type, with two spaces after each.
const margin = 10 + 17

// Print prints one event. Only its first line begins with a time, and no text can
// add a line that does.
func (p *Printer) Print(e protocol.Event) error {
	if p.JSON {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(p.Out, Plain(string(b)))
		return err
	}
	kind, text := e.Type, e.Text
	switch e.Type {
	case protocol.EventStarted:
		p.above = ""
	case protocol.EventClaude, protocol.EventProgress:
		kind, p.above = protocol.EventClaude, text
	case protocol.EventResult:
		// Claude's last words were printed as it wrote them.
		if text != "" && text == p.above {
			text = "(the text above)"
		}
		if e.CostUSD > 0 {
			text += fmt.Sprintf("  ($%.2f)", e.CostUSD)
		}
	case protocol.EventTool:
		if e.Tool != nil {
			text = strings.TrimSpace(line(e.Tool.Name) + "  " + line(e.Tool.Detail))
		}
	case protocol.EventPullRequest:
		text = line(e.URL)
	case protocol.EventNotice, protocol.EventWarning, protocol.EventFailed, protocol.EventStopped:
		if p.FromRunner != nil && e.Source != protocol.SourceControlPlane {
			text = p.FromRunner(text)
		}
	}
	// A notice says the same in words, and most tasks start only once.
	if e.Code != "" && e.Code != protocol.StartNew && e.Type != protocol.EventNotice {
		text = "[" + line(string(e.Code)) + "] " + text
	}
	if len(e.Questions) > 0 {
		text += questions(e.Questions)
	}
	return p.write(e.Time.Local().Format(time.TimeOnly), string(kind), text)
}

// Status prints what is so now, which is no event and has no time.
func (p *Printer) Status(text string) error {
	if p.JSON {
		return nil
	}
	return p.write("", "status", text)
}

func (p *Printer) write(at, kind, text string) error {
	text = strings.TrimRight(Plain(text), " \t\n")
	first, rest, _ := strings.Cut(text, "\n")
	lines := []string{strings.TrimRight(fmt.Sprintf("%-8s  %-15s  %s", at, line(kind), first), " ")}
	if rest != "" {
		for _, l := range strings.Split(rest, "\n") {
			lines = append(lines, strings.TrimRight(strings.Repeat(" ", margin)+l, " "))
		}
	}
	_, err := fmt.Fprintln(p.Out, strings.Join(lines, "\n"))
	return err
}

func questions(qs []protocol.Question) string {
	var b strings.Builder
	for _, q := range qs {
		fmt.Fprintf(&b, "\n\n%s", q.Question)
		for i, o := range q.Options {
			fmt.Fprintf(&b, "\n  %d. %s", i+1, strings.TrimSpace(line(o.Label)+"  "+line(o.Description)))
		}
	}
	return b.String()
}

// Plain strips control characters other than line breaks and tabs, so that no text
// can drive the terminal.
func Plain(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 32 && r != '\n' && r != '\t') || (r >= 127 && r < 160) {
			return -1
		}
		return r
	}, s)
}

func line(s string) string { return strings.NewReplacer("\n", " ", "\t", " ").Replace(Plain(s)) }
