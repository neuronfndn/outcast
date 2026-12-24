package e2e

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// two starts two Casts that know each other.
func two(t *testing.T) (a, b *cast, rootA, rootB *browser) {
	a, b = startCast(t, nearby), startCast(t, nearby)
	rootA, rootB = a.admin(), b.admin()
	rootA.federate("any")
	rootB.federate("any")
	return a, b, rootA, rootB
}

// commentID finds the comment that starts last before some text.
func commentID(t *testing.T, p page, body string) string {
	t.Helper()
	before, _, ok := strings.Cut(p.body, body)
	all := regexp.MustCompile(`id="c-([0-9a-f]+)"`).FindAllStringSubmatch(before, -1)
	if !ok || len(all) == 0 {
		t.Fatalf("no comment %q", body)
	}
	return all[len(all)-1][1]
}

// Amy, who has an account only on a, talks in a repo on b.
func TestTalkElsewhere(t *testing.T) {
	a, b, rootA, rootB := two(t)
	amy, bob := rootA.invite("amy"), rootA.invite("bob")
	sam := rootB.invite("sam").machine("sam")
	rootB.invite("tim")
	sam.project("kelp", "public")
	sam.newRepo("secretkelp", "private")
	sam.post("/sam/kelp/settings/collaborators", "username", "tim", "access", "write").want(t, 200)
	sam.git("kelp", "checkout", "-qb", "tide")
	sam.commit("kelp", "tide.txt", "one\ntwo\nthree\n", "Add a tide")
	sam.git("kelp", "push", "-q", "origin", "tide")
	sam.post("/sam/kelp/pulls", "from", "sam/kelp", "source", "tide", "target", "main", "title", "Tides").want(t, 200)
	sam.post("/sam/kelp/settings/review-rule", "branch", "main", "approvals", "1").want(t, 200)
	there := "/sam@" + b.host() + "/kelp/pulls/1"
	const here = "/sam/kelp/pulls/1"
	badge := `<span class="origin" title="On ` + a.host() + `">`

	p := amy.get(there).want(t, 200, "Tides", "Write a comment", "Review", "Add a tide")
	lacks(t, "the page", p, "Take part on", ">Report<", "/merge", "/request")
	if p := amy.post(there+"/comment", "body", "Lovely **water**").want(t, 200, "<strong>water</strong>", "/comment-edit"); p.path != there {
		t.Errorf("a comment leads to %s", p.path)
	}
	at := sam.get(here).want(t, 200, "<strong>water</strong>", badge)
	id := commentID(t, at, "Lovely")
	sam.post(here+"/comment", "body", "Thanks, amy", "reply_to", id).want(t, 200)
	a.eventually("the reply", func() bool { return strings.Contains(amy.get(there).body, "Thanks, amy") })
	bob.get(there).want(t, 200, "Lovely")

	// Ticks stay on the Cast of the reader.
	marks, _ := ticks(amy.get(there+"/files").want(t, 200, "of 1 viewed"))
	p = amy.post(there+"/viewed", "path", "tide.txt", "mark", marks["tide.txt"], "on", "1", "back", "/files?rev=1").want(t, 200, "tide.txt")
	if _, on := ticks(p); !on["tide.txt"] {
		t.Error("no tick on another Cast")
	}
	if _, on := ticks(bob.get(there + "/files")); on["tide.txt"] {
		t.Error("bob has the tick of amy")
	}
	if got := row(t, amy.get("/sam@"+b.host()+"/kelp/pulls"), "Tides"); !strings.Contains(got, "Waiting for review") {
		t.Errorf("the list says %q", got)
	}

	// It is in the inboxes of both.
	sam.get("/-/inbox?show=all").want(t, 200, "amy on "+a.host())
	a.eventually("news", func() bool { return strings.Contains(amy.get("/-/inbox?show=all").body, "sam commented on Tides") })
	amy.get("/-/inbox?show=all").want(t, 200, `href="`+there+`"`)
	lacks(t, "the inbox of others", bob.get("/-/inbox?show=all"), "Tides")

	// Only Amy changes what Amy wrote, but Sam can delete it.
	bob.post(there+"/comment-edit", "comment", id, "body", "Bad water").want(t, 422, "does not let you")
	amy.post(there+"/comment-edit", "comment", id, "body", "Lovely sea").want(t, 200, "Lovely sea", "(edited)")
	sam.get(here).want(t, 200, "Lovely sea")
	bob.post(there+"/comment-delete", "comment", id).want(t, 422, "does not let you")

	// A comment on lines.
	amy.get(there+"/files").want(t, 200, "tide.txt", "Comment on lines")
	amy.post(there+"/comment", "rev", "1", "side", "new", "new_path", "tide.txt", "old_path", "tide.txt", "start", "2", "end", "3", "body", "Which two?").want(t, 200, "Which two?")
	sam.get(here+"/files").want(t, 200, "Which two?", badge)
	amy.post(there+"/comment", "body", strings.Repeat("<\n", 30<<10)).want(t, 200)
	amy.post(there+"/comment", "rev", "1", "side", "new", "new_path", "none.txt", "start", "2", "body", "Nowhere").want(t, 422, b.host()+" says")

	// A review shows and does not count.
	head := sam.git("kelp", "rev-parse", "tide")
	amy.post(there+"/review", "verdict", "approve", "body", "Ship it", "head", head).want(t, 200, "Ship it", "approved")
	sam.get(here).want(t, 200, "Ship it", "This has 0.")
	amy.post(there+"/review", "verdict", "love", "head", head).want(t, 422)

	// Nothing else is possible.
	for _, x := range []string{"merge", "restack", "assign", "request", "comment-report"} {
		amy.post(there+"/"+x, "method", "merge", "head", head).want(t, 404)
	}
	amy.post(there+"/close").want(t, 422, "does not let you")
	amy.post(there+"/edit", "title", "Mine", "target", "main").want(t, 422, "does not let you")
	amy.post("/sam@"+b.host()+"/secretkelp/pulls/1/comment", "body", "x").want(t, 404)
	amy.post("/sam@"+b.host()+"/kelp/pulls/9/comment", "body", "x").want(t, 404)
	a.browser().post(there+"/comment", "body", "nobody").want(t, 200, "Sign in")

	// The staff of b can deal with it.
	sam.post(here+"/comment-report", "comment", id, "reason", "wet").want(t, 200, "Thank you")
	rootB.get("/-/admin/reports").want(t, 200, "comment by amy@"+a.host())

	// Muting stops the news.
	amy.post(there+"/mute", "on", "1").want(t, 200, "Unmute")
	amy.post("/-/inbox/read", "until", "99999999999").want(t, 200)
	sam.post(here+"/comment", "body", "Quiet one").want(t, 200)
	a.eventually("the new comment", func() bool { return strings.Contains(amy.get(there).body, "Quiet one") })
	amy.get("/-/inbox").want(t, 200, "All caught up")

	// Sam decides who takes part.
	sam.post("/sam/kelp/settings/block-guest", "who", "amy@"+a.host()).want(t, 200, "Blocked from all repos")
	amy.post(there+"/comment", "body", "Still here").want(t, 422, "does not let you")
	bob.post(there+"/comment", "body", "Bob is fine").want(t, 200, "Bob is fine")
	sam.post("/sam/kelp/settings/unblock-guest", "who", "amy@"+a.host()).want(t, 200)
	sam.post("/sam/kelp/settings/block-guest", "who", a.host()).want(t, 200)
	bob.post(there+"/comment", "body", "Not any more").want(t, 422, "does not let you")
	sam.post("/sam/kelp/settings/unblock-guest", "who", a.host()).want(t, 200)
	sam.post("/sam/kelp/settings/guests").want(t, 200)
	amy.post(there+"/comment", "body", "Too late").want(t, 422, "does not take part")
	a.eventually("the switch", func() bool { return strings.Contains(amy.get(there).body, "Take part on") })
	lacks(t, "the talk", sam.get(here), "Still here", "Not any more", "Too late")
	sam.post(here+"/comment-delete", "comment", id).want(t, 200, "This comment was deleted")
}

