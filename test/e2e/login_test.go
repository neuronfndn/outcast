package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// laptop is a machine with only the outcast program and Git: no keys, no
// tokens. A script plays its browser and writes down what it should open.
type laptop struct {
	*gitUser
	opened string
	env    []string
}

func (b *browser) laptop(name string) *laptop {
	home := b.t.TempDir()
	l := &laptop{gitUser: &gitUser{browser: b, name: name, home: home}, opened: filepath.Join(home, "opened")}
	script := filepath.Join(home, "browser.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf %s \"$1\" > \"$0.new\" && mv \"$0.new\" "+l.opened+"\n"), 0o755); err != nil {
		b.t.Fatal(err)
	}
	l.env = []string{"OUTCAST_CONFIG_DIR=" + filepath.Join(home, "outcast"), "OUTCAST_KEYCHAIN=off", "OUTCAST_TEST_PROGRAM=1", "BROWSER=" + script}
	return l
}

func (l *laptop) start(dir string, args ...string) (*exec.Cmd, *syncBuffer) {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	l.t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Dir, cmd.Env = filepath.Join(l.home, dir), append(l.cmd(ctx, dir).Env, l.env...)
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		l.t.Fatal(err)
	}
	return cmd, out
}

// oc runs the outcast program. ok says whether it should succeed.
func (l *laptop) oc(ok bool, dir string, args ...string) string {
	l.t.Helper()
	cmd, out := l.start(dir, args...)
	if err := cmd.Wait(); (err == nil) != ok {
		l.t.Fatalf("outcast %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out.String()
}

func (l *laptop) tryGit(dir string, args ...string) (string, error) {
	cmd := l.cmd(context.Background(), dir, args...)
	cmd.Env = append(cmd.Env, l.env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (l *laptop) mustGit(dir string, args ...string) string {
	l.t.Helper()
	out, err := l.tryGit(dir, args...)
	if err != nil {
		l.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// fields are the hidden inputs of a page's form.
func (p page) fields() (kv []string) {
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)"`).FindAllStringSubmatch(p.body, -1) {
		kv = append(kv, m[1], strings.NewReplacer("&amp;", "&", "&#43;", "+", "&#39;", "'", "&#34;", `"`).Replace(m[2]))
	}
	return kv
}

// login signs the laptop in through the browser of its owner.
func (l *laptop) login(args ...string) string {
	l.t.Helper()
	os.Remove(l.opened)
	cmd, out := l.start("", append(append([]string{"login"}, args...), l.url)...)
	var to string
	l.eventually("the browser opens", func() bool {
		b, err := os.ReadFile(l.opened)
		to = strings.TrimPrefix(string(b), l.url)
		return err == nil
	})
	p := l.get(to).want(l.t, 200, "Sign it in")
	l.post("/-/oauth/authorize", append(p.fields(), "answer", "allow")...).want(l.t, 200, "That machine is signed in")
	if err := cmd.Wait(); err != nil {
		l.t.Fatalf("login: %v\n%s", err, out)
	}
	return out.String()
}

func (l *laptop) stored() map[string]string {
	l.t.Helper()
	b, err := os.ReadFile(filepath.Join(l.home, "outcast", "logins.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	var all map[string]string
	json.Unmarshal(b, &all)
	raw, _ := base64.StdEncoding.DecodeString(all[l.url])
	out := map[string]string{}
	json.Unmarshal(raw, &out)
	return out
}

func TestLoginProgram(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	owner := root.invite("amy")
	l := owner.laptop("amy")
	repo := owner.machine("amy").project("kelp", "private")

	if out := l.oc(true, "", "status"); !strings.Contains(out, "not signed in anywhere") {
		t.Error(out)
	}
	if out := l.login("--name", "Amy's laptop"); !strings.Contains(out, "Signed in to "+c.url+" as amy") {
		t.Error(out)
	}
	if out := l.oc(true, "", "status"); !strings.Contains(out, "signed in as amy on “Amy's laptop”, read and push") {
		t.Error(out)
	}
	for _, f := range []string{"casts.json", "logins.json"} {
		if st, err := os.Stat(filepath.Join(l.home, "outcast", f)); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st, err)
		}
	}
	owner.get("/-/settings").want(t, 200, "Amy&#39;s laptop", "Read and write · Signed in on", "Last used")
	owner.get("/").want(t, 200, "was signed in to your account")

	// Plain Git works, without anything in the address or the config.
	l.mustGit("", "clone", "-q", c.httpURL(repo, ""), "kelp")
	if b, _ := os.ReadFile(filepath.Join(l.home, "kelp/.git/config")); bytes.Contains(b, []byte("outcast_")) {
		t.Error("a token ended up in the repo")
	}
	l.commit("kelp", "a.txt", "a\n", "Add a\n\nBecause.")
	l.mustGit("kelp", "push", "-q", "origin", "main")

	// Tokens renew themselves, also when several commands need that at once.
	before := l.stored()
	c.exec("UPDATE machine_tokens SET expires_at = 1")
	if out, err := l.tryGit("kelp", "fetch"); err == nil {
		t.Errorf("an expired token worked: %s", out) // the program could not know
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if out, err := l.tryGit("kelp", "fetch"); err != nil {
				t.Errorf("fetch: %v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	if after := l.stored(); after["refresh"] == before["refresh"] || after["access"] == before["access"] {
		t.Error("nothing was renewed")
	}

	// Signing in again replaces the machine. Signing it out in the browser
	// takes effect right away.
	l.login("--name", "Renamed", "--read-only")
	page := owner.get("/-/settings").want(t, 200, "Renamed")
	lacks(t, "settings", page, "Amy&#39;s laptop")
	l.commit("kelp", "b.txt", "b\n", "Add b")
	if out, err := l.tryGit("kelp", "push", "origin", "main"); err == nil {
		t.Errorf("pushed with read access: %s", out)
	}
	l.mustGit("kelp", "fetch")
	id := regexp.MustCompile(`/-/settings/machines/([a-z0-9]+)/remove`).FindStringSubmatch(page.body)[1]
	root.post("/-/settings/machines/"+id+"/remove").want(t, 404)
	l.mustGit("kelp", "fetch")
	owner.post("/-/settings/machines/"+id+"/remove").want(t, 200)
	l.tryGit("kelp", "fetch") // finds out
	if out, err := l.tryGit("kelp", "fetch"); err == nil || !strings.Contains(out, "outcast login "+c.url) {
		t.Errorf("a signed-out machine: %v\n%s", err, out)
	}
	if out := l.oc(false, "", "status"); !strings.Contains(out, "signed out") {
		t.Error(out)
	}

	l.login()
	l.oc(true, "", "logout")
	lacks(t, "settings", owner.get("/-/settings").want(t, 200, "None yet"), "Renamed")
	if b, _ := os.ReadFile(filepath.Join(l.home, ".gitconfig")); bytes.Contains(b, []byte("credential")) {
		t.Errorf("Git still asks: %s", b)
	}
	l.oc(false, "", "logout")
	l.oc(false, "", "login", "http://cast.example.com")
	l.oc(false, "", "nonsense")
}

func TestLoginByCode(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	start := func() (*exec.Cmd, *syncBuffer, string) {
		l := amy.laptop("amy")
		cmd, out := l.start("", "login", "-code", "-name", "<b>server</b>", c.url)
		re, code := regexp.MustCompile(`[A-Z]{4}-[A-Z]{4}`), ""
		c.eventually("a code", func() bool { code = re.FindString(out.String()); return code != "" })
		return cmd, out, code
	}
	cmd, out, code := start()
	other, otherOut, otherCode := start() // both at once, as programs only look every few seconds
	amy.get("/-/device").want(t, 200, "Type the code")
	amy.post("/-/device/answer", "code", otherCode, "answer", "deny").want(t, 200, "did not get into")
	amy.post("/-/device", "code", "BBBB-BBBB").want(t, 422, "not right")
	p := amy.post("/-/device", "code", " "+strings.ToLower(code)+" ").want(t, 200, "&lt;b&gt;server", "Did someone send you this code?", "127.0.0.1", "Read and push")
	amy.post("/-/device/answer", append(p.fields(), "answer", "allow")...).want(t, 200, "That machine is signed in")
	amy.post("/-/device/answer", append(p.fields(), "answer", "allow")...).want(t, 422)
	if err := cmd.Wait(); err != nil || !strings.Contains(out.String(), "as amy") {
		t.Fatalf("%v\n%s", err, out)
	}

	if err := other.Wait(); err == nil || !strings.Contains(otherOut.String(), "you refused") {
		t.Fatalf("%v\n%s", err, otherOut)
	}

	// Saying yes takes a recent passkey check, and signed-out people come back
	// here after they signed in.
	c.exec("UPDATE sessions SET passkey_at = 1")
	if p := amy.get("/-/device"); p.path != "/-/reauth" {
		t.Errorf("went to %s", p.path)
	}
	amy.post("/-/device/answer", "code", "BBBB-BBBB", "answer", "allow").want(t, 200, "Confirm it is you")
	c.browser().get("/-/device").want(t, 200, `name="next" value="/-/device"`)
}

// TestOAuth is about programs that do not play by the rules.
func TestOAuth(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	raw := func(path string, kv ...string) (int, map[string]any) {
		t.Helper()
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		res, err := http.PostForm(c.url+path, v)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		b, _ := io.ReadAll(res.Body)
		if json.Unmarshal(b, &out) != nil {
			t.Fatalf("%s: %s", path, b)
		}
		return res.StatusCode, out
	}
	refused := func(want string, kv ...string) {
		t.Helper()
		if st, out := raw("/-/oauth/token", kv...); st != 400 || out["error"] != want || out["access_token"] != nil {
			t.Errorf("%v: %d %v, want %s", kv, st, out, want)
		}
	}
	works := func(token any, want bool) {
		t.Helper()
		req, _ := http.NewRequest("GET", c.url+"/-/oauth/me", nil)
		req.Header.Set("Authorization", "Bearer "+token.(string))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if (res.StatusCode == 200) != want {
			t.Errorf("token: status %d, want it to work: %v", res.StatusCode, want)
		}
	}

	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	const back = "http://127.0.0.1:9/cb"
	query := func(change ...string) string {
		v := url.Values{"response_type": {"code"}, "client_id": {"git"}, "redirect_uri": {back}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"s&t"}}
		for i := 0; i < len(change); i += 2 {
			v.Set(change[i], change[i+1])
		}
		return "/-/oauth/authorize?" + v.Encode()
	}
	amy.http.CheckRedirect = func(req *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	amy.get(query()).want(t, 200, "a Git login helper", "Unnamed machine")
	for _, bad := range [][]string{
		{"redirect_uri", "https://evil.example/cb"}, {"redirect_uri", "http://127.0.0.1.evil.example/"}, {"redirect_uri", "http://127.0.0.1@evil.example/"},
		{"redirect_uri", "http://localhost:9/"}, {"redirect_uri", "javascript:alert(1)"}, {"redirect_uri", ""}, {"redirect_uri", back + "?x=1"},
		{"client_id", "other"}, {"code_challenge", ""}, {"code_challenge", "short"}, {"code_challenge_method", "plain"}, {"response_type", "token"},
		{"scope", "admin"}, {"machine", "a\nb"}, {"machine", strings.Repeat("x", 101)},
	} {
		amy.get(query(bad...)).want(t, 422, "not valid")
		amy.post("/-/oauth/authorize", "client_id", "git", "redirect_uri", back, "code_challenge", challenge, bad[0], bad[1], "answer", "allow")
	}
	if n := c.row("SELECT COUNT(*) FROM machine_logins WHERE redirect_uri != '" + back + "'"); n != "0" {
		t.Errorf("%s codes for other places", n)
	}

	code := func() string {
		t.Helper()
		v := url.Values{"client_id": {"git"}, "redirect_uri": {back}, "code_challenge": {challenge}, "state": {"s&t"}, "answer": {"allow"}}
		res, err := amy.http.Post(c.url+"/-/oauth/authorize", "application/x-www-form-urlencoded", strings.NewReader(v.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		to, _ := url.Parse(res.Header.Get("Location"))
		q := to.Query()
		if to.Host != "127.0.0.1:9" || q.Get("state") != "s&t" || q.Get("iss") != c.url || q.Get("code") == "" {
			t.Fatalf("redirected to %s", to)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' http://127.0.0.1:9;") {
			t.Errorf("CSP: %s", csp)
		}
		return q.Get("code")
	}
	with := func(code string, change ...string) []string {
		return append([]string{"grant_type", "authorization_code", "client_id", "git", "code", code, "redirect_uri", back, "code_verifier", verifier}, change...)
	}
	// A wrong guess uses the code up.
	for _, bad := range [][]string{{"code_verifier", "wrong"}, {"redirect_uri", "http://127.0.0.1:10/cb"}} {
		x := code()
		refused("invalid_grant", with(x, bad...)...)
		refused("invalid_grant", with(x)...)
	}
	x := code()
	refused("invalid_grant", with(x, "client_id", "outcast")...)
	c.exec("UPDATE machine_logins SET expires_at = 1")
	refused("invalid_grant", with(x)...)
	refused("unsupported_grant_type", "grant_type", "password")
	refused("invalid_grant", "grant_type", "refresh_token", "client_id", "git", "refresh_token", "")

	// A code that comes twice signs the machine out again.
	x = code()
	_, first := raw("/-/oauth/token", with(x)...)
	works(first["access_token"], true)
	works(first["refresh_token"], false)
	refused("invalid_grant", with(x)...)
	works(first["access_token"], false)

	renew := func(g map[string]any) []string {
		return []string{"grant_type", "refresh_token", "client_id", "git", "refresh_token", g["refresh_token"].(string)}
	}
	_, one := raw("/-/oauth/token", with(code())...)
	raw("/-/oauth/token", renew(one)...)
	c.exec("UPDATE machines SET renewed_at = renewed_at - 3600")
	_, two := raw("/-/oauth/token", renew(one)...) // as if the answer got lost
	works(two["access_token"], true)
	works(one["access_token"], true) // for a push that is still running
	c.exec("UPDATE machines SET renewed_at = renewed_at - 3600")
	refused("invalid_grant", renew(one)...) // a copy
	works(two["access_token"], false)
	refused("invalid_grant", renew(two)...)
	if n := c.row("SELECT COUNT(*) FROM notices WHERE body LIKE '%old copy%'"); n != "1" {
		t.Errorf("%s notices", n)
	}

	// Suspending someone stops their machines too.
	_, g := raw("/-/oauth/token", with(code())...)
	c.exec("UPDATE users SET state = 'suspended' WHERE username = 'amy'")
	works(g["access_token"], false)
	refused("invalid_grant", renew(g)...)
	c.exec("UPDATE users SET state = 'active' WHERE username = 'amy'")
	works(g["access_token"], true)
	raw("/-/oauth/revoke", "token", g["refresh_token"].(string))
	works(g["access_token"], false)
	raw("/-/oauth/revoke", "token", "unknown")

	// Only hashes are stored.
	if n := c.row("SELECT COUNT(*) FROM machines WHERE length(refresh_hash) != 64"); n != "0" {
		t.Error("a refresh token is stored as it is")
	}

	// Another site cannot answer for a visitor.
	req, _ := http.NewRequest("POST", c.url+"/-/oauth/authorize", strings.NewReader(url.Values{"client_id": {"git"}, "redirect_uri": {back}, "code_challenge": {challenge}, "answer": {"allow"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := amy.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 422 {
		t.Errorf("cross-site: %d", res.StatusCode)
	}

	for range 40 {
		raw("/-/oauth/device_authorization", "client_id", "outcast")
	}
	if _, out := raw("/-/oauth/device_authorization", "client_id", "outcast"); out["error"] != "slow_down" {
		t.Errorf("no limit: %v", out)
	}
}

func TestPushOptions(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	owner := root.invite("amy")
	amy, bob := owner.machine("amy"), root.invite("bob").machine("bob")
	kelp := amy.project("kelp", "public")
	pulls := "/" + kelp + "/pulls"

	amy.git("kelp", "switch", "-q", "-c", "one")
	amy.commit("kelp", "one.txt", "1\n", "Add one\n\nWhy.")
	out := amy.git("kelp", "push", "-o", "title=A $(id) `id` title", "-o", "description=First *line*", "-o", "description=", "-o", "description=Second", "origin", "one")
	if !strings.Contains(out, "Opened push request #1 into main: "+c.url+pulls+"/1") {
		t.Fatal(out)
	}
	amy.get(pulls+"/1").want(t, 200, "A $(id) `id` title", "First <em>line</em>", "<p>Second</p>")
	amy.commit("kelp", "one.txt", "2\n", "More")
	if out := amy.git("kelp", "push", "-o", "push-request", "origin", "one"); !strings.Contains(out, "This updates push request #1") {
		t.Error(out)
	}

	// Problems never undo the push, and plain pushes say nothing.
	for _, x := range [][2]string{
		{"into=nowhere", "no branch named"}, {"titel=x", `does not know the option "titel"`}, {"repo=amy/secret", "cannot open one there"}, {"title=" + strings.Repeat("x", 300), "no push request"},
	} {
		name := strings.Split(x[0], "=")[0]
		amy.git("kelp", "switch", "-q", "-c", name, "main")
		amy.commit("kelp", name+".txt", "x\n", "Add "+name)
		if out := amy.git("kelp", "push", "-o", x[0], "origin", name); !strings.Contains(out, x[1]) {
			t.Errorf("%s: %s", x[0], out)
		}
		if amy.git("kelp", "ls-remote", "origin", name) == "" {
			t.Errorf("%s was not pushed", name)
		}
	}
	if out := amy.git("kelp", "push", "origin", "main:plain"); strings.Contains(out, "push request") {
		t.Error(out)
	}
	if out := amy.git("kelp", "push", "-o", "push-request", "origin", ":plain"); !strings.Contains(out, "no branch changed") {
		t.Error(out)
	}
	amy.get(pulls+"/2").want(t, 404)

	// From a fork it goes to the original.
	mine := bob.fork(kelp)
	bob.git("", "clone", "-q", c.sshURL(mine), "kelp")
	bob.git("kelp", "switch", "-q", "-c", "fix")
	bob.commit("kelp", "fix.txt", "x\n", "Fix it\n\nProperly.")
	if out := bob.git("kelp", "push", "-o", "push-request", "origin", "fix"); !strings.Contains(out, "Opened push request #2 into main: "+c.url+pulls+"/2") {
		t.Fatal(out)
	}
	bob.get(pulls+"/2").want(t, 200, "Fix it", "Properly.", mine)

	// The program does the same with less typing.
	l := owner.laptop("amy")
	l.login()
	l.mustGit("", "clone", "-q", c.httpURL(kelp, ""), "w")
	if out := l.oc(false, "w", "push"); !strings.Contains(out, "you are on main") {
		t.Error(out)
	}
	l.git("w", "switch", "-q", "-c", "two")
	l.commit("w", "two.txt", "2\n", "Add two")
	if out := l.oc(true, "w", "push", "--title", "Two; rm -rf /", "--description", "a\n\nb"); !strings.Contains(out, "Opened push request #3 into main") {
		t.Fatal(out)
	}
	amy.get(pulls+"/3").want(t, 200, "Two; rm -rf /", "<p>b</p>")
	hook := l.get("/-/static/commit-msg").want(t, 200)
	if err := os.WriteFile(filepath.Join(l.home, "w/.git/hooks/commit-msg"), []byte(hook.body), 0o755); err != nil {
		t.Fatal(err)
	}
	l.git("w", "switch", "-q", "-c", "stack", "main")
	l.commit("w", "s1.txt", "1\n", "Stack one")
	l.commit("w", "s2.txt", "2\n", "Stack two")
	if out := l.oc(true, "w", "push", "--stack"); !strings.Contains(out, "Opened a stack of push requests, starting with #4") {
		t.Fatal(out)
	}
	if out := l.oc(true, "w", "push"); !strings.Contains(out, "updates push request #4") && !strings.Contains(out, "up-to-date") {
		t.Error(out)
	}
	amy.get(pulls+"/5").want(t, 200, "Stack two")
}
