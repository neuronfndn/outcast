package e2e

import (
	"net/url"
	"strings"
	"testing"
)

func TestSearch(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	bob := root.invite("bob")
	anon := c.browser()
	pub, priv := amy.newRepo("kelp", "public"), amy.newRepo("kelp-secret", "private")
	amy.post("/"+pub+"/settings/description", "description", "Holds on 100% <b>tight</b>").want(t, 200)
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.write("w", "src/Needle.go", "package src\n\n// A HayStack, with -e and <script>alert(1)</script>\n")
	amy.write("w", "50% #1?.txt", "one\ntwo haystack\n")
	amy.write("w", "bin", "haystack\x00")
	amy.write("w", "min.js", "haystack"+strings.Repeat("x", 100_000)+"\n")
	amy.write("w", "many", strings.Repeat("common\n", 100))
	amy.commit("w", "z", "--output=/tmp/x\n.*\n", "First")
	amy.git("w", "push", "-q", c.sshURL(pub), "main", "main:refs/heads/fix/slow")
	amy.git("w", "push", "-q", c.sshURL(priv), "main")

	// Repos and people. What someone cannot see is not found, by any part.
	find := func(b *browser, q string) page { return b.get("/-/search?q=" + url.QueryEscape(q)) }
	find(amy.browser, "KELP").want(t, 200, "amy/kelp</a>", "amy/kelp-secret</a>", "Private")
	if p := find(bob, "kelp").want(t, 200, "amy/kelp</a>", "Repos 1"); strings.Contains(p.body, "secret") {
		t.Error("search shows a private repo")
	}
	find(bob, "kelp-secret").want(t, 200, "Nothing found")
	find(bob, "100%").want(t, 200, "amy/kelp</a>", "&lt;b&gt;tight")
	find(bob, "k_lp").want(t, 200, "Nothing found")
	find(bob, "%").want(t, 200, "Repos 1")
	bob.get("/-/search?in=people&q=AM").want(t, 200, `href="/amy"`)
	bob.get("/-/search").want(t, 200)
	find(bob, strings.Repeat("x", 201)).want(t, 422)
	if p := find(anon, "amy"); !strings.HasPrefix(p.path, "/-/login") {
		t.Errorf("a visitor got to %s", p.path)
	}

	// Files and code of one repo.
	in := func(b *browser, r, q string) page { return b.get("/" + r + "/search?q=" + url.QueryEscape(q)) }
	in(anon, pub, "needle").want(t, 200, `href="/amy/kelp/tree/main/src/Needle.go"`)
	p := in(anon, pub, "haystack").want(t, 200, "?view=code&amp;line=3#L3", "&lt;script&gt;alert(1)", "50%25%20%231%3F.txt?view=code&amp;line=2#L2")
	if strings.Contains(p.body, ">bin<") || len(p.body) > 50_000 {
		t.Error("search shows a binary file, or a whole long line")
	}
	anon.get("/"+pub+"/tree/main/src/Needle.go?view=code&line=3").want(t, 200, `<mark id="L3">3</mark>`)
	anon.get("/"+pub+"/tree/main/src/Needle.go?view=code&line=99").want(t, 200)
	in(anon, pub, "--output=/tmp/x").want(t, 200, ">z</a>")
	in(anon, pub, "-e").want(t, 200, "Needle.go")
	in(anon, pub, ".*").want(t, 200, ">z</a>")
	in(anon, pub, "one\ntwo").want(t, 200, "Nothing found")
	if n := strings.Count(in(anon, pub, "common").want(t, 200).body, "<code>common"); n != 5 {
		t.Errorf("%d lines of one file", n)
	}
	in(anon, pub, "x").want(t, 422)
	in(anon, pub, "").want(t, 200)
	anon.get("/"+pub+"/search?q=needle&branch=fix/slow").want(t, 200, "/tree/fix/slow/src/Needle.go")
	anon.get("/"+pub+"/search?q=needle&branch=--all").want(t, 404)
	in(bob, priv, "needle").want(t, 404)
	in(anon, priv, "needle").want(t, 404)
	in(amy.browser, amy.newRepo("empty", "public"), "needle").want(t, 200, "Nothing found")
}
