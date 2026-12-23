package e2e

import (
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/app"
)

func TestSetupInviteAndLogin(t *testing.T) {
	c := startCast(t, nil)
	code := c.setupCode()
	root := c.browser()
	root.get("/-/setup/"+code).want(t, 200, "You will be the admin")
	root.signup("setup", code, "root")
	root.get("/-/admin").want(t, 200, "Disk")

	// The setup link is used up.
	c.browser().get("/-/setup/"+code).want(t, 404)
	c.browser().create("/-/signup", map[string]any{"kind": "setup", "code": code, "username": "evil"}).want(t, 404)

	invite := lastSegment(root.post("/-/invites", "note", "for amy").secret(t))
	amy := c.browser()
	amy.get("/-/invite/"+invite).want(t, 200)
	for _, bad := range []string{"", "-a", "a--b", "a/b", "..", "é", "root", "ROOT", strings.Repeat("a", 40)} {
		amy.create("/-/signup", map[string]any{"kind": "invite", "code": invite, "username": bad}).want(t, 422)
	}
	amy.signup("invite", invite, "amy")
	c.browser().get("/-/invite/"+invite).want(t, 404)

	// Admin pages do not exist for others.
	for _, p := range []string{"/-/admin", "/-/admin/users", "/-/admin/audit", "/-/admin/settings"} {
		amy.get(p).want(t, 404)
		c.browser().get(p).want(t, 404)
	}
	amy.post("/-/admin/users/"+root.userID("amy")+"/grant-admin").want(t, 404)
	amy.get("/-/invites").want(t, 404)

	amy.post("/-/logout").want(t, 200, "invite-only")
	amy.assert("/-/login", map[string]any{}).want(t, 200)
	amy.get("/").want(t, 200, "only one passkey")

	// No email features without SMTP.
	if b := amy.get("/-/settings").body; strings.Contains(b, "Email") {
		t.Error("email settings shown without SMTP")
	}
	if b := c.browser().get("/-/recover").body; strings.Contains(b, "email address") {
		t.Error("email recovery shown without SMTP")
	}
	c.browser().post("/-/recover/email", "email", "a@example.com").want(t, 404)
}

func TestInviteRevoke(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	code := lastSegment(root.post("/-/invites", "note", "x").secret(t))
	id := regexp.MustCompile(`/-/invites/(\w+)/revoke`).FindStringSubmatch(root.get("/-/invites").body)[1]
	root.post("/-/invites/"+id+"/revoke").want(t, 200)
	c.browser().get("/-/invite/"+code).want(t, 404)
}

func TestRecoveryCode(t *testing.T) {
	c := startCast(t, nil)
	b := c.browser()
	codes := b.signup("setup", c.setupCode(), "root")

	lost := c.browser()
	bad1 := lost.post("/-/recover/code", "username", "root", "code", "aaaa-aaaa-aaaa-aaaa").want(t, 422)
	bad2 := lost.post("/-/recover/code", "username", "nobody", "code", codes[0]).want(t, 422)
	if bad1.body != bad2.body {
		t.Error("recovery reveals which usernames exist")
	}
	p := lost.post("/-/recover/code", "username", "root", "code", strings.ToUpper(codes[0])).want(t, 200, "finish recovering")
	// Until a passkey is added, nothing else works.
	if p = lost.get("/-/settings"); p.path != "/-/passkeys/new" {
		t.Errorf("recovery session reached %s", p.path)
	}
	lost.get("/-/admin").want(t, 404)
	lost.post("/-/admin/settings", "name", "x").want(t, 404)
	// Old sessions are gone.
	b.get("/").want(t, 200, "invite-only")

	lost.create("/-/passkeys", map[string]any{"name": "new"}).want(t, 200)
	lost.get("/-/admin").want(t, 200)
	c.browser().post("/-/recover/code", "username", "root", "code", codes[0]).want(t, 422)
}

