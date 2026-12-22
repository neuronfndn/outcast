package e2e

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func lacks(t *testing.T, where string, p page, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(p.body, s) {
			t.Errorf("%s shows %q", where, s)
		}
	}
}

// Who sees what on the front page, and above all what they do not.
func TestHome(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	r := amy.project("secretkelp", "private")
	pulls := "/" + r + "/pulls"
	amy.git("secretkelp", "switch", "-q", "-c", "waves")
	amy.commit("secretkelp", "w", "w\n", "waves")
	amy.git("secretkelp", "push", "-q", "origin", "waves")
	amy.post(pulls, "source", "waves", "target", "main", "title", "Hidden waves", "body", "What do you think, @bob and @eve?").want(t, 200)
	amy.get("/").want(t, 200, "Hidden waves", "Opened", "Active repos", `href="/`+r+`"`)
	eve.post("/-/vouch/amy", "on", "1").want(t, 200)
	for name, b := range map[string]*browser{"eve": eve.browser, "bob": bob.browser, "root": root, "a visitor": c.browser()} {
		lacks(t, name+"'s home", b.get("/").want(t, 200), "secretkelp", "Hidden waves")
	}
	lacks(t, "eve's repo list", eve.get("/-/repos").want(t, 200), "secretkelp")

	// With access, the mention counts.
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)
	bob.get("/").want(t, 200, "Mentioned in", "Hidden waves", "opened #1")
	lacks(t, "eve's home", eve.get("/").want(t, 200), "secretkelp", "Hidden waves")
	amy.get(pulls+"/1").want(t, 200, `<a href="/bob" rel="nofollow noreferrer">@bob</a>`, "Ask for a review")

	// Asking people.
	amy.post(pulls+"/1/assign", "person", "bob").want(t, 422, "from the list") // only reads
	amy.post(pulls+"/1/request", "person", "eve").want(t, 422, "from the list")
	amy.post(pulls+"/1/request", "person", "amy").want(t, 422, "from the list")
	bob.post(pulls+"/1/request", "person", "bob").want(t, 403)
	eve.post(pulls+"/1/request", "person", "eve").want(t, 404)
	amy.post(pulls+"/1/request", "person", "bob").want(t, 200, "asked bob for a review", "was asked for a review")
	bob.get("/").want(t, 200, "Review requested", "Hidden waves")
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	amy.post(pulls+"/1/assign", "person", "bob").want(t, 200, "assigned bob")
	head := amy.git("secretkelp", "rev-parse", "waves")
	bob.post(pulls+"/1/review", "verdict", "approve", "head", head).want(t, 200)
	if p := bob.get("/").want(t, 200, "Assigned to", "Ready to merge"); strings.Contains(p.body, "Review requested") {
		t.Error("the review is done but still asked for")
	}
	amy.post(pulls+"/1/assign").want(t, 200, "unassigned bob")
	bob.get("/").want(t, 200, "Mentioned in")

	// Taking the access away takes it off the page.
	amy.post("/"+r+"/settings/visibility", "visibility", "public").want(t, 200)
	eve.get("/").want(t, 200, "Mentioned in", "Hidden waves")
	c.browser().get("/").want(t, 200, "secretkelp", "invite-only")
	lacks(t, "a visitor's push request", c.browser().get(pulls+"/1").want(t, 200), `href="/bob"`)
	amy.post("/"+r+"/settings/visibility", "visibility", "private").want(t, 200)
	lacks(t, "eve's home", eve.get("/").want(t, 200), "secretkelp", "Hidden waves")

	// Merged ones wait for nobody, and the author hears who did it.
	bob.merge(r, 1, "squash").want(t, 200)
	amy.get("/").want(t, 200, "merged #1", "Hidden waves", "No open push requests need you")
	bob.get("/").want(t, 200, "No open push requests need you")
	lacks(t, "eve's home", eve.get("/").want(t, 200), "secretkelp", "Hidden waves")
	amy.post(pulls+"/1/request", "person", "bob").want(t, 422, "is merged")

	// It all comes back from Git.
	people := "SELECT group_concat(pull_id || user_id || reason) FROM pull_people"
	amy.git("secretkelp", "switch", "-q", "-c", "foam", "main")
	amy.commit("secretkelp", "f", "f\n", "foam")
	amy.git("secretkelp", "push", "-q", "origin", "foam")
	amy.post(pulls, "source", "foam", "target", "main", "title", "Foam", "body", "@bob").want(t, 200)
	amy.post(pulls+"/2/request", "person", "bob").want(t, 200)
	before, merger := c.row(people), amy.pull(r, 1, "merged_by")
	if before == "" || merger != root.userID("bob") {
		t.Fatalf("people %q, merged by %q", before, merger)
	}
	c.stop()
	d := openDB(t, c)
	for _, q := range []string{"DELETE FROM pull_people", "DELETE FROM pulls", "UPDATE repos SET pulls_index = 1"} { // as an older version left it
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	c.start()
	c.eventually("the index", func() bool { return c.row(people) == before && amy.pull(r, 1, "merged_by") == merger })
}

