package e2e

import (
	"strings"
	"testing"
)

// chain opens push requests that each build on the branch of the one before.
func (u *gitUser) chain(repo string, names ...string) {
	u.t.Helper()
	dir, below := repo[strings.Index(repo, "/")+1:], "main"
	for _, n := range names {
		u.git(dir, "switch", "-q", "-c", n, below)
		u.commit(dir, n, n+"\n", "Add "+n)
		u.commit(dir, n+"2", n+"\n", "More "+n)
		u.git(dir, "push", "-q", "origin", n)
		u.post("/"+repo+"/pulls", "source", n, "target", below, "title", "PR "+n).want(u.t, 200)
		below = n
	}
}

func TestRestackAbove(t *testing.T) {
	for _, method := range []string{"squash", "rebase", "merge"} {
		t.Run(method, func(t *testing.T) {
			c := startCast(t, nil)
			amy := c.admin().invite("amy").machine("amy")
			r := amy.project("kelp", "private")
			pulls := "/" + r + "/pulls"
			amy.chain(r, "one", "two", "three")
			amy.git("kelp", "switch", "-q", "main")
			amy.commit("kelp", "other", "x\n", "Other")
			amy.git("kelp", "push", "-q", "origin", "main")
			p := amy.get(pulls+"/1").want(t, 200, "Move #2 and #3 along with it")
			head := headRE.FindStringSubmatch(p.body)[1]
			amy.post(pulls+"/1/merge", "method", method, "head", head, "above", "1").want(t, 200, "Merged</strong>")

			amy.git("kelp", "fetch", "-q")
			for n, want := range map[string]string{"1": "main", "2": "main", "3": "two"} {
				if got := c.row("SELECT target FROM pulls WHERE number = " + n); got != want {
					t.Errorf("#%s goes to %s, want %s", n, got, want)
				}
			}
			// Each shows its own commits and nothing from below.
			if got := amy.git("kelp", "log", "--format=%s", "origin/main..origin/two"); got != "More two\nAdd two" {
				t.Errorf("two has\n%s", got)
			}
			if got := amy.git("kelp", "log", "--format=%s", "origin/two..origin/three"); got != "More three\nAdd three" {
				t.Errorf("three has\n%s", got)
			}
			lacks(t, "#2", amy.get(pulls+"/2/files").want(t, 200, "two"), `one2`)
			p = amy.get(pulls+"/2").want(t, 200, "No conflicts with main", "Move #3 along with it")
			head = headRE.FindStringSubmatch(p.body)[1]
			amy.post(pulls+"/2/merge", "method", method, "head", head, "above", "1").want(t, 200, "Merged</strong>")
			amy.merge(r, 3, method).want(t, 200, "Merged</strong>")
			amy.git("kelp", "fetch", "-q")
			if got := amy.git("kelp", "ls-tree", "--name-only", "origin/main"); got != "base.txt\none\none2\nother\nthree\nthree2\ntwo\ntwo2" {
				t.Errorf("main has\n%s", got)
			}
		})
	}
}

func TestRestackLater(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob")
	r := amy.project("kelp", "public")
	pulls := "/" + r + "/pulls"
	amy.chain(r, "one", "two")
	amy.merge(r, 1, "squash").want(t, 200, "Merged</strong>")
	if got := c.row("SELECT target FROM pulls WHERE number = 2"); got != "one" {
		t.Fatalf("#2 moved without being asked to, to %s", got)
	}
	amy.get(pulls+"/2").want(t, 200, "one was merged into main", "Move this onto main")
	lacks(t, "the page for bob", bob.get(pulls+"/2").want(t, 200), "Move this onto main")
	head := amy.git("kelp", "rev-parse", "two")
	bob.post(pulls+"/2/restack", "head", head).want(t, 403)
	amy.post(pulls+"/2/restack", "head", strings.Repeat("0", 40)).want(t, 422)
	// Not over someone's unmerged work, and it says what is in the way.
	amy.git("kelp", "switch", "-q", "main")
	amy.git("kelp", "pull", "-q", "origin", "main")
	amy.commit("kelp", "two", "in the way\n", "In the way")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.post(pulls+"/2/restack", "head", head).want(t, 422, "conflicts in two")
	amy.git("kelp", "rm", "-q", "two")
	amy.git("kelp", "commit", "-q", "-m", "Out of the way")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.post(pulls+"/2/restack", "head", head).want(t, 200, "No conflicts with main")
	amy.git("kelp", "fetch", "-q")
	if got := amy.git("kelp", "log", "--format=%s", "origin/main..origin/two"); got != "More two\nAdd two" {
		t.Errorf("two has\n%s", got)
	}
	head = amy.git("kelp", "rev-parse", "origin/two")
	amy.post(pulls+"/2/restack", "head", head).want(t, 422, "still where this belongs")

	// A stack moves as a whole.
	amy.stack(r, "topic", "a", "b", "c")
	lacks(t, "a fresh stack", amy.get(pulls+"/3").want(t, 200), "newer commits")
	amy.git("kelp", "switch", "-q", "main")
	amy.commit("kelp", "later", "x\n", "Later")
	amy.git("kelp", "push", "-q", "origin", "main")
	amy.get(pulls+"/3").want(t, 200, "main has newer commits", "Restack")
	amy.post(pulls+"/4/restack", "head", amy.git("kelp", "rev-parse", "topic~1")).want(t, 200, "moved with what is below it")
	amy.git("kelp", "fetch", "-q")
	if got := amy.git("kelp", "log", "--format=%s", "origin/main~1..origin/topic"); got != "c\nb\na\nLater" {
		t.Errorf("topic has\n%s", got)
	}
	lacks(t, "a moved stack", amy.get(pulls+"/3").want(t, 200), "newer commits")
	amy.merge(r, 5, "merge").want(t, 200, "Merged</strong>")
}

func TestRestackAboveProblems(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob")
	r := amy.project("kelp", "public")
	set, pulls := "/"+r+"/settings/", "/"+r+"/pulls"
	amy.post(set+"collaborators", "username", "bob", "access", "write").want(t, 200)
	amy.chain(r, "one", "two", "three")
	// Approvals of #2 were for another branch.
	bob.post(pulls+"/2/review", "verdict", "approve", "head", amy.git("kelp", "rev-parse", "two")).want(t, 200, "approved")
	// #3 may not move, because its branch is protected.
	amy.post(set+"review-rule", "branch", "three", "approvals", "1").want(t, 200)
	head := amy.git("kelp", "rev-parse", "one")
	was := amy.git("kelp", "rev-parse", "three")
	amy.post(pulls+"/1/merge", "method", "squash", "head", head, "above", "1").want(t, 200, "Merged</strong>")
	amy.get(pulls+"/3").want(t, 200, "could not be moved onto two", "three only changes through push requests")
	amy.git("kelp", "fetch", "-q")
	if got := amy.git("kelp", "rev-parse", "origin/three"); got != was {
		t.Error("a protected branch moved")
	}
	amy.post(set+"review-rule", "branch", "main", "approvals", "1").want(t, 200)
	amy.get(pulls+"/2").want(t, 200, "#2 needs one more approval")
}
