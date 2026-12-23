package e2e

import (
	"fmt"
	"strings"
	"testing"
)

func TestRequiredReviews(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, cat, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("cat").machine("cat"), root.invite("eve").machine("eve")
	r := amy.project("kelp", "public")
	set := "/" + r + "/settings/"
	for _, who := range []string{"bob", "cat"} {
		amy.post(set+"collaborators", "username", who, "access", "write").want(t, 200)
	}
	for _, bad := range [][2]string{{"", "1"}, {"a b", "1"}, {"main", "0"}, {"main", "11"}, {"main", "-1"}, {"main", "x"}} {
		amy.post(set+"review-rule", "branch", bad[0], "approvals", bad[1]).want(t, 422)
	}
	bob.post(set+"review-rule", "branch", "main", "approvals", "1").want(t, 403)
	amy.post(set+"review-rule", "branch", "main", "approvals", "1").want(t, 200, "1 approval")
	bob.post(set+"remove-review-rule", "branch", "main").want(t, 403)

	// Nobody pushes, rewinds or deletes, not even the owner.
	amy.commit("kelp", "a.txt", "a\n", "Add a")
	for _, spec := range []string{"main", "+main~1:main", ":main"} {
		if spec == "+main~1:main" {
			amy.fails("only changes through push requests", "kelp", "push", "origin", "+"+amy.git("kelp", "commit-tree", "-m", "other", "HEAD^{tree}")+":main")
			continue
		}
		amy.fails("only changes through push requests", "kelp", "push", "origin", spec)
	}
	amy.fails("only changes through push requests", "kelp", "push", "origin", "main", "main:side") // the rest still lands
	amy.git("kelp", "push", "-q", "origin", "main:side")

	head := amy.git("kelp", "rev-parse", "HEAD")
	pulls := "/" + r + "/pulls"
	amy.post(pulls, "source", "side", "target", "main", "title", "Add a").want(t, 200, "needs 1 approval", "#1 needs one more approval")
	merge := func(u *gitUser, n int, head string) page {
		return u.post(fmt.Sprintf("%s/%d/merge", pulls, n), "method", "rebase", "head", head)
	}
	approve := func(u *gitUser, n int, head string) page {
		return u.post(fmt.Sprintf("%s/%d/review", pulls, n), "verdict", "approve", "head", head)
	}
	merge(amy, 1, head).want(t, 422, "needs one more approval")
	approve(amy, 1, head).want(t, 422, "your own")
	approve(eve, 1, head).want(t, 200, "approved") // welcome, but does not count
	merge(amy, 1, head).want(t, 422, "needs one more approval")
	approve(bob, 1, head).want(t, 200, "This has 1")

	// New code needs a new look, and not by whoever pushed it.
	cat.git("", "clone", "-q", c.sshURL(r), "kelp")
	cat.git("kelp", "checkout", "-q", "side")
	head = cat.commit("kelp", "a.txt", "b\n", "Change a")
	cat.git("kelp", "push", "-q", "origin", "side")
	amy.headOf(r, 1, head)
	merge(amy, 1, head).want(t, 422, "needs one more approval")
	approve(cat, 1, head).want(t, 200, "This has 0")
	merge(amy, 1, head).want(t, 422, "needs one more approval")
	cat.post(pulls+"/1/review", "verdict", "request-changes", "head", head).want(t, 200)
	approve(bob, 1, head).want(t, 200)
	merge(amy, 1, head).want(t, 422, "requested changes")
	approve(cat, 1, head).want(t, 200)
	// Someone who can no longer write does not count either.
	amy.post(set+"collaborators", "username", "bob", "access", "read").want(t, 200)
	merge(amy, 1, head).want(t, 422, "needs one more approval")
	amy.post(set+"collaborators", "username", "bob", "access", "write").want(t, 200)
	merge(amy, 1, head).want(t, 200, "Merged")

	// Approval for one target is not approval for another.
	amy.git("kelp", "fetch", "-q", "origin", "main")
	amy.git("kelp", "checkout", "-q", "-b", "two", "FETCH_HEAD")
	amy.git("kelp", "push", "-q", "origin", "two:play")
	head = amy.commit("kelp", "two.txt", "x\n", "Two")
	amy.git("kelp", "push", "-q", "origin", "two")
	amy.post(pulls, "source", "two", "target", "play", "title", "Two").want(t, 200, "#2")
	approve(bob, 2, head).want(t, 200)
	amy.post(pulls+"/2/edit", "title", "Two", "target", "main").want(t, 200, "This has 0")
	merge(amy, 2, head).want(t, 422, "needs one more approval")

	// In a stack everything below needs approval, and merging a part keeps the
	// approvals of the rest.
	amy.git("kelp", "checkout", "-q", "-b", "stack", "origin/main")
	amy.git("kelp", "reset", "-q", "--hard", "FETCH_HEAD")
	var heads []string
	for i := range 3 {
		heads = append(heads, amy.commit("kelp", fmt.Sprintf("s%d.txt", i), "x\n", fmt.Sprintf("Step %d", i)))
	}
	amy.git("kelp", "push", "-q", "origin", "stack")
	amy.post(pulls, "source", "stack", "target", "main", "stack", "1").want(t, 200, "#3")
	approve(bob, 4, heads[1]).want(t, 200)
	approve(bob, 5, heads[2]).want(t, 200)
	merge(amy, 5, heads[2]).want(t, 422, "#3 needs one more approval")
	approve(bob, 3, heads[0]).want(t, 200)
	merge(amy, 2, head).want(t, 422)
	approve(bob, 2, head).want(t, 200)
	merge(amy, 2, head).want(t, 200, "Merged") // so that the stack has to move
	merge(amy, 3, heads[0]).want(t, 200, "Merged")
	p := amy.get(pulls+"/5").want(t, 200)
	if strings.Contains(p.body, "more approval") {
		t.Error("moving a stack lost its approvals")
	}
	amy.merge(r, 5, "rebase").want(t, 200, "Merged")

	// A merge must not move another branch that needs reviews.
	amy.post(set+"remove-review-rule", "branch", "main").want(t, 200)
	amy.git("kelp", "push", "-q", "origin", "two:main", "--force")
	amy.git("kelp", "checkout", "-q", "-b", "guarded")
	amy.git("kelp", "reset", "-q", "--hard", "two")
	for i := range 2 {
		amy.commit("kelp", fmt.Sprintf("g%d.txt", i), "x\n", fmt.Sprintf("Guard %d", i))
	}
	amy.git("kelp", "push", "-q", "origin", "guarded")
	amy.post(pulls, "source", "guarded", "target", "main", "stack", "1").want(t, 200, "#6")
	amy.git("kelp", "checkout", "-q", "two")
	amy.commit("kelp", "more.txt", "x\n", "More")
	amy.git("kelp", "push", "-q", "origin", "two:main")
	amy.post(set+"review-rule", "branch", "guarded", "approvals", "1").want(t, 200)
	amy.merge(r, 6, "rebase").want(t, 422, "guarded only changes")
}

