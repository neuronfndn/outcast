package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fork makes a fork and waits until it has arrived.
func (u *gitUser) fork(repo string, kv ...string) string {
	u.t.Helper()
	name := repo[strings.Index(repo, "/")+1:]
	u.post("/"+repo+"/fork", append([]string{"name", name, "visibility", "public"}, kv...)...).want(u.t, 200)
	mine := u.name + "/" + name
	u.filled(mine)
	return mine
}

func (b *browser) filled(repo string) {
	b.t.Helper()
	b.eventually(repo+" to be filled", func() bool {
		return !strings.Contains(b.get("/"+repo).want(b.t, 200).body, "You can leave this page")
	})
}

func TestForks(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	anon := c.browser()
	kelp := amy.project("kelp", "public")
	amy.git("kelp", "push", "-q", "origin", "main:old/one")
	amy.git("kelp", "tag", "v1")
	amy.git("kelp", "push", "-q", "origin", "v1")

	anon.post("/"+kelp+"/fork", "name", "kelp").want(t, 200, "Sign in")
	bob.get("/"+kelp+"/pulls/new").want(t, 200, "Fork it")
	bob.post("/"+kelp+"/pulls", "source", "main", "target", "old/one", "title", "x").want(t, 403)
	bob.post("/"+kelp+"/fork", "name", "../x").want(t, 422)
	bob.post("/"+kelp+"/fork", "name", "x", "owner", "amy").want(t, 404)
	mine := bob.fork(kelp)
	bob.post("/"+kelp+"/fork", "name", "kelp").want(t, 422, "already a repo")
	anon.get("/"+mine).want(t, 200, "Fork of "+kelp, "base.txt")
	bob.git("", "clone", "-q", c.sshURL(mine), "kelp")
	if got := bob.git("kelp", "for-each-ref", "--format=%(refname)"); !strings.Contains(got, "refs/tags/v1") || !strings.Contains(got, "origin/old/one") {
		t.Errorf("fork has %s", got)
	}
	bob.commit("kelp", "base.txt", numbered(1, 31), "Grow longer\n\nBy one line.")
	bob.fails("", "kelp", "push", "-q", c.sshURL(kelp), "main") // still not amy's
	bob.git("kelp", "push", "-q", "origin", "main:grow")

	// Comparing does not copy anything into the target.
	bob.get("/"+kelp+"/pulls/new?from="+mine+"&source=grow&target=main").want(t, 200, "1 commit", "Grow longer", "By one line.")
	head := bob.git("kelp", "rev-parse", "HEAD")
	target := c.repoDir(c.row("SELECT r.id FROM repos r JOIN users o ON o.id = r.owner_id WHERE r.name = 'kelp' AND o.username = 'amy'"))
	if _, err := amy.try("", "--git-dir="+target, "cat-file", "-e", head); err == nil {
		t.Error("looking at a proposal copied its commits")
	}

	// Only from forks of the repo, and only from those one can push to.
	eve.post("/"+kelp+"/pulls", "from", mine, "source", "grow", "target", "main", "title", "Not mine").want(t, 403)
	other := bob.project("tide", "public")
	bob.post("/"+kelp+"/pulls", "from", other, "source", "main", "target", "main", "title", "x").want(t, 422, "not a fork")
	bob.post("/"+kelp+"/pulls", "from", "bob/none", "source", "main", "target", "main", "title", "x").want(t, 404)
	bob.post("/"+kelp+"/pulls", "from", mine, "source", "nope", "target", "main", "title", "x").want(t, 422, "no branch")

	bob.post("/"+kelp+"/pulls", "from", mine, "source", "grow", "target", "main", "title", "Grow longer").want(t, 200, "#1", mine+":grow", "No conflicts")
	bob.post("/"+kelp+"/pulls", "from", mine, "source", "grow", "target", "main", "title", "Again").want(t, 422, "already open")
	anon.get("/"+kelp+"/pulls").want(t, 200, "Grow longer", "from a fork")
	anon.get("/"+kelp+"/pulls/1/files").want(t, 200, "line 31")

	// The author runs their push request, but does not merge it.
	bob.post("/"+kelp+"/pulls/1/merge", "method", "merge", "head", head).want(t, 403)
	bob.post("/"+kelp+"/pulls/1/edit", "title", "Grow", "target", "main").want(t, 200, "Grow")
	eve.post("/"+kelp+"/pulls/1/close").want(t, 403)
	bob.post("/"+kelp+"/pulls/1/close").want(t, 200, "Closed")
	bob.post("/"+kelp+"/pulls/1/reopen").want(t, 200, "Open")

	// Pushes to the fork arrive.
	head = bob.commit("kelp", "base.txt", numbered(1, 32), "Even longer")
	bob.git("kelp", "push", "-q", "origin", "main:grow")
	amy.headOf(kelp, 1, head)
	amy.post("/"+kelp+"/pulls/1/review", "verdict", "approve", "head", head).want(t, 200, "approved")
	amy.merge(kelp, 1, "squash").want(t, 200, "Merged")
	amy.git("kelp", "pull", "-q", "origin", "main")
	if got := amy.git("kelp", "show", "HEAD:base.txt"); !strings.HasSuffix(got, "line 32") {
		t.Errorf("merged file ends with %q", got[len(got)-10:])
	}
	c.eventually("bob to get credit for merged work", func() bool {
		return c.row("SELECT u.username FROM contributions x JOIN users u ON u.id = x.user_id JOIN repos r ON r.id = x.repo_id JOIN users o ON o.id = r.owner_id WHERE r.name = 'kelp' AND o.username = 'amy' AND u.username = 'bob' LIMIT 1") == "bob"
	})
	if n := c.row("SELECT COUNT(*) FROM contributions x JOIN repos r ON r.id = x.repo_id WHERE r.parent_id <> ''"); n != "0" {
		t.Errorf("%s commits in forks count", n)
	}

	// A stack from a fork. Merging part of it leaves the fork alone.
	bob.git("kelp", "fetch", "-q", c.sshURL(kelp), "main")
	bob.git("kelp", "checkout", "-q", "-b", "stack", "FETCH_HEAD")
	hook, _ := os.ReadFile(filepath.Join(amy.home, "kelp/.git/hooks/commit-msg"))
	if err := os.WriteFile(filepath.Join(bob.home, "kelp/.git/hooks/commit-msg"), hook, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		bob.commit("kelp", fmt.Sprintf("s%d.txt", i), "x\n", fmt.Sprintf("Step %d", i))
	}
	bob.git("kelp", "push", "-q", "origin", "stack")
	bob.post("/"+kelp+"/pulls", "from", mine, "source", "stack", "target", "main", "stack", "1").want(t, 200, "#2", "Stack")
	before := bob.git("kelp", "rev-parse", "HEAD")
	amy.merge(kelp, 2, "rebase").want(t, 200, "Merged")
	if got := bob.git("kelp", "ls-remote", "origin", "stack"); !strings.HasPrefix(got, before) {
		t.Errorf("a merge elsewhere moved the fork's branch: %s", got)
	}
	amy.merge(kelp, 4, "rebase").want(t, 200, "Merged")
	amy.git("kelp", "pull", "-q", "origin", "main")
	if got := amy.git("kelp", "log", "--format=%s", "-3"); got != "Step 2\nStep 1\nStep 0" {
		t.Errorf("log is %q", got)
	}

	// The push request survives its fork.
	bob.git("kelp", "fetch", "-q", c.sshURL(kelp), "main")
	bob.git("kelp", "checkout", "-q", "-b", "last", "FETCH_HEAD")
	bob.commit("kelp", "last.txt", "x\n", "Last")
	bob.git("kelp", "push", "-q", "origin", "last")
	bob.post("/"+kelp+"/pulls", "from", mine, "source", "last", "target", "main", "title", "Last").want(t, 200, "#5")
	bob.post("/"+mine+"/settings/delete", "confirm", "kelp").want(t, 200)
	amy.get("/"+kelp+"/pulls/5").want(t, 200, "a fork you cannot see", "No conflicts")
	amy.merge(kelp, 5, "merge").want(t, 200, "Merged")
	amy.post("/"+kelp+"/settings/delete", "confirm", "kelp").want(t, 200)
}

