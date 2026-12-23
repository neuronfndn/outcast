package e2e

import (
	"regexp"
	"testing"
)

func TestAdvisoryAlerts(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	mal := root.invite("mal").machine("mal")
	lib, app := bob.project("pearl", "public"), amy.project("reef", "public")
	id := regexp.MustCompile(`x_outcast-[a-z2-7]{12}`)
	publish := func(u *gitUser, repo, title string, product ...string) string {
		t.Helper()
		fields := []string{"title", title, "details", "Bad.", "severity", "high", "ecosystem", product[0], "package", product[1], "affected", product[2], "patched", product[3]}
		aid := id.FindString(u.post("/"+repo+"/security", fields...).want(t, 200, title).body)
		u.post("/"+repo+"/security/"+aid+"/publish").want(t, 200, "Published")
		return aid
	}
	// settled waits until the alerts know of everything so far.
	settled := func() {
		t.Helper()
		c.eventually("the alerts", func() bool {
			return c.row(`SELECT (SELECT MAX(id) FROM events) <= (SELECT event_id FROM event_cursors WHERE consumer = 'advisory-alerts') AND NOT EXISTS (SELECT 1 FROM event_deliveries WHERE consumer = 'advisory-alerts')`) == "1"
		})
	}
	host := c.cfg.Host()
	amy.commit("reef", "go.mod", "module x\n\nrequire "+host+"/"+lib+" v1.2.0\n", "go")
	amy.commit("reef", "web/package-lock.json", `{"packages":{"node_modules/Left-Pad":{"version":"1.3.0"}}}`, "npm")
	amy.git("reef", "push", "-q", "origin", "main")

	// Anyone can publish anything, so that alone is no reason to worry.
	malRepo := mal.project("scare", "public")
	scare := publish(mal, malRepo, "Send me money", "npm", "left-pad", "", "")
	settled()
	lacks(t, "the security page", amy.get("/"+app+"/security").want(t, 200), "Send me money", "Problems in what this uses")
	// But the repo of a Go package knows about that package.
	pearl := publish(bob, lib, "Pearls roll away", "Go", host+"/"+lib, "< 1.4.0", "1.4.0")
	settled()
	amy.get("/-/inbox").want(t, 200, "Uses something with a security problem: Pearls roll away")
	amy.get("/"+app+"/security").want(t, 200, "Problems in what this uses", "Pearls roll away", "v1.2.0 in go.mod", "update to 1.4.0")
	amy.get("/-/inbox").want(t, 200, "All caught up")
	for name, b := range map[string]*browser{"bob": bob.browser, "a visitor": c.browser()} {
		lacks(t, "the page for "+name, b.get("/"+app+"/security").want(t, 200), "Pearls", "Problems in what")
	}
	bob.post("/"+app+"/security/"+pearl+"/dismiss", "on", "1").want(t, 403)
	amy.post("/"+app+"/security/"+scare+"/dismiss", "on", "1").want(t, 404)
	amy.post("/"+app+"/security/"+pearl+"/dismiss", "on", "1").want(t, 200, "1 dismissed problem", "Bring back")
	amy.post("/"+app+"/security/"+pearl+"/dismiss").want(t, 200, "Problems in what this uses")

	// Trust makes a difference.
	amy.post("/-/vouch/mal", "on", "1").want(t, 200)
	amy.commit("reef", "x", "x\n", "x")
	amy.git("reef", "push", "-q", "origin", "main")
	settled()
	amy.get("/"+app+"/security").want(t, 200, "Send me money", "1.3.0 in web/package-lock.json", "no patched version yet")
	// What is private stays so, title included.
	mal.post("/"+malRepo+"/settings/visibility", "visibility", "private").want(t, 200)
	lacks(t, "the security page", amy.get("/"+app+"/security").want(t, 200), "Send me money")
	lacks(t, "the inbox", amy.get("/-/inbox?show=all").want(t, 200), "Send me money")

	// Updating makes it go away.
	amy.commit("reef", "go.mod", "module x\n\nrequire "+host+"/"+lib+" v1.4.0\n", "update")
	amy.git("reef", "push", "-q", "origin", "main")
	settled()
	lacks(t, "the security page", amy.get("/"+app+"/security").want(t, 200), "Pearls")
	// It comes back if the advisory turns out to be about more, and goes with it.
	bob.post("/"+lib+"/security/"+pearl+"/edit", "title", "Pearls still roll", "details", "Bad.", "severity", "high", "ecosystem", "Go", "package", host+"/"+lib, "affected", "<= 1.4.0", "patched", "1.5.0").want(t, 200)
	settled()
	amy.get("/"+app+"/security").want(t, 200, "Pearls still roll")
	bob.post("/"+lib+"/security/"+pearl+"/withdraw").want(t, 200)
	settled()
	lacks(t, "the security page", amy.get("/"+app+"/security").want(t, 200), "Pearls")
}
