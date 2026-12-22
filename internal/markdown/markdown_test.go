package markdown

import (
	"strings"
	"testing"
)

func TestHostileInput(t *testing.T) {
	for _, src := range []string{
		"<script>alert(1)</script>",
		"<img src=x onerror=alert(1)>",
		"[x](javascript:alert(1))",
		"[x](JaVaScRiPt:alert(1))",
		"[x](data:text/html;base64,PHNjcmlwdD4=)",
		"[x](vbscript:x)",
		"<javascript:alert(1)>",
		"![x](https://evil.example/track.png)",
		"[![x](https://evil.example/track.png)](https://a.example)",
		"[x](https://a.example \"\\\" onmouseover=alert(1) x=\\\"\")",
		"<a href=\"/\" id=\"body\" name=\"x\" style=\"position:fixed\">x</a>",
		"```\" onclick=alert(1)\nx\n```",
		"<form action=https://evil.example><input name=x></form>",
		"# <svg/onload=alert(1)>",
	} {
		out := strings.ToLower(HTML(src))
		for _, bad := range []string{"<script", "<img", "<svg", "<form", "<style", " id=", " name=", " style=", "href=\"javascript", "href=\"data", "href=\"vbscript", "<input name"} {
			if strings.Contains(out, bad) {
				t.Errorf("%q gave %q", src, out)
			}
		}
		for _, on := range []string{" onerror=", " onclick=", " onmouseover=", " onload="} {
			// Harmless as text, but never inside a tag.
			for tag := range strings.SplitSeq(out, "<") {
				if attrs, _, _ := strings.Cut(tag, ">"); strings.Contains(attrs, on) {
					t.Errorf("%q gave %q", src, out)
				}
			}
		}
	}
}

func TestMarkdown(t *testing.T) {
	out := HTML("# Hi\n\n**bold** `code` ~~old~~\n\n- [x] done\n\n| a |\n| - |\n| b |\n\n```go\nx := 1\n```\n\n[l](https://a.example) ![pic](/p.png)")
	for _, want := range []string{"<h1>Hi</h1>", "<strong>bold</strong>", "<del>old</del>", `type="checkbox"`, "<td>b</td>", `<code class="language-go">`, `rel="nofollow noreferrer"`, `<a href="/p.png" rel="nofollow noreferrer">pic</a>`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %s", want, out)
		}
	}
}

func TestFileLinks(t *testing.T) {
	at := Base{Root: "/a/b/tree/main", Dir: "/docs"}
	for link, want := range map[string]string{
		"x.md":                  "/a/b/tree/main/docs/x.md",
		"../x.md#top":           "/a/b/tree/main/x.md#top",
		"/x.md":                 "/a/b/tree/main/x.md",
		"../../../../-/logout":  "/a/b/tree/main/-/logout",
		"%2e%2e/%2e%2e/%2e%2e/": "/a/b/tree/main",
		"a%20b%3F.md":           "/a/b/tree/main/docs/a%20b%3F.md",
		"#here":                 "#here",
		"https://a.example/x":   "https://a.example/x",
		"mailto:x@a.example":    "mailto:x@a.example",
	} {
		if out := File("[l]("+link+")", at); !strings.Contains(out, `href="`+want+`"`) {
			t.Errorf("%s: want %s in %s", link, want, out)
		}
	}
	if out := File("[l](javascript:alert(1))", at); strings.Contains(out, "href") {
		t.Error(out)
	}
}
