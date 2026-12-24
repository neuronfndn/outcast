package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/webhook"
)

// client is a program that uses the API.
type client struct {
	*cast
	auth string // the Authorization header
}

func (c *cast) client(token string) *client {
	if token != "" {
		token = "Bearer " + token
	}
	return &client{c, token}
}

type answer struct {
	page
	t *testing.T
}

func (x *client) do(method, path, in string) answer {
	x.t.Helper()
	req, err := http.NewRequest(method, x.url+"/-/api/v1"+path, strings.NewReader(in))
	if err != nil {
		x.t.Fatal(err)
	}
	if x.auth != "" {
		req.Header.Set("Authorization", x.auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return answer{page{res.StatusCode, method + " " + path, string(b), res.Header}, x.t}
}

func (x *client) get(path string) answer { x.t.Helper(); return x.do("GET", path, "") }

func (x *client) post(path string, kv ...any) answer {
	x.t.Helper()
	in := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		in[kv[i].(string)] = kv[i+1]
	}
	b, _ := json.Marshal(in)
	return x.do("POST", path, string(b))
}

func (a answer) is(status int, contains ...string) answer {
	a.t.Helper()
	a.want(a.t, status, contains...)
	if ct := a.header.Get("Content-Type"); ct != "application/json" {
		a.t.Fatalf("%s: type %q", a.path, ct)
	}
	return a
}

// at reads a value, such as "checks.0.state".
func (a answer) at(path string) string {
	a.t.Helper()
	var v any
	if err := json.Unmarshal([]byte(a.body), &v); err != nil {
		a.t.Fatalf("%s: %v in %s", a.path, err, a.body)
	}
	for k := range strings.SplitSeq(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i := 0
			fmt.Sscan(k, &i)
			if i >= len(x) {
				return "<none>"
			}
			v = x[i]
		}
	}
	return fmt.Sprint(v)
}

func (a answer) has(path, want string) answer {
	a.t.Helper()
	if got := a.at(path); got != want {
		a.t.Fatalf("%s: %s is %q, want %q in\n%s", a.path, path, got, want, a.body)
	}
	return a
}

