package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var nearby = map[string]string{"CAST_FEDERATION_NETWORKS": "127.0.0.0/8"}

func (c *cast) host() string { return strings.TrimPrefix(c.url, "http://") }

func (b *browser) federate(mode string) {
	b.t.Helper()
	b.post("/-/admin/casts/mode", "federation", mode).want(b.t, 200, "Other Casts")
}

// Amy uses a, and Sam has repos on b.
func TestOtherCasts(t *testing.T) {
	a, b := startCast(t, nearby), startCast(t, nearby)
	rootA, rootB := a.admin(), b.admin()
	amy := rootA.invite("amy")
	sam := rootB.invite("sam").machine("sam")
	sam.project("kelp", "public")
	sam.newRepo("secretkelp", "private")
	sam.newRepo("empty", "public")
	sam.write("kelp", "src/main.go", "package main // forest\n")
	sam.commit("kelp", "README.md", "# Kelp\n\nSee [the code](src/main.go). <script>alert(1)</script>\n", "Plant kelp")
	sam.git("kelp", "push", "-q", "origin", "main")
	sam.git("kelp", "checkout", "-qb", "tide")
	oid := sam.commit("kelp", "src/tide.go", "package main // tide\n", "Add a tide")
	sam.git("kelp", "push", "-q", "origin", "tide")
	sam.post("/sam/kelp/settings/description", "description", "An underwater forest").want(t, 200)
	sam.post("/sam/kelp/pulls", "from", "sam/kelp", "source", "tide", "target", "main", "title", "Tides", "body", "Water **moves**").want(t, 200)
	sam.post("/sam/kelp/pulls/1/comment", "body", "Looks wet").want(t, 200)
	sam.post("/-/settings/profile", "bio", "Diver", "link", "https://github.com/sam", "pronouns", "they/them").want(t, 200)

	at := "/sam@" + b.host()
	kelp := at + "/kelp"

	// Nothing works, and nothing is told, until the admins want it.
	amy.get(kelp).want(t, 404)
	b.browser().get("/-/api/v1/directory").want(t, 404)
	rootA.federate("any")
	rootB.federate("any")

	// Only people with an account see it.
	if p := a.browser().get(kelp).want(t, 200, "Sign in"); strings.Contains(p.body, "Kelp") {
		t.Error("a visitor sees another Cast")
	}

	home := amy.get(kelp).want(t, 200, "Plant kelp", `href="`+kelp+`/tree/main/src/main.go"`, "Open on "+b.host(), "tide", b.url+"/sam/kelp.git", `aria-label="Bookmark"`)
	lacks(t, "the repo page", home, "<script>alert", `/watch"`)
	named := func(p page) {
		t.Helper()
		p.want(t, 200, `<span class="origin" title="On `+b.host()+`">`, "<title>")
		lacks(t, "the text of "+p.path, p, ">sam@", " sam@", b.host()+"/kelp</")
	}
	named(home)
	named(amy.get(at))
	named(amy.get(kelp + "/pulls/1"))
	if home.header.Get("X-Robots-Tag") != "noindex" {
		t.Error("search engines may list it")
	}
	amy.get(kelp+"/tree/main/src/main.go").want(t, 200, "forest", "Plant kelp")
	amy.get(kelp+"/tree/tide/src").want(t, 200, "tide.go", "main.go")
	amy.get(kelp+"/tree/main/README.md?view=code").want(t, 200, "&lt;script&gt;")
	amy.get(kelp+"/commits/tide").want(t, 200, "Add a tide", "Plant kelp")
	amy.get(kelp+"/commit/"+oid).want(t, 200, "Add a tide", "src/tide.go", "package main // tide")
	amy.get(kelp+"/branches").want(t, 200, "tide", "default")
	amy.get(kelp+"/pulls").want(t, 200, "Tides", "by sam,")
	amy.get(kelp+"/pulls/1").want(t, 200, "<strong>moves</strong>", "Looks wet", "Write a comment")
	amy.get(kelp+"/pulls/1/files").want(t, 200, "src/tide.go")
	amy.get(kelp+"/releases").want(t, 200, "No releases yet")
	amy.get(at+"/empty").want(t, 200, "Nobody has pushed")

	// Code is found and blamed as at home.
	amy.get(kelp+"/search?q=forest").want(t, 200, "main.go", kelp+"/tree/main/src/main.go?view=code&amp;line=1")
	amy.get(kelp+"/search?q=tide&branch=tide").want(t, 200, "src/tide.go")
	amy.get(kelp+"/search?q=tide&branch=none").want(t, 404)
	amy.get(kelp+"/search?q=x").want(t, 422, "at least 2")
	amy.get(at+"/empty/search").want(t, 200)
	amy.get(kelp+"/tree/main/src/main.go?view=blame").want(t, 200, "Plant kelp", `class="blame"`)
	amy.get(kelp+"/tree/main/src?view=blame").want(t, 404)

	// Of security reports, only published ones leave b.
	sec := "/sam/kelp/security"
	hole := sam.post(sec, "title", "Leaky net", "details", "Fish **escape**", "severity", "high", "ecosystem", "npm", "package", "kelp", "affected", "<1.5.0", "patched", "1.5.0").want(t, 200).path
	quiet := sam.post(sec, "title", "Quiet hole", "details", "x", "severity", "low").want(t, 200).path
	amy.get(at+"/empty/security").want(t, 200, "None published", b.url+"/sam/empty/security/new")
	sam.post(hole+"/publish").want(t, 200)
	lacks(t, "advisories", amy.get(kelp+"/security").want(t, 200, "Leaky net"), "Quiet")
	amy.get(at+"/kelp"+strings.TrimPrefix(hole, "/sam/kelp")).want(t, 200, "<strong>escape</strong>", "High", "1.5.0")
	amy.get(at+"/kelp"+strings.TrimPrefix(quiet, "/sam/kelp")).want(t, 404)
	token := sam.newToken("repo:write")
	req, _ := http.NewRequest("GET", b.url+"/-/api/v1/repos/sam/kelp/advisories/"+strings.TrimPrefix(quiet, sec+"/"), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 404 {
		t.Errorf("the API shows a private report: %v %v", res, err)
	}
	who := amy.get(at).want(t, 200, "Diver", "they/them", "github.com/sam", "underwater", `href="`+kelp+`"`)
	lacks(t, "the profile", who, "secretkelp", "/-/distrust/")

	// Private repos look like none, and nothing leads out of the address.
	missing := amy.get(at+"/none").want(t, 404)
	if p := amy.get(at+"/secretkelp").want(t, 404); p.body != missing.body {
		t.Error("a private repo looks different from none")
	}
	for _, path := range []string{at + "/kelp/tree/main/..%2f..%2f..%2fuser", at + "/kelp/tree/none", at + "/kelp/commit/" + strings.Repeat("0", 40), at + "/kelp/commit/x", at + "/kelp/settings", at + "/kelp/info/refs?service=git-upload-pack", "/Sam@" + b.host() + "/kelp", "/sam@" + a.host() + "/kelp", "/@" + b.host(), "/sam@/kelp", "/sam@x@y/kelp"} {
		if p := amy.get(path); p.status != 404 {
			t.Errorf("%s: %d", path, p.status)
		}
	}

	// Bookmarks stand beside those of repos here.
	amy.post(kelp+"/bookmark", "on", "1").want(t, 200, "Remove your bookmark")
	amy.get("/-/bookmarks").want(t, 200, `href="`+kelp+`"`, "underwater")
	amy.get("/").want(t, 200, `href="`+kelp+`"`)
	lacks(t, "the bookmarks of others", rootA.get("/-/bookmarks"), kelp)

	// The search knows b since somebody opened it.
	a.eventually("index of b", func() bool { return strings.Contains(amy.get("/-/search?q=kelp").body, `href="`+kelp+`"`) })
	lacks(t, "the search", amy.get("/-/search?q=kelp"), "secretkelp")
	amy.get("/-/search?q=forest").want(t, 200, `href="`+kelp+`"`)
	amy.get("/-/search?in=people&q=sam").want(t, 200, `href="`+at+`"`, "Diver")
	for _, typed := range []string{b.url + "/sam/kelp", b.host() + "/sam/kelp", "sam@" + b.host() + "/kelp", b.url + "/sam/kelp.git", b.url + "/sam/kelp/pulls/1"} {
		if p := amy.get("/-/search?q="+typed).want(t, 200); p.path != kelp {
			t.Errorf("%s leads to %s", typed, p.path)
		}
	}

	// On a, the own repo with this name comes first, then the bookmark.
	amy.post("/-/repos", "name", "kelp", "visibility", "public").want(t, 200)
	rootA.post("/-/repos", "name", "kelp", "visibility", "public").want(t, 200)
	found := amy.get("/-/search?q=kelp").want(t, 200).body
	mine, saved, other := strings.Index(found, `href="/amy/kelp"`), strings.Index(found, `href="`+kelp+`"`), strings.Index(found, `href="/root/kelp"`)
	if mine < 0 || saved < mine || other < saved {
		t.Errorf("wrong order: %d %d %d", mine, saved, other)
	}

	// Admins decide. Moderation needs no restart, and people cannot do it.
	amy.post("/-/admin/casts/add", "host", b.host(), "state", "blocked").want(t, 404)
	rootA.federate("listed")
	amy.get(kelp).want(t, 422, "not one of them")
	lacks(t, "the search", amy.get("/-/search?q=forest"), kelp)
	lacks(t, "the bookmarks", amy.get("/-/bookmarks"), kelp)
	rootA.post("/-/admin/casts/add", "host", b.host(), "state", "listed").want(t, 200, "Listed")
	amy.get(kelp).want(t, 200)
	amy.get("/-/bookmarks").want(t, 200, kelp)
	rootA.post("/-/admin/casts/add", "host", b.host(), "state", "blocked").want(t, 200, "Blocked")
	rootA.federate("any")
	amy.get(kelp).want(t, 422, "blocked")
	lacks(t, "the search", amy.get("/-/search?q=forest"), kelp)
	lacks(t, "the bookmarks", amy.get("/-/bookmarks"), kelp)
	if n := a.row("SELECT COUNT(*) FROM cast_repos"); n != "0" {
		t.Errorf("%s repos of a blocked Cast are left", n)
	}
	rootA.get("/-/admin/audit").want(t, 200, "cast.block")
	rootA.post("/-/admin/casts/forget", "host", b.host()).want(t, 200, "None yet")
	amy.get(kelp).want(t, 200)
	amy.post(kelp+"/bookmark").want(t, 200, `aria-label="Bookmark"`)

	// A Cast that is away says so.
	b.stop()
	amy.get(kelp+"/tree/tide").want(t, 422, "does not answer")
}

func TestCastSetupChoice(t *testing.T) {
	yes := startCast(t, nil)
	yes.browser().create("/-/signup", map[string]any{"kind": "setup", "code": yes.setupCode(), "username": "root", "federation": "on"}).want(t, 200)
	if got := yes.row("SELECT json_extract(value, '$.federation') FROM settings"); got != "any" {
		t.Errorf("federation is %q", got)
	}
	c := startCast(t, nil)
	code := c.setupCode()
	c.browser().get("/-/setup/"+code).want(t, 200, "Connect to other Casts")
	root := c.admin() // does not send the box, like someone who clears it
	if got := c.row("SELECT json_extract(value, '$.federation') FROM settings"); got != "off" {
		t.Errorf("federation is %q", got)
	}
	// Without private networks, only names on the internet are Casts.
	root.federate("any")
	for _, host := range []string{"localhost:1", "127.0.0.1", "10.0.0.1", "169.254.169.254", "[::1]", "b.example:8080", "b", "0x7f.1"} {
		if p := root.get("/sam@" + host + "/kelp"); p.status != 404 {
			t.Errorf("%s: %d", host, p.status)
		}
		if p := root.post("/-/admin/casts/add", "host", host, "state", "listed"); p.status != 422 {
			t.Errorf("%s can be listed: %d", host, p.status)
		}
	}
}

// A Cast can answer anything. None of it may break a page or get into one.
func TestHostileCast(t *testing.T) {
	c := startCast(t, nearby)
	root := c.admin()
	root.federate("any")
	const evil = `"><script>alert(1)</script>`
	oid := strings.Repeat("a", 40)
	var answers atomic.Value // map[string]any by path
	var asked atomic.Int64
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
			t.Error("the other Cast learns too much")
		}
		path := strings.TrimPrefix(r.URL.Path, "/-/api/v1")
		if path == "/cast" {
			fmt.Fprintf(w, `{"name":%q,"url":%q}`, evil, srv.URL)
			return
		}
		switch v := answers.Load().(map[string]any)[path].(type) {
		case nil:
			http.NotFound(w, r)
		case string:
			io.WriteString(w, v)
		case func(http.ResponseWriter):
			v(w)
		default:
			json.NewEncoder(w).Encode(v)
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	at := "/sam@" + host
	type m = map[string]any
	commit := m{"id": oid, "message": evil, "author": evil + "\n<x>", "created_at": "never", "parents": []string{"x", oid}}
	repo := func(name string) m {
		return m{"owner": "sam", "name": name, "description": evil, "clone_ssh": "ssh://-oProxyCommand=x/sam/" + name + ".git", "created_at": "2026-01-01T00:00:00Z"}
	}
	files := func(kv ...any) m {
		f := m{"branch": "main", "commit": oid, "path": "", "kind": "folder", "around": m{"latest": commit, "branches": []string{"main", "../x", evil}, "checks": evil,
			"tree": []m{{"name": "..", "path": "..", "kind": "folder"}, {"name": evil, "path": evil, "kind": "file"}, {"name": "x", "path": "/etc/x", "kind": "file"}, {"name": "ok", "path": "ok", "kind": "strange"}, {"depth": -5, "more": 3}}, "readme": m{"path": "README.md", "text": "[x](javascript:alert(1)) <img src=x onerror=alert(1)> [up](../../../../-/logout)"}}}
		for i := 0; i < len(kv); i += 2 {
			f[kv[i].(string)] = kv[i+1]
		}
		return f
	}
	place := m{"path": evil, "side": evil, "start": 1, "end": 2}
	view := m{"keeper": evil, "problem": evil, "note": evil, "below": evil, "branches": []string{evil, "../x", "main"}, "rows": []m{{"number": 1, "title": evil, "state": evil, "verdicts": m{evil: "approve", "sam": evil}}, {"number": -4}, {"number": 2, "title": evil}},
		"approval": m{"need": -5, "have": -5}, "places": m{evil: place, "a1": m{"path": "../../x", "start": -1}, "a2": m{"path": "x", "start": 9, "end": 2}},
		"revisions": []m{{"base": oid, "head": oid, "author": evil, "match": evil, "created_at": "never"}},
		"timeline": []m{{"id": evil, "type": "comment", "author": "sam", "body": "bad id"}, {"id": "a1", "type": "comment", "author": evil, "body": evil + " [x](javascript:alert(1)) ![x](https://pictures.example/x.png)", "revision": 99, "on": place},
			{"id": "a2", "type": "comment", "author": "sam@" + c.host(), "body": "loop", "reply_to": "a2"}, {"id": "a3", "type": "review", "author": "sam", "verdict": evil}, {"id": "a4", "type": "merge", "author": "sam"},
			{"id": "a5", "type": "state", "author": "sam", "state": evil, "reason": evil}, {"id": "a6", "type": evil}, {"id": "a7", "type": "assign", "author": "sam", "added": []string{evil, "sam"}}, {"id": "a8", "type": "edit", "revision": -7}}}
	hole := m{"id": "h1", "title": evil, "details": evil + " [x](javascript:alert(1))", "state": evil, "severity": evil, "cvss": evil, "cve": evil, "reporter": evil, "introduced": "--all", "fixed": "x", "published_at": "2026-01-01T00:00:00Z", "products": []m{{"ecosystem": evil, "package": evil, "affected": evil, "patched": evil}}}
	hostile := func(change m) m {
		p := m{"number": 1, "title": evil, "body": evil, "state": "open", "author": evil, "fork": evil + "/x", "base": oid, "head": oid, "target": evil, "source": evil, "conflicts": []string{evil}, "missing": []string{evil}, "commits": []m{commit}, "checks": []m{{"name": evil, "state": evil, "url": "javascript:alert(1)"}}, "view": view}
		for k, v := range change {
			p[k] = v
		}
		return p
	}
	all := m{
		"/repos/sam/a": repo("a"), "/repos/sam/a/files": files(),
		"/repos/sam/a/branches":                   m{"branches": []m{{"name": "main", "commit": oid, "latest": commit}, {"name": "x", "commit": "short"}, {"name": "../../y", "commit": oid}}},
		"/repos/sam/a/commits":                    m{"commits": []m{commit, {"id": "short"}, {"id": strings.ToUpper(oid)}}},
		"/repos/sam/a/commits/" + oid:             m{"id": oid, "message": evil, "files": []m{{"path": "x", "patch": "not a patch"}, {"patch": "diff --git a/x b/x\n@@ -1,-5 +99999999999999999999 @@ \n+" + evil + "\n"}, {"patch": "diff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-a\n+" + evil + "\n"}}},
		"/repos/sam/a/commits/" + oid + "/checks": m{"checks": []m{{"name": evil, "state": "passed", "url": "javascript:alert(1)"}, {"name": "x", "state": ""}}},
		"/repos/sam/a/pulls":                      m{"pulls": []m{{"number": 1, "title": evil, "state": evil, "author": evil}, {"number": -1, "title": "negative"}}},
		"/repos/sam/a/stacks":                     m{"stacks": []m{{"target": evil, "source": evil, "author": evil, "updated_at": evil, "pulls": view["rows"]}, {}}},
		"/repos/sam/a/pulls/1":                    hostile(nil),
		"/repos/sam/a/search":                     m{"branch": "main", "branches": []string{evil, "../x"}, "files": []string{"../x", evil}, "code": []m{{"path": evil, "lines": []m{{"line": -1, "text": evil}, {"line": 2, "text": evil}}}, {"path": "/etc/x", "lines": []m{{"line": 1}}}}},
		"/repos/sam/a/advisories":                 m{"advisories": []m{{"id": "../x", "title": evil, "published_at": "2026-01-01T00:00:00Z"}, hole, {}}},
		"/repos/sam/a/advisories/h1":              hole,
		"/repos/sam/a/advisories/h2":              hole,
		"/repos/sam/a/files/main/ok":              files("kind", "file", "path", "ok", "text", "one\ntwo\n"),
		"/repos/sam/a/blame/main/ok":              m{"parts": []m{{"commit": oid, "start": 1, "lines": 2, "author": evil, "subject": evil}}},
		"/repos/sam/a/files/main/odd":             files("kind", "file", "path", "odd", "text", "one\ntwo\n"),
		"/repos/sam/a/blame/main/odd":             m{"parts": []m{{"commit": oid, "start": 1, "lines": 1 << 40}}},
		"/repos/sam/a/pulls/3":                    hostile(m{"number": 3, "head": "--all"}),
		"/repos/sam/a/pulls/4":                    hostile(m{"number": 4, "view": m{}}),
		"/repos/sam/a/pulls/5":                    hostile(m{"number": 6}),
		"/repos/sam/a/pulls/1/commits/" + oid:     m{"id": oid, "message": evil, "files": []m{{"patch": "diff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-a\n+" + evil + "\n"}}},
		"/repos/sam/a/pulls/2":                    m{"number": 2, "title": evil, "body": evil, "state": evil, "author": evil, "base": oid, "head": oid, "fork": evil + "/x", "comments": []m{{"id": "1", "body": evil, "path": evil, "start": -1}, {"id": "2", "reply_to": "1", "body": evil}, {"id": "3", "reply_to": "3"}}, "reviews": []m{{"verdict": evil}, {"verdict": "approve", "body": evil}}},
		"/repos/sam/a/pulls/1/files":              m{"files": []m{{"patch": ""}, {}, {"patch": "diff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-a\n+" + evil + "\n"}}, "markers": []string{evil}, "threads": []m{{"comment": "a1", "place": place, "inline": true}, {"comment": "none"}, {"comment": "a2", "place": m{"path": "y", "start": 1, "end": 999999999}, "inline": true}}},
		"/repos/sam/a/releases":                   m{"releases": []m{{"id": "../x", "tag": "v1", "title": evil, "notes": evil, "author": evil, "commit": "short", "files": []m{{"id": "x", "name": "x"}}}, {"tag": "../v2"}, {"id": "r", "tag": "v3", "files": []m{{"id": "f", "name": "ok.zip", "size": -1}}}}},
		"/users/sam":                              m{"username": "sam", "kind": evil, "bio": evil + "\u202e", "pronouns": "✓", "links": []string{"javascript:alert(1)", "https://ok.example"}, "avatar": "https://tracker.example/x.png", "vouches": -3, "created_at": evil, "repos": []m{repo("a"), repo("../b"), {"name": "p", "private": true}}},
		"/directory":                              m{"more": true, "repos": []m{repo("a"), repo("../b"), {"owner": "UP", "name": "x"}, {"owner": "sam", "name": "priv", "private": true}}, "people": []m{{"username": evil}, {"username": "sam", "kind": evil, "bio": evil}}},
		"/repos/sam/other":                        repo("a"),
		"/repos/sam/broken":                       `{"owner":`,
		"/repos/sam/null":                         "null",
		"/repos/sam/away":                         func(w http.ResponseWriter) { w.Header().Set("Location", "http://127.0.0.1/"); w.WriteHeader(302) },
		"/repos/sam/huge": func(w http.ResponseWriter) {
			for range 10 {
				w.Write(make([]byte, 1<<20))
			}
		},
	}
	for i, bad := range []any{files("commit", "x"), files("branch", "../x"), files("path", "../x"), files("around", nil), files("kind", "file"), files("around", m{"latest": nil}), files("around", m{"latest": m{"id": "x"}})} {
		name := fmt.Sprint("bad", i)
		all["/repos/sam/"+name], all["/repos/sam/"+name+"/files"] = repo(name), bad
	}
	answers.Store(all)

	for _, path := range []string{"", "/a", "/a/branches", "/a/commits/main", "/a/commit/" + oid, "/a/pulls", "/a/pulls/1", "/a/pulls/2", "/a/pulls/1/files", "/a/pulls/1/commits/" + oid, "/a/stacks", "/a/search?q=xx", "/a/security", "/a/security/h1", "/a/tree/main/ok?view=blame", "/a/releases", "/a/releases/v1", "/a/releases/v3"} {
		p := root.get(at+path).want(t, 200)
		lacks(t, path, p, "<script>alert", `href="javascript:`, "onerror=alert", "tracker.example", "ProxyCommand", "/etc/x", "../", "\u202e", `src="http`)
	}
	root.get(at+"/a").want(t, 200, "and 3 more", `rel="nofollow`)
	root.get(at+"/a/commit/"+oid).want(t, 200, "&lt;script&gt;")
	for i := range 7 {
		root.get(fmt.Sprint(at, "/bad", i)).want(t, 422, "does not answer")
	}
	root.get(at+"/a/security/h2").want(t, 422, "does not answer")
	root.get(at+"/a/tree/main/odd?view=blame").want(t, 422, "does not answer")
	root.get(at+"/b/stacks").want(t, 404)
	for i := range 3 {
		root.get(fmt.Sprint(at, "/a/pulls/", i+3)).want(t, 422, "does not answer")
	}
	root.get(at+"/other").want(t, 404)
	root.get(at+"/null").want(t, 404)
	root.get(at+"/away").want(t, 404)
	root.get(at+"/broken").want(t, 422, "does not answer")
	root.get(at+"/huge").want(t, 422, "too large")
	root.get("/-/avatars/"+host+"/..%2fx").want(t, 404)
	root.get("/-/avatars/"+host+"/"+oid).want(t, 404)

	c.eventually("index", func() bool { return c.row("SELECT COUNT(*) FROM casts WHERE indexed_at > 0") == "1" })
	if n := c.row("SELECT group_concat(owner || '/' || name) FROM cast_repos"); n != "sam/a" {
		t.Errorf("indexed %s", n)
	}
	lacks(t, "the search", root.get("/-/search?q=script").want(t, 200, at+"/a"), "<script>alert")
	lacks(t, "the admin page", root.get("/-/admin/casts").want(t, 200, host), "<script>alert")

	// Answers are used again for a moment, and a slow Cast is left alone.
	before := asked.Load()
	for range 5 {
		root.get(at+"/a").want(t, 200)
	}
	if n := asked.Load() - before; n > 2 { // a new minute can begin
		t.Errorf("asked %d times for the same", n)
	}
	all["/repos/sam/fails"] = func(w http.ResponseWriter) { w.WriteHeader(500) }
	root.get(at+"/fails").want(t, 422)
	before = asked.Load()
	start := time.Now()
	root.get(at+"/later").want(t, 422, "does not answer")
	if asked.Load() != before || time.Since(start) > 5*time.Second {
		t.Error("a Cast that fails is asked again at once")
	}
}
