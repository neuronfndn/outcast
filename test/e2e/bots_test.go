package e2e

import (
	"net/url"
	"strings"
	"testing"
)

// as is an address with a name in it, and maybe a token.
func (c *cast) as(name, token, repo string) string {
	u, _ := url.Parse(c.url)
	u.User = url.User(name)
	if token != "" {
		u.User = url.UserPassword(name, token)
	}
	return u.String() + "/" + repo + ".git"
}

func TestBots(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob, eve := root.invite("amy").machine("amy"), root.invite("bob").machine("bob"), root.invite("eve").machine("eve")
	anon := c.browser()
	kelp := amy.project("kelp", "public")
	const set, pulls = "/amy/kelp/settings/", "/amy/kelp/pulls"
	amy.post(set+"collaborators", "username", "bob", "access", "write").want(t, 200)

	// Everyone makes bots for themselves only, and nobody else manages them.
	for _, bad := range []string{"", "amy", "-x", "a/b", "git", "x-access-token"} {
		amy.post("/-/bots", "owner", "amy", "name", bad).want(t, 422)
	}
	anon.post("/-/bots", "owner", "amy", "name", "amy-bot").want(t, 200, "Sign in")
	eve.post("/-/bots", "owner", "amy", "name", "amy-bot").want(t, 403)
	amy.post("/-/bots", "owner", "amy", "name", "Amy-Bot").want(t, 200, "amy-bot", "git clone")
	amy.post("/-/bots", "owner", "amy-bot", "name", "bot-of-bot").want(t, 404)
	amy.get("/-/settings").want(t, 200, "/-/bots/amy-bot/settings")
	anon.get("/-/bots/amy-bot/settings").want(t, 200, "Sign in")
	eve.get("/-/bots/amy-bot/settings").want(t, 403)
	eve.post("/-/bots/amy-bot/profile", "bio", "pwned").want(t, 403)
	eve.post("/-/bots/amy-bot/delete").want(t, 403)
	eve.get("/-/bots/bob/settings").want(t, 404)
	amy.post("/-/bots/amy-bot/profile", "bio", "Fixes typos").want(t, 200)
	if p := eve.get("/amy-bot").want(t, 200, "Fixes typos", "Run by", "bot-tag"); strings.Contains(p.body, ">Vouch<") {
		t.Error("offers to vouch for a bot")
	}
	eve.post("/-/vouch/amy-bot", "on", "1").want(t, 422)
	root.post("/-/admin/users/"+root.userID("amy-bot")+"/verify").want(t, 422)

	// The sign-in of its owner works for it, over HTTPS and over SSH.
	write := amy.post("/-/settings/tokens", "name", "w", "scope", "repo:write", "days", "1").secret(t)
	read := amy.post("/-/settings/tokens", "name", "r", "scope", "repo:read", "days", "1").secret(t)
	eves := eve.post("/-/settings/tokens", "name", "e", "scope", "repo:write", "days", "1").secret(t)
	botSSH := strings.Replace(c.sshURL(kelp), "git@", "amy-bot@", 1)
	secret := amy.project("secret", "private")
	amy.git("", "clone", "-q", c.as("amy-bot", write, secret), "s1")
	amy.git("", "clone", "-q", strings.Replace(c.sshURL(secret), "git@", "amy-bot@", 1), "s2")
	eve.fails("not a bot that you can use", "", "clone", "-q", c.as("amy-bot", eves, secret), "no")
	eve.fails("not a bot that you can use", "", "clone", "-q", strings.Replace(c.sshURL(kelp), "git@", "amy-bot@", 1), "no")
	eve.fails("", "", "clone", "-q", c.as("amy-bot", "outcast_wrong", secret), "no")

	// It pushes to branches, but not to the default one.
	amy.git("", "clone", "-q", c.as("amy-bot", write, kelp), "bot")
	amy.commit("bot", "b.txt", "x\n", "Bot work")
	const no = "Bots cannot change the default branch"
	amy.fails(no, "bot", "push", "-q", "origin", "HEAD:main")
	amy.fails(no, "bot", "push", "-q", botSSH, "HEAD:main")
	amy.fails(no, "bot", "push", "-q", "origin", ":main")
	amy.fails("", "bot", "push", "-q", c.as("amy-bot", read, kelp), "HEAD:refs/heads/fix")
	amy.git("bot", "push", "-q", "-o", "push-request", "-o", "title=Fix it", "origin", "HEAD:refs/heads/fix")
	head := amy.git("bot", "rev-parse", "HEAD")
	bob.get(pulls+"/1").want(t, 200, "Fix it", "amy-bot", "bot-tag")
	bob.get("/").want(t, 200, "bot-tag")

	// Its work counts as its owner's, so somebody else has to approve it.
	approve := func(u *gitUser) page { return u.post(pulls+"/1/review", "verdict", "approve", "head", head) }
	amy.post(set+"review-rule", "branch", "main", "approvals", "1").want(t, 200)
	approve(amy).want(t, 422, "your own")
	merge := func(want int, text string) {
		t.Helper()
		amy.post(pulls+"/1/merge", "method", "merge", "head", head).want(t, want, text)
	}
	merge(422, "needs one more approval")
	amy.post(pulls+"/1/close").want(t, 200, "Reopen")
	amy.post(pulls+"/1/reopen").want(t, 200)
	approve(bob).want(t, 200)

	// Code that a bot pushed is its owner's too, whoever opened the push request.
	bob.git("", "clone", "-q", c.sshURL(kelp), "w")
	bob.git("w", "checkout", "-q", "-b", "joint")
	bob.commit("w", "j.txt", "x\n", "Joint")
	bob.git("w", "push", "-q", "origin", "joint")
	bob.post(pulls, "source", "joint", "target", "main", "title", "Joint").want(t, 200, "#2")
	amy.git("bot", "fetch", "-q", "origin", "joint")
	amy.git("bot", "checkout", "-q", "FETCH_HEAD")
	joint := amy.commit("bot", "k.txt", "x\n", "More")
	amy.git("bot", "push", "-q", "origin", "HEAD:joint")
	amy.post(set+"collaborators", "username", "eve", "access", "write").want(t, 200)
	amy.headOf(kelp, 2, joint)
	amy.post(pulls+"/2/review", "verdict", "approve", "head", joint).want(t, 200)
	amy.post(pulls+"/2/merge", "method", "merge", "head", joint).want(t, 422, "needs one more approval")
	merge(200, "Merged")

	// The owner of a repo can let bots change the default branch. A rule about
	// reviews still holds.
	bob.post(set+"bots", "merge", "on").want(t, 403)
	amy.post(set+"bots", "merge", "on").want(t, 200)
	amy.git("bot", "fetch", "-q", "origin", "main")
	amy.git("bot", "checkout", "-q", "FETCH_HEAD")
	amy.commit("bot", "c.txt", "x\n", "Direct")
	amy.fails("", "bot", "push", "-q", "origin", "HEAD:main")
	amy.post(set+"remove-review-rule", "branch", "main").want(t, 200)
	amy.git("bot", "push", "-q", "origin", "HEAD:main")
	amy.post(set+"bots").want(t, 200)
	amy.commit("bot", "d.txt", "x\n", "Again")
	amy.fails(no, "bot", "push", "-q", "origin", "HEAD:main")

	// The first push to an empty repo is fine. Replacing the default branch by
	// one that comes before it is not.
	empty := amy.newRepo("empty", "public")
	amy.git("bot", "push", "-q", c.as("amy-bot", write, empty), "HEAD:refs/heads/trunk")
	amy.fails(no, "bot", "push", "-q", c.as("amy-bot", write, empty), "HEAD:refs/heads/main")

	// It reaches what its owner reaches, and only as long as they do.
	bobs := bob.project("clam", "private")
	amy.fails("", "", "clone", "-q", c.as("amy-bot", write, bobs), "c0")
	bob.post("/"+bobs+"/settings/collaborators", "username", "amy", "access", "read").want(t, 200)
	bob.post("/"+bobs+"/settings/collaborators", "username", "amy-bot", "access", "write").want(t, 422, "no user")
	amy.git("", "clone", "-q", c.as("amy-bot", write, bobs), "c1")
	amy.commit("c1", "x.txt", "x\n", "x")
	amy.fails("do not have write access", "c1", "push", "-q", "origin", "HEAD:refs/heads/x")
	bob.post("/"+bobs+"/settings/remove-collaborator", "user_id", root.userID("amy")).want(t, 200)
	amy.fails("", "c1", "fetch", "-q", "origin")

	// Suspended or gone, it does not quietly turn into its owner.
	bot := "/-/admin/users/" + root.userID("amy-bot")
	root.get("/-/admin/bots").want(t, 200, "amy-bot")
	root.get(bot).want(t, 200, "Run by")
	root.post(bot+"/suspend").want(t, 200)
	amy.fails("not a bot that you can use", "s1", "fetch", "-q", "origin")
	root.post(bot+"/unsuspend").want(t, 200)
	amy.git("s1", "fetch", "-q", "origin")
	amy.post("/-/bots/amy-bot/delete").want(t, 200)
	amy.fails("not a bot that you can use", "s1", "fetch", "-q", "origin")
	amy.post("/-/bots", "owner", "amy", "name", "amy-bot").want(t, 422, "taken")
	bob.get(pulls+"/1").want(t, 200, "Fix it")
}

