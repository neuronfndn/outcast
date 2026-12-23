package e2e

import (
	"archive/zip"
	"bytes"
	"mime/multipart"
	"regexp"
	"strings"
	"testing"
)

func (b *browser) attach(path string, files ...string) page {
	b.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for i := 0; i < len(files); i += 2 {
		f, _ := w.CreateFormFile("file", files[i])
		f.Write([]byte(files[i+1]))
	}
	w.Close()
	return b.do("POST", path, w.FormDataContentType(), &body)
}

func TestReleases(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	bob, anon := root.invite("bob"), c.browser()
	r := "/" + amy.project("kelp", "public")
	secret := "/" + amy.project("secret", "private")
	anon.get(r+"/releases").want(t, 200, "No releases yet")
	anon.get(r+"/tags").want(t, 200, "No tags yet")
	anon.get(r).want(t, 200, `href="/amy/kelp/releases"`, "/archive/branches/main.zip")
	amy.git("kelp", "tag", "-a", "v0.1", "-m", "First")
	amy.git("kelp", "tag", "odd/näme")
	amy.git("kelp", "push", "-q", c.sshURL(r[1:]), "--tags")
	anon.get(r+"/tags").want(t, 200, "v0.1", "odd/näme", "/archive/tags/v0.1.zip")

	// Only people who can write make releases.
	for _, b := range []*browser{bob, anon} {
		b.get(r+"/release/new").want(t, 403)
		b.post(r+"/release/new", "tag", "v0.1", "publish", "1").want(t, 403)
		b.get(secret+"/releases").want(t, 404)
		b.get(secret+"/tags").want(t, 404)
		b.get(secret+"/archive/branches/main.zip").want(t, 404)
	}
	form := r + "/release/new"
	amy.get(form).want(t, 200, `<option value="v0.1">`)
	for _, tag := range []string{"", "-x", "a..b", "a b", "a.lock", "../x", "x/", "a:b", "@{1}"} {
		amy.post(form, "tag", tag, "target", "main", "publish", "1").want(t, 422)
	}
	amy.post(form, "tag", "v9", "target", "nope", "publish", "1").want(t, 422)

	// One of a tag that exists.
	p := amy.post(form, "tag", "v0.1", "title", "The <first>", "notes", "**Bold** <script>x</script>", "publish", "1")
	p.want(t, 200, "The &lt;first&gt;", "<strong>Bold</strong>", "Latest")
	if strings.Contains(p.body, "<script>x") {
		t.Error("notes run scripts")
	}
	amy.post(form, "tag", "v0.1", "publish", "1").want(t, 422, "already a release")

	// A draft shows to nobody else, nor do its files.
	p = amy.post(form, "tag", "v1.0", "target", "main", "notes", "Soon").want(t, 200, "Draft", "Upload")
	edit := p.path
	base := strings.TrimSuffix(edit, "/edit")
	amy.attach(base+"/files", "../../kelp.tgz", "content", "page.html", "<script>alert(1)</script>").want(t, 200, "kelp.tgz", "page.html")
	amy.attach(base+"/files", "kelp.tgz", "again").want(t, 422, "already has")
	amy.attach(base+"/files").want(t, 422)
	bob.attach(base+"/files", "evil", "x").want(t, 403)
	file := regexp.MustCompile(`/amy/kelp/release/[^"]*/kelp\.tgz`).FindString(amy.get(edit).body)
	page := regexp.MustCompile(`/amy/kelp/release/[^"]*/page\.html`).FindString(amy.get(edit).body)
	amy.get(file).want(t, 200, "content")
	anon.get(file).want(t, 404)
	anon.get(r+"/releases/v1.0").want(t, 404)
	lacks(t, "the list", anon.get(r+"/releases").want(t, 200, "The &lt;first&gt;"), "v1.0", "Draft")
	lacks(t, "the tags", anon.get(r+"/tags"), "v1.0")
	// The files of one repo cannot be had through another.
	bob.get(strings.Replace(file, "/amy/kelp/", "/"+bobs(bob)+"/", 1)).want(t, 404)

	amy.post(edit, "tag", "v1.0", "target", "main", "notes", "Now", "publish", "1").want(t, 200, "v1.0", "Latest", "kelp.tgz")
	if p := anon.get(file).want(t, 200, "content"); !strings.HasPrefix(p.header.Get("Content-Disposition"), "attachment") {
		t.Errorf("header %q", p.header.Get("Content-Disposition"))
	}
	if p := anon.get(page).want(t, 200); p.header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(p.header.Get("Content-Disposition"), "attachment") {
		t.Error("a browser would show an attached page")
	}
	if out := amy.git("kelp", "ls-remote", "--tags", c.sshURL(r[1:])); !strings.Contains(out, "refs/tags/v1.0") {
		t.Errorf("no tag: %s", out)
	}
	// A published release keeps its tag, and early ones are not the latest.
	amy.post(edit, "tag", "v2.0", "target", "main", "early", "1").want(t, 200, "v1.0", "Pre-release")
	anon.get(r+"/releases").want(t, 200, "Pre-release", "Latest")

	// Source code.
	z := anon.get(r+"/archive/tags/v0.1.zip").want(t, 200)
	zr, err := zip.NewReader(strings.NewReader(z.body), int64(len(z.body)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "kelp-v0.1/") {
			t.Errorf("file %q", f.Name)
		}
	}
	anon.get(r+"/archive/tags/v0.1.tar.gz").want(t, 200)
	anon.get(r+"/archive/branches/main.tar.gz").want(t, 200)
	anon.get(r+"/archive/tags/odd/n%C3%A4me.zip").want(t, 200)
	for _, bad := range []string{"tags/nope.zip", "tags/v0.1.rar", "tags/.zip", "heads/main.zip", "tags/--output=x.zip", "tags/v0.1"} {
		anon.get(r+"/archive/"+bad).want(t, 404)
	}

	// Deleting.
	used := c.row("SELECT size_bytes FROM repos WHERE name = 'kelp'")
	bob.post(base+"/delete").want(t, 403)
	amy.post(strings.Split(file, "/kelp.tgz")[0]+"/delete").want(t, 200)
	anon.get(file).want(t, 404)
	if now := c.row("SELECT size_bytes FROM repos WHERE name = 'kelp'"); now == used {
		t.Error("the space is not free again")
	}
	amy.post(base+"/delete").want(t, 200)
	anon.get(page).want(t, 404)
	anon.get(r+"/tags").want(t, 200, "v1.0")
	amy.git("kelp", "push", "-q", c.sshURL(r[1:]), ":refs/tags/v0.1")
	anon.get(r+"/releases/v0.1").want(t, 200, "is gone")
}

func bobs(b *browser) string {
	b.t.Helper()
	b.post("/-/repos", "name", "mine", "visibility", "public").want(b.t, 200)
	return "bob/mine"
}

func TestReleaseQuota(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := "/" + amy.project("kelp", "public")
	edit := amy.post(r+"/release/new", "tag", "v1", "target", "main").want(t, 200).path
	c.exec("UPDATE users SET max_bytes = 100000 WHERE username = 'amy'")
	files := strings.TrimSuffix(edit, "/edit") + "/files"
	amy.attach(files, "big", strings.Repeat("x", 200_000)).want(t, 422, "not enough storage")
	amy.attach(files, "small", "x").want(t, 200, "small")
}
