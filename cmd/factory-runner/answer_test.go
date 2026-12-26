package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

func TestReadAnswer(t *testing.T) {
	options := []protocol.Option{{Label: "red"}, {Label: "green"}, {Label: "blue"}}
	one := protocol.Question{ID: "1", Question: "Which?", Options: options}
	many := one
	many.MultiSelect = true
	for _, c := range []struct {
		name  string
		q     protocol.Question
		typed string
		want  []string // nil if it must be refused
	}{
		{"one number", one, "2", []string{"green"}},
		{"own words", one, "purple, or 1,3", []string{"purple, or 1,3"}},
		{"a number that is no option", one, "7", []string{"7"}},
		{"one choice only", one, "1,3", []string{"1,3"}},
		{"several numbers", many, "1,3", []string{"red", "blue"}},
		{"spaces and repeats", many, " 3, 1 ,3 ", []string{"blue", "red"}},
		{"several, own words", many, "red and pink", []string{"red and pink"}},
		{"several, one out of range", many, "1,9", nil},
	} {
		got, err := readAnswer(c.q, c.typed)
		if !slices.Equal(got, c.want) || (err != nil) != (c.want == nil) {
			t.Errorf("%s: %q %v, want %q", c.name, got, err, c.want)
		}
	}
}

func TestAskSaysWhenSeveralChoicesAreAllowed(t *testing.T) {
	round := []protocol.Question{
		{ID: "1", Question: "Which\x1b[2J?", Options: []protocol.Option{{Label: "a"}, {Label: "b"}}, MultiSelect: true},
		{ID: "2", Question: "Why?"},
	}
	var out bytes.Buffer
	got, err := askRound(strings.NewReader("1,9\n1,2\nbecause\n"), &out, round)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got["1"], []string{"a", "b"}) || !slices.Equal(got["2"], []string{"because"}) {
		t.Errorf("answers %q", got)
	}
	if n := strings.Count(out.String(), "1,3"); n != 2 { // asked again after the bad number
		t.Errorf("the hint is shown %d times: %s", n, out.String())
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Error("the question can drive the terminal")
	}
	if _, err := askRound(strings.NewReader("\n"), &out, round); err == nil {
		t.Error("took an empty answer")
	}
	if _, err := askRound(strings.NewReader("9,9"), &out, round); err == nil {
		t.Error("took a bad answer at the end of the input")
	}
}
