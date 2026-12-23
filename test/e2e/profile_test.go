package e2e

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func (b *browser) upload(data []byte) page { return b.uploadTo("/-/settings/avatar", data) }

func (b *browser) uploadTo(path string, data []byte) page {
	b.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	f, _ := w.CreateFormFile("picture", "../../x.svg")
	f.Write(data)
	w.Close()
	return b.do("POST", path, w.FormDataContentType(), &body)
}

// thisMonth is the row of the activity table for the current month.
func thisMonth(commits, pulls, repos int) string {
	return fmt.Sprintf("<th>%s</th><td>%d</td><td>%d</td><td>%d</td>", time.Now().UTC().Format("January 2006"), commits, pulls, repos)
}

func TestProfileShowsOnlyWhatYouMaySee(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob"), root.invite("eve")
	anon := c.browser()

	// Signed out, someone without public repos looks like no one.
	secret := amy.newRepo("secret", "private")
	if a, b := anon.get("/amy"), anon.get("/nobody"); a.status != 404 || a.body != b.body {
		t.Errorf("tells that amy exists: %d", a.status)
	}
	bob.get("/nobody").want(t, 404)

	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a.go", "package a", "one")
	amy.commit("w", "b.go", "package a", "two")
	amy.git("w", "push", "-q", c.sshURL(secret), "main")
	amy.post("/"+secret+"/settings/description", "description", "hush hush").want(t, 200)
	c.eventually("commits of amy", func() bool { return strings.Contains(amy.get("/amy").body, thisMonth(2, 0, 1)) })
	c.eventually("the language", func() bool { return regexp.MustCompile(`</svg>\s*Go\s*</span>`).MatchString(amy.get("/amy").body) })
	amy.get("/amy").want(t, 200, "secret", "hush hush", "Edit profile", "Edit showcase", "Recent repos")

	for _, who := range []*browser{bob, eve, root} { // not even the admin
		for _, tab := range []string{"", "?tab=repos"} {
			p := who.get("/amy"+tab).want(t, 200)
			if strings.Contains(p.body, "secret") || strings.Contains(p.body, "hush") || strings.Contains(p.body, "Edit profile") {
				t.Errorf("leaks the private repo:\n%s", p.body)
			}
		}
		who.get("/amy").want(t, 200, thisMonth(0, 0, 0))
	}
	amy.post("/"+secret+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)
	bob.get("/amy").want(t, 200, "hush hush", thisMonth(2, 0, 1))
	eve.get("/amy").want(t, 200, thisMonth(0, 0, 0))

	amy.post("/"+secret+"/settings/visibility", "visibility", "public").want(t, 200)
	anon.get("/amy").want(t, 200, "hush hush", thisMonth(2, 0, 1))

	// Rebased commits count once.
	amy.git("w", "commit", "-q", "--amend", "--no-edit", "--reset-author", "--date=now")
	amy.git("w", "switch", "-q", "-c", "again", "HEAD~1")
	amy.commit("w", "c.go", "package a", "three")
	amy.git("w", "push", "-q", c.sshURL(secret), "again", "again:refs/heads/copy")
	c.eventually("the third commit", func() bool { return strings.Contains(eve.get("/amy").body, thisMonth(3, 0, 1)) })

	uid := root.userID("amy")
	root.post("/-/admin/users/"+uid+"/suspend").want(t, 200)
	anon.get("/amy").want(t, 404)
	bob.get("/amy").want(t, 404)
}