// A rule must not lock out people who have nobody to ask.
func TestReviewsWithFewWriters(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	r := amy.project("kelp", "public")
	set, pulls := "/"+r+"/settings/", "/"+r+"/pulls"
	amy.post(set+"review-rule", "branch", "main", "approvals", "2").want(t, 200)
	open := func(n int) string {
		t.Helper()
		name := fmt.Sprintf("b%d", n)
		amy.git("kelp", "fetch", "-q", "origin", "main")
		amy.git("kelp", "checkout", "-q", "-b", name, "FETCH_HEAD")
		head := amy.commit("kelp", name, "x\n", "Add "+name)
		amy.git("kelp", "push", "-q", "origin", name)
		amy.post(pulls, "source", name, "target", "main", "title", "Add "+name).want(t, 200)
		return head
	}
	do := func(u *gitUser, n int, what string, kv ...string) page {
		return u.post(fmt.Sprintf("%s/%d/%s", pulls, n, what), kv...)
	}

	// Alone: through a push request, but without an approval.
	head := open(1)
	amy.fails("only changes through push requests", "kelp", "push", "origin", "b1:main")
	amy.get(pulls+"/1").want(t, 200, "No approval needed")
	eve.post(pulls+"/1/merge", "method", "rebase", "head", head).want(t, 403)
	do(amy, 1, "merge", "method", "rebase", "head", head).want(t, 200, "Merged")

	// With one more writer, that one has to agree. Readers do not count.
	head = open(2)
	amy.post(set+"collaborators", "username", "bob", "access", "write").want(t, 200)
	amy.post(set+"collaborators", "username", "eve", "access", "read").want(t, 200)
	amy.get(pulls+"/2").want(t, 200, "needs 1 approval")
	do(eve, 2, "review", "verdict", "approve", "head", head).want(t, 200)
	do(amy, 2, "merge", "method", "rebase", "head", head).want(t, 422, "needs one more approval")
	do(bob, 2, "review", "verdict", "approve", "head", head).want(t, 200)
	do(amy, 2, "merge", "method", "rebase", "head", head).want(t, 200, "Merged")
}
