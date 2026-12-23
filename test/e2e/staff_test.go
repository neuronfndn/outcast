package e2e

import (
	"bytes"
	"database/sql"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// find returns the first group of re on a page.
func (p page) find(t *testing.T, re string) string {
	t.Helper()
	m := regexp.MustCompile(re).FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("%s: nothing matches %s in\n%s", p.path, re, p.body)
	}
	return m[1]
}

func TestReportsAndModerators(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	mod, eve, anon := root.invite("mod"), root.invite("eve"), c.browser()
	const kelp, secret, reports = "amy/kelp", "amy/secret", "/-/admin/reports"
	amy.newRepo("kelp", "public")
	amy.newRepo("secret", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a.txt", "one", "one")
	amy.git("w", "push", "-q", c.sshURL(kelp), "main")
	amy.git("w", "switch", "-qc", "topic")
	amy.commit("w", "b.txt", "two", "two")
	amy.git("w", "push", "-q", c.sshURL(kelp), "topic")
	amy.post("/"+kelp+"/pulls", "source", "topic", "target", "main", "title", "Two").want(t, 200)
	pull := "/" + kelp + "/pulls/1"
	bob.post(pull+"/comment", "body", "buy my @mod **pills**").want(t, 200, "<strong>pills</strong>")
	comment := amy.get(pull).find(t, `id="report-(\w+)"`)

	// Moderators see one page. Nobody else sees even that.
	root.post("/-/admin/staff", "username", "nobody", "role", "moderator").want(t, 422, "no user")
	root.post("/-/admin/staff", "username", "mod", "role", "king").want(t, 422)
	eve.post("/-/admin/staff", "username", "eve", "role", "admin").want(t, 404)
	mod.get(reports).want(t, 404)
	root.post("/-/admin/staff", "username", "mod", "role", "moderator").want(t, 200, "Handles reports")
	if p := mod.get("/-/admin").want(t, 200, "Nothing to look at"); p.path != reports || strings.Contains(p.body, "Audit log") {
		t.Errorf("a moderator sees %s", p.path)
	}
	eveID := root.userID("eve")
	repoID := root.get("/-/admin/repos").find(t, `/-/admin/repos/(\w+)/disable`)
	for _, p := range []string{"", "/users", "/users/" + eveID, "/orgs", "/repos", "/staff", "/invites", "/announcements", "/settings", "/branding", "/limits", "/features", "/jobs", "/backups", "/audit"} {
		eve.get("/-/admin"+p).want(t, 404)
		anon.get("/-/admin"+p).want(t, 404)
		if p != "" {
			mod.get("/-/admin"+p).want(t, 404)
		}
	}
	for _, p := range []string{"/users/" + eveID + "/suspend", "/users/" + eveID + "/delete", "/users/" + root.userID("mod") + "/grant-admin", "/repos/" + repoID + "/disable", "/repos/" + repoID + "/delete", "/staff", "/settings",
		"/limits", "/features", "/branding", "/branding/logo", "/branding/logo/remove", "/jobs/repo-delete/1/retry", "/backups", "/backups/settings", "/announcements"} {
		mod.post("/-/admin"+p, "username", "mod", "role", "admin", "name", "x", "body", "x").want(t, 404)
		eve.post("/-/admin"+p).want(t, 404)
	}
	eve.get(reports).want(t, 404)
	anon.get(reports).want(t, 404)

	// What someone cannot see, they cannot report, and it looks like nothing is there.
	const why = "Sells pills"
	eve.post("/"+secret+"/report", "reason", why).want(t, 404)
	eve.post("/-/report/nobody", "reason", why).want(t, 404)
	eve.post(pull+"/comment-report", "comment", strings.Repeat("0", 40), "reason", why).want(t, 404)
	anon.post("/"+kelp+"/report", "reason", why).want(t, 200, "Sign in")
	anon.post("/-/report/amy", "reason", why).want(t, 200, "Sign in")
	eve.post("/"+kelp+"/report", "reason", "  ").want(t, 422)
	eve.post("/"+kelp+"/report", "reason", strings.Repeat("a", 1001)).want(t, 422)
	amy.post("/"+kelp+"/report", "reason", why).want(t, 422, "yours")

	// A comment: hide it, and bring it back.
	eve.post(pull+"/comment-report", "comment", comment, "reason", why).want(t, 200, "will look at it")
	eve.post(pull+"/comment-report", "comment", comment, "reason", why).want(t, 422, "already")
	amy.post(pull+"/comment-report", "comment", comment, "reason", "<script>alert(1)</script>").want(t, 200)
	p := mod.get(reports).want(t, 200, "A comment by bob in amy/kelp #1", why, "buy my @mod **pills**", "&lt;script&gt;")
	lacks(t, "reports", p, "<script>alert")
	id := p.find(t, `/reports/(\w+)/hide`)
	eve.post(reports+"/"+id+"/hide").want(t, 404)
	mod.post(reports+"/"+id+"/disable").want(t, 404) // not a repo
	mod.post(reports+"/"+id+"/undo").want(t, 404)
	mod.post(reports+"/"+id+"/hide").want(t, 200, "Nothing to look at", "Comment hidden") // and both reports are closed
	mod.post(reports+"/"+id+"/hide").want(t, 404)
	for _, b := range []*browser{amy.browser, bob.browser, anon} {
		lacks(t, "the push request", b.get(pull).want(t, 200, "staff of this Cast removed"), "pills")
	}
	eve.get("/").want(t, 200, "Thank you for your report about a comment by bob")
	bob.post(pull+"/comment-edit", "comment", comment, "body", "more pills") // the author cannot bring it back
	lacks(t, "the push request", eve.get(pull), "pills")
	mod.post(reports+"/"+id+"/undo").want(t, 200, "Undone")
	eve.get(pull).want(t, 200, "pills")
	mod.post(reports+"/"+id+"/undo").want(t, 404)

	// A repo, and the person behind it.
	eve.post("/"+kelp+"/report", "reason", why).want(t, 200)
	id = mod.get(reports).find(t, `/reports/(\w+)/disable`)
	mod.post(reports+"/"+id+"/disable").want(t, 200, "Repo disabled")
	eve.get("/"+kelp).want(t, 422, "disabled")
	mod.post(reports+"/"+id+"/undo").want(t, 200)
	eve.get("/"+kelp).want(t, 200)
	eve.post("/-/report/amy", "reason", why).want(t, 200)
	id = mod.get(reports).find(t, `/reports/(\w+)/suspend`)
	mod.post(reports+"/"+id+"/suspend").want(t, 200, "amy suspended")
	amy.get("/-/settings").want(t, 200, "Sign in")
	mod.post(reports+"/"+id+"/undo").want(t, 200)
	if s := c.row("SELECT state FROM users WHERE username = 'amy'"); s != "active" {
		t.Errorf("amy is %s", s)
	}
}

func TestModeratorsCannotSuspendStaff(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	mod, eve := root.invite("mod"), root.invite("eve")
	root.post("/-/admin/staff", "username", "mod", "role", "moderator").want(t, 200)
	eve.post("/-/report/root", "reason", "Rude").want(t, 200)
	p := mod.get("/-/admin/reports")
	lacks(t, "reports", p, "Suspend root")
	id := p.find(t, `/reports/(\w+)/dismiss`)
	mod.post("/-/admin/reports/"+id+"/suspend").want(t, 422, "Only admins")
	root.get("/-/admin").want(t, 200, "Users")
	mod.post("/-/admin/reports/"+id+"/dismiss").want(t, 200, "Dismissed")
	root.get("/-/admin/audit?only=report&q=mod").want(t, 200, "report.dismissed")
	lacks(t, "the filtered log", root.get("/-/admin/audit?only=user&q=eve").want(t, 200, "Nothing matches"), "report.dismissed")

	// Losing the role closes the page at once.
	root.post("/-/admin/users/"+root.userID("mod")+"/revoke-moderator").want(t, 200, "Make moderator")
	mod.get("/-/admin/reports").want(t, 404)
}

func TestFeatureSwitches(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	const kelp = "amy/kelp"
	amy.newRepo("kelp", "public")
	amy.newRepo("own", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a.txt", "one", "one")
	amy.git("w", "push", "-q", c.sshURL(kelp), "main")
	bob.get("/"+kelp).want(t, 200, "/amy/kelp/fork")

	root.post("/-/admin/features").want(t, 200) // no box ticked
	lacks(t, "the repo", bob.get("/"+kelp).want(t, 200), "/amy/kelp/fork")
	bob.get("/"+kelp+"/fork").want(t, 404)
	bob.post("/"+kelp+"/fork", "name", "kelp").want(t, 422, "turned off")
	bob.get("/-/repos/import").want(t, 404)
	bob.post("/-/repos/import", "name", "x", "address", "https://example.com/x/y.git").want(t, 422, "turned off")
	bob.post("/-/orgs", "name", "kelpco").want(t, 422, "Only admins")
	root.post("/-/orgs", "name", "rootco").want(t, 200)
	bob.post("/-/repos", "name", "x", "visibility", "public").want(t, 422, "private")
	bob.post("/-/repos", "name", "x", "visibility", "private").want(t, 200)
	amy.post("/amy/own/settings/visibility", "visibility", "public")
	if s := c.row("SELECT private FROM repos WHERE name = 'own'"); s != "1" {
		t.Error("a private repo became public")
	}
	c.browser().get("/"+kelp).want(t, 200) // what is public stays

	root.post("/-/admin/features", "forks", "on", "public_repos", "on").want(t, 200)
	bob.post("/"+kelp+"/fork", "name", "kelp", "visibility", "public").want(t, 200)
}

func TestBranding(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	root.post("/-/admin/branding", "accent", `x" onload="`).want(t, 422)
	root.post("/-/admin/branding", "accent", "teal").want(t, 200)
	c.browser().get("/").want(t, 200, "accent-teal")

	root.uploadTo("/-/admin/branding/logo", []byte("<svg onload=alert(1)>")).want(t, 422, "could not be read")
	var pic bytes.Buffer
	png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 400, 300)))
	root.uploadTo("/-/admin/branding/logo", pic.Bytes()).want(t, 200)
	src := c.browser().get("/").find(t, `src="(/-/logo/\w+)"`)
	if p := c.browser().get(src).want(t, 200); http.DetectContentType([]byte(p.body)) != "image/png" {
		t.Error("the logo is not a PNG")
	}
	root.post("/-/admin/settings", "name", "Kelp", "invite_days", "3").want(t, 200, src) // other settings leave it alone
	root.post("/-/admin/branding/logo/remove").want(t, 200)
	c.browser().get(src).want(t, 404)
}

