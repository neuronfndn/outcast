package e2e

import (
	"fmt"
	"strings"
	"testing"
)

func TestOrganizations(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	anon := c.browser()
	bobID, amyID := root.userID("bob"), root.userID("amy")

	for _, bad := range []string{"", "bob", "-x", "a/b", "../x"} {
		amy.post("/-/orgs", "name", bad).want(t, 422)
	}
	anon.post("/-/orgs", "name", "kelpco").want(t, 200, "Sign in")
	amy.post("/-/orgs", "name", "KelpCo").want(t, 200, "kelpco", "Invite someone")
	eve.post("/-/orgs", "name", "kelpco").want(t, 422, "taken")
	anon.get("/kelpco").want(t, 404) // nothing public yet

	// Only owners create repos and see the settings.
	for _, u := range []*gitUser{bob, eve} {
		u.post("/-/repos", "owner", "kelpco", "name", "x").want(t, 403)
		u.get("/-/orgs/kelpco/settings").want(t, 403)
		u.post("/-/orgs/kelpco/invite", "username", "eve", "role", "3").want(t, 403)
		u.post("/-/orgs/kelpco/profile", "bio", "pwned").want(t, 403)
		u.post("/-/orgs/kelpco/showcase", "kind", "cve", "title", "CVE-2026-12345").want(t, 403)
		u.post("/-/orgs/kelpco/delete", "confirm", "kelpco").want(t, 403)
		u.post("/-/orgs/kelpco/accept").want(t, 404)
	}
	anon.get("/-/orgs/kelpco/settings").want(t, 200, "Sign in")
	amy.get("/-/repos/new?owner=kelpco").want(t, 200, `<option value="kelpco" selected`)
	amy.post("/-/repos", "owner", "kelpco", "name", "secret", "visibility", "private").want(t, 200)
	const secret = "kelpco/secret"
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a.txt", "one", "one")
	amy.git("w", "push", "-q", c.sshURL(secret), "main")

	// An invitation gives nothing until it is accepted.
	amy.post("/-/orgs/kelpco/invite", "username", "nobody", "role", "2").want(t, 422, "no user")
	amy.post("/-/orgs/kelpco/invite", "username", "kelpco", "role", "2").want(t, 422, "no user")
	amy.post("/-/orgs/kelpco/invite", "username", "bob", "role", "4").want(t, 422)
	amy.post("/-/orgs/kelpco/invite", "username", "bob", "role", "1").want(t, 200, "not joined yet")
	amy.post("/-/orgs/kelpco/invite", "username", "bob", "role", "1").want(t, 422, "already")
	bob.get("/"+secret).want(t, 404)
	if p := eve.get("/kelpco").want(t, 200); strings.Contains(p.body, `href="/bob"`) || strings.Contains(p.body, "secret") {
		t.Error("shows an open invitation or a private repo")
	}
	bob.get("/").want(t, 200, "invited you to join kelpco")
	bob.post("/-/orgs/kelpco/accept").want(t, 200, "secret", `href="/bob"`)
	bob.post("/-/orgs/kelpco/accept").want(t, 404)

	// Read, then write, then nothing.
	bob.get("/"+secret).want(t, 200)
	bob.git("", "clone", "-q", c.sshURL(secret), "w")
	bob.commit("w", "b.txt", "two", "two")
	bob.fails("", "w", "push", "-q", c.sshURL(secret), "main")
	bob.get("/"+secret+"/settings").want(t, 403)
	bob.post("/-/orgs/kelpco/role", "user_id", bobID, "role", "3").want(t, 403)
	amy.post("/-/orgs/kelpco/role", "user_id", bobID, "role", "2").want(t, 200)
	bob.git("w", "push", "-q", c.sshURL(secret), "main")
	bob.get("/"+secret+"/settings").want(t, 403)
	bob.get("/").want(t, 200, secret)
	eve.get("/"+secret).want(t, 404)
	root.get("/"+secret).want(t, 404)
	eve.fails("", "", "clone", "-q", c.sshURL(secret), "no")
	amy.post("/-/orgs/kelpco/remove", "user_id", bobID).want(t, 200)
	bob.get("/"+secret).want(t, 404)
	bob.fails("", "w", "pull", "-q", c.sshURL(secret), "main")

	// There is always an owner.
	amy.post("/-/orgs/kelpco/leave").want(t, 422, "needs an owner")
	amy.post("/-/orgs/kelpco/remove", "user_id", amyID).want(t, 422, "needs an owner")
	amy.post("/-/orgs/kelpco/role", "user_id", amyID, "role", "1").want(t, 422, "needs an owner")
	amy.post("/-/orgs/kelpco/invite", "username", "bob", "role", "3").want(t, 200)
	amy.post("/-/orgs/kelpco/leave").want(t, 422, "needs an owner") // bob has not agreed
	root.post("/-/admin/users/"+amyID+"/delete").want(t, 422, "only owner of kelpco")
	bob.post("/-/orgs/kelpco/accept").want(t, 200, "Settings")
	bob.get("/"+secret+"/settings").want(t, 200)
	amy.post("/-/orgs/kelpco/leave").want(t, 200)
	amy.get("/"+secret).want(t, 404)

	// Organizations cannot sign in, join, collaborate or become admins.
	oid := root.userID("kelpco")
	for _, action := range []string{"grant-admin", "recovery"} {
		root.post("/-/admin/users/"+oid+"/"+action).want(t, 422)
	}
	anon.post("/-/recover/code", "username", "kelpco", "code", "aaaa-aaaa-aaaa-aaaa").want(t, 422)
	mine := amy.newRepo("mine", "private")
	amy.post("/"+mine+"/settings/collaborators", "username", "kelpco", "access", "write").want(t, 422, "no user")

	// Its number per person is limited.
	for i := range 3 {
		eve.post("/-/orgs", "name", fmt.Sprintf("reef-%d", i)).want(t, 200)
	}
	eve.post("/-/orgs", "name", "reef-3").want(t, 422, "up to 3")

	// Profile, showcase, vouches and the checkmark.
	bob.post("/-/orgs/kelpco/profile", "bio", "We grow kelp", "pronouns", "they", "show_private", "1", "link", "").want(t, 200, "We grow kelp")
	bob.post("/"+secret+"/settings/visibility", "visibility", "public").want(t, 200)
	bob.post("/-/vouch/kelpco", "on", "1").want(t, 422, "you are in")
	eve.post("/-/vouch/kelpco", "on", "1").want(t, 200, "Vouched for by 1 person")
	p := anon.get("/kelpco").want(t, 200, "We grow kelp", "is-org", "secret")
	for _, no := range []string{"bob", "eve", "they", "Activity", "checkmark"} {
		if strings.Contains(p.body, no) {
			t.Errorf("shows %q to a visitor", no)
		}
	}
	for i := range 7 {
		want := 200
		if i == 6 {
			want = 422
		}
		bob.post("/-/orgs/kelpco/showcase", "kind", "cve", "title", fmt.Sprintf("CVE-2026-1000%d", i)).want(t, want)
	}
	root.post("/-/admin/users/"+oid+"/verify").want(t, 200)
	const filled = `class="checkmark is-org"`
	bob.post("/-/orgs/kelpco/showcase", "kind", "cve", "title", "CVE-2026-10007").want(t, 200) // more room
	anon.get("/"+secret).want(t, 200, filled)
	anon.get("/kelpco").want(t, 200, filled)
	if p := bob.get("/bob").want(t, 200); strings.Contains(p.body, "Member of") {
		t.Error("shows a membership nobody chose to show")
	}
	bob.post("/-/orgs/kelpco/show", "on", "1").want(t, 200, "on your profile")
	bob.get("/bob").want(t, 200, "Member of kelpco")
	eve.post("/-/orgs/kelpco/show", "on", "1").want(t, 404)

	// Suspending or deleting it takes its repos away from everyone.
	root.post("/-/admin/users/"+oid+"/suspend").want(t, 200)
	bob.get("/"+secret).want(t, 404)
	bob.get("/-/orgs/kelpco/settings").want(t, 404)
	root.post("/-/admin/users/"+oid+"/unsuspend").want(t, 200)
	bob.post("/-/orgs/kelpco/delete", "confirm", "nope").want(t, 422)
	bob.post("/-/orgs/kelpco/delete", "confirm", "kelpco").want(t, 200)
	bob.get("/"+secret).want(t, 404)
	bob.get("/kelpco").want(t, 404)
	bob.post("/-/orgs", "name", "kelpco").want(t, 422, "taken")
	root.post("/-/admin/users/"+bobID+"/delete").want(t, 200)
}
