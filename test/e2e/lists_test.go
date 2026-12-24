package e2e

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// row is one push request in a list, without the space between the tags.
func row(t *testing.T, p page, title string) string {
	t.Helper()
	for _, li := range strings.Split(p.body, "<li") {
		if strings.Contains(li, ">"+title+"</a>") {
			li, _, _ = strings.Cut(li, "</li>")
			return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString("<"+li, " ")), " ")
		}
	}
	t.Fatalf("no push request %q in the list", title)
	return ""
}

func TestPullList(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve, anon := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve"), c.browser()
	r := amy.project("kelp", "public")
	pulls := "/" + r + "/pulls"
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	amy.git("kelp", "push", "-q", "origin", "main:old")
	heads := map[string]string{}
	for i, x := range []struct{ title, target string }{{"Fix 100% of leaks", "main"}, {"Paint <waves>", "main"}, {"Patch the old one", "old"}} {
		b := fmt.Sprintf("topic%d", i)
		amy.git("kelp", "checkout", "-q", "-b", b, "main")
		heads[b] = amy.commit("kelp", b, "x\n", x.title)
		amy.git("kelp", "push", "-q", "origin", b)
		amy.post(pulls, "source", b, "target", x.target, "title", x.title).want(t, 200)
	}
	amy.git("kelp", "checkout", "-q", "-b", "pile", "main")
	amy.commit("kelp", "p1", "x\n", "Lower half")
	amy.commit("kelp", "p2", "x\n", "Upper half")
	amy.git("kelp", "push", "-q", "origin", "pile")
	amy.post(pulls, "source", "pile", "target", "main", "stack", "1").want(t, 200)

	is := func(p page, title, want string) {
		t.Helper()
		if got := row(t, p, title); !strings.Contains(got, want) {
			t.Errorf("%s: %q lacks %q", title, got, want)
		}
	}
	p := anon.get(pulls).want(t, 200, "Paint &lt;waves&gt;", "Merged and closed")
	is(p, "Fix 100% of leaks", "Waiting for review")
	is(p, "Lower half", "Stack 1 of 2")
	is(p, "Upper half", "Stack 2 of 2")
	is(p, "Patch the old one", "into old")
	if strings.Contains(row(t, p, "Lower half"), "into") {
		t.Error("the list names the default branch")
	}
	lacks(t, "a visitor", p, "Needs my review", ">Mine", "New push request")
	anon.get(pulls+"?show=mine").want(t, 200, "No push requests like that")

	// What outsiders and authors think is shown on the page, but not counted.
	eve.post(pulls+"/1/review", "verdict", "request-changes", "head", heads["topic0"], "body", "No").want(t, 200)
	is(amy.get(pulls), "Fix 100% of leaks", "Waiting for review 1")
	amy.post(pulls+"/1/request", "person", "bob").want(t, 200)
	is(amy.get(pulls), "Fix 100% of leaks", "Waiting for review")
	is(bob.get(pulls).want(t, 200, "Needs my review"), "Fix 100% of leaks", "Your review")
	p = bob.get(pulls+"?show=review").want(t, 200, "Fix 100% of leaks")
	lacks(t, "what waits for bob", p, "Upper half")
	amy.get(pulls+"?show=review").want(t, 200, "No push requests like that")
	bob.post(pulls+"/1/review", "verdict", "request-changes", "head", heads["topic0"]).want(t, 200)
	is(bob.get(pulls), "Fix 100% of leaks", "Changes requested")
	bob.post(pulls+"/1/review", "verdict", "approve", "head", heads["topic0"], "body", "Good now").want(t, 200)
	is(bob.get(pulls), "Fix 100% of leaks", "Approved 2")
	p = anon.get(pulls+"?show=approved").want(t, 200, "Fix 100% of leaks")
	lacks(t, "what is approved", p, "Upper half")

	// Rules decide how many it takes, and who can write still counts later.
	root.invite("cat")
	amy.post("/"+r+"/settings/collaborators", "username", "cat", "access", "write").want(t, 200)
	amy.post("/"+r+"/settings/review-rule", "branch", "main", "approvals", "2").want(t, 200)
	is(amy.get(pulls), "Fix 100% of leaks", "Waiting for review")
	amy.post("/"+r+"/settings/review-rule", "branch", "main", "approvals", "1").want(t, 200)
	is(amy.get(pulls), "Fix 100% of leaks", "Approved")
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)
	is(amy.get(pulls), "Fix 100% of leaks", "Waiting for review")
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	amy.git("kelp", "checkout", "-q", "topic0")
	head := amy.commit("kelp", "topic0", "y\n", "Again")
	amy.git("kelp", "push", "-q", "origin", "topic0")
	amy.headOf(r, 1, head)
	is(amy.get(pulls), "Fix 100% of leaks", "Waiting for review")

	// Titles, with nothing in them special.
	p = amy.get(pulls+"?q=100%25").want(t, 200, "Fix 100% of leaks", `value="100%"`)
	lacks(t, "what was found", p, "Upper half")
	amy.get(pulls+"?q=PAINT").want(t, 200, "Paint &lt;waves&gt;")
	amy.get(pulls+"?q=_").want(t, 200, "No push requests like that")
	amy.get(pulls+"?q=%22%3E%3Cb%3E").want(t, 200, "&#34;&gt;&lt;b&gt;")
	amy.get(pulls+"?q="+strings.Repeat("x", 201)).want(t, 422)
	p = amy.get(pulls+"?show=mine&q=half").want(t, 200, "Upper half", "Lower half", "state=closed")
	lacks(t, "both filters", p, "waves&gt;</a>")
	lacks(t, "someone else's", bob.get(pulls+"?show=mine").want(t, 200), "Upper half")

	amy.post(pulls+"/2/close").want(t, 200)
	is(amy.get(pulls+"?state=closed"), "Paint &lt;waves&gt;", "Closed")
	lacks(t, "closed ones", amy.get(pulls+"?state=closed&show=approved").want(t, 200, "Paint"), "Needs my review")

	// The same after the index was built again.
	bob.post(pulls+"/1/review", "verdict", "approve", "head", head).want(t, 200)
	before := row(t, amy.get(pulls), "Fix 100% of leaks")
	c.exec("DELETE FROM pull_verdicts")
	c.exec("UPDATE pulls SET comments = 0")
	c.exec("UPDATE repos SET pulls_index = 2") // as the last version left it
	amy.post(pulls+"/3/comment", "body", "Hm").want(t, 200)
	if after := row(t, amy.get(pulls), "Fix 100% of leaks"); after != before || !strings.Contains(after, "Approved") {
		t.Errorf("before %q, after %q", before, after)
	}
}