func TestProfileEdit(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob")
	form := url.Values{"pronouns": {"they/them"}, "bio": {"<b>hi</b> i do\u202e things"}, "location": {"Lithuania"}, "link": {"bsky.app/profile/amy.dev", "", "https://www.example.com", ""}}
	amy.do("POST", "/-/settings/profile", "application/x-www-form-urlencoded", strings.NewReader(form.Encode())).want(t, 200, "they/them", `value="https://bsky.app/profile/amy.dev"`, `aria-label="Link 4"`)
	p := bob.get("/amy").want(t, 200, "they/them", "&lt;b&gt;hi&lt;/b&gt; i do things", "Lithuania", `href="https://bsky.app/profile/amy.dev"`, `>amy.dev<`, "Bluesky", "example.com", "nofollow noopener")
	if strings.Contains(p.body, "\u202e") {
		t.Error("kept an invisible character")
	}
	amy.post("/-/settings/profile", "link", "javascript:alert(1)").want(t, 422)
	amy.post("/-/settings/profile", "bio", strings.Repeat("x", 201)).want(t, 422)
}

func TestAvatar(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	var pic bytes.Buffer
	png.Encode(&pic, image.NewGray(image.Rect(0, 0, 300, 200)))
	amy.upload(pic.Bytes()).want(t, 200)
	re := regexp.MustCompile(`/-/avatars/\w+`)
	src := re.FindString(root.get("/amy").want(t, 200).body)
	if src == "" {
		t.Fatal("no picture on the profile")
	}
	res, err := http.Get(c.url + src)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	h := res.Header
	if res.StatusCode != 200 || h.Get("Content-Type") != "image/jpeg" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") == "" {
		t.Errorf("picture: %d %v", res.StatusCode, h)
	}

	amy.upload([]byte("<svg onload=alert(1)>")).want(t, 422)
	amy.upload(nil).want(t, 422)
	amy.upload(bytes.Repeat([]byte{1}, 9<<20)).want(t, 422, "8 MB")
	if got := re.FindString(root.get("/amy").body); got != src {
		t.Error("a refused picture replaced the old one")
	}
	c.browser().upload(pic.Bytes()).want(t, 200, "Sign in")

	amy.post("/-/settings/avatar/remove").want(t, 200)
	amy.get(src).want(t, 404)
	amy.upload(pic.Bytes()).want(t, 200)
	root.post("/-/admin/users/"+root.userID("amy")+"/delete").want(t, 200)
	root.get(src).want(t, 404)
}

func TestPrivateActivity(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob"), root.invite("eve")
	secret := amy.newRepo("secret", "private")
	amy.post("/"+secret+"/settings/description", "description", "hush hush").want(t, 200)
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a.go", "package a", "one")
	amy.commit("w", "b.go", "package a", "two")
	amy.git("w", "push", "-q", c.sshURL(secret), "main")
	c.eventually("commits of amy", func() bool { return strings.Contains(amy.get("/amy").body, thisMonth(2, 0, 1)) })
	flat := func(p page) string { return regexp.MustCompile(`>\s+<`).ReplaceAllString(p.body, "><") }

	// Off until asked for.
	if p := eve.get("/amy").want(t, 200); strings.Contains(p.body, "rivate") {
		t.Error("counts private work without being asked")
	}
	amy.post("/-/settings/profile", "show_private", "1").want(t, 200)

	// Two commits and a new repo become one number, for the admin too.
	for _, who := range []*browser{eve, root} {
		p := who.get("/amy").want(t, 200, "3 private")
		if !strings.Contains(flat(p), thisMonth(0, 0, 0)+"<td>3</td></tr>") {
			t.Errorf("wrong numbers:\n%s", p.body)
		}
		for _, leak := range []string{"secret", "hush"} {
			if strings.Contains(p.body, leak) || strings.Contains(who.get("/amy?tab=repos").body, leak) {
				t.Errorf("leaks %q", leak)
			}
		}
	}
	// Someone who only has private repos still looks like no one.
	if a, b := c.browser().get("/amy"), c.browser().get("/nobody"); a.status != 404 || a.body != b.body {
		t.Errorf("tells that amy exists: %d", a.status)
	}
	// Who may see the repo gets the real numbers, and nothing twice.
	amy.post("/"+secret+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)
	for _, who := range []*browser{amy.browser, bob} {
		if p := who.get("/amy").want(t, 200); !strings.Contains(flat(p), thisMonth(2, 0, 1)+"</tr>") {
			t.Errorf("wrong numbers:\n%s", p.body)
		}
	}
	amy.newRepo("open", "public")
	c.browser().get("/amy").want(t, 200, "3 private", "1 new repo")

	amy.post("/-/settings/profile", "bio", "hi").want(t, 200)
	if p := eve.get("/amy").want(t, 200); strings.Contains(p.body, "3 private") {
		t.Error("still counts private work after turning it off")
	}
}

