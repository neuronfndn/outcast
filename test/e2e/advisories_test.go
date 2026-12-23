package e2e

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestAdvisories(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, cat, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("cat").machine("cat"), root.invite("eve").machine("eve")
	anon := c.browser()
	r := amy.project("kelp", "public")
	amy.post("/"+r+"/settings/collaborators", "username", "cat", "access", "write").want(t, 200)
	sec := "/" + r + "/security"

	anon.get(sec).want(t, 200, "None published")
	anon.get(sec+"/new").want(t, 200, "Sign in")
	anon.post(sec, "title", "x", "details", "y").want(t, 200, "Sign in")
	for _, bad := range [][]string{
		{"title", "", "details", "y"}, {"title", "x", "details", " "}, {"title", strings.Repeat("x", 257), "details", "y"}, {"title", "x", "details", strings.Repeat("y", 65<<10)},
		{"title", "x", "details", "y", "severity", "awful"}, {"title", "x", "details", "y", "cve", "CVE-1"}, {"title", "x", "details", "y", "fixed_commit", "--all"},
	} {
		bob.post(sec, bad...).want(t, 422)
	}
	const secret = "Kelp leaks its roots"
	p := bob.post(sec, "title", secret, "details", "Pull **hard** <script>alert(1)</script>", "credit", "1").want(t, 200, "Private", "<strong>hard</strong>")
	if strings.Contains(p.body, "<script>alert") {
		t.Error("runs scripts from a report")
	}
	one := p.path
	id := one[strings.LastIndex(one, "/")+1:]
	if !regexp.MustCompile(`^x_outcast-[a-z2-7]{12}$`).MatchString(id) {
		t.Fatalf("ID %q", id)
	}

	// Private means private, on every route.
	other := eve.project("other", "public")
	for _, u := range []*browser{eve.browser, anon} {
		u.get(one).want(t, 404)
		u.get(one+".json").want(t, 404)
		if p := u.get(sec); strings.Contains(p.body, secret) || strings.Contains(p.body, id) {
			t.Error("the list shows a private report")
		}
	}
	for _, action := range []string{"comment", "comment-delete", "edit", "publish", "withdraw", "close", "reopen", "fix"} {
		eve.post(one+"/"+action, "body", "x", "title", "x", "details", "x").want(t, 404)
		eve.post("/"+other+"/security/"+id+"/"+action, "body", "x", "title", "x", "details", "x").want(t, 404) // by way of their own repo
	}
	eve.get("/"+other+"/security/"+id).want(t, 404)
	bob.get(one+".json").want(t, 404) // nothing to export yet
	bob.get(sec).want(t, 200, secret)
	if p := bob.get("/" + r); strings.Contains(p.body, "Security (") {
		t.Error("the count is shown to people who cannot write")
	}
	cat.get("/"+r).want(t, 200, "Security (1)")
	home := amy.get("/").want(t, 200, "new private security report for "+r)
	if strings.Contains(home.body, secret) {
		t.Error("the notice gives the title away")
	}

	// Who may do what.
	bob.post(one+"/comment", "body", "Any news?").want(t, 200, "Any news?")
	bob.post(one+"/comment", "body", "Hello?").want(t, 200)
	if n := strings.Count(amy.get("/").body, "new comment on a private security report"); n != 1 {
		t.Errorf("%d notices for two comments", n)
	}
	cat.post(one+"/comment", "body", "Looking.").want(t, 200, "Looking.")
	note := regexp.MustCompile(`name="comment" value="([a-z2-7]{26})"`).FindStringSubmatch(cat.get(one).body)[1]
	bob.post(one+"/comment-delete", "comment", note).want(t, 403)
	amy.post(one+"/comment-delete", "comment", note).want(t, 200)
	if strings.Contains(bob.get(one).body, "Looking.") {
		t.Error("a deleted comment is still there")
	}
	bob.post(one+"/edit", "title", "x", "details", "y").want(t, 403)
	bob.post(one+"/publish").want(t, 403)
	cat.post(one+"/publish").want(t, 403)
	bob.post(one+"/fix").want(t, 403)
	amy.post(one+"/publish").want(t, 422, "Choose a severity")

	// A private fix that the reporter can push to, and nobody else sees.
	fixName := regexp.MustCompile(`cat/kelp-fix-[a-z2-7]{6}`)
	fix := fixName.FindString(cat.post(one+"/fix").want(t, 200, "private fix").body)
	if fix == "" { // it is still being filled
		fix = "cat/" + c.row("SELECT name FROM repos WHERE name LIKE 'kelp-fix-%'")
	}
	if !strings.HasPrefix(fix, "cat/kelp-fix-") {
		t.Fatalf("the fix is in %s", fix)
	}
	cat.filled(fix)
	cat.post(one+"/fix").want(t, 200, "Push the fix in private", "git switch -c fix-", "/"+fix+".git fix-")
	if n := c.row("SELECT COUNT(*) FROM repos WHERE name LIKE 'kelp-fix-%'"); n != "1" {
		t.Errorf("%s private fixes", n)
	}
	eve.get("/"+fix).want(t, 404)
	anon.get("/"+fix).want(t, 404)
	amy.get("/"+fix).want(t, 200)
	if p := eve.get("/cat"); strings.Contains(p.body, "kelp-fix") {
		t.Error("a profile shows the private fix")
	}
	bob.git("", "clone", "-q", c.sshURL(fix), "fix")
	commit := bob.commit("fix", "base.txt", "no roots\n", "Hide the roots")
	bob.git("fix", "push", "-q", "origin", "main")
	lacks(t, "the reporter's page", bob.get(one).want(t, 200, "The private fix has 1 commit", "Hide the roots", fix), "Merge into main")
	cat.get(one).want(t, 200, "Merge into main", "can read these commits from then on")

	fields := []string{"title", secret, "details", "Do not pull.", "severity", "high", "cve", "cve-2026-12345", "ecosystem", "npm", "package", "kelp", "affected", ">=1.0.0,<1.5.0", "patched", "1.5.0", "ecosystem", "Other", "package", "", "affected", "every <b>box</b>", "patched", "", "ecosystem", "", "package", "", "affected", "", "patched", "", "fixed_commit", commit}
	cat.post(one+"/edit", fields...).want(t, 200, "High", "CVE-2026-12345")
	amy.post(one+"/publish").want(t, 200, "Published")
	p = anon.get(one).want(t, 200, "Do not pull.", "&gt;= 1.0.0, &lt; 1.5.0", "every &lt;b&gt;box", "None yet", "Reported by", "bob")
	for _, hidden := range []string{"Any news?", fix, "Private discussion"} {
		if strings.Contains(p.body, hidden) {
			t.Errorf("publishing showed %q", hidden)
		}
	}
	anon.get(sec).want(t, 200, secret, "High")
	bob.get("/").want(t, 200, "is now published")

	var o struct {
		SchemaVersion string `json:"schema_version"`
		ID, Modified  string
		Published     string
		Withdrawn     string
		Aliases       []string
		Affected      []struct {
			Package *struct{ Ecosystem, Name string }
			Ranges  []struct {
				Type, Repo string
				Events     []map[string]string
			}
		}
		Credits []struct{ Name, Type string }
	}
	if err := json.Unmarshal([]byte(anon.get(one+".json").want(t, 200).body), &o); err != nil {
		t.Fatal(err)
	}
	if o.SchemaVersion == "" || o.ID != id || o.Modified == "" || o.Published == "" || o.Withdrawn != "" || o.Aliases[0] != "CVE-2026-12345" || o.Credits[0].Name != "bob" {
		t.Errorf("export %+v", o)
	}
	if a := o.Affected[0]; len(o.Affected) != 2 || a.Package.Ecosystem != "npm" || a.Package.Name != "kelp" || a.Ranges[0].Type != "SEMVER" || a.Ranges[0].Events[0]["introduced"] != "1.0.0" || a.Ranges[0].Events[1]["fixed"] != "1.5.0" {
		t.Errorf("package %+v", o.Affected)
	}
	if g := o.Affected[1].Ranges[0]; g.Type != "GIT" || !strings.HasSuffix(g.Repo, "/amy/kelp.git") || g.Events[0]["introduced"] != "0" || g.Events[1]["fixed"] != commit {
		t.Errorf("range %+v", g)
	}

	anon.get(sec).want(t, 200, "affects kelp &gt;= 1.0.0, &lt; 1.5.0 and 1 more")
	for _, bad := range [][]string{{"", "kelp", "", ""}, {"nope", "kelp", "", ""}, {"npm", "", "< 1", ""}, {"npm", "kelp", "up to 1.4", ""}, {"npm", "kelp", "", "soon <b>"}} {
		amy.post(one+"/edit", "title", "x", "details", "y", "severity", "low", "ecosystem", bad[0], "package", bad[1], "affected", bad[2], "patched", bad[3]).want(t, 422)
	}
	// It cannot be hidden again, only withdrawn.
	amy.post(one+"/close").want(t, 422)
	amy.post(one+"/edit", "title", "x", "details", "y").want(t, 422, "needs a severity")
	amy.post(one+"/withdraw").want(t, 200, "Withdrawn")
	anon.get(one).want(t, 200, "This was withdrawn")
	anon.get(one+".json").want(t, 200, `"withdrawn"`)

	// Without credit, nobody learns who it was. One person cannot flood a repo.
	two := bob.post(sec, "title", "Quiet", "details", "x", "severity", "low").want(t, 200).path
	amy.post(two+"/publish").want(t, 200)
	if p := anon.get(two).want(t, 200); strings.Contains(p.body, "bob") || strings.Contains(anon.get(two+".json").body, "bob") {
		t.Error("names a reporter who did not want that")
	}
	for range 5 {
		eve.post(sec, "title", "Noise", "details", "x").want(t, 200)
	}
	noise := eve.post(sec, "title", "Noise", "details", "x")
	noise.want(t, 422, "5 open reports")
	three := regexp.MustCompile(`/security/x_outcast-[a-z2-7]{12}`).FindString(eve.get(sec).body)
	amy.post("/"+r+three+"/close").want(t, 200, "Closed")
	eve.get("/"+r+three).want(t, 200, "Closed")
	anon.get("/"+r+three).want(t, 404)
	amy.post("/"+r+three+"/reopen").want(t, 200, "Private")

	// In a private repo, "published" is for those who can read it.
	amy.post("/"+r+"/settings/visibility", "visibility", "private").want(t, 200)
	for _, u := range []*browser{anon, bob.browser} {
		u.get(sec).want(t, 404)
		u.get(one).want(t, 404)
		u.get(one+".json").want(t, 404)
	}
	amy.post("/"+r+"/settings/delete", "confirm", "kelp").want(t, 200)
}