func TestAdminUserActions(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	id, rootID := root.userID("amy"), root.userID("root")

	for _, a := range []string{"revoke-admin", "suspend", "delete"} {
		root.post("/-/admin/users/"+rootID+"/"+a).want(t, 422, "last admin")
	}

	link := root.post("/-/admin/users/" + id + "/recovery").secret(t)
	amy.get("/").want(t, 200, "root created a recovery link")
	path := strings.TrimPrefix(link, c.url)
	r := c.browser()
	r.get(path).want(t, 200) // looking does not use it up
	r.post(path).want(t, 200, "finish recovering")
	c.browser().post(path).want(t, 404)
	r.create("/-/passkeys", map[string]any{"name": "new"}).want(t, 200)

	root.post("/-/admin/users/"+id+"/suspend").want(t, 200)
	r.get("/").want(t, 200, "invite-only")
	r.assert("/-/login", map[string]any{}).want(t, 422, "suspended")
	root.post("/-/admin/users/"+id+"/unsuspend").want(t, 200)
	r.assert("/-/login", map[string]any{}).want(t, 200)
	root.post("/-/admin/users/"+id+"/grant-admin").want(t, 200)
	r.get("/-/admin").want(t, 200)
	root.post("/-/admin/users/"+id+"/delete").want(t, 200)
	r.assert("/-/login", map[string]any{}).want(t, 422)

	// The name stays reserved.
	code := lastSegment(root.post("/-/invites", "note", "x").secret(t))
	c.browser().create("/-/signup", map[string]any{"kind": "invite", "code": code, "username": "amy"}).want(t, 422, "taken")

	root.get("/-/admin/audit").want(t, 200, "user.recovery-link", "user.suspend", "user.grant-admin", "user.delete", "invite.create", "admin.setup")
}

func TestReauth(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	db := openDB(t, c)
	if _, err := db.Exec("UPDATE sessions SET passkey_at = 1"); err != nil {
		t.Fatal(err)
	}
	if p := root.post("/-/admin/settings", "name", "x"); p.path == "/-/admin/settings" && p.status != 422 {
		t.Fatalf("settings: %d %s", p.status, p.path)
	}
	for _, path := range []string{"/-/invites", "/-/settings/codes", "/-/settings/tokens"} {
		if p := root.post(path, "note", "x", "days", "1", "name", "n", "scope", "repo:read"); p.path != "/-/reauth" {
			t.Errorf("%s worked without a recent passkey check: %s", path, p.path)
		}
	}
	root.assert("/-/reauth", map[string]any{"next": "//evil.example"}).want(t, 200, `"next":"/"`)
	root.post("/-/invites", "note", "x").secret(t)
}

func TestKeysAndTokens(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJ4bAoG1cXpHQAA2dy2zJwcRkQZ1vKqFsYf6tCVcQ0kv amy@laptop"
	amy.post("/-/settings/keys", "key", key).want(t, 200, "amy@laptop", "SHA256:")
	root.post("/-/settings/keys", "key", key).want(t, 422, "already registered")
	for _, bad := range []string{"", "nope", `command="x" ` + key, key + "\n" + key} {
		root.post("/-/settings/keys", "key", bad).want(t, 422)
	}
	tok := amy.post("/-/settings/tokens", "name", "ci", "scope", "repo:read", "days", "30").secret(t)
	if !strings.HasPrefix(tok, "outcast_") {
		t.Errorf("token %q", tok)
	}
	amy.post("/-/settings/tokens", "name", "ci", "scope", "admin", "days", "30").want(t, 422)

	// Users cannot touch each other's keys.
	id := regexp.MustCompile(`/-/settings/keys/(\w+)/remove`).FindStringSubmatch(amy.get("/-/settings").body)[1]
	root.post("/-/settings/keys/"+id+"/remove").want(t, 404)
	amy.post("/-/settings/keys/"+id+"/remove").want(t, 200)

	// Nothing secret is stored in the clear.
	var n int
	if err := openDB(t, c).QueryRow("SELECT COUNT(*) FROM access_tokens WHERE hash LIKE 'outcast_%'").Scan(&n); err != nil || n != 0 {
		t.Errorf("token stored in the clear: %d %v", n, err)
	}
}