// Amy forks a repo of b on a and offers changes back.
func TestForkElsewhere(t *testing.T) {
	a, b, rootA, rootB := two(t)
	amy, bob := rootA.invite("amy").machine("amy"), rootA.invite("bob")
	sam := rootB.invite("sam").machine("sam")
	sam.project("kelp", "public")
	there := "/sam@" + b.host() + "/kelp"

	amy.get(there+"/pulls/new").want(t, 200, "Fork it")
	amy.get(there).want(t, 200, `href="`+there+`/fork"`)
	amy.get(there+"/fork").want(t, 200, "Create fork", "The fork is public")
	amy.post(there+"/fork", "name", "weed").want(t, 200)
	a.eventually("the fork", func() bool { return strings.Contains(amy.get("/amy/weed").body, "base.txt") })
	amy.get("/amy/weed").want(t, 200, "Fork of sam/kelp on ", `href="`+there+`"`)
	amy.git("", "clone", "-q", amy.sshURL("amy/weed"), "weed")
	amy.git("weed", "checkout", "-qb", "surf")
	amy.commit("weed", "surf.txt", "wave\n", "Add surf")
	amy.git("weed", "push", "-q", "origin", "surf")

	// The original moved on meanwhile.
	sam.commit("kelp", "later.txt", "later\n", "Later")
	sam.git("kelp", "push", "-q", "origin", "main")

	amy.get(there+"/pulls/new?from=amy/weed&source=surf&target=main").want(t, 200, "Add surf", "1 commit", "Open push request")
	amy.post(there+"/pulls", "from", "sam/kelp", "source", "surf", "target", "main", "title", "x").want(t, 404)
	bob.post(there+"/pulls", "from", "amy/weed", "source", "surf", "target", "main", "title", "x").want(t, 403)
	p := amy.post(there+"/pulls", "from", "amy/weed", "source", "surf", "target", "main", "title", "Surf's up", "body", "Hi").want(t, 200, "Add surf", "weed:surf")
	if p.path != there+"/pulls/1" {
		t.Fatalf("it is at %s", p.path)
	}
	const here = "/sam/kelp/pulls/1"
	sam.get(here).want(t, 200, "Add surf", "amy/weed:surf", "No conflicts", "/merge")
	sam.get(here+"/files").want(t, 200, "surf.txt")
	sam.get("/-/inbox?show=all").want(t, 200, "amy on "+a.host()+" opened")

	// The author changes it, and nobody else on that Cast.
	amy.post(there+"/pulls/1/edit", "title", "Surf is up", "body", "Hello", "target", "main").want(t, 200, "Surf is up")
	bob.post(there+"/pulls/1/close").want(t, 422)
	amy.post(there+"/pulls/1/close").want(t, 200, "Reopen push request")
	amy.post(there+"/pulls/1/reopen").want(t, 200, "Close push request")

	// What is pushed to the fork arrives.
	amy.commit("weed", "foam.txt", "foam\n", "Add foam")
	amy.git("weed", "push", "-q", "origin", "surf")
	b.eventually("the second revision", func() bool { return strings.Contains(sam.get(here).body, "Add foam") })
	a.eventually("it on a", func() bool { return strings.Contains(amy.get(there+"/pulls/1").body, "Add foam") })
	amy.get(there+"/pulls/1/files?rev=2&from=1").want(t, 200, "foam.txt")
	head := amy.git("weed", "rev-parse", "HEAD")
	amy.get(there+"/pulls/1/commits/"+head).want(t, 200, "Add foam", "foam.txt")

	// So does the end of it.
	sam.post(here+"/merge", "method", "merge", "head", head).want(t, 200, "Merged")
	a.eventually("the merge", func() bool { return strings.Contains(amy.get("/-/inbox?show=all").body, "sam merged Surf is up") })
	amy.get(there+"/pulls/1").want(t, 200, "Merged")
	sam.git("kelp", "pull", "-q", "origin", "main")
	sam.git("kelp", "cat-file", "-e", "HEAD:foam.txt")

	// A stack.
	amy.git("weed", "checkout", "-qb", "deep")
	amy.commit("weed", "d1.txt", "1\n", "Deep one\n\nChange-Id: I1111111111111111111111111111111111111111")
	amy.commit("weed", "d2.txt", "2\n", "Deep two\n\nChange-Id: I2222222222222222222222222222222222222222")
	amy.git("weed", "push", "-q", "origin", "deep")
	amy.post(there+"/pulls", "from", "amy/weed", "source", "deep", "target", "main", "stack", "1").want(t, 200, "Deep one", "Deep two", "The bottom one merges first")
	amy.get(there+"/stacks").want(t, 200, "Deep one", "Deep two")
	sam.get("/sam/kelp/stacks").want(t, 200, "Deep two")
	if s := b.log.String(); strings.Contains(s, "level=ERROR") {
		t.Error("errors in the log of b")
	}
	if s := a.log.String(); strings.Contains(s, "level=ERROR") {
		t.Error("errors in the log of a")
	}
}

