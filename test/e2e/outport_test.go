package e2e

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/pod"
)

// pack downloads a pod in the browser.
func (b *browser) pack() []byte {
	b.t.Helper()
	return []byte(b.post("/-/outport/pack").want(b.t, 200).body)
}

func openPod(t *testing.T, b []byte) *pod.File {
	t.Helper()
	f, err := pod.Open(bytes.NewReader(b), int64(len(b)))
	if err == nil {
		err = f.Check()
	}
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (b *browser) uploadPod(data []byte) page {
	b.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	f, _ := w.CreateFormFile("pod", "../../x.pod")
	f.Write(data)
	w.Close()
	return b.do("POST", "/-/outport/upload", w.FormDataContentType(), &body)
}

// land chooses things, and repos written as index, owner, name, access.
func (b *browser) land(things []string, repos ...[4]string) page {
	b.t.Helper()
	v := url.Values{}
	for _, x := range things {
		v.Set(x, "on")
	}
	for _, r := range repos {
		v.Add("repo", r[0])
		v.Set("owner-"+r[0], r[1])
		v.Set("name-"+r[0], r[2])
		v.Set("access-"+r[0], r[3])
	}
	return b.do("POST", "/-/outport/land", "application/x-www-form-urlencoded", strings.NewReader(v.Encode()))
}

// at finds a repo in a pod.
func at(t *testing.T, f *pod.File, name string) (string, pod.Repo) {
	t.Helper()
	for i, r := range f.Repos {
		if r.Owner+"/"+r.Name == name {
			return fmt.Sprint(i), r
		}
	}
	t.Fatalf("%s is not in the pod", name)
	return "", pod.Repo{}
}

func TestOutport(t *testing.T) {
	old := startCast(t, nil)
	root := old.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	kelp := amy.project("kelp", "private")
	amy.newRepo("empty", "public")
	amy.post("/-/orgs", "name", "reef").want(t, 200)
	amy.post("/-/repos", "owner", "reef", "name", "coral", "visibility", "private").want(t, 200)
	bobs := bob.project("mine", "private")
	amy.post("/amy/kelp/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	const pulls = "/amy/kelp/pulls"

	// #1 is merged, #2 is open and approved by bob, who also asks a question.
	push := func(u *gitUser, branch, title string) {
		t.Helper()
		u.git("kelp", "switch", "-q", "-c", branch, "main")
		u.commit("kelp", branch, branch+"\n", title)
		u.git("kelp", "push", "-q", "origin", branch)
		u.post(pulls, "source", branch, "target", "main", "title", title, "body", "For @bob").want(t, 200, title)
	}
	push(amy, "one", "First change")
	amy.merge(kelp, 1, "merge").want(t, 200, "Merged")
	push(amy, "two", "Second change")
	bob.post(pulls+"/2/comment", "body", "What about @amy and @root?").want(t, 200)
	bob.post(pulls+"/2/comment", "body", "Something awful").want(t, 200)
	amy.post(pulls+"/2/comment", "body", "My own words").want(t, 200)
	bob.post(pulls+"/2/review", "verdict", "approve", "body", "Nice", "head", amy.git("kelp", "rev-parse", "two")).want(t, 200)
	amy.stack(kelp, "pile", "a", "b") // #3 and #4
	awful := old.row("SELECT json_extract(i.value, '$.ID') FROM pulls p, json_each(p.data, '$.Items') i WHERE p.number = 2 AND json_extract(i.value, '$.Body') = 'Something awful'")
	old.exec("INSERT INTO hidden_comments (repo_id, comment_id, created_at) VALUES (?, ?, 1)", repoID(t, old, "kelp"), awful)
	amy.post("/-/settings/profile", "bio", "Likes the sea", "link", "https://example.com/amy").want(t, 200)
	amy.post("/-/settings/showcase", "kind", "link", "title", "My book", "url", "https://example.com/book").want(t, 200)
	amy.post(showcaseAdd, "kind", "pull", "ref", repoID(t, old, "kelp")+"/"+old.pull(kelp, 1, "id")).want(t, 200)

	file := amy.pack()
	f := openPod(t, file)
	if f.User.Name != "amy" || len(f.Repos) != 3 || f.Cast != old.url {
		t.Fatalf("%+v", f.Pod)
	}
	kelpAt, r := at(t, f, "amy/kelp")
	emptyAt, _ := at(t, f, "amy/empty")
	coralAt, _ := at(t, f, "reef/coral")
	if !r.Private || r.Pulls != 4 || len(r.People) != 2 || len(r.Hidden) != 1 {
		t.Errorf("%+v", r)
	}
	if bytes.Contains(file, []byte(bobs)) {
		t.Error("the pod has a repo of someone else")
	}
	old.browser().post("/-/outport/pack").want(t, 200, "Sign in")
	old.exec("UPDATE sessions SET passkey_at = 0 WHERE user_id = ?", root.userID("bob"))
	if p := bob.post("/-/outport/pack"); !strings.HasPrefix(p.path, "/-/reauth") {
		t.Errorf("packs without a fresh passkey: %s", p.path)
	}

	// On the new Cast, bob is someone else and amy's name is taken.
	c := startCast(t, nil)
	root = c.admin()
	root.invite("amy")
	mel, bob2, eve := root.invite("mel").machine("mel"), root.invite("bob"), root.invite("eve")
	c.browser().uploadPod(file).want(t, 200, "Sign in")
	mel.uploadPod([]byte("no pod")).want(t, 422, "not a pod")
	mel.uploadPod(bytes.Replace(file, []byte("Likes the sea"), []byte("Likes the tea"), 1)).want(t, 422, "not a pod")
	mel.uploadPod(file[:len(file)-100]).want(t, 422, "not a pod")
	mel.uploadPod(file).want(t, 200, "amy from "+f.Host(), "could not be asked", "amy/kelp", "reef/coral", "Likes the sea", "4 push requests")
	if p := eve.get("/-/outport").want(t, 200); strings.Contains(p.body, "kelp") {
		t.Error("someone else sees the pod")
	}
	eve.land(nil, [4]string{kelpAt, "", "kelp", "public"}).want(t, 422, "no pod")
	mel.land(nil).want(t, 422)
	mel.land(nil, [4]string{"99", "", "kelp", "public"}).want(t, 404)
	mel.land(nil, [4]string{kelpAt, "eve", "kelp", "public"}).want(t, 404)
	mel.land([]string{"profile", "links", "showcase", "keys"},
		[4]string{kelpAt, "", "kelp", "private"}, [4]string{emptyAt, "", "../x", "private"}, [4]string{coralAt, "", "coral", "private"}).
		want(t, 200, "/mel/kelp", "/mel/coral", "Repo names use")
	mel.filled("mel/kelp")
	mel.filled("mel/coral")
	mel.land(nil, [4]string{kelpAt, "", "kelp", "private"}).want(t, 200, "already a repo with that name")
	eve.get("/mel/kelp").want(t, 404)
	mel.get("/mel").want(t, 200, "Likes the sea", "example.com/amy", "My book", "First change")

	// The code and its history are the same, and nothing of the server came in
	// that was not looked at.
	mel.git("", "clone", "-q", c.sshURL("mel/kelp"), "kelp")
	if a, b := amy.git("kelp", "ls-remote", "origin", "refs/heads/*"), mel.git("kelp", "ls-remote", "origin", "refs/heads/*"); a != b {
		t.Errorf("branches differ:\n%s\n\n%s", a, b)
	}
	const landed = "/mel/kelp/pulls"
	p := mel.get(landed+"/2").want(t, 200, "Second change", "What about @amy and @root?", "My own words", "from "+f.Host(), "Not confirmed", "This was taken down")
	lacks(t, "landed push request", p, "Something awful", `href="/amy"`, `href="/root"`, `href="/bob"`)
	mel.get(landed+"/1").want(t, 200, "First change", "Merged")
	if got := c.row("SELECT COUNT(*) FROM pull_people WHERE user_id IN (?, ?)", root.userID("bob"), root.userID("amy")); got != "0" {
		t.Error("someone here is told about push requests that name others")
	}
	if got := c.pull("mel/kelp", 2, "author_id"); got != root.userID("mel") {
		t.Errorf("author is %s", got)
	}

	// The old approval is shown, but only one from here counts.
	mel.post("/mel/kelp/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	mel.post("/mel/kelp/settings/review-rule", "branch", "main", "approvals", "1").want(t, 200)
	head := mel.git("kelp", "rev-parse", "origin/two")
	mel.post(landed+"/2/merge", "method", "merge", "head", head).want(t, 422, "approval")
	bob2.post(landed+"/2/review", "verdict", "approve", "body", "", "head", head).want(t, 200)
	mel.merge("mel/kelp", 2, "merge").want(t, 200, "Merged")

	// All goes on as usual: edits, new push requests, the stack, and building
	// the index again.
	mel.post(landed+"/3/edit", "title", "Renamed", "body", "Now for @bob").want(t, 200, "Renamed", `href="/bob"`)
	mel.git("kelp", "switch", "-q", "-c", "five", "origin/main")
	mel.commit("kelp", "five", "5\n", "Fifth")
	mel.git("kelp", "push", "-q", "origin", "five")
	mel.post(landed, "source", "five", "target", "main", "title", "Fifth", "body", "").want(t, 200, "#5")
	before := c.row("SELECT json_group_array(data) FROM (SELECT data FROM pulls ORDER BY number)")
	c.stop()
	c.exec("DELETE FROM pulls")
	c.exec("DELETE FROM stacks")
	c.exec("UPDATE repos SET pulls_index = 0")
	c.start()
	c.eventually("the same index", func() bool {
		return c.row("SELECT json_group_array(data) FROM (SELECT data FROM pulls ORDER BY number)") == before
	})
	mel.post("/-/outport/discard").want(t, 200, "The .pod file from your other Cast")
	if left, _ := filepath.Glob(filepath.Join(c.env["CAST_DATA_DIR"], "pods", "*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}

	// The Cast itself knows its own pods.
	amy.uploadPod(file).want(t, 200, "amy from")
	amy.land(nil, [4]string{kelpAt, "", "kelp2", "private"}).want(t, 200)
	amy.filled("amy/kelp2")
	amy.get("/amy/kelp2/pulls/2").want(t, 200, "confirmed this when the repo came here")
	_, key, _ := ed25519.GenerateKey(nil)
	var fake bytes.Buffer
	if err := pod.NewWriter(&fake).Close(&pod.Pod{Cast: old.url, User: pod.User{Name: "bob"}}, key); err != nil {
		t.Fatal(err)
	}
	amy.uploadPod(fake.Bytes()).want(t, 422, "did not make it")
}

// evil makes a bundle with push requests that no Cast would write.
type evil struct {
	t   *testing.T
	dir string
}

func (e evil) git(in string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Stdin = e.dir, strings.NewReader(in)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.Output()
	if err != nil {
		e.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func (e evil) change(kind, prev, actor string, keep []string, actions ...string) string {
	e.t.Helper()
	var tree strings.Builder
	for i, a := range append(actions, `{"type":"`+kind+`","version":1}`) {
		name := fmt.Sprint(i)
		if i == len(actions) {
			name = "manifest"
		}
		fmt.Fprintf(&tree, "100644 blob %s\t%s\n", e.git(a, "hash-object", "-w", "--stdin"), name)
	}
	c := "tree " + e.git(tree.String(), "mktree") + "\n"
	if prev != "" {
		c += "parent " + prev + "\n"
	}
	for _, k := range keep {
		c += "parent " + k + "\n"
	}
	c += "author O <o@localhost> 1700000000 +0000\ncommitter O <o@localhost> 1700000000 +0000\n"
	if prev != "" {
		c += "outcast-prev " + prev + "\n"
	}
	return e.git(c+"outcast-actor "+actor+"\noutcast-repo elsewhere\n\nx\n", "hash-object", "-t", "commit", "-w", "--stdin")
}

func TestHostilePods(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	victim := root.userID("root")
	if victim == "" {
		victim = c.row("SELECT id FROM users WHERE is_admin = 1")
	}
	e := evil{t, t.TempDir()}
	e.git("", "init", "-q", "-b", "main", ".")
	e.git("", "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-q", "--allow-empty", "-m", "One")
	base := e.git("", "rev-parse", "HEAD")
	e.git("", "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-q", "--allow-empty", "-m", "Two")
	head := e.git("", "rev-parse", "HEAD")
	blob := e.git("hello", "hash-object", "-w", "--stdin")
	none := strings.Repeat("d", 40)
	both := []string{head, base}
	rev := `{"type":"revision","base":"` + base + `","head":"` + head + `","match":"branch"}`
	open := func(n int, more string) string {
		return fmt.Sprintf(`{"type":"open","number":%d,"title":"Pull %d","target":"main","source":"main"%s}`, n, n, more)
	}
	pull := func(oid, tip string) { e.git("", "update-ref", "refs/outcast/cobs/pull/"+oid, tip) }
	single := func(oid string) { pull(oid, oid) }

	// One that is fine but for its actors: a user of this Cast, and names that
	// are no names.
	good := e.change("pull", "", victim, both, open(1, `,"body":"@amy hello"`), rev)
	tip := e.change("pull", good, "strange", nil, `{"type":"review","verdict":"approve","revision":"`+good+`","body":"ok"}`)
	tip = e.change("pull", tip, "self", nil, `{"type":"review","verdict":"approve","revision":"`+good+`","body":"ok"}`)
	tip = e.change("pull", tip, "self", nil, `{"type":"assign","users":["`+victim+`"]}`)
	tip = e.change("pull", tip, "self", nil, `{"type":"request","users":["`+victim+`"]}`)
	pull(good, tip)
	// And ones that must not come in.
	single(e.change("pull", "", "self", both, open(16, ""), rev)) // a number twice: one of them comes in
	single(e.change("pull", "", "self", both, open(16, `,"body":"other"`), rev))
	single(e.change("pull", "", "self", both, open(-5, ""), rev))                                    //
	single(e.change("pull", "", "self", both, open(6, "")))                                          // no code
	single(e.change("pull", "", "self", nil, open(7, ""), strings.ReplaceAll(rev, head, none)))      // commits that are not there
	single(e.change("pull", "", "self", nil, open(8, ""), strings.ReplaceAll(rev, head, blob)))      // or are none
	single(e.change("pull", "", "self", nil, open(9, ""), strings.ReplaceAll(rev, head, "--all")))   //
	single(e.change("pull", "", "self", both, open(10, `,"changeId":"../../x"`), rev))               //
	single(e.change("pull", "", "self", both, strings.Replace(open(11, ""), "main", "--x", 1), rev)) // branches that are options
	single(e.change("pull", "", "self", both, strings.Replace(open(12, ""), "main", "a..b", 1), rev))
	single(e.change("pull", "", "self", both, open(13, `,"body":"`+strings.Repeat("x", 70<<10)+`"`), rev))
	single(e.change("pull", "", "self", both, `{"type":"comment","body":"x"}`, rev))
	single(e.change("stack", "", "self", nil, `{"type":"arrange","target":"main","source":"s","entries":[]}`))
	twice := e.change("pull", "", "self", both, open(14, ""), rev)
	pull(twice, e.change("pull", twice, "self", nil, open(15, "")))
	pull(none, good)
	single(head) // no change at all
	e.git("", "update-ref", "refs/outcast/cobs/stack/"+head, e.change("stack", "", "self", nil, `{"type":"arrange","target":"main","source":"s","entries":[{"changeId":"I1","pull":"`+none+`","commit":"`+head+`"}]}`))
	e.git("", "update-ref", "refs/other/x", head)
	bundle := func() string {
		e.git("", "bundle", "create", "-q", "x.bundle", "--all")
		b, err := os.ReadFile(filepath.Join(e.dir, "x.bundle"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	whole := bundle()
	header, _, _ := strings.Cut(whole, "\n\n")
	bundles := []string{
		whole,
		"",
		"# v2 git bundle\n" + strings.Repeat("x", 100<<10),
		strings.Replace(whole, "# v2 git bundle\n", "# v2 git bundle\n-"+none+" needs this\n", 1),
		whole[:len(whole)-200],
		strings.Replace(whole, header, header+"\n"+none+" refs/heads/missing", 1),
		strings.Replace(whole, header, header+"\n"+blob+" refs/heads/blob", 1),
		strings.Replace(whole, header, header+"\n"+head+" refs/heads/../../config\n"+head+" refs/heads/x\x00 y\n"+head+" ../../x", 1),
	}
	_, key, _ := ed25519.GenerateKey(nil)
	var file bytes.Buffer
	w := pod.NewWriter(&file)
	p := &pod.Pod{Cast: "https://cast.invalid", Made: 1, User: pod.User{ID: "self", Name: `"><script>`, Bio: "<script>alert(1)</script>", Links: []string{"javascript:alert(1)"}, Picture: []byte("<svg onload=x>"),
		Keys:      []pod.Key{{Name: "k", Line: "command=\"sh\" ssh-ed25519 AAAA"}},
		Bookmarks: []string{"javascript:alert(1)", "https://cast.invalid/a/b"},
		Showcase:  []pod.Card{{Kind: "link", Title: "x", URL: "javascript:alert(1)"}, {Kind: "repo", Repo: "r0"}, {Kind: "pull", Repo: "r0", Pull: good}, {Kind: "odd"}}}}
	for i, b := range bundles {
		r := pod.Repo{ID: fmt.Sprint("r", i), Owner: "../x", Name: "<b>", Description: "a\nb", People: map[string]string{"strange": "admin\"> <b>", victim: "root"}}
		if err := w.Bundle(&r, func(w io.Writer) error { _, err := io.WriteString(w, b); return err }); err != nil {
			t.Fatal(err)
		}
		p.Repos = append(p.Repos, r)
	}
	if err := w.Close(p, key); err != nil {
		t.Fatal(err)
	}

	lacks(t, "choices", amy.uploadPod(file.Bytes()).want(t, 200, "cast.invalid"), "<script>alert", "javascript:", "<b>", `"><script>`)
	var repos [][4]string
	for i := range bundles {
		repos = append(repos, [4]string{fmt.Sprint(i), "", fmt.Sprint("r", i), "private"})
	}
	lacks(t, "results", amy.land([]string{"profile", "links", "picture", "showcase", "keys"}, repos...).want(t, 200, "SSH key"), "<script>alert", "javascript:")
	// Asking for the pages all the time would reach their rate limit.
	c.eventually("all repos to end", func() bool {
		return c.row("SELECT COUNT(*) FROM fills WHERE state <> 'failed'") == "0"
	})
	if p := amy.get("/amy/r0").want(t, 200); strings.Contains(p.body, "This did not work") {
		t.Fatalf("the good repo did not come in:\n%s", regexp.MustCompile(`(?s)<main.*</main>`).FindString(p.body))
	}
	page := amy.get("/amy/r0/pulls/1").want(t, 200, "Pull 1", "root", "someone", "from cast.invalid")
	lacks(t, "push request", page, "admin&#34;", "<b>")
	if got := c.row("SELECT group_concat(number) FROM (SELECT number FROM pulls WHERE repo_id = ? ORDER BY number)", repoID(t, c, "r0")); got != "1,16" {
		t.Errorf("push requests %s came in", got)
	}
	if got := c.row("SELECT COUNT(*) FROM stacks"); got != "0" {
		t.Error("a stack came in")
	}
	if got := c.pull("amy/r0", 1, "author_id"); got != "?root@cast.invalid" {
		t.Errorf("the author is %s", got)
	}
	if got := c.row("SELECT COUNT(*) FROM pull_people"); got != "0" {
		t.Error("the pod gave work to people here")
	}
	refs := c.repoRefs(repoID(t, c, "r0"))
	if strings.Contains(refs, "refs/other") || strings.Contains(refs, twice) || strings.Count(refs, "cobs") != 2 {
		t.Errorf("refs:\n%s", refs)
	}
	for i := 1; i < len(bundles); i++ {
		name := fmt.Sprint("/amy/r", i)
		last := amy.get(name).want(t, 200).body
		if i < len(bundles)-1 && !strings.Contains(last, "This did not work") {
			t.Errorf("%s came in", name)
		} else if strings.Contains(last, "Something went wrong") {
			t.Errorf("%s was not expected: %s", name, last)
		}
	}
	if refs := c.repoRefs(repoID(t, c, fmt.Sprint("r", len(bundles)-1))); strings.Contains(refs, "config") || strings.Contains(refs, "heads/x") {
		t.Errorf("refs:\n%s", refs)
	}
	if got := c.row("SELECT avatar || links FROM users WHERE username = 'amy'"); got != "" {
		t.Errorf("profile: %s", got)
	}
	if got := c.row("SELECT COUNT(*) FROM ssh_keys"); got != "0" {
		t.Error("a key with options came in")
	}
	amy.get("/amy").want(t, 200)
}

func (c *cast) repoRefs(id string) string {
	c.t.Helper()
	out, err := exec.Command("git", "-C", c.repoDir(id), "for-each-ref").Output()
	if err != nil {
		c.t.Fatal(err)
	}
	return string(out)
}

// The outcast program packs with the sign-in it has, and keeps a fresh pod.
func TestOutportProgram(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	b := root.invite("amy")
	amy := b.machine("amy")
	amy.project("kelp", "private")
	l := b.laptop("laptop")
	pods := filepath.Join(l.home, "pods")
	l.env = append(l.env, "OUTCAST_PODS_DIR="+pods)
	l.oc(false, "", "outport", "pack")
	l.login()
	l.oc(true, "", "outport", "pack", "-o", "my.pod")
	if out := l.oc(true, "", "outport", "check", "my.pod"); !strings.Contains(out, "amy/kelp") {
		t.Error(out)
	}
	fi, err := os.Stat(filepath.Join(l.home, "my.pod"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	os.WriteFile(filepath.Join(l.home, "bad.pod"), []byte("x"), 0o600)
	l.oc(false, "", "outport", "check", "bad.pod")
	os.WriteFile(filepath.Join(l.home, "notes.txt"), []byte("precious"), 0o600)
	l.oc(false, "", "outport", "pack", "-o", "notes.txt")

	// Tokens for Git alone, and none at all, get nothing.
	for _, token := range []string{"", amy.newToken("repo:write")} {
		req, _ := http.NewRequest("GET", c.url+"/-/outport/pod", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("status %d", res.StatusCode)
		}
	}

	l.oc(true, "", "outport", "auto", "on")
	name := regexp.MustCompile(`[^a-z0-9.-]`).ReplaceAllString(strings.TrimPrefix(c.url, "http://"), "-") + "-amy.pod"
	made := func() int64 {
		b, err := os.ReadFile(filepath.Join(pods, name))
		if err != nil {
			t.Fatal(err)
		}
		return openPod(t, b).Made
	}
	first := made()
	state := filepath.Join(l.home, "outcast", "pods.json")
	due := func() {
		t.Helper()
		var m map[string]map[string]any
		raw, _ := os.ReadFile(state)
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		m[c.url]["next"] = time.Now().Add(-time.Minute)
		raw, _ = json.Marshal(m)
		os.WriteFile(state, raw, 0o600)
	}
	waits := func() bool { // until the background run has set the time for tomorrow
		var m map[string]struct{ Next time.Time }
		raw, _ := os.ReadFile(state)
		return json.Unmarshal(raw, &m) == nil && time.Until(m[c.url].Next) > 20*time.Hour
	}
	time.Sleep(1100 * time.Millisecond) // times in pods are in seconds
	due()
	l.mustGit("", "clone", "-q", c.url+"/amy/kelp.git", "k1")
	c.eventually("a run without news", waits)
	if made() != first {
		t.Error("downloaded again, although nothing had changed")
	}
	amy.commit("kelp", "new", "new\n", "New")
	amy.git("kelp", "push", "-q", "origin", "main")
	due()
	l.mustGit("", "clone", "-q", c.url+"/amy/kelp.git", "k2")
	c.eventually("a fresh pod", waits)
	if made() == first {
		t.Error("the pod is still the old one")
	}

	// A Cast that lost a repo does not take the last copy with it.
	amy.newRepo("other", "private")
	c.exec("UPDATE repos SET state = 'disabled' WHERE name = 'kelp'")
	l.oc(true, "", "outport", "auto", "on")
	if left, _ := filepath.Glob(filepath.Join(pods, "*.pod")); len(left) != 2 {
		t.Errorf("pods: %v", left)
	}
	l.oc(true, "", "outport", "auto", "off")
}
