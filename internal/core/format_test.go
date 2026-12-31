package core

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jeffiston/V-Chat/internal/store"
)

type formatCase struct {
	In    string `json:"in"`
	HTML  string `json:"html"`
	Plain string `json:"plain"`
}

// The same cases are checked against web/static/format.js by
// scripts/format_test.mjs, so previews and the chat window agree.
func loadFormatCases(t *testing.T) []formatCase {
	t.Helper()
	b, err := os.ReadFile("testdata/format_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []formatCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestPlainText(t *testing.T) {
	for _, c := range loadFormatCases(t) {
		if got := PlainText(c.In); got != c.Plain {
			t.Errorf("PlainText(%q) = %q, want %q", c.In, got, c.Plain)
		}
	}
}

func TestPreviewStripsFormatting(t *testing.T) {
	m := &store.Message{Text: "*Urgent:* the build is ==red==,\n_please_ check"}
	if got, want := Preview(m), "Urgent: the build is red, please check"; got != want {
		t.Fatalf("Preview = %q, want %q", got, want)
	}
}

// Long messages full of stray markers must not slow previews down.
func TestPlainTextIsFast(t *testing.T) {
	text := strings.Repeat("*a _b ==c ", MaxTextLen/10)
	start := time.Now()
	PlainText(text)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("PlainText of %d bytes took %s", len(text), d)
	}
}