// A Cast that lies gets no further than one that does not.
func TestGuestNotes(t *testing.T) {
	c := startCast(t, nearby)
	root := c.admin()
	root.federate("any")
	sam := root.invite("sam").machine("sam")
	sam.project("kelp", "public")
	sam.project("secretkelp", "private")
	for _, r := range []string{"kelp", "secretkelp"} {
		sam.git(r, "checkout", "-qb", "tide")
		sam.commit(r, "tide.txt", "one\n", "Add a tide")
		sam.git(r, "push", "-q", "origin", "tide")
		sam.post("/sam/"+r+"/pulls", "from", "sam/"+r, "source", "tide", "target", "main", "title", "Tides").want(t, 200)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	oid := strings.Repeat("a", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/-/outport/key":
			json.NewEncoder(w).Encode(map[string]any{"key": []byte(pub)})
		case strings.HasSuffix(r.URL.Path, "/branches"):
			json.NewEncoder(w).Encode(map[string]any{"branches": []any{map[string]any{"name": "surf", "commit": oid}, map[string]any{"name": "--upload-pack=x", "commit": oid}, map[string]any{"name": "odd", "commit": "--all"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	from := strings.TrimPrefix(srv.URL, "http://")
	type m = map[string]any
	n := 0
	send := func(what string, key ed25519.PrivateKey, status int, change m) {
		t.Helper()
		n++
		note := m{"type": "pull", "id": fmt.Sprint("note", n), "from": from, "to": c.host(), "sent": time.Now().Unix(), "by": "eve", "repo": "sam/kelp", "number": 1, "do": "comment", "body": what}
		for k, v := range change {
			note[k] = v
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.Encode(note)
		b := buf.Bytes()
		req, _ := http.NewRequest("POST", c.url+"/-/api/v1/notes", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Outcast-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte("outcast note 1\n"), b...))))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			body, _ := io.ReadAll(res.Body)
			t.Errorf("%s: %d %s, want %d", what, res.StatusCode, body, status)
		}
	}
	send("good", key, 200, m{"id": "same"})
	send("replayed", key, 422, m{"id": "same"})
	send("without an ID", key, 422, m{"id": ""})
	send("forged", other, 422, nil)
	send("in the name of this Cast", key, 422, m{"from": c.host()})
	send("as sam", key, 422, m{"by": "sam@" + c.host()})
	send("as an ID", key, 422, m{"by": "~sam"})
	send("private", key, 404, m{"repo": "sam/secretkelp"})
	send("none", key, 404, m{"repo": "sam/none"})
	send("odd repo", key, 404, m{"repo": "../sam/kelp"})
	send("empty", key, 422, m{"body": " "})
	send("too long", key, 422, m{"body": strings.Repeat("<", 70<<10)})
	send("long", key, 200, m{"body": strings.Repeat("<", 60<<10)})
	send("merge", key, 422, m{"do": "merge"})
	send("close", key, 403, m{"do": "close"})
	send("push to what is not from a fork", key, 403, m{"do": "pushed"})
	send("a branch of this repo", key, 403, m{"do": "open", "source": "tide", "target": "main", "title": "x"})
	send("a repo of this Cast", key, 404, m{"do": "open", "fork": "sam@" + c.host() + "/kelp", "source": "tide", "target": "main", "title": "x"})
	send("a path", key, 404, m{"do": "open", "fork": "eve/../../x", "source": "surf", "target": "main", "title": "x"})
	send("an option", key, 422, m{"do": "open", "fork": "eve/weed", "source": "--upload-pack=x", "target": "main", "title": "x"})
	send("an odd commit", key, 422, m{"do": "open", "fork": "eve/weed", "source": "odd", "target": "main", "title": "x"})
	send("no such branch", key, 422, m{"do": "open", "fork": "eve/weed", "source": "none", "target": "main", "title": "x"})
	send("commits that never come", key, 422, m{"do": "open", "fork": "eve/weed", "source": "surf", "target": "main", "title": "x"})
	send("news about nothing", key, 404, m{"type": "news", "for": "sam", "repo": "eve/weed", "what": "merged", "state": "merged", "title": "Spam"})
	send("odd news", key, 422, m{"type": "news", "for": "sam", "repo": "eve/weed", "what": "Click here", "state": "open", "title": "Spam"})
	p := sam.get("/sam/kelp/pulls/1").want(t, 200, "good")
	lacks(t, "the talk", p, "replayed", "forged", "in the name of", "as sam", "as an ID")
	lacks(t, "the inbox", sam.get("/-/inbox?show=all"), "Spam")
	if got := c.row("SELECT COUNT(*) FROM pulls"); got != "2" {
		t.Errorf("%s push requests", got)
	}
	sam.git("kelp", "checkout", "-q", "main")
	if got := sam.git("kelp", "ls-remote", "origin", "refs/heads/*"); strings.Count(got, "\n") != 1 {
		t.Errorf("branches changed:\n%s", got)
	}
	// Someone who writes without end has to wait.
	for range 30 {
		send("many", key, 200, m{"by": "flood"})
	}
	send("one too many", key, 429, m{"by": "flood"})
	send("someone else", key, 200, m{"by": "kim"})
	if s := c.log.String(); strings.Contains(s, "level=ERROR") {
		t.Error("errors in the log")
	}
}
