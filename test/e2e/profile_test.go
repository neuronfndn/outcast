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

func (b *browser) upload(data []byte) page {
	b.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	f, _ := w.CreateFormFile("picture", "../../x.svg")
	f.Write(data)
	w.Close()
	return b.do("POST", "/-/settings/avatar", w.FormDataContentType(), &body)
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
	amy.get("/amy").want(t, 200, "secret", "hush hush", "Edit profile", "Suggested repos to pin")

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

func TestProfileEditAndPins(t *testing.T) {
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

	for i := range 7 {
		amy.newRepo(fmt.Sprintf("r%d", i), "public")
	}
	for i := range 6 {
		amy.post(fmt.Sprintf("/amy/r%d/settings/pin", i), "on", "1").want(t, 200)
	}
	amy.post("/amy/r6/settings/pin", "on", "1").want(t, 422, "up to 6")
	bob.post("/amy/r0/settings/pin", "on", "0").want(t, 403)
	if p := bob.get("/amy").want(t, 200, "Pinned", ">r0<"); strings.Contains(p.body, ">r6<") {
		t.Error("shows a repo that is not pinned")
	}
	if p := amy.post("/amy/r0/settings/pin", "on", "0", "tab", "repos").want(t, 200, "New repo"); p.path != "/amy" {
		t.Errorf("unpinning leads to %s", p.path)
	}
	amy.post("/amy/r6/settings/pin", "on", "1").want(t, 200)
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
