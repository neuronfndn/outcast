package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// gitUser is a user with a machine: an SSH key, a token and working copies.
type gitUser struct {
	*browser
	name  string
	home  string
	token string
}

func (b *browser) machine(name string) *gitUser {
	b.t.Helper()
	u := &gitUser{browser: b, name: name, home: b.t.TempDir()}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, name)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(u.home, "key"), pem.EncodeToMemory(block), 0o600); err != nil {
		b.t.Fatal(err)
	}
	sp, _ := ssh.NewPublicKey(pub)
	b.post("/-/settings/keys", "name", name, "key", string(ssh.MarshalAuthorizedKey(sp))[:len(ssh.MarshalAuthorizedKey(sp))-1]).want(b.t, 200)
	u.token = b.newToken("repo:write")
	return u
}

func (b *browser) newToken(scope string) string {
	b.t.Helper()
	return b.post("/-/settings/tokens", "name", "t", "scope", scope, "days", "1").secret(b.t)
}

func (c *cast) sshURL(repo string) string {
	return "ssh://git@" + c.env["CAST_SSH_ADDR"] + "/" + repo + ".git"
}

func (c *cast) httpURL(repo, token string) string {
	u, _ := url.Parse(c.url)
	if token != "" {
		u.User = url.UserPassword("x", token)
	}
	return u.String() + "/" + repo + ".git"
}

func (u *gitUser) cmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = filepath.Join(u.home, dir)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + u.home, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=" + u.name, "GIT_AUTHOR_EMAIL=" + u.name + "@example.com",
		"GIT_COMMITTER_NAME=" + u.name, "GIT_COMMITTER_EMAIL=" + u.name + "@example.com",
		"GIT_SSH_COMMAND=ssh -F none -i " + filepath.Join(u.home, "key") + " -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR",
	}
	return cmd
}

