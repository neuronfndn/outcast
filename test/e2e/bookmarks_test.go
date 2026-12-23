package e2e

import (
	"strings"
	"testing"
)

func TestBookmarks(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob"), root.invite("eve")
	const kelp, secret = "amy/kelp", "amy/secretkelp"
	amy.newRepo("kelp", "public")
	amy.newRepo("secretkelp", "private")
	const add, remove = `aria-label="Bookmark"`, "Remove your bookmark"

	lacks(t, "a visitor's page", c.browser().get("/"+kelp).want(t, 200), "bookmark")
	c.browser().post("/"+kelp+"/bookmark", "on", "1").want(t, 200, "Sign in")
	c.browser().get("/-/bookmarks").want(t, 200, "Sign in")
	bob.get("/-/bookmarks").want(t, 200, "Nothing here yet")
	bob.get("/"+kelp).want(t, 200, add)
	bob.post("/"+kelp+"/bookmark", "on", "1").want(t, 200, remove)
	bob.post("/"+kelp+"/bookmark", "on", "1").want(t, 200, remove) // twice is fine
	bob.get("/-/bookmarks").want(t, 200, `href="/amy/kelp"`)
	bob.get("/").want(t, 200, "All bookmarks", `href="/amy/kelp"`)

	// Nobody else learns of it.
	for who, b := range map[string]*browser{"the owner": amy.browser, "an admin": root, "eve": eve} {
		b.get("/"+kelp).want(t, 200, add)
		lacks(t, who+"'s bookmarks", b.get("/-/bookmarks").want(t, 200), "amy/kelp")
	}

	// A private repo looks like one that is not there, and is gone from the list with the access.
	a, b := eve.post("/"+secret+"/bookmark", "on", "1"), eve.post("/amy/none/bookmark", "on", "1")
	if a.status != 404 || a.body != b.body {
		t.Errorf("bookmarking tells that a repo exists: %d", a.status)
	}
	amy.post("/"+secret+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)
	bob.post("/"+secret+"/bookmark", "on", "1").want(t, 200)
	bob.get("/-/bookmarks").want(t, 200, "amy/secretkelp", "Private")
	id := c.row("SELECT id FROM users WHERE username = 'bob'")
	amy.post("/"+secret+"/settings/remove-collaborator", "user_id", id).want(t, 200)
	if n := c.row("SELECT COUNT(*) FROM collaborators"); n != "0" {
		t.Fatalf("bob still has access: %s", n)
	}
	for _, p := range []string{"/-/bookmarks", "/"} {
		lacks(t, p, bob.get(p).want(t, 200), "secretkelp")
	}

	// It follows a new name, and goes with the bookmark, the repo and the account.
	amy.post("/"+kelp+"/settings/rename", "name", "tide")
	bob.get("/-/bookmarks").want(t, 200, "amy/tide")
	if p := bob.post("/amy/tide/bookmark").want(t, 200, add); !strings.Contains(p.path, "tide") {
		t.Errorf("landed on %s", p.path)
	}
	lacks(t, "bob's bookmarks", bob.get("/-/bookmarks").want(t, 200), "amy/tide")
	bob.post("/amy/tide/bookmark", "on", "1").want(t, 200)
	root.post("/-/admin/users/"+id+"/delete", "confirm", "bob")
	if n := c.row("SELECT COUNT(*) FROM bookmarks"); n != "0" {
		t.Errorf("%s bookmarks outlive their account", n)
	}
}