const showcaseAdd = "/-/settings/showcase"

// choice finds what a button of the add dialog sends for a repo or pull.
func (p page) choice(t *testing.T, name string) string {
	t.Helper()
	m := regexp.MustCompile(`name="ref" value="([^"]+)">\s*<strong>` + regexp.QuoteMeta(name) + `<`).FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("no choice %q in\n%s", name, p.body)
	}
	return m[1]
}

// cards lists the names of what is in a showcase, in order.
func (p page) cards() string {
	var out []string
	for _, m := range regexp.MustCompile(`(?s)<li class="repo-card[^>]*>.*?<h3>.*?</svg>\s*(?:<a [^>]*>)?([^<]+)<`).FindAllStringSubmatch(p.body, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	return strings.Join(out, ", ")
}

func (p page) cardID(t *testing.T, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)action="(/-/settings/showcase/[^"]+)"(?:[^<]|<[^/]|</[^f])*?aria-label="Remove ` + regexp.QuoteMeta(name) + `"`).FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("no card %q in\n%s", name, p.body)
	}
	return m[1]
}

func TestShowcase(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, eve := root.invite("amy").machine("amy"), root.invite("eve")
	const edit = "/amy?edit=showcase"
	see := func(who *browser, want string) {
		t.Helper()
		if got := who.get("/amy").want(t, 200).cards(); got != want {
			t.Errorf("shows %q, want %q", got, want)
		}
	}
	for i := range 6 {
		amy.newRepo(fmt.Sprintf("r%d", i), "public")
	}
	amy.newRepo("secret", "private")

	// Only the owner gets the editor, and there are no buttons outside it.
	amy.get(edit).want(t, 200, "Add to showcase", "Done", "0 of 6 used")
	if p := eve.get(edit).want(t, 200, "Recent repos"); strings.Contains(p.body, "Add to showcase") || strings.Contains(p.body, "secret") {
		t.Error("shows the editor to someone else")
	}
	if p := amy.get("/amy"); strings.Contains(p.body, showcaseAdd) {
		t.Error("shows edit buttons outside the editor")
	}

	add := func(name string) page {
		return amy.post(showcaseAdd, "kind", "repo", "ref", amy.get(edit).choice(t, name))
	}
	secretID, r5 := amy.get(edit).choice(t, "secret"), amy.get(edit).choice(t, "r5")
	add("r1").want(t, 200, "Done")
	add("secret").want(t, 200)
	amy.post(showcaseAdd, "kind", "repo", "ref", secretID).want(t, 422, "already")
	amy.post(showcaseAdd, "kind", "cve", "title", " cve-2026-12345 ", "about", "<b>Request</b> smuggling").want(t, 200)
	amy.post(showcaseAdd, "kind", "link", "title", "My talk", "url", "www.example.com/talk?x=1", "about", "Waves").want(t, 200)
	see(amy.browser, "r1, secret, CVE-2026-12345, My talk")
	see(eve, "r1, CVE-2026-12345, My talk")
	eve.get("/amy").want(t, 200, "Showcase", `href="https://www.cve.org/CVERecord?id=CVE-2026-12345"`, "&lt;b&gt;Request&lt;/b&gt;", `href="https://www.example.com/talk?x=1"`, "example.com/talk<", "nofollow noopener")

	// Order and removal.
	p := amy.get(edit)
	talk := p.cardID(t, "My talk")
	amy.post(talk, "do", "earlier").want(t, 200, "Done")
	see(eve, "r1, My talk, CVE-2026-12345")
	amy.post(p.cardID(t, "r1"), "do", "earlier").want(t, 200) // is first already
	amy.post(p.cardID(t, "r1"), "do", "later").want(t, 200)
	see(amy.browser, "secret, r1, My talk, CVE-2026-12345")
	for _, do := range []string{"remove", "earlier"} {
		eve.post(talk, "do", do).want(t, 404)
	}
	see(eve, "r1, My talk, CVE-2026-12345")

	// Bad input, and things that belong to others.
	for _, bad := range [][]string{
		{"kind", "link", "title", "x", "url", "javascript:alert(1)"}, {"kind", "link", "title", "x", "url", "javascript://a.b/%0aalert(1)"},
		{"kind", "link", "title", "\u202e", "url", "a.b"}, {"kind", "link", "title", strings.Repeat("x", 81), "url", "a.b"},
		{"kind", "link", "title", "x", "url", "a.b", "about", strings.Repeat("x", 141)},
		{"kind", "cve", "title", "CVE-2026-1"}, {"kind", "cve", "title", "CVE-2026-12345&x=<"}, {"kind", "cve", "title", "CVE-2026-12345"}, {"kind", "award"}, {},
	} {
		amy.post(showcaseAdd, bad...).want(t, 422)
	}
	eve.post(showcaseAdd, "kind", "repo", "ref", r5).want(t, 404)
	eve.post(showcaseAdd, "kind", "repo", "ref", secretID).want(t, 404)
	amy.post(showcaseAdd, "kind", "repo", "ref", "nope").want(t, 404)
	c.browser().post(showcaseAdd, "kind", "cve", "title", "CVE-2026-99999").want(t, 200, "Sign in")

	add("r2").want(t, 200)
	add("r3").want(t, 200, "6 of 6 used")
	amy.post(showcaseAdd, "kind", "repo", "ref", r5).want(t, 422, "up to 6")

	// A deleted repo leaves.
	amy.post("/amy/r1/settings/delete", "confirm", "r1").want(t, 200)
	see(eve, "My talk, CVE-2026-12345, r2, r3")

	root.post("/-/admin/users/"+root.userID("amy")+"/delete").want(t, 200)
	eve.get("/amy").want(t, 404)
}

