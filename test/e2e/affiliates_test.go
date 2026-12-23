package e2e

import (
	"strings"
	"testing"
)

func TestAffiliates(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve")
	anon := c.browser()
	bobID := root.userID("bob")
	const mark = `class="affiliation"`
	for _, name := range []string{"reef", "tide"} {
		amy.post("/-/orgs", "name", name).want(t, 200)
		amy.post("/-/repos", "owner", name, "name", "open", "visibility", "public").want(t, 200)
	}
	amy.post("/-/repos", "owner", "reef", "name", "secret", "visibility", "private").want(t, 200)
	bob.newRepo("mine", "public")
	shows := func(want bool, texts ...string) {
		t.Helper()
		for _, b := range []*browser{anon, eve} {
			p := b.get("/bob").want(t, 200)
			if strings.Contains(p.body, mark) != want {
				t.Errorf("mark beside the name: want %v", want)
			}
			p.want(t, 200, texts...)
		}
	}

	// Only verified organizations can, and only their owners.
	amy.get("/-/orgs/reef/settings").want(t, 200, "An admin has to verify this organization")
	amy.post("/-/orgs/reef/affiliate", "username", "bob", "title", "Maintainer").want(t, 422, "verified")
	for _, name := range []string{"reef", "tide"} {
		root.post("/-/admin/users/"+root.userID(name)+"/verify").want(t, 200)
	}
	for _, b := range []*browser{eve, bob.browser} {
		b.post("/-/orgs/reef/affiliate", "username", "bob").want(t, 403)
		b.post("/-/orgs/reef/unaffiliate", "user_id", bobID).want(t, 403)
	}
	for _, bad := range []string{"\u2705 Staff", strings.Repeat("x", 41)} {
		amy.post("/-/orgs/reef/affiliate", "username", "bob", "title", bad).want(t, 422)
	}
	amy.post("/-/orgs/reef/affiliate", "username", "nobody").want(t, 422, "no user")
	amy.post("/-/orgs/reef/affiliate", "username", "tide").want(t, 422, "no user")
	amy.post("/-/orgs/reef/affiliate", "username", "bob", "title", "Maintainer").want(t, 200, "has not accepted yet")
	amy.post("/-/orgs/reef/affiliate", "username", "bob").want(t, 422, "already")

	// Nothing shows before the person agrees, to exactly what they were shown.
	shows(false)
	bob.get("/").want(t, 200, "reef wants to confirm you")
	bob.get("/-/settings").want(t, 200, "Wants to confirm you as Maintainer")
	bob.post("/-/orgs/reef/by-name", "on", "1").want(t, 404)
	bob.post("/-/orgs/reef/accept-affiliation", "title", "Owner").want(t, 404)
	eve.post("/-/orgs/reef/accept-affiliation", "title", "Maintainer").want(t, 404)
	bob.post("/-/orgs/reef/accept-affiliation", "title", "Maintainer").want(t, 200, "beside your name")
	shows(true, "Maintainer at reef, confirmed by reef")

	// It gives no access.
	bob.get("/reef/secret").want(t, 404)
	bob.get("/-/orgs/reef/settings").want(t, 403)
	bob.get("/reef/open/settings").want(t, 403)

	// A second one goes to the list only, until chosen.
	amy.post("/-/orgs/tide/affiliate", "username", "bob").want(t, 200)
	bob.post("/-/orgs/tide/accept-affiliation", "title", "").want(t, 200)
	shows(true, "Maintainer at reef, confirmed by reef", "Affiliated with tide")
	bob.post("/-/orgs/tide/by-name", "on", "1").want(t, 200)
	shows(true, "Affiliated with tide, confirmed by tide", "Maintainer at reef")
	bob.post("/-/orgs/tide/by-name", "on", "0").want(t, 200)
	shows(false, "Affiliated with tide", "Maintainer at reef")
	bob.post("/-/orgs/reef/by-name", "on", "1").want(t, 200)

	// It hides while the organization is not verified or has nothing public.
	reef := root.userID("reef")
	root.post("/-/admin/users/"+reef+"/unverify").want(t, 200)
	shows(false)
	root.post("/-/admin/users/"+reef+"/verify").want(t, 200)
	amy.post("/reef/open/settings/visibility", "visibility", "private").want(t, 200)
	shows(false)
	amy.get("/-/orgs/reef/settings").want(t, 200, "until reef has a public repo")
	amy.post("/reef/open/settings/visibility", "visibility", "public").want(t, 200)
	shows(true)

	// Either side ends it.
	bob.post("/-/orgs/tide/end-affiliation").want(t, 200)
	amy.post("/-/orgs/reef/unaffiliate", "user_id", bobID).want(t, 200)
	shows(false)
	if p := anon.get("/bob"); strings.Contains(p.body, "at reef") || strings.Contains(p.body, "with tide") {
		t.Error("still lists an affiliation that ended")
	}
}