func TestCrossSiteRequestsRefused(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	req, _ := http.NewRequest("POST", c.url+"/-/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	res, err := root.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	root.get("/-/admin").want(t, 200) // still signed in
	if res.StatusCode == 200 {
		t.Errorf("cross-site logout: %d", res.StatusCode)
	}
}

func TestAdminLinkForLockouts(t *testing.T) {
	c := startCast(t, nil)
	c.admin()
	link, err := app.AdminLink(t.Context(), c.cfg, slog.New(slog.DiscardHandler)) // while the server runs
	if err != nil {
		t.Fatal(err)
	}
	b := c.browser()
	b.signup("setup", lastSegment(link), "rescue")
	b.get("/-/admin").want(t, 200)
}

func TestEmailInDevelopment(t *testing.T) {
	c := startCast(t, map[string]string{"CAST_DEV": "true"})
	root := c.admin()
	root.post("/-/settings/emails", "email", "root@example.com").want(t, 200, "not confirmed")
	find := func(kind string) string {
		re := regexp.MustCompile(`/-/` + kind + `/(\w{52})`)
		var m []string
		c.eventually(kind+" mail", func() bool { m = re.FindStringSubmatch(c.log.String()); return m != nil })
		return m[0]
	}
	// An unconfirmed address cannot recover the account.
	c.browser().post("/-/recover/email", "email", "root@example.com").want(t, 200, "If that address")
	verify := find("verify-email")
	// Only the owner can confirm it, and trying does not use the link up.
	root.invite("amy").post(verify).want(t, 404)
	if strings.Contains(c.log.String(), "Recover your account") {
		t.Fatal("recovery mail sent to an unconfirmed address")
	}
	if p := root.post(verify).want(t, 200); strings.Contains(p.body, "not confirmed") {
		t.Fatal("address not confirmed")
	}
	c.browser().post("/-/recover/email", "email", "ROOT@example.com").want(t, 200, "If that address")
	r := c.browser()
	r.post(find("recover")).want(t, 200, "finish recovering")
}

func TestSettingsPersist(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	root.post("/-/admin/settings", "name", "Kelp", "users_can_invite", "on", "invite_days", "3").want(t, 200, "Kelp")
	form := []string{"max_orgs_per_user", "3", "max_repos_per_user", "5", "max_mb_per_user", "10",
		"max_mb_per_repo", "10", "max_push_mb", "5", "git_procs", "2", "git_procs_per_repo", "1", "git_queue", "9", "git_queue_seconds", "60", "git_run_seconds", "60"}
	root.post("/-/admin/limits", form...).want(t, 200, `value="9"`)
	root.post("/-/admin/limits", "git_queue", "9").want(t, 422)
	c.stop()
	c.start()
	amy := root.invite("amy")
	amy.get("/").want(t, 200, "Kelp")
	amy.post("/-/invites", "note", "friend").secret(t)
}

func TestAdminUserPage(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	m := amy.machine("amy")
	m.newRepo("secret", "private")
	m.newRepo("open", "public")
	id := root.userID("amy")
	page := "/-/admin/users/" + id
	amy.get(page).want(t, 404)
	c.browser().get(page).want(t, 404)
	root.get("/-/admin/users/nobody").want(t, 404)
	root.get(page).want(t, 200, "2 repos", "Make admin", "Suspend", "Create link")
	root.post(page+"/limits", "max_repos", "7", "max_mb", "").want(t, 200, `value="7"`)
	repos := root.get("/-/admin/repos").want(t, 200, "amy/secret", `href="/amy/open"`)
	lacks(t, "the list of repos", repos, `href="/amy/secret"`)

	// Whoever gives up being an admin lands on a page they can still see.
	root.post(page+"/grant-admin").want(t, 200, "Remove admin")
	if p := amy.post(page+"/revoke-admin").want(t, 200); p.path != "/" {
		t.Errorf("landed on %s", p.path)
	}
	amy.get(page).want(t, 404)
	root.post(page+"/delete").want(t, 200)
	root.get(page).want(t, 404)
}