func TestAPI(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	open, hidden := amy.project("kelp", "public"), amy.project("secret", "private")
	amy.post("/"+open+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	anon := c.client("")
	reads, writes, decides, checks := c.client(amy.newToken("repo:read")), c.client(amy.token), c.client(amy.newToken("repo:merge")), c.client(amy.newToken("checks:write"))
	bobs, eves := c.client(bob.newToken("repo:merge")), c.client(eve.newToken("repo:merge"))
	kelp, secret := "/repos/"+open, "/repos/"+hidden
	base := amy.git("kelp", "rev-parse", "HEAD")
	hiddenHead := amy.git("secret", "rev-parse", "HEAD")

	// Who is asking.
	anon.get("/user").is(401, "access token")
	reads.get("/user").is(200).has("username", "amy").has("scope", "repo:read").has("bot", "false")
	for _, bad := range []string{"Bearer outcast_wrong", "Bearer", "Basic !!", "Digest x"} {
		(&client{c, bad}).get(kelp).is(401)
	}
	// The sign-in of a browser means nothing here.
	amy.browser.get("/-/api/v1/user").want(t, 401)
	amy.browser.get("/-/api/v1"+secret).want(t, 404)
	if p := amy.browser.json("/-/api/v1"+kelp+"/pulls", map[string]any{}); p.status != 401 {
		t.Errorf("a browser session can write: %d", p.status)
	}

	// Private repos do not exist for others, on every route.
	for _, x := range []*client{anon, eves} {
		for _, p := range []string{"", "/branches", "/files", "/files/main/base.txt", "/commits", "/commits/" + hiddenHead, "/commits/" + hiddenHead + "/checks", "/pulls", "/pulls/1", "/pulls/1/files", "/releases", "/releases/x", "/releases/x/files/y/z"} {
			if got, gone := x.get(secret+p).is(404), x.get("/repos/amy/nothing"+p).is(404); got.body != gone.body {
				t.Errorf("%s: %s, but %s for a missing repo", p, got.body, gone.body)
			}
		}
	}
	for _, p := range []string{"/commits/" + hiddenHead + "/checks", "/pulls", "/pulls/1/comments", "/pulls/1/reviews", "/pulls/1/merge", "/releases", "/releases/x/files?name=a"} {
		eves.post(secret + p).is(404)
		anon.post(secret + p).is(401)
	}
	anon.get("/repos/amy/../amy/secret").want(t, 404)
	anon.get("/nothing").is(404)

	// Looking around.
	if l := reads.get("/repos").is(200); !strings.Contains(l.body, hidden) {
		t.Error("own private repo is missing")
	}
	if l := eves.get("/repos").is(200); strings.Contains(l.body, "secret") {
		t.Error("lists a private repo of someone else")
	}
	anon.get(kelp).is(200).has("path", open).has("default_branch", "main").has("access", "read").has("private", "false")
	reads.get(secret).is(200).has("private", "true").has("access", "read")
	writes.get(secret).is(200).has("access", "own")
	anon.get(kelp+"/branches").is(200).has("branches.0.name", "main").has("branches.0.commit", base).has("branches.0.protected", "false")
	anon.get(kelp+"/files").is(200).has("kind", "folder").has("entries.0.path", "base.txt")
	anon.get(kelp+"/files/main/base.txt").is(200).has("kind", "file").has("text", numbered(1, 30))
	anon.get(kelp+"/files/main/../../secret").want(t, 404)
	anon.get(kelp + "/files/main/%2e%2e%2f%2e%2e%2fcast.db").is(404)
	anon.get(kelp+"/commits").is(200).has("commits.0.id", base).has("more", "false")
	anon.get(kelp + "/commits?branch=--all").is(404)
	anon.get(kelp + "/commits?page=x").is(404)
	anon.get(kelp+"/commits/"+base).is(200).has("files.0.path", "base.txt").has("files.0.status", "added")

	// Push requests.
	amy.git("kelp", "checkout", "-q", "-b", "side")
	head := amy.commit("kelp", "a.txt", "a\n", "Add a")
	amy.git("kelp", "push", "-q", "origin", "side")
	reads.post(kelp+"/pulls", "source", "side", "target", "main", "title", "x").is(403, "only read")
	checks.post(kelp+"/pulls", "source", "side", "target", "main", "title", "x").is(403, "only read")
	writes.post(kelp+"/pulls", "source", "side", "target", "main", "titel", "x").is(422, "titel")
	writes.do("POST", kelp+"/pulls", "[]").is(422)
	writes.do("POST", kelp+"/pulls", `{"source":"side"} {}`).is(422)
	writes.do("POST", kelp+"/pulls", `{"title":"`+strings.Repeat("x", 300<<10)+`"}`).is(422, "too much")
	eves.post(kelp+"/pulls", "source", "side", "target", "main", "title", "x").is(403)
	writes.post(kelp+"/pulls", "source", "side", "target", "main", "title", "Add a", "body", "Why").is(201).
		has("number", "1").has("head", head).has("author", "amy").has("state", "open").has("commits.0.id", head).has("mergeable", "true")
	one := kelp + "/pulls/1"
	anon.get(kelp+"/pulls").is(200).has("pulls.0.number", "1").has("pulls.0.checks", "")
	anon.get(kelp+"/pulls?state=closed").is(200).has("pulls.0", "<none>")
	anon.get(kelp + "/pulls?state=x").is(422)
	anon.get(one+"/files").is(200).has("files.0.path", "a.txt")
	anon.get(kelp + "/pulls/2").is(404)
	eves.do("PATCH", one, `{"title":"Pwned"}`).is(403)
	writes.do("PATCH", one, `{"title":"Add the letter a"}`).is(200).has("title", "Add the letter a").has("body", "Why")
	writes.do("PATCH", one, `{"state":"merged"}`).is(422)
	writes.do("PATCH", one, `{"state":"closed"}`).is(200).has("state", "closed")
	writes.do("PATCH", one, `{"state":"open"}`).is(200).has("state", "open")
	id := eves.post(one+"/comments", "body", "Nice").is(201).has("author", "eve").has("body", "Nice").at("id")
	bobs.post(one+"/comments", "body", "Yes", "reply_to", id).is(201).has("reply_to", id)
	bobs.post(one+"/comments", "body", "This", "path", "a.txt", "revision", 1, "start", 1).is(201).has("path", "a.txt").has("side", "new").has("end", "1")
	bobs.post(one+"/comments", "body", "This", "path", "../x", "revision", 1, "start", 1).want(t, 422)

	// Approving and merging take a token made for it.
	bobWrites := c.client(bob.token)
	bobWrites.post(one+"/reviews", "verdict", "approve", "head", head).is(403, "cannot approve")
	bobWrites.post(one+"/reviews", "verdict", "x", "head", head).is(403)
	writes.post(one+"/merge", "method", "squash", "head", head).is(403, "cannot approve or merge")
	decides.post(one+"/reviews", "verdict", "approve", "head", head).is(422, "your own")
	bobs.post(one+"/reviews", "verdict", "approve", "head", base).is(422, "newer")
	bobs.post(one+"/reviews", "verdict", "approve", "head", head).is(201).has("verdict", "approve").has("author", "bob")
	eves.post(one+"/merge", "method", "squash", "head", head).is(403)
	decides.post(one+"/merge", "method", "squash", "head", "").is(422)

	// A bot has the limits of a bot, with the token of its owner.
	amy.browser.post("/-/bots", "owner", "amy", "name", "amy-bot").want(t, 200)
	basic := func(name, token string) *client {
		req, _ := http.NewRequest("GET", "/", nil)
		req.SetBasicAuth(name, token)
		return &client{c, req.Header.Get("Authorization")}
	}
	token := strings.TrimPrefix(decides.auth, "Bearer ")
	bot := basic("amy-bot", token)
	bot.get("/user").is(200).has("username", "amy-bot").has("bot", "true")
	bot.post(one+"/comments", "body", "Beep").is(201).has("author", "amy-bot")
	bot.post(one+"/merge", "method", "squash", "head", head).want(t, 422)
	for _, verdict := range []string{"approve", "request-changes"} {
		bot.post(one+"/reviews", "verdict", verdict, "head", head).is(422, "Bots cannot review")
	}
	basic("amy-bot", strings.TrimPrefix(eves.auth, "Bearer ")).get("/user").is(422, "not a bot")

	decides.post(one+"/merge", "method", "squash", "head", head).is(200).has("state", "merged")

	// Releases.
	reads.post(kelp+"/releases", "tag", "v1", "target", "main").is(403)
	eves.post(kelp+"/releases", "tag", "v1", "target", "main").is(403)
	rel := writes.post(kelp+"/releases", "tag", "v1", "target", "main", "title", "First", "notes", "Hi", "draft", true).is(201).has("draft", "true").at("id")
	anon.get(kelp + "/releases/" + rel).is(404)
	anon.get(kelp+"/releases").is(200).has("releases.0", "<none>")
	f := writes.do("POST", kelp+"/releases/"+rel+"/files?name=kelp.txt", "leaf").is(201).has("files.0.size", "4").at("files.0.id")
	writes.do("POST", kelp+"/releases/"+rel+"/files", "leaf").is(422)
	reads.do("POST", kelp+"/releases/"+rel+"/files?name=b.txt", "leaf").is(403)
	file := kelp + "/releases/" + rel + "/files/" + f + "/kelp.txt"
	anon.get(file).is(404)
	if p := writes.get(file).want(t, 200); p.body != "leaf" || p.header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("file: %q %v", p.body, p.header)
	}
	writes.post(kelp+"/releases", "tag", "v2", "target", "main", "title", "Second").is(201).has("draft", "false")
	anon.get(kelp+"/releases").is(200).has("releases.0.tag", "v2").has("releases.0.latest", "true")

	// Git knows the new kinds of tokens.
	amy.git("kelp", "push", "-q", c.httpURL(open, token), "side:viatoken")
	amy.fails("write access", "kelp", "push", c.httpURL(open, strings.TrimPrefix(checks.auth, "Bearer ")), "side:nope")
	amy.browser.post("/-/settings/tokens", "name", "t", "scope", "admin", "days", "1").want(t, 422)

	// Suspending someone stops their tokens.
	root.post("/-/admin/users/"+root.userID("eve")+"/suspend", "reason", "x")
	eves.get("/user").is(401)
}

