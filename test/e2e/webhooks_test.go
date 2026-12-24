package e2e

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/neuronfndn/outcast/internal/webhook"
)

// receiver is a program that a webhook calls.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	got    []hookCall
}

type hookCall struct {
	id, at, signature, body string
	msg                     webhook.Message
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{status: 200}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		x := hookCall{id: q.Header.Get("Webhook-Id"), at: q.Header.Get("Webhook-Timestamp"), signature: q.Header.Get("Webhook-Signature"), body: string(b)}
		json.Unmarshal(b, &x.msg)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, x)
		if r.status == 302 {
			w.Header().Set("Location", r.URL+"/elsewhere")
		}
		w.WriteHeader(r.status)
		io.WriteString(w, "internal secret")
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) answer(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

func (r *receiver) calls() []hookCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]hookCall{}, r.got...)
}

// next waits for the next call of a type after the first n.
func (r *receiver) next(c *cast, n int, typ string) hookCall {
	c.t.Helper()
	var out hookCall
	c.eventually("a call about "+typ, func() bool {
		for _, x := range r.calls()[n:] {
			if x.msg.Type == typ {
				out = x
				return true
			}
		}
		return false
	})
	return out
}

var hookRE = regexp.MustCompile(`/settings/webhooks/(\w+)`)

func (b *browser) hook(repo, url string, events ...string) (id, secret string) {
	b.t.Helper()
	kv := []string{"url", url}
	for _, e := range events {
		kv = append(kv, "events", e)
	}
	p := b.post("/"+repo+"/settings/webhooks", kv...).want(b.t, 200)
	return hookRE.FindStringSubmatch(p.body)[1], html.UnescapeString(p.secret(b.t))
}