func TestShowcasePullRequests(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve")
	r := amy.project("kelp", "private")
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	bob.git("", "clone", "-q", c.sshURL(r), "kelp")
	bob.git("kelp", "switch", "-q", "-c", "fix")
	bob.commit("kelp", "fix.txt", "x", "Calm the sea")
	bob.git("kelp", "push", "-q", "origin", "fix")
	bob.post("/"+r+"/pulls", "source", "fix", "target", "main", "title", "Calm the sea").want(t, 200)
	if strings.Contains(bob.get("/bob?edit=showcase").body, `value="pull"/><button`) {
		t.Error("offers a push request that is not merged")
	}
	bob.merge(r, 1, "squash").want(t, 200)
	ref := bob.get("/bob?edit=showcase").want(t, 200).choice(t, "Calm the sea")
	for _, who := range []*browser{amy.browser, eve} { // not theirs
		who.post(showcaseAdd, "kind", "pull", "ref", ref).want(t, 404)
	}
	bob.post(showcaseAdd, "kind", "pull", "ref", ref).want(t, 200)
	bob.post(showcaseAdd, "kind", "pull", "ref", ref).want(t, 422, "already")
	amy.get("/bob").want(t, 200, "Calm the sea", "Merged into amy/kelp", `href="/amy/kelp/pulls/1"`)
	for _, who := range []*browser{eve, root} {
		if p := who.get("/bob").want(t, 200); strings.Contains(p.body, "Calm") || strings.Contains(p.body, "kelp") || strings.Contains(p.body, "Showcase") {
			t.Errorf("leaks a private push request:\n%s", p.body)
		}
	}
	amy.post("/"+r+"/settings/visibility", "visibility", "public").want(t, 200)
	eve.get("/bob").want(t, 200, "Calm the sea")

	// Nothing remains to see once the owner of the repo is suspended.
	uid := root.userID("amy")
	root.post("/-/admin/users/"+uid+"/suspend").want(t, 200)
	if p := eve.get("/bob").want(t, 200); strings.Contains(p.body, "Calm") || strings.Contains(p.body, "<td>1</td>") {
		t.Error("shows work in a repo of someone suspended")
	}
	p := bob.get("/bob?edit=showcase").want(t, 200, "No longer available")
	bob.post(p.cardID(t, "this card"), "do", "remove").want(t, 200, "0 of 6 used")
}