func TestChecks(t *testing.T) {
	c := startCast(t, map[string]string{"CAST_WEBHOOK_NETWORKS": "127.0.0.0/8"})
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	r := amy.project("kelp", "public")
	set, pulls := "/"+r+"/settings/", "/"+r+"/pulls"
	amy.post(set+"collaborators", "username", "bob", "access", "write").want(t, 200)
	in := newReceiver(t)
	amy.hook(r, in.URL, "check")
	ci, eves, anon := c.client(amy.newToken("checks:write")), c.client(eve.newToken("repo:merge")), c.client("")
	report := func(x *client, commit, name, state string) answer {
		t.Helper()
		return x.post("/repos/"+r+"/commits/"+commit+"/checks", "name", name, "state", state, "summary", "took <b>3s</b>", "url", "https://ci.example.com/1")
	}

	for _, bad := range [][3]string{{"main", "0", ""}, {"main", "0", " \n "}, {"main", "11", "test"}, {"main", "0", strings.Repeat("x", 101)}} {
		amy.post(set+"review-rule", "branch", bad[0], "approvals", bad[1], "checks", bad[2]).want(t, 422)
	}
	amy.post(set+"review-rule", "branch", "main", "approvals", "0", "checks", "test\r\nlint\r\ntest\r\n").want(t, 200, "checks: test, lint")
	amy.commit("kelp", "x", "x\n", "Straight in")
	amy.fails("push requests", "kelp", "push", "origin", "main")
	amy.git("kelp", "reset", "-q", "--hard", "HEAD~1")

	amy.git("kelp", "checkout", "-q", "-b", "side")
	head := amy.commit("kelp", "a.txt", "a\n", "Add a")
	amy.git("kelp", "push", "-q", "origin", "side")
	amy.post(pulls, "source", "side", "target", "main", "title", "Add a").want(t, 200, "Waiting for a report", "Required", "#1 needs the check “test” to pass.")
	merge := func(n int, head string) page {
		return amy.post(fmt.Sprintf("%s/%d/merge", pulls, n), "method", "rebase", "head", head)
	}
	merge(1, head).want(t, 422, "needs the check")

	// Only people who can write report, and only real commits and states.
	report(eves, head, "test", "passed").is(403)
	report(anon, head, "test", "passed").is(401)
	report(c.client(bob.newToken("repo:read")), head, "test", "passed").is(403)
	report(ci, strings.Repeat("a", 40), "test", "passed").is(404)
	report(ci, "main", "test", "passed").is(422)
	report(ci, head, "test", "great").is(422)
	report(ci, head, "", "passed").is(422)
	ci.post("/repos/"+r+"/commits/"+head+"/checks", "name", "test", "state", "passed", "url", "javascript:alert(1)").is(422)

	report(ci, head, "test", "running").is(200).has("state", "running").has("by", "amy")
	in.next(c, 0, "check.changed")
	report(ci, head, "test", "passed").is(200).has("state", "passed")
	report(ci, head, "extra", "failed").is(200) // not required
	merge(1, head).want(t, 422, "“lint”")
	report(ci, head, "lint", "failed").is(200)
	merge(1, head).want(t, 422, "“lint”")
	p := amy.get(pulls+"/1").want(t, 200, "2 of 3 checks failed", "https://ci.example.com/1", "took &lt;b&gt;3s")
	if strings.Contains(p.body, "took <b>") {
		t.Error("a summary is not escaped")
	}
	eve.get(pulls).want(t, 200, "A check failed")
	anon.get("/repos/"+r+"/pulls/1").is(200).has("mergeable", "false").has("missing.0", "#1 needs the check “lint” to pass.")
	report(ci, head, "lint", "passed").is(200)
	anon.get("/repos/"+r+"/pulls/1").is(200).has("mergeable", "true")

	// New code has to pass again.
	next := amy.commit("kelp", "a.txt", "b\n", "Change a")
	amy.git("kelp", "push", "-q", "origin", "side")
	amy.headOf(r, 1, next)
	merge(1, next).want(t, 422, "needs the check")
	report(ci, next, "test", "passed").is(200)
	report(ci, next, "lint", "passed").is(200)
	merge(1, next).want(t, 200, "Merged")

	// In a stack, everything below has to pass, too.
	amy.git("kelp", "fetch", "-q", "origin", "main")
	amy.git("kelp", "checkout", "-q", "main")
	amy.git("kelp", "reset", "-q", "--hard", "FETCH_HEAD")
	amy.stack(r, "topic", "s1", "s2")
	low, high := amy.git("kelp", "rev-parse", "HEAD~1"), amy.git("kelp", "rev-parse", "HEAD")
	for _, n := range []string{"test", "lint"} {
		report(ci, high, n, "passed").is(200)
	}
	merge(3, high).want(t, 422, "#2 needs the check")
	for _, n := range []string{"test", "lint"} {
		report(ci, low, n, "passed").is(200)
	}
	merge(3, high).want(t, 200, "Merged")

	// A passed check shows on the commit, once that is public.
	oid := c.client("").get("/repos/" + r + "/branches").is(200).at("branches.0.commit")
	report(ci, oid, "test", "passed").is(200)
	eve.get("/"+r).want(t, 200, "Checks passed")
	eve.get("/"+r+"/commit/"+oid).want(t, 200, "All 2 checks passed")
	anon.get("/repos/"+r+"/commits/"+oid+"/checks").is(200).has("checks.0.name", "lint").has("checks.1.name", "test")
	amy.git("kelp", "checkout", "-q", "-b", "gone")
	lost := amy.commit("kelp", "g", "g\n", "Gone")
	amy.git("kelp", "push", "-q", "origin", "gone")
	report(ci, lost, "test", "passed").is(200)
	amy.git("kelp", "push", "-q", "origin", ":gone")
	anon.get("/repos/" + r + "/commits/" + lost + "/checks").is(404)
	amy.post(set+"remove-review-rule", "branch", "main").want(t, 200)
	amy.git("kelp", "push", "-q", "origin", "gone:main")
	var msg webhook.Message
	json.Unmarshal([]byte(in.next(c, 0, "check.changed").body), &msg)
	if msg.Data.Check == nil || msg.Data.Check.Name != "test" || msg.Data.Repo.Path != r {
		t.Errorf("check: %+v", msg)
	}
}
