package e2e

import (
	"strings"
	"testing"
)

func TestCommitPages(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	bob := root.invite("bob").machine("bob")
	r := amy.project("kelp", "private")
	page := "/" + r + "/commit/"
	git := func(args ...string) string { return amy.git("kelp", args...) }

	first := git("rev-parse", "HEAD")
	amy.commit("kelp", "a.txt", "<script>alert(1)</script>\n", "Add <b>a\n\nWhy: </pre><script>alert(2)</script>")
	second := git("rev-parse", "HEAD")
	blob, tree := git("rev-parse", "HEAD:a.txt"), git("rev-parse", "HEAD^{tree}")
	git("switch", "-q", "-c", "side", first)
	amy.commit("kelp", "side.txt", "side\n", "Add side")
	side := git("rev-parse", "HEAD")
	git("switch", "-q", "main")
	git("merge", "-q", "--no-ff", "-m", "Bring in side", "side")
	merge := git("rev-parse", "HEAD")
	git("push", "-q", "origin", "main")

	amy.get("/"+r+"/commits/main").want(t, 200, page+second, page+merge)
	amy.get("/"+r+"/branches").want(t, 200, page+merge)
	p := amy.get(page+second).want(t, 200, "Add &lt;b&gt;a", "Why: &lt;/pre&gt;", "+&lt;script&gt;alert(1)", page+first, "1 file changed")
	if strings.Contains(p.body, "<script>alert") {
		t.Error("a commit put a script on the page")
	}
	amy.get(page+first).want(t, 200, "base.txt") // has no parent
	amy.get(page+merge).want(t, 200, "This is a merge", "side.txt", page+side)

	for _, bad := range []string{
		"main", "HEAD", second[:10], strings.ToUpper(second), second + "0", "--all", "--output=x", second + "%0a", "..%2f..%2fconfig",
		strings.Repeat("0", 40), blob, tree,
	} {
		if p := amy.get(page + bad); p.status != 404 {
			t.Errorf("commit %q: got %d", bad, p.status)
		}
	}
	for _, u := range []*browser{bob.browser, c.browser()} {
		if p := u.get(page + second); p.status != 404 || strings.Contains(p.body, "Add ") {
			t.Errorf("someone without access: got %d", p.status)
		}
	}

	// A commit that was taken back stays in the repo for a while, but not on its page.
	git("switch", "-q", "-c", "oops")
	amy.commit("kelp", "password.txt", "hunter2\n", "Add password")
	secret := git("rev-parse", "HEAD")
	git("push", "-q", "origin", "oops")
	amy.get(page+secret).want(t, 200, "hunter2")
	git("reset", "-q", "--hard", "main")
	git("push", "-q", "-f", "origin", "oops")
	if p := amy.get(page + secret); p.status != 404 {
		t.Errorf("a commit that no branch has: got %d", p.status)
	}
	git("push", "-q", "origin", ":oops")

	// A tag is enough.
	git("tag", "v1", side)
	git("push", "-q", "origin", "v1")
	amy.get(page+side).want(t, 200, "side.txt")
}

func TestCommitsOfPushRequests(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	bob := root.invite("bob").machine("bob")
	r := amy.project("kelp", "public")
	fork := bob.fork(r)
	bob.git("", "clone", "-q", c.sshURL(fork), "kelp")
	bob.commit("kelp", "b.txt", "from bob\n", "Add b")
	oid := bob.git("kelp", "rev-parse", "HEAD")
	bob.git("kelp", "push", "-q", "origin", "HEAD:refs/heads/topic")
	bob.post("/"+r+"/pulls", "from", fork, "source", "topic", "target", "main", "title", "Add b").want(t, 200, "/pulls/1/commits/"+oid)

	amy.get("/"+r+"/pulls/1/commits/"+oid).want(t, 200, "+from bob", "#1 Add b")
	for _, bad := range []string{"/commit/" + oid, "/pulls/2/commits/" + oid, "/pulls/1/commits/" + amy.git("kelp", "rev-parse", "main"), "/pulls/1/commits/--all"} {
		if p := amy.get("/" + r + bad); p.status != 404 {
			t.Errorf("%s: got %d", bad, p.status)
		}
	}
	amy.post("/"+r+"/settings/visibility", "visibility", "private").want(t, 200)
	if p := c.browser().get("/" + r + "/pulls/1/commits/" + oid); p.status != 404 {
		t.Errorf("a commit of a private repo: got %d", p.status)
	}
	// The branch list knows about open push requests and review rules.
	amy.git("kelp", "push", "-q", "origin", "main:refs/heads/same")
	amy.git("kelp", "switch", "-q", "-c", "spare")
	amy.commit("kelp", "c.txt", "c\n", "Add c")
	amy.git("kelp", "push", "-q", "origin", "spare")
	amy.post("/"+r+"/settings/review-rule", "branch", "main", "approvals", "1").want(t, 200)
	if p := amy.get("/"+r+"/branches").want(t, 200, "needs review", "source=spare&amp;target=main"); strings.Contains(p.body, "source=same") {
		t.Error("a push request is offered for a branch without changes")
	}
}