func TestBotsOfOrganizations(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	amy.post("/-/orgs", "name", "kelpco").want(t, 200)
	amy.post("/-/orgs/kelpco/invite", "username", "bob", "role", "2").want(t, 200)
	bob.post("/-/orgs/kelpco/accept").want(t, 200)
	bob.post("/-/bots", "owner", "kelpco", "name", "kelp-bot").want(t, 403)
	amy.post("/-/bots", "owner", "kelpco", "name", "kelp-bot").want(t, 200)
	amy.get("/-/orgs/kelpco/settings").want(t, 200, "kelp-bot")
	bob.get("/-/bots/kelp-bot/settings").want(t, 403)

	amy.post("/-/repos", "owner", "kelpco", "name", "sea", "visibility", "private").want(t, 200)
	own := amy.project("own", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a.txt", "one", "one")
	bot := func(repo string) string { return strings.Replace(c.sshURL(repo), "git@", "kelp-bot@", 1) }
	amy.git("w", "push", "-q", bot("kelpco/sea"), "main")
	amy.fails("repo not found", "", "clone", "-q", bot(own), "no") // its owner is not amy
	bob.fails("not a bot that you can use", "", "clone", "-q", bot("kelpco/sea"), "no")

	// Without the organization there is no bot.
	state := "/-/admin/users/" + root.userID("kelpco")
	root.post(state+"/suspend").want(t, 200)
	amy.fails("not a bot that you can use", "", "clone", "-q", bot("kelpco/sea"), "no")
	root.post(state+"/unsuspend").want(t, 200)
	amy.git("", "clone", "-q", bot("kelpco/sea"), "yes")
	amy.post("/kelpco/sea/settings/delete", "confirm", "sea").want(t, 200)
	amy.post("/-/orgs/kelpco/delete", "confirm", "kelpco").want(t, 200)
	amy.fails("not a bot that you can use", "", "clone", "-q", bot(own), "no")
}

func TestBotWithLogin(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	owner := root.invite("amy")
	repo := owner.machine("amy").project("kelp", "private")
	owner.post("/-/bots", "owner", "amy", "name", "amy-bot").want(t, 200)
	l := owner.laptop("amy")
	l.login()
	l.mustGit("", "clone", "-q", c.as("amy-bot", "", repo), "kelp")
	l.mustGit("kelp", "switch", "-q", "-c", "fix")
	l.write("kelp", "b.txt", "x\n")
	l.mustGit("kelp", "add", "-A")
	l.mustGit("kelp", "commit", "-q", "-m", "From the bot")
	l.oc(true, "kelp", "push")
	owner.get("/"+repo+"/pulls/1").want(t, 200, "amy-bot", "bot-tag")
}
