package e2e

import (
	"fmt"
	"html"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

func numbered(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

// project makes a repo with a first commit on main and a clone that has the
// commit-msg hook this Cast offers.
func (u *gitUser) project(name, visibility string) string {
	u.t.Helper()
	r := u.newRepo(name, visibility)
	u.git("", "init", "-q", "-b", "main", name)
	u.git(name, "remote", "add", "origin", u.sshURL(r))
	u.commit(name, "base.txt", numbered(1, 30), "Start")
	u.git(name, "push", "-q", "origin", "main")
	hook := u.get("/-/static/commit-msg").want(u.t, 200, "#!/bin/sh")
	if err := os.WriteFile(filepath.Join(u.home, name, ".git/hooks/commit-msg"), []byte(hook.body), 0o755); err != nil {
		u.t.Fatal(err)
	}
	return r
}

// row reads one value from the database.
func (c *cast) row(query string, args ...any) (s string) {
	c.t.Helper()
	d := openDB(c.t, c)
	defer d.Close()
	d.QueryRow(query, args...).Scan(&s)
	return s
}

func (c *cast) pull(repo string, n int, col string) string {
	return c.row("SELECT p."+col+" FROM pulls p JOIN repos r ON r.id = p.repo_id WHERE r.name = ? AND p.number = ?", repo[strings.Index(repo, "/")+1:], n)
}

// headOf waits until a pull request shows a commit, and returns its page.
func (b *browser) headOf(repo string, n int, oid string) page {
	b.t.Helper()
	var p page
	b.eventually(fmt.Sprintf("#%d to be at %s", n, oid), func() bool {
		p = b.get(fmt.Sprintf("/%s/pulls/%d", repo, n))
		return strings.Contains(p.body, `name="head" value="`+oid+`"`) || strings.Contains(b.pull(repo, n, "data"), `"Head":"`+oid+`"`) && strings.Contains(p.body, oid[:10])
	})
	return p
}

var headRE = regexp.MustCompile(`name="head" value="([0-9a-f]{40})"`)

func (b *browser) merge(repo string, n int, method string) page {
	b.t.Helper()
	var p page
	b.eventually("the page to be ready to merge", func() bool {
		p = b.get(fmt.Sprintf("/%s/pulls/%d", repo, n)).want(b.t, 200)
		return !strings.Contains(p.body, "still being processed")
	})
	m := headRE.FindStringSubmatch(p.body)
	if m == nil {
		// The author sees no review form, and conflicts hide the merge form.
		d := regexp.MustCompile(`"Head":"([0-9a-f]{40})"`).FindAllStringSubmatch(b.pull(repo, n, "data"), -1)
		m = d[len(d)-1]
	}
	return b.post(fmt.Sprintf("/%s/pulls/%d/merge", repo, n), "method", method, "head", m[1])
}

func (u *gitUser) changeID(dir, rev string) string {
	u.t.Helper()
	id := u.git(dir, "log", "-1", "--format=%(trailers:key=Change-Id,valueonly)", rev)
	if id == "" {
		u.t.Fatalf("no change ID in %s", rev)
	}
	return id
}

// The flow from the first change to the merged stack.
func TestStackedReview(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	r := amy.project("kelp", "private")
	pulls := "/" + r + "/pulls"
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200)

	amy.git("kelp", "switch", "-q", "-c", "topic")
	amy.commit("kelp", "one.txt", numbered(1, 10), "Add one\n\nWhy *one*.")
	amy.commit("kelp", "two.txt", "two\n", "Add two")
	amy.commit("kelp", "three.txt", "three\n", "Add three")
	ids := []string{amy.changeID("kelp", "HEAD~2"), amy.changeID("kelp", "HEAD~1"), amy.changeID("kelp", "HEAD")}
	amy.git("kelp", "push", "-q", "origin", "topic")

	amy.get(pulls+"/new?source=topic&target=main").want(t, 200, "3 commits", "Open a stack of 3 push requests")
	amy.post(pulls, "source", "topic", "target", "main", "stack", "1").want(t, 200, "#1 Add one", "<em>one</em>", "#2 Add two", "#3 Add three", "No conflicts with main")
	amy.post(pulls, "source", "topic", "target", "main", "stack", "1").want(t, 422, "already open")

	// Bob reads and comments on a line of the bottom change.
	bob.get(pulls+"/1/files").want(t, 200, "+line 5", "Comment on lines")
	bob.post(pulls+"/1/comment", "rev", "1", "side", "new", "new_path", "one.txt", "start", "8", "body", "Is **this** right?").want(t, 200, "one.txt, line 8", "<strong>this</strong>")
	bob.post(pulls+"/1/comment", "rev", "1", "side", "new", "new_path", "one.txt", "start", "3", "end", "4", "body", "And these?").want(t, 200)
	bob.post(pulls+"/1/comment", "rev", "1", "side", "new", "new_path", "one.txt", "start", "11", "body", "x").want(t, 422, "lines that the diff shows")

	// Amy rewrites the bottom change: line 3 changes, two lines go in on top.
	one := "new top\nnew second\n" + strings.Replace(numbered(1, 10), "line 3\n", "line three\n", 1)
	amy.write("kelp", "one.txt", one)
	amy.git("kelp", "add", "-A")
	amy.git("kelp", "commit", "-q", "--fixup", "HEAD~2")
	amy.git("kelp", "-c", "sequence.editor=true", "rebase", "-q", "-i", "--autosquash", "main")
	for i, id := range ids {
		if got := amy.changeID("kelp", fmt.Sprintf("HEAD~%d", 2-i)); got != id {
			t.Fatalf("the hook changed ID %d: %s, was %s", i, got, id)
		}
	}
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	bottom := amy.git("kelp", "rev-parse", "HEAD~2")
	p := bob.headOf(r, 1, bottom)
	p.want(t, 200, "one.txt, line 10", "one.txt, lines 3 to 4", "Outdated", "What changed since revision 1")
	diff := bob.get(pulls+"/1/files?rev=2&from=1").want(t, 200, "+new top", "-line 3", "+line three")
	if strings.Contains(diff.body, "+line 5") {
		t.Error("the interdiff repeats unchanged lines")
	}
	bob.get(pulls+"/1/files").want(t, 200, `data-line="10"`, "1 comment not on a line shown here")
	bob.get(pulls+"/1/files?rev=1").want(t, 200, `data-line="8"`, `data-line="4"`)
	// The changes above moved with it, but nothing in them changed.
	bob.get(pulls+"/3/files?rev=2&from=1").want(t, 200, "No changes.")

	// Reviews.
	bob.post(pulls+"/1/review", "verdict", "approve", "head", "0000", "body", "").want(t, 422, "newer revision")
	bob.post(pulls+"/1/review", "verdict", "approve", "head", bottom, "body", "Nice").want(t, 200, "approved")
	amy.post(pulls+"/1/review", "verdict", "approve", "head", bottom).want(t, 422, "your own")
	bob.post(pulls+"/1/merge", "method", "squash", "head", bottom).want(t, 403)

	// Merge the bottom one while main has moved, then the rest.
	amy.git("kelp", "switch", "-q", "main")
	amy.commit("kelp", "other.txt", "other\n", "Unrelated")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.merge(r, 1, "rebase").want(t, 200, "Merged</strong>")
	amy.git("kelp", "fetch", "-q")
	if got := amy.git("kelp", "log", "--format=%s", "origin/main"); got != "Add one\nUnrelated\nStart" {
		t.Errorf("main is\n%s", got)
	}
	if got := amy.git("kelp", "log", "--format=%s %an %cn", "origin/main..origin/topic"); got != "Add three amy amy\nAdd two amy amy" {
		t.Errorf("the rest is\n%s", got)
	}
	if amy.changeID("kelp", "origin/topic") != ids[2] {
		t.Error("restacking lost the change ID")
	}
	amy.get(pulls+"/2").want(t, 200, "moved with what is below it", "No longer in the stack (1)")
	bob.get(pulls+"/2/files?rev=3&from=2").want(t, 200, "No changes.")
	amy.merge(r, 3, "squash").want(t, 200, "Merged</strong>")
	amy.git("kelp", "pull", "-q", "origin", "main")
	if got := amy.git("kelp", "ls-files"); got != "base.txt\none.txt\nother.txt\nthree.txt\ntwo.txt" {
		t.Errorf("files are\n%s", got)
	}
	amy.get(pulls).want(t, 200, "No open push requests")
	amy.get(pulls+"?state=closed").want(t, 200, "#1", "#2", "#3")
	// Pushing merged changes again is refused by name.
	amy.git("kelp", "push", "-q", "-f", "origin", "topic:again")
	amy.get(pulls+"/new?source=again&target=main").want(t, 200)
	amy.git("kelp", "fsck", "--strict")
	if out, err := exec.Command("git", "-C", c.repoDir(repoID(t, c, "kelp")), "fsck", "--strict").CombinedOutput(); err != nil {
		t.Errorf("fsck: %s", out)
	}
}

// stack pushes one commit per name to a branch and opens it. Each commit adds
// a file with its name.
func (u *gitUser) stack(repo, branch string, names ...string) {
	u.t.Helper()
	dir := repo[strings.Index(repo, "/")+1:]
	u.git(dir, "switch", "-q", "-c", branch, "main")
	for _, n := range names {
		u.commit(dir, n, n+"\n", n)
	}
	u.git(dir, "push", "-q", "origin", branch)
	u.post("/"+repo+"/pulls", "source", branch, "target", "main", "stack", "1").want(u.t, 200, "<h3>Stack</h3>")
}

func (u *gitUser) order(repo string, n int) string {
	u.t.Helper()
	p := u.get(fmt.Sprintf("/%s/pulls/%d", repo, n)).want(u.t, 200)
	_, list, _ := strings.Cut(p.body, " data-stack>")
	list, _, _ = strings.Cut(list, "</ul>")
	var out []string
	for _, m := range regexp.MustCompile(`#(\d+)`).FindAllStringSubmatch(list, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

func TestStackMatching(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	pulls := "/" + r + "/pulls"
	amy.stack(r, "topic", "a", "b", "c") // #1 #2 #3
	for i, n := range []string{"a", "b", "c"} {
		amy.post(fmt.Sprintf("%s/%d/comment", pulls, i+1), "rev", "1", "side", "new", "new_path", n, "start", "1", "body", "about "+n).want(t, 200)
	}
	a, b, cc := amy.git("kelp", "rev-parse", "HEAD~2"), amy.git("kelp", "rev-parse", "HEAD~1"), amy.git("kelp", "rev-parse", "HEAD")
	push := func(picks ...string) {
		t.Helper()
		amy.git("kelp", "reset", "-q", "--hard", "main")
		for _, p := range picks {
			if len(p) == 40 {
				amy.git("kelp", "cherry-pick", p)
			} else {
				amy.commit("kelp", p, p+"\n", p)
			}
		}
		amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	}
	wantOrder := func(n int, want string) {
		t.Helper()
		amy.eventually("order "+want, func() bool { return amy.order(r, n) == want })
		for i, f := range []string{"a", "b", "c"} {
			amy.get(fmt.Sprintf("%s/%d", pulls, i+1)).want(t, 200, "about "+f)
		}
	}
	wantProblem := func(want ...string) {
		t.Helper()
		amy.eventually("a problem", func() bool {
			p := html.UnescapeString(amy.get(pulls + "/3").body)
			for _, w := range want {
				if !strings.Contains(p, w) {
					return false
				}
			}
			return true
		})
	}
	// Lists show the top first.
	wantOrder(1, "3 2 1")
	push(cc, a, b)
	wantOrder(1, "2 1 3")
	push(cc, "x", a, b)
	wantOrder(1, "2 1 4 3")
	d := amy.git("kelp", "rev-parse", "HEAD~2")
	push(cc, d, b)
	wantOrder(3, "2 4 3")
	amy.get(pulls+"/1").want(t, 200, "Closed</strong>", "no longer in the stack", "about a")
	amy.post(pulls+"/1/reopen").want(t, 422, "dropped from its stack")
	push(a, b, cc)
	wantOrder(1, "3 2 1")
	amy.get(pulls+"/1").want(t, 200, "Open</strong>", "back in the stack")

	// Two commits with one ID: refused, naming both, and nothing changes.
	id := amy.changeID("kelp", b)
	push(a, b)
	first := amy.git("kelp", "rev-parse", "HEAD")
	amy.commit("kelp", "dup", "dup\n", "dup\n\nChange-Id: "+id)
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	wantProblem("have the same change ID", first[:10], amy.git("kelp", "rev-parse", "HEAD")[:10])
	amy.post(pulls+"/2/merge", "method", "rebase", "head", first).want(t, 422)
	// No ID, and a squash that kept two.
	push(a, b)
	amy.git("kelp", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "bare")
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	wantProblem("“bare” has no change ID")
	push(a)
	amy.git("kelp", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "both\n\nChange-Id: I1\n\nother\n\nChange-Id: I2")
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	wantProblem("several change IDs")
	// A merge inside.
	push(a)
	amy.git("kelp", "merge", "-q", "--no-ff", "-m", "m", b)
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	wantProblem("a straight line of commits")
	// The branch goes away and comes back.
	amy.git("kelp", "push", "-q", "origin", ":topic")
	wantProblem("topic was deleted")
	push(a, b, cc)
	amy.eventually("the problem to clear", func() bool { return !strings.Contains(amy.get(pulls+"/3").body, "topic was deleted") })
	wantOrder(1, "3 2 1")

	// An ID can only be in one open stack.
	amy.git("kelp", "push", "-q", "origin", "topic:copy")
	amy.post(pulls, "source", "copy", "target", "main", "stack", "1").want(t, 422, "already belongs to #1")
	// Closing one closes all; reopening brings all back.
	amy.post(pulls+"/2/close").want(t, 200, "Closed</strong>")
	amy.get(pulls).want(t, 200, "No open push requests")
	amy.post(pulls+"/3/reopen").want(t, 200, "Open</strong>")
	wantOrder(2, "3 2 1")
	// A merged ID cannot be submitted again.
	amy.merge(r, 1, "squash").want(t, 200)
	amy.git("kelp", "push", "-q", "origin", a+":refs/heads/old")
	amy.git("kelp", "switch", "-q", "-c", "old", "main")
	amy.git("kelp", "commit", "-q", "--allow-empty", "-m", "different\n\nChange-Id: "+amy.changeID("kelp", a))
	amy.git("kelp", "push", "-q", "-f", "origin", "old")
	amy.post(pulls, "source", "old", "target", "main", "stack", "1").want(t, 422, "already merged as #1")
}

func TestJujutsuHeaders(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	os.Remove(filepath.Join(amy.home, "kelp/.git/hooks/commit-msg"))
	// Write commits the way jj does, with a header Git itself never adds.
	add := func(parent, file, id string) string {
		t.Helper()
		amy.git("kelp", "read-tree", parent)
		amy.write("kelp", file, file+"\n")
		amy.git("kelp", "update-index", "--add", file)
		tree := amy.git("kelp", "write-tree")
		raw := fmt.Sprintf("tree %s\nparent %s\nauthor Amy <amy@example.com> 1700000000 +0100\ncommitter Amy <amy@example.com> 1700000000 +0100\nchange-id %s\n\n%s\n", tree, parent, id, file)
		cmd := amy.cmd(t.Context(), "kelp", "hash-object", "-t", "commit", "-w", "--stdin")
		cmd.Stdin = strings.NewReader(raw)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	x := add(amy.git("kelp", "rev-parse", "main"), "x", "kkmpptxzrspxrzommnulwmwkkqwworpl")
	y := add(x, "y", "qpvuntsmwlqtpsluzzsnyyzlmlwvmlnu")
	amy.git("kelp", "push", "-q", "origin", y+":refs/heads/jj")
	amy.git("kelp", "reset", "-q", "--hard", "main")
	amy.git("kelp", "clean", "-qfd")
	amy.commit("kelp", "z", "z\n", "z")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.post("/"+r+"/pulls", "source", "jj", "target", "main", "stack", "1").want(t, 200, "#1 x", "#2 y")
	amy.merge(r, 1, "squash").want(t, 200, "Merged")
	amy.git("kelp", "fetch", "-q")
	for ref, id := range map[string]string{"origin/main": "change-id kkmpptxzrspxrzommnulwmwkkqwworpl", "origin/jj": "change-id qpvuntsmwlqtpsluzzsnyyzlmlwvmlnu"} {
		if raw := amy.git("kelp", "cat-file", "commit", ref); !strings.Contains(raw, id+"\n") || !strings.Contains(raw, "author Amy <amy@example.com> 1700000000 +0100") {
			t.Errorf("%s lost its headers:\n%s", ref, raw)
		}
	}
}

func TestOrdinaryPull(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	os.Remove(filepath.Join(amy.home, "kelp/.git/hooks/commit-msg"))
	pulls := "/" + r + "/pulls"
	open := func(branch, title string) {
		t.Helper()
		amy.git("kelp", "push", "-q", "origin", branch)
		amy.post(pulls, "source", branch, "target", "main", "title", title, "body", "**b** <script>x</script>").want(t, 200, title, "<strong>b</strong>")
	}
	branch := func(name string, files ...string) {
		t.Helper()
		amy.git("kelp", "switch", "-q", "-c", name, "main")
		for _, f := range files {
			amy.commit("kelp", f, f+"\n", "Add "+f)
		}
	}
	branch("m", "m1", "m2")
	amy.git("kelp", "push", "-q", "origin", "m")
	amy.get(pulls+"/new?source=m&target=main").want(t, 200, "has no change ID", "Open push request")
	open("m", "By merge") // #1
	branch("s", "s1", "s2")
	open("s", "By squash") // #2
	branch("r", "r1", "r2")
	open("r", "By rebase") // #3
	amy.merge(r, 1, "merge").want(t, 200, "Merged")
	amy.merge(r, 2, "squash").want(t, 200, "Merged")
	amy.merge(r, 3, "rebase").want(t, 200, "Merged")
	amy.git("kelp", "switch", "-q", "main")
	amy.git("kelp", "pull", "-q", "origin", "main")
	want := "Add r2\nAdd r1\nBy squash (#2)\nMerge push request #1 from m\nStart"
	if got := amy.git("kelp", "log", "--first-parent", "--format=%s"); got != want {
		t.Errorf("main is\n%s", got)
	}

	// Each push is a revision, even when two arrive at once.
	branch("p", "p1")
	open("p", "Pushed") // #4
	for _, f := range []string{"p2", "p3"} {
		amy.commit("kelp", f, f+"\n", f)
		amy.git("kelp", "push", "-q", "origin", "p")
	}
	amy.headOf(r, 4, amy.git("kelp", "rev-parse", "HEAD")).want(t, 200, "revision 3")
	amy.get(pulls+"/4/files?rev=2").want(t, 200, "p2")
	amy.get(pulls+"/4/files?rev=4").want(t, 404)
	amy.get(pulls+"/4/files?rev=x").want(t, 404)
	amy.get(pulls+"/4/files?rev=1&from=2").want(t, 422)

	// Conflicts are shown and block the merge.
	branch("x")
	amy.commit("kelp", "base.txt", "mine\n", "Mine")
	open("x", "Conflict") // #5
	amy.git("kelp", "switch", "-q", "main")
	amy.commit("kelp", "base.txt", "theirs\n", "Theirs")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.get(pulls+"/5").want(t, 200, "conflicts with main", "base.txt")
	for _, m := range []string{"merge", "squash", "rebase"} {
		amy.merge(r, 5, m).want(t, 422, "conflicts with main in base.txt")
	}
	amy.post(pulls+"/5/merge", "method", "octopus", "head", "x").want(t, 422)

	// Close, push, reopen: it catches up.
	amy.post(pulls+"/5/close").want(t, 200, "Closed")
	amy.git("kelp", "switch", "-q", "x")
	head := amy.commit("kelp", "later", "later\n", "Later")
	amy.git("kelp", "push", "-q", "origin", "x")
	amy.post(pulls+"/5/reopen").want(t, 200, "Open", head[:10])
	// Edit, including the target branch.
	amy.git("kelp", "push", "-q", "origin", "p:refs/heads/next")
	amy.post(pulls+"/5/edit", "title", "New\ntitle", "body", "", "target", "next").want(t, 200, "New title", "into <code>next</code>")
	amy.post(pulls+"/5/edit", "title", " ", "body", "").want(t, 422)
	amy.post(pulls+"/5/edit", "title", "x", "target", "nope").want(t, 422)

	// Comments: reply, edit, delete.
	amy.post(pulls+"/5/comment", "body", "first").want(t, 200, "first")
	id := regexp.MustCompile(`id="c-([0-9a-f]{40})"`).FindStringSubmatch(amy.get(pulls + "/5").body)[1]
	amy.post(pulls+"/5/comment", "body", "answer", "reply_to", id).want(t, 200, "answer")
	amy.post(pulls+"/5/comment-edit", "body", "reworded", "comment", id).want(t, 200, "reworded", "(edited)")
	if p := amy.post(pulls+"/5/comment-delete", "comment", id).want(t, 200, "This comment was deleted", "answer"); strings.Contains(p.body, "reworded") {
		t.Error("the deleted text is still shown")
	}
	amy.post(pulls+"/5/comment", "body", "x", "reply_to", strings.Repeat("0", 40)).want(t, 404)
	amy.post(pulls+"/5/comment", "body", "  ").want(t, 422)
	amy.post(pulls+"/5/comment", "body", strings.Repeat("x", 65<<10)).want(t, 422)
}

func TestRestackConflict(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	pulls := "/" + r + "/pulls"
	amy.git("kelp", "switch", "-q", "-c", "topic")
	amy.commit("kelp", "a", "a\n", "a")
	amy.commit("kelp", "base.txt", "mine\n", "b")
	amy.commit("kelp", "c", "c\n", "c")
	amy.git("kelp", "push", "-q", "origin", "topic")
	old := amy.git("kelp", "rev-parse", "HEAD")
	amy.post(pulls, "source", "topic", "target", "main", "stack", "1").want(t, 200)
	amy.git("kelp", "switch", "-q", "main")
	amy.commit("kelp", "base.txt", "theirs\n", "Theirs")
	amy.git("kelp", "push", "-q", "origin", "main")
	// Up to #2 is all or nothing.
	amy.merge(r, 2, "rebase").want(t, 422, "#2 “b” conflicts with main in base.txt")
	amy.merge(r, 1, "rebase").want(t, 200, "Merged")
	amy.get(pulls+"/2").want(t, 200, "could not be moved onto main: #2 “b” conflicts in base.txt", "Open</strong>")
	amy.git("kelp", "fetch", "-q")
	if got := amy.git("kelp", "rev-parse", "origin/topic"); got != old {
		t.Error("the branch moved in spite of the conflict")
	}
	// Amy solves it and the stack goes on.
	amy.git("kelp", "switch", "-q", "topic")
	amy.try("kelp", "rebase", "origin/main")
	amy.write("kelp", "base.txt", "both\n")
	amy.git("kelp", "add", "-A")
	amy.git("kelp", "-c", "core.editor=true", "rebase", "--continue")
	amy.git("kelp", "push", "-q", "-f", "origin", "topic")
	p := amy.headOf(r, 3, amy.git("kelp", "rev-parse", "HEAD"))
	if strings.Contains(p.body, "could not be moved") {
		t.Error("the problem is still shown")
	}
	amy.merge(r, 3, "merge").want(t, 200, "Merged")
	amy.git("kelp", "fetch", "-q")
	if got := amy.git("kelp", "show", "origin/main:base.txt"); got != "both" {
		t.Errorf("base.txt is %q", got)
	}
}

func TestPullPermissions(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, eve := root.invite("amy").machine("amy"), root.invite("eve").machine("eve")
	r := amy.project("kelp", "private")
	amy.stack(r, "topic", "a", "b")
	oid := amy.git("kelp", "rev-parse", "HEAD")
	missing := "/amy/nothing"
	anon := c.browser()
	for _, who := range []*browser{eve.browser, root, anon} {
		for _, path := range []string{"/pulls", "/pulls?state=closed", "/pulls/new", "/pulls/new?source=topic&target=main", "/pulls/1", "/pulls/9", "/pulls/x", "/pulls/1/files", "/pulls/1/files?rev=1"} {
			a, b := who.get("/"+r+path), who.get(missing+path)
			if a.status != 404 || a.body != b.body {
				t.Errorf("GET %s tells that the repo exists: %d", path, a.status)
			}
		}
		for _, act := range []string{"", "/1/comment", "/1/comment-edit", "/1/comment-delete", "/1/comment-report", "/1/review", "/1/edit", "/1/close", "/1/reopen", "/1/merge", "/1/nonsense"} {
			kv := []string{"body", "x", "title", "x", "method", "squash", "head", oid, "source", "topic", "target", "main", "stack", "1"}
			a, b := who.post("/"+r+"/pulls"+act, kv...), who.post(missing+"/pulls"+act, kv...)
			if a.status != 404 || a.body != b.body {
				t.Errorf("POST %s tells that the repo exists: %d", act, a.status)
			}
		}
	}
	// A public repo: everyone reads, people with accounts comment, no more.
	amy.post("/"+r+"/settings/visibility", "visibility", "public").want(t, 200)
	pulls := "/" + r + "/pulls"
	anon.get(pulls+"/1/files").want(t, 200, "Sign in")
	if p := anon.post(pulls+"/1/comment", "body", "anonymous"); p.path != "/-/login" {
		t.Errorf("an anonymous comment led to %s", p.path)
	}
	eve.post(pulls+"/1/comment", "body", "hello").want(t, 200, "hello")
	id := regexp.MustCompile(`id="c-([0-9a-f]{40})"`).FindStringSubmatch(eve.get(pulls + "/1").body)[1]
	eve.get(pulls+"/new").want(t, 200, "Fork it")
	eve.post(pulls, "source", "topic", "target", "main", "title", "x").want(t, 403)
	eve.post(pulls+"/1/edit", "title", "x").want(t, 403)
	eve.post(pulls+"/1/close").want(t, 403)
	eve.post(pulls+"/1/merge", "method", "squash", "head", oid).want(t, 403)
	eve.get(pulls+"/1").want(t, 200, `popovertarget="edit-`+id, `popovertarget="delete-`+id)
	if p := amy.get(pulls+"/1").want(t, 200, `popovertarget="delete-`+id); strings.Contains(p.body, `"edit-`+id) {
		t.Error("an owner is offered to edit someone else's words")
	}
	amy.post(pulls+"/1/comment-edit", "comment", id, "body", "forged").want(t, 403)
	amy.post(pulls+"/1/comment-delete", "comment", id).want(t, 200, "This comment was deleted")
	// Another site cannot act for Amy.
	req, _ := http.NewRequest("POST", c.url+pulls+"/1/close", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := amy.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 422 || amy.pull(r, 1, "state") != "open" {
		t.Errorf("a request from another site: status %d", res.StatusCode)
	}
}

func TestHostilePulls(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	pulls := "/" + r + "/pulls"
	for _, name := range []string{"--upload-pack=touch /tmp/x", "-h", "../../etc/passwd", "refs/heads/main", "main~1", "main^{commit}", "$(id)", "HEAD", "refs/outcast/cobs/pull/x", "a\x00b", ""} {
		amy.post(pulls, "source", name, "target", "main", "title", "x").want(t, 422)
		amy.post(pulls, "source", "main", "target", name, "title", "x").want(t, 422)
		amy.post(pulls, "source", name, "target", "main", "stack", "1").want(t, 422)
	}
	// Names and contents that try to break the page or the diff parser.
	amy.git("kelp", "switch", "-q", "-c", "evil")
	files := map[string]string{
		"<img src=x onerror=alert(1)>.txt": "</pre><script>alert(1)</script>\n",
		"quote\"'&.txt":                    "x\rdiff --git a/f b/f\r\n@@ -1 +1 @@\u2028diff --git a/g b/g\n",
		"-rf":                              "--- a/x\n+++ b/x\n",
		"new\nline":                        "x\n",
		"back\\slash\ttab":                 "x\n",
		"invalid\xff":                      "\xff\xfe\n",
		"bin":                              "\x00\x01",
	}
	for n, body := range files {
		p := filepath.Join(amy.home, "kelp", n)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Logf("skipping file name %q: %v", n, err) // macOS refuses invalid UTF-8
		}
	}
	amy.git("kelp", "add", "-A")
	amy.git("kelp", "commit", "-q", "-m", "<script>alert(2)</script>")
	amy.git("kelp", "push", "-q", "origin", "evil:<b>evil")
	amy.post(pulls, "source", "<b>evil", "target", "main", "title", "<script>alert(3)</script>", "body", "[x](javascript:alert(4))").want(t, 200)
	for _, path := range []string{"", "/1", "/1/files", "/new?source=%3Cb%3Eevil&target=main"} {
		p := amy.get(pulls+path).want(t, 200)
		for _, bad := range []string{"<script>alert", "<img src=x", "href=\"javascript", "<b>evil"} {
			if strings.Contains(p.body, bad) {
				t.Errorf("%s contains %q", path, bad)
			}
		}
	}
	p := amy.get(pulls+"/1/files").want(t, 200, "Binary file.", "data-tree")
	if strings.ContainsAny(p.body, "\r\u2028") {
		t.Error("line breaks from a file reached the page")
	}
	for _, path := range []string{"../base.txt", "/etc/passwd", "base.txt", "--help", "nope"} {
		amy.post(pulls+"/1/comment", "rev", "1", "side", "new", "new_path", path, "start", "1", "body", "x").want(t, 422)
	}
	for _, line := range []string{"0", "-1", "999999999", "x"} {
		amy.post(pulls+"/1/comment", "rev", "1", "side", "new", "new_path", "-rf", "start", line, "body", "x").want(t, 422)
	}
	amy.post(pulls+"/1/comment", "rev", "1", "side", "new", "new_path", "-rf", "start", "1", "body", "x").want(t, 200)
	amy.post(pulls+"/1/comment", "body", "x", "back", "/files?//evil.example").want(t, 200)
	res, err := amy.http.Get(c.url + "/-/static/diff/")
	if err != nil || res.StatusCode != 404 {
		t.Errorf("directory listing: %v %v", res.StatusCode, err)
	}
	res.Body.Close()
	res, _ = amy.http.Get(c.url + pulls + "/1/files")
	res.Body.Close()
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self';") {
		t.Errorf("scripts are not restricted: %s", csp)
	}
}

// The index can be lost or left behind at any point and comes back from Git.
func TestPullIndexRebuild(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	pulls := "/" + r + "/pulls"
	amy.stack(r, "topic", "a", "b")
	amy.post(pulls+"/2/comment", "body", "kept").want(t, 200)
	amy.commit("kelp", "c", "c\n", "c")
	amy.git("kelp", "push", "-q", "origin", "topic")
	amy.eventually("the push", func() bool { return amy.order(r, 1) == "3 2 1" })
	amy.merge(r, 1, "squash").want(t, 200)
	// Hidden from clients.
	if ls := amy.git("kelp", "ls-remote", "origin"); strings.Contains(ls, "cobs") {
		t.Errorf("listed:\n%s", ls)
	}
	tip := amy.pull(r, 2, "tip")
	amy.fails("rejected", "kelp", "push", "origin", "+topic:refs/outcast/cobs/pull/"+amy.pull(r, 2, "id"))
	dump := func() string {
		return c.row("SELECT group_concat(id || tip || number || state || title || stack_id || data) FROM (SELECT * FROM pulls ORDER BY number)") +
			c.row("SELECT group_concat(id || tip || open || data) FROM (SELECT * FROM stacks ORDER BY id)")
	}
	before := dump()
	c.stop()
	d := openDB(t, c)
	exec := func(q string) {
		t.Helper()
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Everything gone.
	exec("DELETE FROM pulls")
	exec("DELETE FROM stacks")
	exec("UPDATE repos SET pulls_index = 0")
	c.start()
	c.eventually("a full rebuild", func() bool { return dump() == before })
	c.stop()
	// A crash after Git was written: one entry is behind.
	exec("UPDATE pulls SET tip = 'old', title = 'old', state = 'closed' WHERE number = 2")
	exec("UPDATE repos SET pulls_index = -1")
	c.start()
	c.eventually("a repair", func() bool { return dump() == before })
	if amy.pull(r, 2, "tip") != tip {
		t.Error("the tip changed")
	}
	amy.post(pulls+"/2/comment", "body", "still works").want(t, 200, "kept", "still works")
}

// Merges, pushes and comments at the same time: nothing is lost.
func TestConcurrentPulls(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.project("kelp", "private")
	pulls := "/" + r + "/pulls"
	const n = 4
	for i := range n {
		b := fmt.Sprint("b", i)
		amy.git("kelp", "switch", "-q", "-c", b, "main")
		amy.commit("kelp", b, b+"\n", b)
		amy.git("kelp", "push", "-q", "origin", b)
		amy.post(pulls, "source", b, "target", "main", "title", b).want(t, 200)
	}
	var wg sync.WaitGroup
	for i := range n {
		head := amy.git("kelp", "rev-parse", fmt.Sprint("b", i))
		wg.Go(func() { // a push to main can win the race, so retry like a person
			for range 50 {
				p := amy.post(fmt.Sprintf("%s/%d/merge", pulls, i+1), "method", "rebase", "head", head)
				if p.status == 200 {
					return
				}
				if !strings.Contains(p.body, "at the same moment") {
					t.Errorf("merge: %d %s", p.status, p.body)
					return
				}
			}
			t.Error("the merge never went through")
		})
		wg.Go(func() { amy.post(fmt.Sprintf("%s/%d/comment", pulls, i+1), "body", "hi").want(t, 200) })
	}
	wg.Go(func() {
		amy.git("", "clone", "-q", "-b", "main", c.sshURL(r), "other")
		for i := range 5 {
			f := fmt.Sprint("p", i)
			amy.commit("other", f, f, f)
			for {
				if _, err := amy.try("other", "push", "-q", "origin", "main"); err == nil {
					break
				}
				amy.git("other", "pull", "-q", "--rebase", "origin", "main")
			}
		}
	})
	wg.Wait()
	amy.git("kelp", "fetch", "-q")
	files := strings.Fields(amy.git("kelp", "ls-tree", "--name-only", "origin/main"))
	if len(files) != 1+n+5 {
		t.Errorf("main has %v", files)
	}
	if got := c.row("SELECT count(*) FROM pulls WHERE state = 'merged' AND data LIKE '%\"Body\":\"hi\"%'"); got != fmt.Sprint(n) {
		t.Errorf("%s push requests are merged with their comment", got)
	}
}

func TestPullButtons(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob")
	r := amy.project("kelp", "public")
	one := "/" + r + "/pulls/1"
	amy.git("kelp", "checkout", "-qb", "side")
	amy.commit("kelp", "side.txt", "x\n", "Add side")
	amy.git("kelp", "push", "-q", "origin", "side")
	amy.post("/"+r+"/pulls", "source", "side", "target", "main", "title", "Side").want(t, 200)

	if p := amy.get(one).want(t, 200, "Close push request"); strings.Contains(p.body, "Submit review") {
		t.Error("amy can review their own push request")
	}
	for _, tab := range []string{"", "/files"} {
		bob.get(one+tab).want(t, 200, "Submit review")
	}
	if p := bob.get(one); strings.Contains(p.body, "Close push request") {
		t.Error("bob is offered to close it")
	}
	bob.post(one+"/close", "body", "Bye").want(t, 403)
	amy.post(one+"/close", "body", "Not needed after all").want(t, 200, "Not needed after all", "Reopen push request")
	amy.post(one+"/reopen", "body", "").want(t, 200, "Close push request")
}
