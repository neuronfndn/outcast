// Package markdown turns text from users into safe HTML.
package markdown

import (
	"bytes"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Raw HTML is dropped by goldmark, and what is left goes through a short list
// of allowed elements. IDs and names are not on it: they could take the place
// of elements that scripts look for.
var (
	md = goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(imageLinks{}, 100), util.Prioritized(fileLinks{}, 200), util.Prioritized(mentionLinks{}, 300))),
	)
	policy = newPolicy()
)

func newPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "code",
		"em", "strong", "del", "ul", "ol", "li", "table", "thead", "tbody", "tr", "th", "td")
	p.AllowAttrs("start").Matching(bluemonday.Integer).OnElements("ol")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^language-[A-Za-z0-9_+#-]{1,30}$`)).OnElements("code")
	p.AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input")
	p.AllowAttrs("checked", "disabled").Matching(regexp.MustCompile(`^$`)).OnElements("input")
	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	p.AllowRelativeURLs(true)
	p.RequireParseableURLs(true)
	p.RequireNoFollowOnLinks(true)
	p.RequireNoReferrerOnLinks(true)
	return p
}

// HTML renders src. The result is safe to put into a page.
func HTML(src string) string { return render(src, parser.NewContext()) }

// Base is where a Markdown file lives, so its links to other files work.
type Base struct {
	Root string // address of the top folder, already escaped
	Dir  string // folder of the file, not escaped
}

var (
	baseKey  = parser.NewContextKey()
	knownKey = parser.NewContextKey()
)

// Talk renders what people say to each other: known names after an @ lead to
// their profiles.
func Talk(src string, known map[string]bool) string {
	pc := parser.NewContext()
	pc.Set(knownKey, known)
	return render(src, pc)
}

// File renders a Markdown file from a repo.
func File(src string, at Base) string {
	pc := parser.NewContext()
	pc.Set(baseKey, at)
	return render(src, pc)
}

func render(src string, pc parser.Context) string {
	var b bytes.Buffer
	if err := md.Convert([]byte(src), &b, parser.WithContext(pc)); err != nil {
		return "<p>This text could not be shown.</p>"
	}
	return policy.Sanitize(b.String())
}

// imageLinks turns images into links. Loading them would tell other servers who
// reads a page, and the content security policy blocks them anyway.
type imageLinks struct{}

func (imageLinks) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	var images []*ast.Image
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if img, ok := n.(*ast.Image); ok && entering {
			images = append(images, img)
		}
		return ast.WalkContinue, nil
	})
	for _, img := range images {
		parent := img.Parent()
		var with ast.Node
		if inLink(parent) { // links cannot be nested
			with = ast.NewString([]byte("image"))
		} else {
			l := ast.NewLink()
			l.Destination = img.Destination
			for c := img.FirstChild(); c != nil; {
				next := c.NextSibling()
				l.AppendChild(l, c)
				c = next
			}
			if !l.HasChildren() {
				l.AppendChild(l, ast.NewString([]byte("image")))
			}
			with = l
		}
		parent.ReplaceChild(parent, img, with)
	}
}

// fileLinks points relative links in a file at the page of the file they mean.
type fileLinks struct{}

func (fileLinks) Transform(doc *ast.Document, _ text.Reader, pc parser.Context) {
	at, ok := pc.Get(baseKey).(Base)
	if !ok {
		return
	}
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering {
			l.Destination = at.resolve(l.Destination)
		}
		return ast.WalkContinue, nil
	})
}

func (at Base) resolve(dest []byte) []byte {
	u, err := url.Parse(string(dest))
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return dest
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") {
		p = at.Dir + "/" + p
	}
	// Cleaning a rooted path cannot leave the root.
	to := url.URL{Path: path.Clean("/" + p)}
	out := at.Root + to.EscapedPath()
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return []byte(strings.TrimSuffix(out, "/"))
}

func inLink(n ast.Node) bool {
	for ; n != nil; n = n.Parent() {
		if n.Kind() == ast.KindLink {
			return true
		}
	}
	return false
}