func TestPrivateForks(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	secret := amy.project("secret", "private")
	eve.get("/"+secret+"/fork").want(t, 404)
	eve.post("/"+secret+"/fork", "name", "mine").want(t, 404)
	amy.post("/"+secret+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)
	mine := bob.fork(secret, "visibility", "public")
	eve.get("/"+mine).want(t, 404) // private although bob asked for public

	bob.git("", "clone", "-q", c.sshURL(mine), "w")
	first := bob.commit("w", "a.txt", "a\n", "One")
	bob.git("w", "push", "-q", "origin", "main:fix")
	bob.post("/"+secret+"/pulls", "from", mine, "source", "fix", "target", "main", "title", "Fix").want(t, 200, "#1")
	amy.get("/"+secret+"/pulls/1").want(t, 200, "a fork you cannot see")
	if p := amy.get("/" + secret + "/pulls/1"); strings.Contains(p.body, mine) {
		t.Error("names a private fork")
	}

	// Once bob is out, the public fork does not name the original, and pushes
	// to it change nothing there.
	bob.post("/"+mine+"/settings/visibility", "visibility", "public").want(t, 200)
	amy.post("/"+secret+"/settings/remove-collaborator", "user_id", root.userID("bob")).want(t, 200)
	for _, u := range []*browser{bob.browser, eve.browser, c.browser()} {
		if p := u.get("/"+mine).want(t, 200); strings.Contains(p.body, "Fork of") || strings.Contains(p.body, secret) {
			t.Error("a fork names a private original")
		}
	}
	bob.post("/"+secret+"/pulls", "from", mine, "source", "main", "target", "main", "title", "x").want(t, 404)
	bob.commit("w", "a.txt", "b\n", "Two")
	bob.git("w", "push", "-q", "origin", "main:fix")
	amy.eventually("the push to be refused", func() bool {
		return strings.Contains(amy.get("/"+secret+"/pulls/1").body, "someone who cannot see this repo")
	})
	if d := c.pull(secret, 1, "data"); strings.Count(d, `"Head"`) != 1 || !strings.Contains(d, first) {
		t.Error("applied a push by someone without access")
	}
}