func TestWebhooks(t *testing.T) {
	c := startCast(t, map[string]string{"CAST_WEBHOOK_NETWORKS": "127.0.0.0/8"})
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	r := amy.project("kelp", "private")
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	in := newReceiver(t)

	// Owners only, and only real addresses and events.
	bob.post("/"+r+"/settings/webhooks", "url", in.URL, "events", "push").want(t, 403)
	for _, bad := range []string{"", "ci", "ftp://127.0.0.1/", "http://a:b@127.0.0.1/", "javascript:alert(1)"} {
		amy.post("/"+r+"/settings/webhooks", "url", bad, "events", "push").want(t, 422)
	}
	amy.post("/"+r+"/settings/webhooks", "url", in.URL).want(t, 422)
	amy.post("/"+r+"/settings/webhooks", "url", in.URL, "events", "secrets").want(t, 422)
	id, secret := amy.hook(r, in.URL+"/hook", "push", "pull", "review", "comment", "release")
	page := "/" + r + "/settings/webhooks/" + id
	if p := amy.get(page).want(t, 200, "/hook"); strings.Contains(p.body, secret) {
		t.Error("shows the secret again")
	}
	amy.get("/"+r+"/settings").want(t, 200, id)
	bob.get(page).want(t, 403)
	for _, do := range []string{"edit", "secret", "test", "resend", "pause", "resume", "remove"} {
		bob.post(page+"/"+do, "url", in.URL, "events", "push").want(t, 403)
	}
	other := bob.project("reef", "public")
	bob.get("/"+other+"/settings/webhooks/"+id).want(t, 404)
	bob.post("/"+other+"/settings/webhooks/"+id+"/secret").want(t, 404)
	bob.post("/"+other+"/settings/webhooks/"+id+"/remove").want(t, 404)

	amy.post(page+"/test").want(t, 200)
	x := in.next(c, 0, "test")
	if want := webhook.Sign(secret, x.id, x.at, x.body); x.signature != want {
		t.Errorf("signature %q, want %q", x.signature, want)
	}
	n := len(in.calls())
	amy.git("kelp", "checkout", "-q", "-b", "side")
	head := amy.commit("kelp", "a.txt", "a\n", "Add a")
	amy.git("kelp", "push", "-q", "origin", "side")
	x = in.next(c, n, "push")
	if d := x.msg.Data; d.Repo.Path != r || d.Actor != "amy" || len(d.Refs) != 1 || d.Refs[0].Branch != "side" || d.Refs[0].Before != "" || d.Refs[0].After != head {
		t.Errorf("push: %s", x.body)
	}
	pulls := "/" + r + "/pulls"
	amy.post(pulls, "source", "side", "target", "main", "title", "Add a", "body", strings.Repeat("long ", 3000)).want(t, 200)
	x = in.next(c, n, "pull.opened")
	if p := x.msg.Data.Pull; p == nil || p.Number != 1 || p.Head != head || p.Author != "amy" || !x.msg.Data.More || len(p.Body) > 9000 {
		t.Errorf("opened: %s", x.body)
	}
	bob.post(pulls+"/1/comment", "body", "Nice").want(t, 200)
	if x = in.next(c, n, "comment.created"); x.msg.Data.Comment == nil || x.msg.Data.Comment.Body != "Nice" || x.msg.Data.Actor != "bob" {
		t.Errorf("comment: %s", x.body)
	}
	bob.post(pulls+"/1/review", "verdict", "approve", "head", head).want(t, 200)
	if x = in.next(c, n, "review.approved"); x.msg.Data.Review == nil || x.msg.Data.Review.Author != "bob" {
		t.Errorf("review: %s", x.body)
	}
	amy.post(pulls+"/1/edit", "title", "Add the letter a", "body", "").want(t, 200)
	in.next(c, n, "pull.edited")
	head = amy.commit("kelp", "a.txt", "b\n", "Change a")
	amy.git("kelp", "push", "-q", "origin", "side")
	if x = in.next(c, n, "pull.pushed"); x.msg.Data.Pull.Head != head || x.msg.Data.Pull.Revision != 2 {
		t.Errorf("pushed: %s", x.body)
	}
	amy.merge(r, 1, "squash").want(t, 200)
	if x = in.next(c, n, "pull.merged"); x.msg.Data.Pull.State != "merged" || x.msg.Data.Pull.MergedAs == "" {
		t.Errorf("merged: %s", x.body)
	}
	seen := map[string]bool{}
	for _, x := range in.calls() {
		if seen[x.id] {
			t.Errorf("%s came twice", x.id)
		}
		seen[x.id] = true
	}

	// Failures are kept, tried again and can be sent by hand. What the address
	// answered is not shown.
	in.answer(500)
	n = len(in.calls())
	amy.post(page+"/test").want(t, 200)
	x = in.next(c, n, "test")
	c.eventually("the failure to be noted", func() bool { return strings.Contains(amy.get(page).body, "It answered 500.") })
	if p := amy.get(page).want(t, 200, "tries again", "Failing", x.id); strings.Contains(p.body, "internal secret") {
		t.Error("shows the answer")
	}
	in.answer(200)
	n = len(in.calls())
	c.exec("UPDATE webhook_deliveries SET next_at = 1 WHERE id = ?", x.id)
	c.exec("UPDATE webhooks SET hold_until = 0")
	if again := in.next(c, n, "test"); again.id != x.id || again.body != x.body {
		t.Error("the second try is a different message")
	}
	c.eventually("it to work again", func() bool { return !strings.Contains(amy.get(page).body, "Failing") })
	n = len(in.calls())
	amy.post(page+"/resend", "delivery", x.id).want(t, 200)
	if again := in.next(c, n, "test"); again.id != x.id {
		t.Error("sent something else again")
	}
	amy.get(page+"/sent/"+x.id).want(t, 200, "&#34;type&#34;: &#34;test&#34;")
	amy.post(page+"/resend", "delivery", "nope").want(t, 404)
	bob.get(page+"/sent/"+x.id).want(t, 403)

	// Redirects are not followed.
	in.answer(302)
	n = len(in.calls())
	amy.post(page+"/test").want(t, 200)
	c.eventually("the redirect to be noted", func() bool { return strings.Contains(amy.get(page).body, "leads elsewhere") })
	if got := len(in.calls()); got != n+1 {
		t.Errorf("%d calls, want 1", got-n)
	}

	// A new secret replaces the old one.
	in.answer(200)
	fresh := html.UnescapeString(amy.post(page+"/secret").want(t, 200).secret(t))
	n = len(in.calls())
	amy.post(page+"/test").want(t, 200)
	var y hookCall
	c.eventually("a call with the new secret", func() bool {
		for _, z := range in.calls()[n:] {
			if z.id != x.id && z.signature == webhook.Sign(fresh, z.id, z.at, z.body) {
				y = z
				return true
			}
		}
		return false
	})
	if fresh == secret || y.signature == webhook.Sign(secret, y.id, y.at, y.body) {
		t.Error("the secret is the same")
	}

	// Gone means gone, and a paused one hears nothing.
	in.answer(410)
	amy.post(page+"/test").want(t, 200)
	c.eventually("the webhook to be paused", func() bool { return strings.Contains(amy.get(page).body, "Paused") })
	amy.post(page+"/test").want(t, 422, "paused")
	in.answer(200)
	sent := c.row("SELECT COUNT(*) FROM webhook_deliveries")
	amy.git("kelp", "push", "-q", "origin", "side:quiet")
	c.eventually("the push to be handled", func() bool {
		return c.row(`SELECT NOT EXISTS (SELECT 1 FROM events WHERE id > (SELECT event_id FROM event_cursors WHERE consumer = 'webhooks'))
			AND NOT EXISTS (SELECT 1 FROM event_deliveries WHERE consumer = 'webhooks')`) == "1"
	})
	if got := c.row("SELECT COUNT(*) FROM webhook_deliveries"); got != sent {
		t.Errorf("%s deliveries, want %s", got, sent)
	}
	amy.post(page+"/remove").want(t, 200)
	amy.get(page).want(t, 404)
	if got := c.row("SELECT COUNT(*) FROM webhook_deliveries"); got != "0" {
		t.Errorf("%s deliveries are left", got)
	}

	// Admins can turn all of them off.
	root.post("/-/admin/features", "public_repos", "on").want(t, 200)
	amy.post("/"+r+"/settings/webhooks", "url", in.URL, "events", "push").want(t, 422, "turned off")
}

// Without a setting that allows it, nobody can reach into the network of a Cast.
func TestWebhookAddresses(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "public")
	for _, bad := range []string{"http://example.com/", "https://example.com:8443/"} {
		amy.post("/"+r+"/settings/webhooks", "url", bad, "events", "push").want(t, 422, "https://")
	}
	for _, host := range []string{"127.0.0.1", "localhost", "[::1]", "169.254.169.254", "10.0.0.1", "2130706433"} {
		id, _ := amy.hook(r, "https://"+host+"/", "push")
		page := "/" + r + "/settings/webhooks/" + id
		amy.post(page+"/test").want(t, 200)
		c.eventually(host+" to be refused", func() bool { return strings.Contains(amy.get(page).body, "Could not connect.") })
		amy.post(page+"/remove").want(t, 200)
	}
}
