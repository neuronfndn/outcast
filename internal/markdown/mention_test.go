package markdown

import (
	"slices"
	"strings"
	"testing"
)

func TestMentions(t *testing.T) {
	for src, want := range map[string]string{
		"@bob":                         "bob",
		"hi @Bob, and (@amy-b)":        "bob amy-b",
		"@bob @bob":                    "bob",
		"**@bob** _@amy_":              "bob amy",
		"see @bob.":                    "bob",
		"a@bob":                        "",
		"mail bob@example.com":         "",
		"`@bob` and\n\n```\n@amy\n```": "",
		"\n    @bob in code":           "",
		"[@bob](https://a.example)":    "",
		"npm i @types/node":            "",
		"@bob.example.com":             "",
		"@bob_b @-bob a_@bob @@bob":    "",
		`\@bob`:                        "",
		"> @bob\n\n- @amy":             "bob amy",
		"line\n@bob\nline":             "bob",
		"@" + strings.Repeat("x", 40):  "",
		"é@bob @bobé":                  "",
		"<div>@bob</div>":              "",
	} {
		if got := strings.Join(Mentions(src), " "); got != want {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
	if n := len(Mentions(strings.Repeat("@a", 1) + func() (s string) {
		for i := range 100 {
			s += " @u" + strings.Repeat("z", i%30+1)
		}
		return s
	}())); n != maxMentions {
		t.Errorf("%d mentions in one text", n)
	}
}

func TestTalk(t *testing.T) {
	known := map[string]bool{"bob": true, "amy": true}
	got := Talk("Hi @Bob and @eve, ask @amy.\nNext `@bob`", known)
	want := `<p>Hi <a href="/bob" rel="nofollow noreferrer">@Bob</a> and @eve, ask <a href="/amy" rel="nofollow noreferrer">@amy</a>.` + "\n" + `Next <code>@bob</code></p>`
	if strings.TrimSpace(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for _, src := range []string{"@bob<script>alert(1)</script>", "[@bob](javascript:alert(1))", "![@bob](https://evil.example/x.png)"} {
		if out := Talk(src, known); strings.Contains(out, "<script") || strings.Contains(out, "javascript:") || strings.Contains(out, "<img") {
			t.Errorf("%q gave %q", src, out)
		}
	}
	if out := HTML("@bob"); strings.Contains(out, "<a") {
		t.Errorf("linked without knowing the name: %s", out)
	}
	if !slices.Equal(Mentions("no names"), nil) {
		t.Error("found a name")
	}
}