func TestPullListPages(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "public")
	pulls := "/" + r + "/pulls"
	amy.git("kelp", "checkout", "-q", "-b", "many")
	for i := range 50 {
		amy.commit("kelp", "f", fmt.Sprint(i), fmt.Sprintf("Step %d", i+1))
	}
	amy.git("kelp", "push", "-q", "origin", "many")
	amy.post(pulls, "source", "many", "target", "main", "stack", "1").want(t, 200)
	amy.git("kelp", "checkout", "-q", "-b", "last", "main")
	amy.commit("kelp", "g", "x\n", "Last")
	amy.git("kelp", "push", "-q", "origin", "last")
	amy.post(pulls, "source", "last", "target", "main", "title", "Last").want(t, 200)
	p := amy.get(pulls+"?show=mine").want(t, 200, "Last", "Stack 50 of 50", "before=2&amp;show=mine")
	lacks(t, "the first page", p, ">Step 1</a>")
	lacks(t, "the second page", amy.get(pulls+"?before=2").want(t, 200, ">Step 1</a>"), ">Last</a>", "before=")
}

var tickForm = regexp.MustCompile(`(?s)name="path" value="([^"]*)".*?name="mark" value="([0-9a-f]*)".*?role="checkbox" aria-label="Viewed" title="Viewed" aria-checked="(true|false)"`)

