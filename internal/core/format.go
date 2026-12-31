package core

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Text formatting: *bold* (or **bold**), _italic_ and ==highlight== are
// written as markers in the message text and drawn by the web UI
// (web/static/format.js). PlainText removes them for notification and
// reply previews, with the same rules; testdata/format_cases.json keeps
// both sides in step.

// A link starts after anything but a letter or digit (group 1 is the link;
// RE2 has no look-behind, so the character before it is matched too).
var formatURL = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(https?://[^\s<>"']+[^\s<>"'.,;:!?)\]*_])`)

// Longest marker first, so ** is tried before *.
var formatMarks = []string{"==", "**", "*", "_"}

// fatom is a code point, or a whole link (url != "").
type fatom struct {
	r   rune
	url string
}

type fparser struct {
	atoms   []fatom
	closers [][]int // per marker: positions where it can close
	lineEnd []int   // index of the first newline at or after each position
}

func newFormatParser(text string) *fparser {
	p := &fparser{}
	last := 0
	for _, m := range formatURL.FindAllStringSubmatchIndex(text, -1) {
		for _, r := range text[last:m[2]] {
			p.atoms = append(p.atoms, fatom{r: r})
		}
		p.atoms = append(p.atoms, fatom{url: text[m[2]:m[3]]})
		last = m[3]
	}
	for _, r := range text[last:] {
		p.atoms = append(p.atoms, fatom{r: r})
	}
	n := len(p.atoms)
	p.closers = make([][]int, len(formatMarks))
	for k, mark := range formatMarks {
		for j := 1; j < n; j++ {
			if p.markAt(j, mark) && p.canClose(j, mark) {
				p.closers[k] = append(p.closers[k], j)
			}
		}
	}
	p.lineEnd = make([]int, n+1)
	p.lineEnd[n] = n
	for i := n - 1; i >= 0; i-- {
		if p.atoms[i].url == "" && p.atoms[i].r == '\n' {
			p.lineEnd[i] = i
		} else {
			p.lineEnd[i] = p.lineEnd[i+1]
		}
	}
	return p
}

func (p *fparser) char(i int) (rune, bool) {
	if i < 0 || i >= len(p.atoms) || p.atoms[i].url != "" {
		return 0, false
	}
	return p.atoms[i].r, true
}

func (p *fparser) markAt(i int, mark string) bool {
	k := 0
	for _, r := range mark {
		if c, ok := p.char(i + k); !ok || c != r {
			return false
		}
		k++
	}
	return true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

func (p *fparser) canOpen(i int, mark string) bool {
	next := i + len(mark)
	if next >= len(p.atoms) {
		return false
	}
	if c, ok := p.char(next); ok && (unicode.IsSpace(c) || c == rune(mark[0])) {
		return false
	}
	if i == 0 {
		return true
	}
	c, ok := p.char(i - 1)
	return !ok || !(isWordRune(c) || c == rune(mark[0]))
}

func (p *fparser) canClose(j int, mark string) bool {
	if c, ok := p.char(j - 1); ok && (unicode.IsSpace(c) || c == rune(mark[0])) {
		return false
	}
	next := j + len(mark)
	if next >= len(p.atoms) {
		return true
	}
	c, ok := p.char(next)
	return !ok || !(isWordRune(c) || c == rune(mark[0]))
}

// plain writes atoms [from, to) to b without the formatting markers.
func (p *fparser) plain(b *strings.Builder, from, to int) {
	i := from
outer:
	for i < to {
		a := p.atoms[i]
		if a.url != "" {
			b.WriteString(a.url)
			i++
			continue
		}
		for k, mark := range formatMarks {
			if !p.markAt(i, mark) || !p.canOpen(i, mark) {
				continue
			}
			start := i + len(mark)
			list := p.closers[k]
			idx := sort.SearchInts(list, start+1) // something between the markers
			if idx == len(list) {
				continue
			}
			j := list[idx]
			if j+len(mark) > to || j > p.lineEnd[start] {
				continue
			}
			p.plain(b, start, j)
			i = j + len(mark)
			continue outer
		}
		b.WriteRune(a.r)
		i++
	}
}

// PlainText returns text without its formatting markers.
func PlainText(text string) string {
	if !strings.ContainsAny(text, "*_=") {
		return text
	}
	p := newFormatParser(text)
	var b strings.Builder
	p.plain(&b, 0, len(p.atoms))
	return b.String()
}