func TestJobsAndBackups(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	root.invite("amy")
	dir := filepath.Join(c.cfg.DataDir, "backups")
	c.eventually("the daily backup", func() bool { l, _ := filepath.Glob(filepath.Join(dir, "*.db")); return len(l) == 1 })
	root.post("/-/admin/backups/settings", "keep", "0").want(t, 422)
	root.post("/-/admin/backups/settings", "keep", "1").want(t, 200)
	first := root.get("/-/admin/backups").find(t, `(outcast-[\d-]+\.db)`)
	c.eventually("a newer backup in the place of the first", func() bool {
		root.post("/-/admin/backups").want(t, 200)
		_, err := os.Stat(filepath.Join(dir, first))
		return os.IsNotExist(err)
	})
	list, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(list) != 1 {
		t.Fatalf("kept %v", list)
	}
	if st, _ := os.Stat(list[0]); st.Mode().Perm() != 0o600 {
		t.Errorf("mode is %v", st.Mode())
	}
	d, err := sql.Open("sqlite", list[0])
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var n int
	if err := d.QueryRow("SELECT COUNT(*) FROM users WHERE username = 'amy'").Scan(&n); err != nil || n != 1 {
		t.Errorf("the backup has %d of amy: %v", n, err)
	}

	// A job that was given up.
	w, err := sql.Open("sqlite", "file:"+filepath.Join(c.cfg.DataDir, "outcast.db")+"?_pragma=busy_timeout(10000)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	add := func(consumer string) string {
		t.Helper()
		tx, err := w.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, q := range []string{
			"INSERT INTO events (type, payload, created_at) VALUES ('test', '{}', 1)",
			"UPDATE event_cursors SET event_id = (SELECT MAX(id) FROM events)", // or the workers would hand it out as well
			"INSERT INTO event_deliveries (event_id, consumer, attempts, next_at, dead, last_error) SELECT MAX(id), '" + consumer + "', 9, 0, 1, 'disk <gone>' FROM events",
		} {
			if _, err := tx.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return root.get("/-/admin/jobs").want(t, 200, "Given up", "disk &lt;gone&gt;").find(t, `/-/admin/jobs/`+consumer+`/(\d+)/retry`)
	}
	id := add("repo-delete")
	root.get("/-/admin").want(t, 200, "given up. See Jobs.")
	root.post("/-/admin/jobs/repo-delete/"+id+"x/retry").want(t, 404)
	root.post("/-/admin/jobs/pull-push/"+id+"/retry").want(t, 404)
	root.post("/-/admin/jobs/repo-delete/"+id+"/retry").want(t, 200)
	c.eventually("the job to be done", func() bool { return c.row("SELECT COUNT(*) FROM event_deliveries") == "0" })
	id = add("pull-push")
	root.post("/-/admin/jobs/pull-push/"+id+"/drop").want(t, 200, "Nothing is waiting")
}

func TestAdminFilters(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	root.invite("bob")
	amy.post("/-/orgs", "name", "kelpco").want(t, 200)
	m := amy.machine("amy")
	m.newRepo("secret", "private")
	m.newRepo("open", "public")
	root.post("/-/admin/users/" + root.userID("bob") + "/suspend")

	lacks(t, "a search", root.get("/-/admin/users?q=AM").want(t, 200, "Manage amy"), "Manage bob")
	lacks(t, "suspended users", root.get("/-/admin/users?only=suspended").want(t, 200, "Manage bob"), "Manage amy")
	lacks(t, "users", root.get("/-/admin/users").want(t, 200), "Manage kelpco")
	lacks(t, "organizations", root.get("/-/admin/orgs").want(t, 200, "Manage kelpco"), "Manage amy")
	root.get("/-/admin/users?q=%25").want(t, 200, "Nothing matches")
	lacks(t, "private repos", root.get("/-/admin/repos?only=private").want(t, 200, "amy/secret"), "amy/open")
	lacks(t, "a search for repos", root.get("/-/admin/repos?only=largest&q=AMY/o").want(t, 200, "amy/open"), "amy/secret")
	root.get(`/-/admin/audit?q=bob`).want(t, 200, "user.suspend")
	root.get(`/-/admin/users?q=%22%3E%3Cscript%3E`).want(t, 200, "&#34;&gt;&lt;script&gt;")
}