// ticks maps the files of a page to their marks, and those ticked off to true.
func ticks(p page) (marks map[string]string, on map[string]bool) {
	marks, on = map[string]string{}, map[string]bool{}
	for _, m := range tickForm.FindAllStringSubmatch(p.body, -1) {
		marks[m[1]], on[m[1]] = m[2], m[3] == "true"
	}
	return marks, on
}

func TestViewedFiles(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, anon := root.invite("amy").machine("amy"), root.invite("bob"), c.browser()
	r := amy.project("kelp", "public")
	amy.commit("kelp", "long.txt", numbered(1, 40), "Long")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.git("kelp", "checkout", "-q", "-b", "topic")
	amy.commit("kelp", "a.txt", "one\n", "A")
	amy.commit("kelp", "long.txt", strings.Replace(numbered(1, 40), "line 30\n", "thirty\n", 1), "B")
	amy.git("kelp", "push", "-q", "origin", "topic")
	pulls := "/" + r + "/pulls"
	amy.post(pulls, "source", "topic", "target", "main", "title", "Two files").want(t, 200)
	files := pulls + "/1/files"

	marks, _ := ticks(bob.get(files).want(t, 200, "of 2 viewed"))
	if len(marks) != 2 {
		t.Fatalf("ticks: %v", marks)
	}
	for path, mark := range marks {
		p := bob.post(pulls+"/1/viewed", "path", path, "mark", mark, "on", "1", "back", "/files?rev=1").want(t, 200, "is-folded")
		if p.path != files {
			t.Errorf("a tick leads to %s", p.path)
		}
	}
	if _, on := ticks(bob.get(files)); !on["a.txt"] || !on["long.txt"] {
		t.Errorf("ticked off: %v", on)
	}
	if _, on := ticks(amy.get(files)); on["a.txt"] || on["long.txt"] {
		t.Error("ticks show for others")
	}
	lacks(t, "a visitor", anon.get(files).want(t, 200, "2 files changed"), "viewed", `role="checkbox"`)
	if p := anon.post(pulls+"/1/viewed", "path", "a.txt", "mark", marks["a.txt"], "on", "1"); !strings.Contains(p.path, "login") {
		t.Errorf("a visitor ticks and gets %s", p.path)
	}

	// Lines that move keep the tick. Others lose it, and only that file.
	amy.git("kelp", "checkout", "-q", "main")
	amy.commit("kelp", "long.txt", "new top\n"+numbered(1, 40), "Move")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.git("kelp", "checkout", "-q", "topic")
	amy.git("kelp", "rebase", "-q", "main")
	head := amy.commit("kelp", "a.txt", "two\n", "Change a")
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	bob.headOf(r, 1, head)
	if _, on := ticks(bob.get(files)); on["a.txt"] || !on["long.txt"] {
		t.Errorf("after a push: %v", on)
	}
	lacks(t, "a comparison", bob.get(files+"?rev=2&from=1").want(t, 200), `role="checkbox"`)

	bob.post(pulls+"/1/viewed", "path", "long.txt", "mark", marks["long.txt"], "on", "").want(t, 200)
	if _, on := ticks(bob.get(files)); on["long.txt"] {
		t.Error("the tick stays")
	}
	for _, bad := range [][2]string{{"", marks["a.txt"]}, {"a.txt", ""}, {"a.txt", "zz"}, {strings.Repeat("a", 5000), marks["a.txt"]}} {
		bob.post(pulls+"/1/viewed", "path", bad[0], "mark", bad[1], "on", "1").want(t, 422)
	}
	bob.post(pulls+"/9/viewed", "path", "a.txt", "mark", marks["a.txt"], "on", "1").want(t, 404)
	if p := bob.post(pulls+"/1/viewed", "path", "a.txt", "mark", marks["a.txt"], "on", "1", "back", "//evil.example"); p.path != pulls+"/1" {
		t.Errorf("leads to %s", p.path)
	}
	amy.post("/"+r+"/settings/visibility", "visibility", "private")
	bob.post(pulls+"/1/viewed", "path", "a.txt", "mark", marks["a.txt"], "on", "1").want(t, 404)
}