func (u *gitUser) try(dir string, args ...string) (string, error) {
	out, err := u.cmd(context.Background(), dir, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (u *gitUser) git(dir string, args ...string) string {
	u.t.Helper()
	out, err := u.try(dir, args...)
	if err != nil {
		u.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// fails runs git and requires it to fail with a message.
func (u *gitUser) fails(want, dir string, args ...string) {
	u.t.Helper()
	out, err := u.try(dir, args...)
	if err == nil {
		u.t.Fatalf("git %s succeeded\n%s", strings.Join(args, " "), out)
	}
	if !strings.Contains(out, want) {
		u.t.Fatalf("git %s: missing %q in\n%s", strings.Join(args, " "), want, out)
	}
}

func (u *gitUser) write(dir, file, body string) {
	u.t.Helper()
	p := filepath.Join(u.home, dir, file)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		u.t.Fatal(err)
	}
}

func (u *gitUser) commit(dir, file, body, msg string) string {
	u.t.Helper()
	u.write(dir, file, body)
	u.git(dir, "add", "-A")
	u.git(dir, "commit", "-q", "-m", msg)
	return u.git(dir, "rev-parse", "HEAD")
}

func (u *gitUser) newRepo(name, visibility string) string {
	u.t.Helper()
	u.post("/-/repos", "name", name, "visibility", visibility).want(u.t, 200, "Clone")
	return u.name + "/" + name
}

func (c *cast) pushEvents() []string {
	c.t.Helper()
	rows, err := openDB(c.t, c).Query("SELECT payload FROM events WHERE type = 'repo.push' ORDER BY id")
	if err != nil {
		c.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestPushAndClone(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")

	amy.git("", "init", "-q", "-b", "main", "w")
	for i := range 5 {
		amy.commit("w", "f.txt", strings.Repeat("line\n", i+1), fmt.Sprintf("c%d", i))
	}
	amy.git("w", "tag", "-a", "v1", "-m", "v1")
	amy.git("w", "push", "-q", c.sshURL(r), "main", "v1")
	head := amy.git("w", "rev-parse", "HEAD")
	for name, u := range map[string]string{"ssh": c.sshURL(r), "http": c.httpURL(r, amy.token)} {
		amy.git("", "clone", "-q", u, "full-"+name)
		if got := amy.git("full-"+name, "rev-parse", "HEAD"); got != head {
			t.Errorf("%s: got %s", name, got)
		}
		amy.git("", "clone", "-q", "--depth=1", u, "shallow-"+name)
		if n := amy.git("shallow-"+name, "rev-list", "--count", "HEAD"); n != "1" {
			t.Errorf("%s: shallow clone has %s commits", name, n)
		}
		amy.git("", "clone", "-q", "--filter=blob:none", "--no-checkout", u, "partial-"+name)
		if n := amy.git("partial-"+name, "rev-list", "--objects", "--missing=print", "HEAD"); !strings.Contains(n, "?") {
			t.Errorf("%s: partial clone is not partial", name)
		}
		amy.git("partial-"+name, "checkout", "-q", "main") // fetches what is missing
		amy.git("", "-c", "protocol.version=0", "clone", "-q", u, "v0-"+name)
	}
	amy.commit("full-http", "g.txt", "x", "over http")
	amy.git("full-http", "push", "-q", "origin", "main", "main:refs/heads/topic")
	amy.git("full-http", "push", "-q", "origin", ":topic")
	if ev := c.pushEvents(); len(ev) != 3 {
		t.Errorf("events: %v", ev)
	}
	var left int
	if err := openDB(t, c).QueryRow("SELECT COUNT(*) FROM push_intents").Scan(&left); err != nil || left != 0 {
		t.Errorf("%d intents left, %v", left, err)
	}
}

func TestPrivateRepoIsInvisible(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	bob := root.invite("bob").machine("bob")
	r := amy.newRepo("secret", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a", "a", "a")
	amy.git("w", "push", "-q", c.sshURL(r), "main")

	anon := c.browser()
	paths := []string{"", "/settings", "/pulls", "/stacks", "/branches", "/tree/main", "/tree/main/a", "/commits/main", "/info/refs?service=git-upload-pack", "/info/refs?service=git-receive-pack", "/nothing", ".git"}
	for _, who := range []*browser{bob.browser, root, anon} { // not even the admin
		for _, p := range paths {
			real, fake := who.get("/amy/secret"+p), who.get("/amy/missing"+p)
			if real.status != fake.status || strings.ReplaceAll(real.body, "secret", "missing") != fake.body || real.status < 400 {
				t.Errorf("%s tells private from missing: %d %d", p, real.status, fake.status)
			}
		}
		for _, a := range []string{"rename", "visibility", "collaborators", "delete"} {
			who.post("/amy/secret/settings/"+a, "name", "x", "confirm", "secret").want(t, 404)
		}
	}
	bob.git("", "init", "-q", "-b", "main", "w")
	bob.commit("w", "b", "b", "b")
	for _, name := range []string{"amy/secret", "amy/missing"} {
		bob.fails("repo not found", "", "clone", c.sshURL(name), "x")
		bob.fails("repo not found", "w", "push", c.sshURL(name), "main")
		bob.fails("not found", "", "clone", c.httpURL(name, bob.token), "x")
		bob.fails("not found", "w", "push", c.httpURL(name, bob.token), "main")
		bob.fails("could not read Username", "", "clone", c.httpURL(name, ""), "x")
		bob.fails("Authentication failed", "", "clone", c.httpURL(name, "outcast_wrong"), "x")
	}

	// Read access, then write access.
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "read").want(t, 200, "bob")
	bob.git("", "clone", "-q", c.sshURL(r), "x")
	bob.commit("x", "b", "b", "b")
	bob.fails("do not have write access", "x", "push", "origin", "main")
	bob.fails("do not have write access", "x", "push", c.httpURL(r, bob.token), "main")
	bob.get("/"+r+"/settings").want(t, 403)
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	bob.git("x", "push", "-q", "origin", "main")
	bob.commit("x", "b", "c", "c")
	bob.fails("write access", "x", "push", c.httpURL(r, bob.newToken("repo:read")), "main")
	amy.post("/"+r+"/settings/remove-collaborator", "user_id", root.userID("bob")).want(t, 200)
	bob.fails("repo not found", "x", "fetch", "origin")
}

func TestPublicRepo(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	r := amy.newRepo("open", "public")
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a", "a", "a")
	amy.git("w", "push", "-q", c.httpURL(r, amy.token), "main")
	bob.git("", "clone", "-q", c.httpURL(r, ""), "x")
	bob.commit("x", "b", "b", "b")
	bob.fails("could not read Username", "x", "push", "origin", "main")
	bob.fails("write access", "x", "push", c.sshURL(r), "main")

	id := repoID(t, c, "open")
	root.post("/-/admin/repos/"+id+"/disable").want(t, 200)
	bob.fails("disabled this repo", "", "clone", c.sshURL(r), "y")
	root.post("/-/admin/repos/"+id+"/enable").want(t, 200)
	bob.git("", "clone", "-q", c.sshURL(r), "y")
	root.post("/-/admin/users/"+root.userID("amy")+"/suspend").want(t, 200)
	bob.fails("repo not found", "", "clone", c.sshURL(r), "z")
	amy.fails("Permission denied", "w", "push", c.sshURL(r), "main")
	amy.fails("Authentication failed", "w", "push", c.httpURL(r, amy.token), "main")
}

func repoID(t *testing.T, c *cast, name string) (id string) {
	t.Helper()
	if err := openDB(t, c).QueryRow("SELECT id FROM repos WHERE name = ?", name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (c *cast) repoDir(id string) string {
	return filepath.Join(c.cfg.DataDir, "repos", id[:2], id+".git")
}

func TestServerRefsAreProtected(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	head := amy.commit("w", "a", "a", "a")
	amy.git("w", "push", "-q", c.sshURL(r), "main")
	for _, ref := range []string{"refs/outcast/pulls/1", "refs/outcast", "refs/notes/x", "refs/pull/1/head", "refs/x"} {
		for _, u := range []string{c.sshURL(r), c.httpURL(r, amy.token)} {
			amy.fails("rejected", "w", "push", u, "main:"+ref)
		}
	}
	// One bad ref rejects the whole push.
	amy.fails("rejected", "w", "push", c.sshURL(r), "main:refs/heads/ok", "main:refs/notes/x")
	// The server's own refs are neither listed nor deletable.
	dir := c.repoDir(repoID(t, c, "kelp"))
	if out, err := exec.Command("git", "-C", dir, "update-ref", "refs/outcast/pulls/1", head).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if ls := amy.git("w", "ls-remote", c.sshURL(r)); strings.Contains(ls, "outcast") || strings.Contains(ls, "ok") {
		t.Errorf("listed: %s", ls)
	}
	amy.fails("", "w", "push", c.sshURL(r), ":refs/outcast/pulls/1")
	if out, _ := exec.Command("git", "-C", dir, "rev-parse", "refs/outcast/pulls/1").Output(); strings.TrimSpace(string(out)) != head {
		t.Error("server ref was deleted")
	}
}

func TestRenameAndDelete(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	for _, bad := range []string{"", ".", "..", "a/b", "-x", ".git", "a.git", "KELP", "a b", "../x", strings.Repeat("a", 101)} {
		amy.post("/-/repos", "name", bad).want(t, 422)
	}
	dir := c.repoDir(repoID(t, c, "kelp"))
	amy.post("/"+r+"/settings/rename", "name", "Moss").want(t, 200)
	amy.get("/amy/kelp").want(t, 404)
	amy.get("/amy/moss").want(t, 200)
	amy.post("/amy/moss/settings/delete", "confirm", "no").want(t, 422)
	amy.post("/amy/moss/settings/delete", "confirm", "Moss").want(t, 200)
	amy.get("/amy/moss").want(t, 404)
	amy.newRepo("moss", "private") // the name is free at once
	c.eventually("data to be deleted", func() bool { _, err := os.Stat(dir); return os.IsNotExist(err) })
}

// A new repo can start with files, in a commit that Git takes like any other.
func TestNewRepoStartsWithFiles(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	form := []string{"visibility", "public", "description", "Holds on tight", "readme", "on", "ignore", "go"}
	for _, bad := range []string{"../ignore/go", "MIT", "/etc/passwd"} {
		amy.post("/-/repos", append(form, "name", "kelp", "license", bad)...).want(t, 422, "from the lists")
	}
	amy.get("/amy/kelp").want(t, 404) // and no half of it stays
	amy.post("/-/repos", append(form, "name", "kelp", "license", "mit")...).want(t, 200, "README.md", "LICENSE", ".gitignore")
	amy.get("/amy?tab=repos").want(t, 200, "Holds on tight")

	amy.git("", "clone", "-q", c.sshURL("amy/kelp"), "kelp")
	amy.git("kelp", "fsck", "--strict")
	if got := amy.git("kelp", "log", "--format=%an %s %D"); !strings.Contains(got, "amy First commit") || !strings.Contains(got, "origin/main") {
		t.Errorf("the log says %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(amy.home, "kelp/README.md")); string(b) != "# kelp\n\nHolds on tight\n" {
		t.Errorf("the README says %q", b)
	}
	amy.commit("kelp", "main.go", "package main\n", "More")
	amy.git("kelp", "push", "-q")

	// Without any files it is empty, and takes a repo that exists already.
	amy.post("/-/repos", "name", "moss", "visibility", "private").want(t, 200, "Nothing here yet")
	amy.git("kelp", "push", "-q", c.sshURL("amy/moss"), "main")
}

func TestQuotas(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	noise := make([]byte, 3<<20)
	rand.Read(noise)
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "noise", string(noise), "big")

	limits := func(repos, mb string) {
		t.Helper()
		root.post("/-/admin/users/"+root.userID("amy")+"/limits", "max_repos", repos, "max_mb", mb).want(t, 200)
	}
	limits("1", "2")
	amy.post("/-/repos", "name", "second").want(t, 422, "limit of 1")
	amy.fails("storage limit", "w", "push", c.sshURL(r), "main")
	limits("", "")
	save := func(push string) {
		t.Helper()
		root.post("/-/admin/limits", "max_orgs_per_user", "3", "max_repos_per_user", "5", "max_mb_per_user", "100", "max_mb_per_repo", "100",
			"max_push_mb", push, "git_procs", "2", "git_procs_per_repo", "1", "git_queue", "9", "git_queue_seconds", "60", "git_run_seconds", "60").want(t, 200)
	}
	save("1")
	amy.fails("", "w", "push", c.sshURL(r), "main")
	amy.fails("", "w", "push", c.httpURL(r, amy.token), "main")
	save("50")
	amy.git("w", "push", "-q", c.httpURL(r, amy.token), "main")
	if len(c.pushEvents()) != 1 {
		t.Error("rejected pushes made events")
	}
}

// A crash after refs moved but before the event was written must not lose it.
func TestCrashBetweenRefsAndEvent(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	head := amy.commit("w", "a", "a", "a")
	amy.git("w", "push", "-q", c.sshURL(r), "main")
	c.stop()

	d := openDB(t, c)
	zero := strings.Repeat("0", 40)
	intent := func(id, ref, old, new string, at int64) {
		t.Helper()
		b, _ := json.Marshal([]map[string]string{{"ref": ref, "old": old, "new": new}})
		if _, err := d.Exec("INSERT INTO push_intents VALUES (?, ?, 'u', ?, 0, ?)", id, repoID(t, c, "kelp"), string(b), at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	intent("moved", "refs/heads/main", zero, head, now)
	intent("never", "refs/heads/other", zero, head, now-3600)
	intent("maybe", "refs/heads/later", zero, head, now)
	c.start()
	c.eventually("the lost event", func() bool { return len(c.pushEvents()) == 2 })
	if e := c.pushEvents()[1]; !strings.Contains(e, `"moved"`) {
		t.Errorf("event %s", e)
	}
	c.eventually("intents to settle", func() bool {
		var s string
		return d.QueryRow("SELECT group_concat(id) FROM push_intents").Scan(&s) == nil && s == "maybe"
	})
}

func TestConcurrentPushes(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	amy.commit("w", "a", "a", "a")
	amy.git("w", "push", "-q", c.sshURL(r), "main")
	const n = 12
	var wg sync.WaitGroup
	for i := range n {
		dir := fmt.Sprintf("c%d", i)
		amy.git("", "clone", "-q", filepath.Join(amy.home, "w"), dir)
		amy.commit(dir, dir, dir, dir)
		remote := c.sshURL(r)
		if i%2 == 0 {
			remote = c.httpURL(r, amy.token)
		}
		wg.Go(func() {
			if out, err := amy.try(dir, "push", "-q", remote, "main:"+dir); err != nil {
				t.Errorf("push %d: %s", i, out)
			}
		})
	}
	wg.Wait()
	if ev := c.pushEvents(); len(ev) != n+1 {
		t.Errorf("%d events", len(ev))
	}
}

// A client that vanishes in the middle of a push leaves nothing behind.
func TestAbortedPushCleansUp(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	dir := c.repoDir(repoID(t, c, "kelp"))
	incoming := func() bool { m, _ := filepath.Glob(filepath.Join(dir, "objects", "*incoming*")); return len(m) > 0 }

	line := strings.Repeat("0", 40) + " " + strings.Repeat("a", 40) + " refs/heads/main\x00report-status"
	half := fmt.Sprintf("%04x%s0000PACK\x00\x00\x00\x02\x00\x00\x00\x09\x95", len(line)+4, line)

	for name, start := range map[string]func(ctx context.Context, body io.Reader) error{
		"http": func(ctx context.Context, body io.Reader) error {
			req, _ := http.NewRequestWithContext(ctx, "POST", c.httpURL(r, amy.token)+"/git-receive-pack", body)
			req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
			_, err := http.DefaultClient.Do(req)
			return err
		},
		"ssh": func(ctx context.Context, body io.Reader) error {
			cmd := amy.ssh(ctx, "git-receive-pack '"+r+".git'")
			in, _ := cmd.StdinPipe()
			go io.Copy(in, body)
			return cmd.Run()
		},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		pr, pw := io.Pipe()
		done := make(chan struct{})
		go func() { start(ctx, pr); close(done) }()
		go io.WriteString(pw, half) // and then nothing more
		c.eventually(name+": the upload to start", incoming)
		root.get("/-/admin").want(t, 200, "1 heavy")
		cancel()
		c.eventually(name+": the quarantine to be removed", func() bool { return !incoming() })
		c.eventually(name+": the process to end", func() bool { return strings.Contains(root.get("/-/admin").body, "0 heavy") })
		pw.Close() // the HTTP client waits for its body before it returns
		<-done
	}
	if ev := c.pushEvents(); len(ev) != 0 {
		t.Errorf("events: %v", ev)
	}
}

func (u *gitUser) ssh(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "ssh", "-F", "none", "-i", filepath.Join(u.home, "key"), "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-p", strings.Split(u.env["CAST_SSH_ADDR"], ":")[1], "git@127.0.0.1", command)
}

func TestHostilePaths(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy").machine("amy")
	amy.newRepo("kelp", "private")
	for _, p := range []string{"/..%2f..%2fetc/passwd", "/amy/..%2f..%2fcast.db", "/amy/kelp%00", "/amy/--help/info/refs?service=git-upload-pack",
		"/%2e%2e/%2e%2e/info/refs?service=git-upload-pack", "/amy/kelp/objects/info/packs", "/amy/kelp/HEAD", "/-/static/..%2fhttpd.go", "/amy/kelp/config"} {
		if g := amy.get(p); g.status < 400 {
			t.Errorf("%s: %d", p, g.status)
		}
	}
	amy.get("/amy/kelp/info/refs?service=git-upload-archive").want(t, 403)
	amy.get("/amy/kelp/info/refs?service=--help").want(t, 403)
	for _, cmd := range []string{"id", "git-upload-pack --help", "git-upload-pack '../../cast.db'", "git-upload-pack 'amy/kelp' --exec=id", "git-upload-archive 'amy/kelp'"} {
		raw, err := amy.ssh(t.Context(), cmd).CombinedOutput()
		if err == nil {
			t.Errorf("%q succeeded", cmd)
		}
		if out := string(raw); !strings.Contains(out, "only git clone") && !strings.Contains(out, "not found") {
			t.Errorf("%q: %s", cmd, out)
		}
	}
}