func TestImport(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	c.browser().get("/-/repos/import").want(t, 200, "Sign in")
	amy.get("/-/repos/import").want(t, 200, "Import repo")
	for _, bad := range []string{
		"", "kelp", "http://example.com/a.git", "ssh://git@example.com/a", "file:///etc", "ext::sh -c id", "--upload-pack=id", "https://", "https://example.com",
		"https://example.com:8443/a", "https://bob:pw@example.com/a", "https://example.com/a?token=x", "https://example.com/a b", "/etc/passwd",
	} {
		amy.post("/-/repos/import", "name", "bad", "address", bad).want(t, 422)
	}
	amy.get("/amy/bad").want(t, 404)

	// Nothing inside the network can be reached, whatever it is called.
	for i, inside := range []string{"127.0.0.1", "localhost", "[::1]", "169.254.169.254", "10.0.0.1", "[::ffff:127.0.0.1]", "0.0.0.0", "2130706433"} {
		name := fmt.Sprintf("in-%d", i)
		amy.post("/-/repos/import", "name", name, "address", "https://"+inside+"/x/y.git").want(t, 200)
		amy.eventually(inside+" to be refused", func() bool {
			return strings.Contains(amy.get("/amy/"+name).body, "does not lead to the public internet")
		})
	}
	amy.post("/amy/in-0/settings/retry").want(t, 200)
	amy.get("/amy/in-0/settings").want(t, 200)
}
