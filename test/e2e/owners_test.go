package e2e

import (
	"strings"
	"testing"
)

func TestCodeOwners(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	eve, dan := root.invite("eve"), root.invite("dan")
	r := amy.project("kelp", "public")
	for _, who := range []string{"bob", "eve"} {
		amy.post("/"+r+"/settings/collaborators", "username", who, "access", "read").want(t, 200)
	}
	// dan has no part in the repo, so a file cannot send anything to dan.
	amy.write("kelp", "CODEOWNERS", "* @amy @dan\n*.md @Bob\n/sea/ @eve\n")
	amy.commit("kelp", "sea/a", "a\n", "owners")
	amy.git("kelp", "push", "-q", "origin", "main")
	pulls := "/" + r + "/pulls"

	amy.git("kelp", "switch", "-q", "-c", "words")
	// Changing the file here changes nothing here.
	amy.write("kelp", "CODEOWNERS", "* @eve\n")
	amy.commit("kelp", "x.md", "x\n", "words")
	amy.git("kelp", "push", "-q", "origin", "words")
	amy.post(pulls, "source", "words", "target", "main", "title", "Words").want(t, 200, "bob owns some of this code and was asked")
	lacks(t, "the push request", amy.get(pulls+"/1"), "eve owns", "dan owns", "amy owns", "bob and")
	c.eventually("bob's inbox", func() bool { return contains(bob.get("/-/inbox"), "amy asked for your review of Words") })

	// More files, more owners. Nobody is asked twice.
	amy.post(pulls+"/1/request").want(t, 200, "no longer asks bob")
	amy.commit("kelp", "sea/b", "b\n", "sea")
	amy.git("kelp", "push", "-q", "origin", "words")
	amy.headOf(r, 1, amy.git("kelp", "rev-parse", "HEAD"))
	p := amy.get(pulls+"/1").want(t, 200, "eve owns some of this code and was asked")
	lacks(t, "the push request", p, "bob and eve own")
	if got := c.row(`SELECT COUNT(*) FROM pull_people WHERE reason = 1`); got != "1" {
		t.Errorf("%s people are asked", got)
	}
	lacks(t, "dan's inbox", dan.get("/-/inbox"), "Words")
	eve.get("/").want(t, 200, "Review requested")

	// A stack asks for each of its push requests.
	amy.git("kelp", "switch", "-q", "main")
	amy.git("kelp", "switch", "-q", "-c", "pile")
	amy.commit("kelp", "y.md", "y\n", "One\n\n"+"Change-Id: I"+"1111111111111111111111111111111111111111")
	amy.commit("kelp", "sea/c", "c\n", "Two\n\n"+"Change-Id: I"+"2222222222222222222222222222222222222222")
	amy.git("kelp", "push", "-q", "origin", "pile")
	amy.post(pulls, "source", "pile", "target", "main", "stack", "1").want(t, 200)
	amy.get(pulls+"/2").want(t, 200, "bob owns")
	amy.get(pulls+"/3").want(t, 200, "eve owns")
}

func contains(p page, text string) bool { return len(p.body) > 0 && strings.Contains(p.body, text) }