func TestCheckmarks(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := amy.newRepo("kelp", "public")
	uid, anon := root.userID("amy"), c.browser()
	const outline, filled = `class="checkmark is-vouched"`, `class="checkmark is-verified"`
	badge := func(want string) {
		t.Helper()
		for _, path := range []string{"/amy", "/" + r} {
			got := ""
			for _, b := range []string{outline, filled} {
				if strings.Contains(anon.get(path).want(t, 200).body, b) {
					got += b
				}
			}
			if got != want {
				t.Errorf("%s: got %q, want %q", path, got, want)
			}
		}
	}
	amy.post("/-/vouch/amy", "on", "1").want(t, 422, "yourself")
	amy.post("/-/vouch/nobody", "on", "1").want(t, 404)
	anon.post("/-/vouch/amy", "on", "1").want(t, 200, "Sign in")
	if p := amy.get("/amy"); strings.Contains(p.body, "/-/vouch/") {
		t.Error("offers to vouch for yourself")
	}

	var friends []*browser
	for i := range 10 {
		f := root.invite(fmt.Sprintf("friend%d", i))
		friends = append(friends, f)
		if i < 9 {
			f.post("/-/vouch/amy", "on", "1").want(t, 200, "Vouched")
			f.post("/-/vouch/amy", "on", "1").want(t, 200) // counts once
		}
	}
	badge("")
	friends[9].post("/-/vouch/amy", "on", "1").want(t, 200, "Vouched for by 10 people", "friend3")
	badge(outline)
	// Signed out, the number shows but not who has an account.
	if p := anon.get("/amy?tab=vouches").want(t, 200, "Vouched for by 10 people", "to see who they are"); strings.Contains(p.body, "friend") || strings.Contains(p.body, "/-/vouch/") {
		t.Error("tells a visitor who vouches")
	}
	friends[0].post("/-/vouch/amy", "on", "0").want(t, 200, "Vouched for by 9 people")
	badge("")
	friends[0].post("/-/vouch/amy", "on", "1").want(t, 200)
	sock := root.userID("friend1")
	root.post("/-/admin/users/"+sock+"/suspend").want(t, 200)
	badge("")
	root.post("/-/admin/users/"+sock+"/unsuspend").want(t, 200)
	badge(outline)

	// Only admins verify.
	amy.post("/-/admin/users/"+uid+"/verify").want(t, 404)
	badge(outline)
	root.post("/-/admin/users/"+uid+"/verify").want(t, 200, ">Verified<", "Remove checkmark")
	badge(filled)
	root.get("/-/admin/audit").want(t, 200, "user.verify")
	root.post("/-/admin/users/"+uid+"/unverify").want(t, 200)
	badge(outline)
	root.post("/-/admin/users/"+root.userID("friend2")+"/delete").want(t, 200)
	badge("")

	// Nothing beside a name may look like a checkmark.
	friends[4].post("/-/settings/profile", "pronouns", "she ✔").want(t, 422)
}

