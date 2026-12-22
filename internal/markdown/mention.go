package markdown

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

const maxMentions = 20 // in one text

// The names that account.CheckUsername allows, in any case.
var mention = regexp.MustCompile(`@([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)`)

// Mentions returns the names that src mentions with an @, in lowercase and
// each once. Code, links and addresses do not count.
func Mentions(src string) []string {
	if !strings.Contains(src, "@") {
		return nil
	}
	b := []byte(src)
	var out []string
	eachText(md.Parser().Parse(text.NewReader(b)), func(t *ast.Text) {
		for _, m := range mentionsIn(b, t.Segment) {
			if n := name(b, m); len(out) < maxMentions && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	})
	return out
}

func name(src []byte, m text.Segment) string {
	return strings.ToLower(string(src[m.Start+1 : m.Stop]))
}

func mentionsIn(src []byte, in text.Segment) []text.Segment {
	var out []text.Segment
	for _, at := range mention.FindAllIndex(src[in.Start:in.Stop], -1) {
		m := text.NewSegment(in.Start+at[0], in.Start+at[1])
		if m.Len() <= 40 && starts(src[:m.Start]) && ends(src[m.Stop:]) {
			out = append(out, m)
		}
	}
	return out
}

func joins(c byte) bool {
	return c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.IndexByte(`._-+/@\`, c) >= 0
}

// starts tells @bob from amy@bob. Underscores around a name make it italic.
func starts(before []byte) bool {
	before = bytes.TrimRight(before, "_")
	return len(before) == 0 || !joins(before[len(before)-1])
}

// ends tells @bob from @bob/package, @bob.example.com and @bob_b.
func ends(rest []byte) bool {
	rest = bytes.TrimLeft(rest, "_")
	if len(rest) == 0 {
		return true
	}
	if rest[0] == '.' {
		return len(rest) == 1 || !joins(rest[1])
	}
	return rest[0] == '-' || !joins(rest[0])
}

// eachText calls fn for text outside of code and links.
func eachText(doc ast.Node, fn func(*ast.Text)) {
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch n.Kind() {
		case ast.KindLink, ast.KindCodeSpan, ast.KindImage:
			return ast.WalkSkipChildren, nil
		}
		if t, ok := n.(*ast.Text); ok && entering {
			fn(t)
		}
		return ast.WalkContinue, nil
	})
}

type mentionLinks struct{}

func (mentionLinks) Transform(doc *ast.Document, r text.Reader, pc parser.Context) {
	known, _ := pc.Get(knownKey).(map[string]bool)
	if len(known) == 0 {
		return
	}
	src := r.Source()
	var texts []*ast.Text
	eachText(doc, func(t *ast.Text) { texts = append(texts, t) })
	for _, t := range texts {
		parent := t.Parent()
		for _, m := range mentionsIn(src, t.Segment) {
			n := name(src, m)
			if !known[n] {
				continue
			}
			l := ast.NewLink()
			l.Destination = []byte("/" + n)
			l.AppendChild(l, ast.NewTextSegment(m))
			if t.Segment.Start < m.Start {
				parent.InsertBefore(parent, t, ast.NewTextSegment(text.NewSegment(t.Segment.Start, m.Start)))
			}
			parent.InsertBefore(parent, t, l)
			t.Segment = text.NewSegment(m.Stop, t.Segment.Stop) // keeps the line break after it
		}
	}
}
