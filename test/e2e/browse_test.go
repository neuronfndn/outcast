package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowse(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	bob := root.invite("bob")
	r := "/" + amy.newRepo("kelp", "public")
	amy.get(r).want(t, 200, "Nothing here yet", "git push -u origin main", " Settings</a>", " Push Requests</a>")
	bob.get(r).want(t, 200, "Nobody has pushed")
	bob.get(r+"/branches").want(t, 200, "No branches yet")

	amy.git("", "init", "-q", "-b", "main", "w")
	amy.git("w", "remote", "add", "origin", c.sshURL(r[1:]))
	amy.write("w", "README.md", "# Kelp <script>alert(1)</script>\n\n[guide](docs/guide.md) [up](../../../../-/settings) [x](javascript:alert(1)) ![p](p.png)\n")
	amy.write("w", "docs/guide.md", "[back](../README.md) [here](#top) [abs](/src/a.go)\n")
	amy.write("w", "src/a.go", "\n\npackage a // </pre><script>alert(2)</script>\n")
	amy.write("w", "src/deep/er/b.txt", "b\n")
	amy.write("w", "empty", "")
	amy.write("w", "binary", "a\x00b")
	amy.write("w", "latin1", "caf\xe9")
	amy.write("w", "big", strings.Repeat("x", 2<<20))
	amy.write("w", "\"><script>alert(3)</script>", "hi")
	amy.write("w", "50% #1?.txt", "odd name")
	amy.write("w", "--upload-pack=x", "option")
	os.Symlink("/etc/passwd", filepath.Join(amy.home, "w", "link"))
	amy.commit("w", "z", "z", "First <b>commit</b>")
	amy.git("w", "push", "-q", "origin", "main", "main:refs/heads/fix/slow")

	p := amy.get(r).want(t, 200, "<h1>Kelp", `href="`+r+`/tree/main/docs/guide.md"`, `aria-current="page"`, "Files", "Preview")
	for _, bad := range []string{"<script>alert", "href=\"javascript", "<img"} {
		if strings.Contains(p.body, bad) {
			t.Errorf("the page has %q", bad)
		}
	}
	if !strings.Contains(p.body, r+`/tree/main/-/settings`) {
		t.Error("a link left the repo")
	}
	amy.get(r+"?view=code").want(t, 200, "&lt;script&gt;alert(1)")
	amy.get(r+"/tree/main/docs").want(t, 200, "guide.md")
	amy.get(r+"/tree/main/docs/guide.md").want(t, 200, `href="`+r+`/tree/main/README.md"`, `href="`+r+`/tree/main/src/a.go"`, `href="#top"`)
	amy.get(r+"/tree/main/src/a.go").want(t, 200, "\n\n\npackage a // &lt;/pre&gt;&lt;script&gt;", "3 lines")
	amy.get(r+"/tree/main/src/deep/er/b.txt").want(t, 200, "b.txt", "depth-3")
	amy.get(r+"/tree/main/empty").want(t, 200, "This file is empty")
	amy.get(r+"/tree/main/binary").want(t, 200, "not text")
	amy.get(r+"/tree/main/latin1").want(t, 200, "not text")
	amy.get(r+"/tree/main/big").want(t, 200, "too large")
	amy.get(r+"/tree/main/50%25%20%231%3F.txt").want(t, 200, "odd name")
	amy.get(r+"/tree/main/--upload-pack=x").want(t, 200, "option")
	if p := amy.get(r+"/tree/main/link").want(t, 200, "This is a link to", "/etc/passwd"); strings.Contains(p.body, "root:") {
		t.Error("a symbolic link was followed")
	}
	amy.get(r+"/tree/fix/slow/src").want(t, 200, "a.go")
	amy.get(r+"/branches").want(t, 200, "fix/slow", "default", "First &lt;b&gt;commit")
	amy.get(r+"/commits/fix/slow").want(t, 200, "First &lt;b&gt;commit")
	amy.get(r+"/commits/main?page=9").want(t, 200, "no more commits")

	head := amy.git("w", "rev-parse", "HEAD")
	for _, bad := range []string{
		"/tree/nope", "/tree/" + head, "/tree/HEAD", "/tree/--output=x", "/tree/refs/heads/main", "/tree/main/nope", "/tree/main/z/z",
		"/tree/main/..%2f..%2fconfig", "/tree/main/%2e%2e/config", "/tree/..%2fmain", "/tree/main/link/x", "/tree/main/src%00",
		"/commits/--all", "/commits/" + head, "/commits/main/x", "/commits/main?page=100000000", "/commits/main%0a",
	} {
		if p := amy.get(r + bad); p.status != 404 {
			t.Errorf("%s: got %d", bad, p.status)
		}
	}
	if p := bob.get(r); strings.Contains(p.body, r+"/settings") {
		t.Error("settings are offered to someone who cannot change them")
	}

	for i := range 55 {
		amy.git("w", "commit", "-q", "--allow-empty", "-m", "Step "+string(rune('A'+i%26)))
	}
	amy.git("w", "push", "-q", "origin", "main")
	amy.get(r+"/commits/main").want(t, 200, "Older")
	amy.get(r+"/commits/main?page=2").want(t, 200, "Newer", "First &lt;b&gt;commit")
}
