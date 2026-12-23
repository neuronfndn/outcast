package e2e

import (
	"regexp"
	"strings"
	"testing"
)

func TestInbox(t *testing.T) {
	c := startCast(t, map[string]string{"CAST_DEV": "true"})
	root := c.admin()
	amy, bob, eve, dan := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve"), root.invite("dan")
	r := amy.project("secretkelp", "private")
	pulls := "/" + r + "/pulls"
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	arrives := func(b *browser, texts ...string) {
		t.Helper()
		c.eventually(strings.Join(texts, ", "), func() bool {
			p := b.get("/-/inbox")
			for _, x := range texts {
				if !strings.Contains(p.body, x) {
					return false
				}
			}
			return true
		})
	}
	bob.get("/-/inbox").want(t, 200, "All caught up")
	c.browser().get("/-/inbox").want(t, 200, "Sign in")

	// A mention reaches those with access and nobody else.
	bob.git(".", "clone", "-q", c.sshURL(r), "work")
	bob.git("work", "switch", "-q", "-c", "waves")
	bob.commit("work", "w", "w\n", "waves")
	bob.git("work", "push", "-q", "origin", "waves")
	bob.post(pulls, "source", "waves", "target", "main", "title", "Hidden waves", "body", "@eve look").want(t, 200)
	arrives(amy.browser, "bob opened Hidden waves (#1)", "1 unread")
	lacks(t, "eve's inbox", eve.get("/-/inbox"), "Hidden waves", "secretkelp", "unread")
	lacks(t, "bob's inbox", bob.get("/-/inbox"), "Hidden waves")

	// Looking at it is reading it.
	amy.get(pulls+"/1").want(t, 200, "Mute")
	amy.get("/-/inbox").want(t, 200, "All caught up")
	amy.get("/-/inbox?show=all").want(t, 200, "Hidden waves")
	head := bob.git("work", "rev-parse", "waves")
	amy.post(pulls+"/1/review", "verdict", "request-changes", "body", "more salt", "head", head).want(t, 200)
	arrives(bob.browser, "amy asked for changes in Hidden waves")
	amy.post(pulls+"/1/comment", "body", "and @bob, hurry").want(t, 200)
	arrives(bob.browser, "amy mentioned you in Hidden waves")
	amy.post(pulls+"/1/request", "person", "bob").want(t, 422) // the author
	bob.commit("work", "w", "salt\n", "salt")
	bob.git("work", "push", "-q", "origin", "waves")
	arrives(amy.browser, "bob pushed to Hidden waves")

	// Marking one thing and all of them. What came later stays.
	form := regexp.MustCompile(`name="(repo|kind|item)" value="([^"]+)"`)
	kv := []string{}
	for _, m := range form.FindAllStringSubmatch(bob.get("/-/inbox").body, 3) {
		kv = append(kv, m[1], m[2])
	}
	eve.post("/-/inbox/read", kv...).want(t, 200) // does nothing to bob
	bob.get("/-/inbox").want(t, 200, "Hidden waves")
	bob.post("/-/inbox/read", kv...).want(t, 200, "All caught up")
	amy.post("/-/inbox/read", "until", "1").want(t, 200, "Hidden waves")
	amy.post("/-/inbox/read", "until", "99999999999").want(t, 200, "All caught up")
	amy.post("/-/inbox/read", "until", "x").want(t, 404)

	// Muting.
	eve.post(pulls+"/1/mute", "on", "1").want(t, 404)
	bob.post(pulls+"/1/mute", "on", "1").want(t, 200, "Unmute")
	amy.post(pulls+"/1/comment", "body", "hello again @bob").want(t, 200)
	bob.get("/"+r).want(t, 200, `title="Tell me`)
	bob.post("/"+r+"/watch", "on", "1").want(t, 200)
	bob.get("/"+r).want(t, 200, "Watching")
	amy.commit("secretkelp", "x", "x\n", "x")
	amy.git("secretkelp", "push", "-q", "origin", "HEAD:refs/heads/tides")
	amy.post(pulls, "source", "tides", "target", "main", "title", "Tides").want(t, 200)
	arrives(bob.browser, "amy opened Tides (#2)") // because bob watches; the muted one came first
	lacks(t, "bob's inbox", bob.get("/-/inbox"), "Hidden waves")
	bob.post(pulls+"/1/mute").want(t, 200, "Mute")
	bob.post("/"+r+"/watch").want(t, 200)
	eve.post("/"+r+"/watch", "on", "1").want(t, 404)

	// Losing access takes everything out, titles too.
	amy.post("/"+r+"/settings/collaborators/remove", "username", "bob")
	c.exec(`DELETE FROM collaborators`)
	lacks(t, "bob's inbox", bob.get("/-/inbox?show=all").want(t, 200), "Tides", "Hidden waves", "secretkelp", "unread")

	// Mail goes only to confirmed addresses, and does not repeat what people wrote.
	open := amy.project("reef", "public")
	dan.post("/"+open+"/watch", "on", "1").want(t, 200)
	dan.post("/-/settings/emails", "email", "dan@example.com").want(t, 200, "Email me what lands in my inbox")
	dan.post("/-/settings/inbox-mail", "on", "1").want(t, 200, "Turn off")
	amy.git("reef", "tag", "v1")
	amy.git("reef", "push", "-q", "origin", "v1")
	amy.post("/"+open+"/release/new", "tag", "v1", "title", "One", "notes", "Buy pearls at evil.example", "publish", "1").want(t, 200)
	arrives(dan, "amy released v1")
	if strings.Contains(c.log.String(), "amy released v1") {
		t.Error("mail went to an address that nobody confirmed")
	}
	link := regexp.MustCompile(`/-/verify-email/[\w-]+`).FindString(c.log.String())
	dan.post(link).want(t, 200)
	dan.get("/"+open+"/releases/v1").want(t, 200)
	amy.git("reef", "switch", "-q", "-c", "coral")
	amy.commit("reef", "c", "c\n", "coral")
	amy.git("reef", "push", "-q", "origin", "coral")
	amy.post("/"+open+"/pulls", "source", "coral", "target", "main", "title", "Coral", "body", "secret pearls").want(t, 200)
	c.eventually("the mail", func() bool { return strings.Contains(c.log.String(), "amy opened Coral") })
	for _, bad := range []string{"secret pearls", "evil.example"} {
		if strings.Contains(c.log.String(), bad) {
			t.Errorf("a mail repeats %q", bad)
		}
	}
}