func TestDistrust(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	mal := root.invite("mal").machine("mal")
	r := mal.newRepo("bait", "public")
	mal.git("", "clone", "-q", c.sshURL(r), "bait")
	mal.commit("bait", "a.txt", "a\n", "Start")
	mal.git("bait", "push", "-q", "origin", "HEAD:main")
	mal.commit("bait", "b.txt", "b\n", "More")
	mal.git("bait", "push", "-q", "origin", "HEAD:more")
	mal.post("/"+r+"/pulls", "source", "more", "target", "main", "title", "More").want(t, 200)
	bob, amy, eve, anon := root.invite("bob"), root.invite("amy"), root.invite("eve"), c.browser()
	const tag = `class="distrust-tag"`
	pages := []string{"/mal", "/" + r, "/" + r + "/pulls/1"}
	sees := func(who string, b *browser, text string) {
		t.Helper()
		for _, p := range pages {
			body := b.get(p).want(t, 200).body
			if text == "" && (strings.Contains(body, tag) || strings.Contains(body, "istrusted by")) {
				t.Errorf("%s sees a warning on %s", who, p)
			} else if text != "" && !strings.Contains(body, `title="`+text+`"`) {
				t.Errorf("%s does not see %q on %s", who, text, p)
			}
		}
	}

	anon.post("/-/distrust/mal", "on", "1").want(t, 200, "Sign in")
	mal.post("/-/distrust/mal", "on", "1").want(t, 422, "yourself")
	bob.post("/-/distrust/nobody", "on", "1").want(t, 404)
	sees("bob", bob, "")

	// Vouching and distrusting replace each other.
	bob.post("/-/vouch/mal", "on", "1").want(t, 200, "Vouched for by 1 person")
	if p := bob.post("/-/distrust/mal", "on", "1").want(t, 200, "Nobody vouches", "You distrust mal"); strings.Contains(p.body, "Vouched for by") {
		t.Error("vouches for and distrusts the same person")
	}
	bob.post("/-/distrust/mal", "on", "1").want(t, 200) // counts once
	sees("bob", bob, "Distrusted by you")

	// Only people who vouch for bob hear of it, and never mal.
	amy.post("/-/vouch/bob", "on", "1").want(t, 200)
	mal.post("/-/vouch/bob", "on", "1").want(t, 200)
	sees("amy", amy, "Distrusted by bob")
	sees("eve", eve, "")
	sees("mal", mal.browser, "")
	sees("a visitor", anon, "")
	for _, b := range []*browser{eve, mal.browser, anon} {
		if p := b.get("/mal?tab=vouches").want(t, 200); strings.Contains(p.body, "Distrusted by") {
			t.Error("the tab tells someone who should not know")
		}
	}
	amy.get("/mal?tab=vouches").want(t, 200, "Distrusted by", ">bob</a>")
	amy.post("/-/distrust/mal", "on", "1").want(t, 200)
	sees("amy", amy, "Distrusted by you and bob")
	amy.post("/-/distrust/mal", "on", "0").want(t, 200)

	// A suspended account no longer counts.
	root.post("/-/admin/users/"+root.userID("bob")+"/suspend").want(t, 200)
	sees("amy", amy, "")
	root.post("/-/admin/users/"+root.userID("bob")+"/unsuspend").want(t, 200)
	sees("amy", amy, "Distrusted by bob")

	// Not for one's own organization or for bots.
	mal.post("/-/orgs", "name", "den").want(t, 200)
	mal.post("/-/repos", "owner", "den", "name", "x", "visibility", "public").want(t, 200)
	mal.post("/-/distrust/den", "on", "1").want(t, 422, "you are in")
	mal.post("/-/vouch/eve", "on", "1").want(t, 200)
	eve.post("/-/distrust/den", "on", "1").want(t, 200, "Distrusted")
	if p := mal.get("/den").want(t, 200); strings.Contains(p.body, tag) {
		t.Error("tells a member about their organization")
	}
	mal.post("/-/bots", "owner", "mal", "name", "mal-bot").want(t, 200)
	amy.post("/-/distrust/mal-bot", "on", "1").want(t, 422)

	amy.post("/-/vouch/mal", "on", "1").want(t, 200, "Vouched for by 1 person")
	root.post("/-/admin/users/"+root.userID("bob")+"/delete").want(t, 200)
	if n := c.row("SELECT COUNT(*) FROM distrusts WHERE user_id = '" + root.userID("mal") + "'"); n != "0" {
		t.Errorf("%s distrusts are left after the account is gone", n)
	}
}