// In an organization, people who can only read see all repos, but no reports
// and no fixes.
func TestAdvisoriesInOrgs(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	amy.post("/-/orgs", "name", "reef").want(t, 200)
	amy.post("/-/repos", "owner", "reef", "name", "kelp", "visibility", "public").want(t, 200)
	amy.post("/-/orgs/reef/invite", "username", "eve", "role", "1").want(t, 200)
	eve.post("/-/orgs/reef/accept").want(t, 200)
	if got := c.row("SELECT COUNT(*) FROM members WHERE role = 1 AND accepted_at IS NOT NULL"); got != "1" {
		t.Fatalf("%s readers", got)
	}
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a", "a\n", "One")
	amy.git("w", "push", "-q", c.sshURL("reef/kelp"), "main")
	one := bob.post("/reef/kelp/security", "title", "Hole", "details", "x").want(t, 200).path
	eve.get(one).want(t, 404)
	amy.post(one+"/fix").want(t, 200)
	fix := "/amy/" + c.row("SELECT name FROM repos WHERE name LIKE 'kelp-fix-%'")
	eve.get(fix).want(t, 404)
	bob.get(fix).want(t, 200)
}

func TestMergePrivateFix(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve")
	r := amy.project("kelp", "public")
	one := bob.post("/"+r+"/security", "title", "Hole", "details", "x", "severity", "high").want(t, 200).path
	amy.post(one+"/fix").want(t, 200)
	fix := "amy/" + c.row("SELECT name FROM repos WHERE name LIKE 'kelp-fix-%'")
	amy.filled(fix)
	head := func() string {
		t.Helper()
		m := regexp.MustCompile(`name="head" value="([0-9a-f]{40})"`).FindStringSubmatch(amy.get(one).want(t, 200).body)
		if m == nil {
			t.Fatal("there is nothing to merge")
		}
		return m[1]
	}

	// Bob follows the commands on the page.
	bob.git("", "clone", "-q", c.sshURL(r), "kelp")
	bob.git("kelp", "fetch", "-q", c.sshURL(fix), "main")
	bob.git("kelp", "switch", "-q", "-c", "fix", "FETCH_HEAD")
	first := bob.commit("kelp", "a", "a\n", "Close the hole")
	bob.git("kelp", "push", "-q", c.sshURL(fix), "fix:main")
	if got := head(); got != first {
		t.Fatalf("the page offers %s", got)
	}
	bob.post(one+"/fix-merge", "head", first).want(t, 403)
	eve.post(one+"/fix-merge", "head", first).want(t, 404)
	second := bob.commit("kelp", "b", "b\n", "Close it more")
	bob.git("kelp", "push", "-q", c.sshURL(fix), "fix:main")
	amy.post(one+"/fix-merge", "head", first).want(t, 422, "Look at it before you merge")
	if got := c.browser().get("/" + r + "/commit/" + second); got.status != 404 {
		t.Errorf("the fix is public before the merge: %d", got.status)
	}

	// Meanwhile main moves on, and gets in the way once.
	amy.commit("kelp", "a", "other\n", "In the way")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.post(one+"/fix-merge", "head", second).want(t, 422, "conflicts with main in a")
	amy.git("kelp", "rm", "-q", "a")
	amy.git("kelp", "commit", "-q", "-m", "Out of the way")
	amy.git("kelp", "push", "-q", "origin", "main")
	// Reviews are not optional.
	amy.post("/"+r+"/settings/review-rule", "branch", "main", "approvals", "1").want(t, 200)
	if page := amy.get(one).want(t, 200, "main needs approvals", "git push origin fix-"); strings.Contains(page.body, "/fix-merge") {
		t.Error("the page offers a merge that is refused")
	}
	amy.post(one+"/fix-merge", "head", second).want(t, 422, "push requests that were approved")
	amy.post("/"+r+"/settings/remove-review-rule", "branch", "main").want(t, 200)

	amy.post(one+"/fix-merge", "head", second).want(t, 200, "The fix is merged", "merged the fix", "Fixed by commit")
	amy.git("kelp", "pull", "-q", "origin", "main")
	if got := amy.git("kelp", "ls-files"); got != "a\nb\nbase.txt" {
		t.Errorf("files are\n%s", got)
	}
	if got, want := c.row("SELECT fixed_commit FROM advisories"), amy.git("kelp", "rev-parse", "HEAD"); got != want {
		t.Errorf("fixed by %s, want %s", got, want)
	}
	amy.post(one+"/fix-merge", "head", second).want(t, 422, "already has everything")
}