func TestAnnouncements(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	const admin = "/-/admin/announcements"
	amy.get(admin).want(t, 404)
	amy.post(admin, "body", "mine now").want(t, 404)
	c.browser().post(admin, "body", "mine now").want(t, 404)
	root.post(admin, "body", " ").want(t, 422, "Write something")
	root.post(admin, "body", strings.Repeat("x", 11<<10)).want(t, 422, "10 KB")
	root.post(admin, "body", "Down on **Sunday** <script>alert(1)</script>", "pin", "on").want(t, 200, "Down on")
	home := amy.get("/").want(t, 200, "Down on <strong>Sunday</strong>", "Pinned", "by root", "from the Outcast team")
	lacks(t, "home", home, "<script>alert")
	lacks(t, "a visitor's home", c.browser().get("/").want(t, 200), "Sunday")
	root.post(admin, "body", "Second", "pin", "on").want(t, 200)
	if n := c.row("SELECT COUNT(*) FROM announcements WHERE pinned = 1"); n != "1" {
		t.Errorf("%s pinned", n)
	}
	id := c.row("SELECT id FROM announcements WHERE pinned = 1")
	amy.post(admin+"/"+id+"/delete").want(t, 404)
	root.post(admin+"/"+id+"/nonsense").want(t, 404)
	root.post(admin+"/nothing/pin").want(t, 404)
	if n := c.row("SELECT id FROM announcements WHERE pinned = 1"); n != id {
		t.Error("a failed pin removed the other one")
	}
	root.post(admin+"/"+id+"/edit", "body", "Second, edited").want(t, 200, "Second, edited")
	amy.get("/").want(t, 200, "Second, edited", "(edited)")
	root.post(admin+"/"+id+"/delete").want(t, 200)
	lacks(t, "home", amy.get("/").want(t, 200), "Second, edited")
	if n := c.row("SELECT COUNT(*) FROM audit_log WHERE action LIKE 'announcement.%'"); n != "4" {
		t.Errorf("%s audit entries", n)
	}
}

// The preferences of the sidebar and the greeting come from cookies that
// anyone can write.
func TestSidebar(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "public")
	const open = `data-side="side" checked`
	amy.get("/").want(t, 200, `data-side="side-home" checked`, "Hello, amy")
	page := amy.get("/"+r).want(t, 200, `data-side="side"`, `aria-current="true"`)
	if strings.Contains(page.body, open) {
		t.Error("the sidebar is open outside of home")
	}
	u, _ := url.Parse(c.url)
	set := func(name, v string) { amy.http.Jar.SetCookies(u, []*http.Cookie{{Name: name, Value: v, Path: "/"}}) }
	set("side", "1")
	set("side-home", "0")
	set("tz", "<b>1</b>")
	amy.get("/"+r).want(t, 200, open)
	if p := amy.get("/").want(t, 200, "Hello, amy"); strings.Contains(p.body, `data-side="side-home" checked`) {
		t.Error("the sidebar does not stay closed")
	}
	set("tz", "120")
	lacks(t, "home", amy.get("/").want(t, 200), "Hello, amy")
	c.browser().get("/"+r).want(t, 200, "Sign in", `data-side="side"`)
}
