package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/tangled"
)

// weave plays the index of Tangled and a knot, for one person with one repo.
type weave struct {
	t *testing.T
	*httptest.Server
	dir, owner, repo string

	mu     sync.Mutex
	knot   string // the host that the index names
	answer map[string]string
	asked  map[string]int
	feed   []any

	fork      string // the DID of a fork by someone else
	forkOwner string
	tickets   map[int]*ticket

	made   int // records that were written
	forks  map[string]*weaveFork
	rounds map[string]map[string]any // records of revisions, by key
	closed bool                      // only members can have repos here
	stuck  bool                      // it takes no revisions
	tokens []string                  // that were used
	old    bool                      // an older knot
	twist  bool                      // it stores other things than it was sent
	no     string                    // what it says to everything
}

func (w *weave) git(args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", w.dir, "-c", "user.name=Sam", "-c", "user.email=sam@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.Output()
	if err != nil {
		w.t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func (w *weave) commit(message string, files map[string]string) string {
	w.t.Helper()
	for name, text := range files {
		at := filepath.Join(w.dir, name)
		if text == "" {
			os.Remove(at)
			continue
		}
		os.MkdirAll(filepath.Dir(at), 0o755)
		if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
	w.git("add", "-A")
	w.git("commit", "-qm", message)
	return strings.TrimSpace(w.git("rev-parse", "HEAD"))
}

// say replaces what a method answers. "" makes it real again.
func (w *weave) say(method, answer string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answer[method] = answer
}

func (w *weave) count(method string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.asked[method]
}

func (w *weave) manifest() map[string]any {
	return map[string]any{"uri": "at://" + w.repo + "/org.tangled.repo.manifest/self", "value": map[string]any{
		"createdAt": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "description": "An underwater <b>forest</b>", "declaration": map[string]string{"name": "kelp", "owner": w.owner},
	}}
}

func startWeave(t *testing.T, owner string) *weave {
	w := &weave{t: t, dir: t.TempDir(), owner: owner, repo: newDID(), fork: newDID(), tickets: map[int]*ticket{}, forks: map[string]*weaveFork{}, rounds: map[string]map[string]any{}, answer: map[string]string{}, asked: map[string]int{}}
	w.git("init", "-q")
	m := http.NewServeMux()
	m.HandleFunc("GET /xrpc/{method}", func(out http.ResponseWriter, r *http.Request) {
		method, q := strings.TrimPrefix(r.PathValue("method"), "org.tangled."), r.URL.Query()
		w.mu.Lock()
		defer w.mu.Unlock()
		w.asked[method]++
		if a := w.answer[method]; a != "" {
			out.Write([]byte(a))
			return
		}
		none := func(status int) { out.WriteHeader(status); out.Write([]byte(`{"error":"NotFound","message":"x"}`)) }
		say := func(v any) { json.NewEncoder(out).Encode(v) }
		if strings.HasPrefix(method, "git.") {
			if f := w.forks[q.Get("repo")]; f != nil && method == "git.getBranch" {
				b, err := exec.Command("git", "-C", f.dir, "rev-parse", "--verify", "-q", "refs/heads/"+q.Get("name")).Output()
				if err != nil {
					none(404)
					return
				}
				say(map[string]any{"name": q.Get("name"), "hash": strings.TrimSpace(string(b)), "message": "x", "author": map[string]string{"name": "x", "when": stamp(time.Now())}})
				return
			}
			if q.Get("repo") != w.repo {
				none(404)
				return
			}
			w.serveGit(method, q, out, none, say)
			return
		}
		if strings.HasPrefix(method, "temp.git.") {
			w.serveWide(method, q, out, none, say)
			return
		}
		switch method {
		case "repo.getRepoByName":
			for _, f := range w.forks {
				if q.Get("owner") == f.owner && q.Get("name") == f.name {
					v := w.forkManifest(f)
					v["defaultBranch"], v["knot"] = "main", w.knot
					say(v)
					return
				}
			}
			if q.Get("owner") != w.owner || q.Get("name") != "kelp" {
				none(404)
				return
			}
			v := w.manifest()
			v["defaultBranch"], v["knot"] = "main", w.knot
			say(v)
		case "repo.listRepos":
			items := []any{}
			if q.Get("subject") == w.owner {
				items = append(items, w.manifest())
			}
			for _, f := range w.forks {
				if q.Get("subject") == f.owner {
					items = append(items, w.forkManifest(f))
				}
			}
			say(map[string]any{"items": items, "total": len(items)})
		case "repo.getReposByRepoDids":
			if q.Get("dids") == w.fork {
				v := w.manifest()
				v["uri"] = "at://" + w.fork + "/org.tangled.repo.manifest/self"
				v["value"].(map[string]any)["declaration"] = map[string]string{"name": "tide-pool", "owner": w.forkOwner}
				say(map[string]any{"items": []any{v}})
				return
			}
			say(map[string]any{"items": []any{w.manifest()}})
		case "actor.getProfile":
			if q.Get("actor") != "at://"+w.owner+"/org.tangled.actor.profile/self" {
				none(404)
				return
			}
			say(map[string]any{"value": map[string]any{"description": "Diver <script>", "location": "The sea", "links": []string{"javascript:alert(1)", "https://sam.example.com"}, "createdAt": "2025-02-23T18:43:18.000000Z"}})
		case "actor.searchActorsTypeahead":
			say(map[string]any{"actors": []any{map[string]string{"did": w.owner, "handle": "sam.reef.net"}, map[string]string{"handle": "handle.invalid"}, map[string]string{"handle": "../x"}}})
		case "search.query":
			say(map[string]any{"hits": []any{w.manifest()}})
		case "feed.getTimeline":
			say(map[string]any{"feed": w.feed})
		default:
			w.servePulls(method, q, none, say)
		}
	})
	m.HandleFunc("POST /xrpc/{method}", w.take)
	m.HandleFunc("/{did}/{rest...}", w.serveClone)
	w.Server = httptest.NewServer(m)
	w.knot = strings.TrimPrefix(w.URL, "http://")
	was := tangled.Index
	tangled.Index = w.URL
	t.Cleanup(func() { w.Close(); tangled.Index = was })
	return w
}

func (w *weave) serveGit(method string, q url.Values, out http.ResponseWriter, none func(int), say func(any)) {
	run := func(args ...string) (string, bool) {
		b, err := exec.Command("git", append([]string{"-C", w.dir}, args...)...).Output()
		return string(b), err == nil
	}
	log := func(rev string, n int) []any {
		text, _ := run("log", "-n", strconv.Itoa(n), "--format=%H%x00%an%x00%aI%x00%B%x01", rev, "--")
		list := []any{}
		for _, c := range strings.Split(strings.Trim(text, "\n\x01"), "\x01") {
			if f := strings.Split(strings.TrimPrefix(c, "\n"), "\x00"); len(f) == 4 {
				list = append(list, map[string]any{"hash": f[0], "author": map[string]string{"name": f[1], "when": f[2]}, "message": f[3]})
			}
		}
		return list
	}
	ref, p := q.Get("ref"), q.Get("path")
	switch method {
	case "git.listBranches":
		text, _ := run("for-each-ref", "--format=%(refname:short)", "refs/heads")
		list := []any{}
		for _, b := range strings.Fields(text) {
			c := log(b, 1)[0].(map[string]any)
			list = append(list, map[string]any{"name": b, "oid": c["hash"], "author": c["author"], "message": c["message"]})
		}
		say(map[string]any{"branches": list, "total": len(list), "defaultBranch": "main"})
	case "git.getTree":
		text, ok := run("ls-tree", "-l", "-z", ref+":"+p)
		if !ok {
			none(404)
			return
		}
		list := []any{}
		for _, l := range strings.Split(strings.Trim(text, "\x00"), "\x00") {
			about, name, _ := strings.Cut(l, "\t")
			f := strings.Fields(about)
			size, _ := strconv.Atoi(f[3])
			list = append(list, map[string]any{"name": name, "mode": fmt.Sprintf("%07s", f[0]), "size": size})
		}
		say(map[string]any{"entries": list})
	case "git.getBlob":
		text, ok := run("cat-file", "blob", ref+":"+p)
		if !ok {
			none(404)
			return
		}
		out.Write([]byte(text))
	case "git.listCommits":
		n, _ := strconv.Atoi(q.Get("limit"))
		from := ref
		if c := q.Get("cursor"); c != "" {
			from = c + "~1"
		}
		list := log(from, n)
		if len(list) == 0 && q.Get("cursor") == "" {
			none(404)
			return
		}
		v := map[string]any{"commits": list}
		if len(list) == n {
			v["cursor"] = list[n-1].(map[string]any)["hash"]
		}
		say(v)
	case "git.getDiff":
		text, ok := run("diff", "--raw", "-z", "--no-abbrev", "-M", q.Get("base"), q.Get("head"))
		if !ok {
			none(404)
			return
		}
		list := []any{}
		f := strings.Split(strings.Trim(text, "\x00"), "\x00")
		for i := 0; i+1 < len(f); i += 2 {
			h := strings.Fields(f[i])
			old, new := f[i+1], f[i+1]
			switch h[4][0] {
			case 'R': // new and deleted files have a path on both sides
				new = f[i+2]
				i++
			}
			list = append(list, map[string]any{"lhsSrc": map[string]any{"path": old, "oid": h[2], "size": 10}, "rhsSrc": map[string]any{"path": new, "oid": h[3], "size": 10}, "hunks": []any{}})
		}
		say(map[string]any{"diffs": list})
	case "git.getBranch":
		if _, ok := run("rev-parse", "--verify", "-q", "refs/heads/"+q.Get("name")); !ok {
			none(404)
			return
		}
		v := log("refs/heads/"+q.Get("name"), 1)[0].(map[string]any)
		v["name"], v["oid"] = q.Get("name"), v["hash"]
		say(v)
	case "git.getBlame":
		w.serveBlame(q, none, say)
	default:
		none(404)
	}
}

const samAt = "/sam.reef.net@tangled"

// startReef has Amy, who can open Tangled, where Sam has a repo.
func startReef(t *testing.T) (c *cast, w *weave, p *provider, root, amy *browser) {
	sam := newDID()
	w, p = startWeave(t, sam), startProvider(t)
	name("sam.reef.net", sam)
	document(sam, "sam.reef.net", p.URL)
	document(w.repo, "kelp.reef.net", w.URL)
	w.commit("Plant kelp", map[string]string{"README.md": "# Kelp\n\nSee [the code](src/main.go). <script>alert(1)</script>\n", "src/main.go": "package main // forest\n", "src/deep/er/leaf.txt": "leaf\n"})
	c = startCast(t, nearby)
	root = c.admin()
	return c, w, p, root, root.invite("amy")
}

func TestTangled(t *testing.T) {
	c, w, _, root, amy := startReef(t)
	oid := w.commit("Move the forest", map[string]string{"src/main.go": "package main // forest\n\nfunc main() {}\n", "src/deep/er/leaf.txt": "", "new.txt": "new\n"})
	w.git("branch", "tide/high")
	kelp := samAt + "/kelp"

	// Nothing works until an admin wants it, and nobody is told about it.
	amy.get(kelp).want(t, 404)
	lacks(t, "the search", amy.get("/-/search?q=kelp").want(t, 200), "in=tangled")
	if n := w.count("repo.getRepoByName"); n != 0 {
		t.Error("Tangled was asked although it is off")
	}
	root.federate("any")
	if pg := c.browser().get(kelp).want(t, 200, "Sign in"); strings.Contains(pg.body, "Kelp") {
		t.Error("a visitor sees Tangled")
	}

	// People and repos are found by handle, by link, and by words.
	for _, words := range []string{"@sam.reef.net", "sam.reef.net@tangled", "at://sam.reef.net", "https://tangled.org/sam.reef.net", "https://tangled.org/@Sam.reef.net/", w.owner + "@tangled"} {
		if pg := amy.get("/-/search?q="+url.QueryEscape(words)).want(t, 200, "Diver &lt;script&gt;"); !strings.HasSuffix(pg.path, "@tangled") {
			t.Errorf("%q leads to %s", words, pg.path)
		}
	}
	amy.get("/-/search?q="+url.QueryEscape("https://tangled.org/sam.reef.net/kelp/issues/4")).want(t, 200, "Move the forest")
	if n := w.count("search.query"); n != 0 {
		t.Error("words were sent without being asked to")
	}
	amy.get("/-/search?q=kelp").want(t, 200, "in=tangled")
	if n := w.count("search.query"); n != 0 {
		t.Error("words were sent without being asked to")
	}
	found := amy.get("/-/search?q=kelp&in=tangled").want(t, 200, `href="`+samAt+`"`, `href="`+kelp+`"`, "Search Tangled")
	lacks(t, "the search", found, "invalid", "../x")

	who := amy.get(samAt).want(t, 200, "The sea", "https://sam.example.com", `href="`+kelp+`"`, "Open on Tangled", "https://tangled.org/sam.reef.net", "An underwater &lt;b&gt;forest", "/-/connect?")
	lacks(t, "the profile", who, "javascript:", "<script>alert", "/-/distrust/")
	if who.header.Get("X-Robots-Tag") != "noindex" {
		t.Error("search engines may list it")
	}

	for _, p := range []page{who, found, amy.get(kelp)} {
		p.want(t, 200, `<span class="origin" title="On Tangled">`, "<span>Tangled</span>")
		lacks(t, "the text of "+p.path, p, "@tangled<", "@tangled/kelp<", ">@tangled")
	}
	amy.get(kelp).want(t, 200, "<title>sam.reef.net/kelp on Tangled")
	home := amy.get(kelp).want(t, 200, "Move the forest", `href="`+kelp+`/tree/main/src/main.go"`, "https://tangled.org/sam.reef.net/kelp", "git@tangled.org:sam.reef.net/kelp", "Star on Tangled", `href="`+kelp+`/fork"`)
	lacks(t, "the repo", home, "<script>alert", `/watch"`, `/follow"`, "/releases", "/stacks")
	amy.get(kelp+"/tree/main/src/main.go").want(t, 200, "func main")
	amy.get(kelp+"/tree/main/src").want(t, 200, "main.go")
	amy.get(kelp+"/tree/tide/high/src/main.go").want(t, 200, "func main")
	amy.get(kelp+"/tree/main/README.md?view=code").want(t, 200, "&lt;script&gt;")
	amy.get(kelp+"/branches").want(t, 200, "tide/high", "default")
	amy.get(kelp+"/commits/main").want(t, 200, "Plant kelp", "Move the forest")
	amy.get(kelp+"/commits/tide/high").want(t, 200, "Plant kelp")
	amy.get(kelp+"/commit/"+oid).want(t, 200, "Move the forest", "+func main() {}", "new.txt", "leaf.txt")
	first := strings.TrimSpace(w.git("rev-parse", "HEAD~1"))
	amy.get(kelp+"/commit/"+first).want(t, 200, "Plant kelp", "Open it on Tangled", "https://tangled.org/sam.reef.net/kelp/commit/"+first)
	for _, bad := range []string{"/tree/main/nope", "/tree/nope", "/tree/main/..%2f..%2fetc", "/tree/main/src/main.go/x", "/commit/HEAD", "/commit/" + strings.Repeat("0", 40), "/commits/nope", "/commits/main?page=99", "/pulls/1", "/settings"} {
		amy.get(kelp+bad).want(t, 404)
	}
	amy.get(samAt+"/none").want(t, 404)
	name("nobody.reef.net", newDID())
	amy.get("/nobody.reef.net@tangled").want(t, 404)
	amy.get("/did:plc:..@tangled").want(t, 404)

	root.post("/-/admin/casts/mode", "federation", "any").want(t, 200) // the switch is off now
	amy.get(kelp).want(t, 404)
	root.post("/-/admin/casts/mode", "federation", "off", "tangled", "1").want(t, 200)
	amy.get(kelp).want(t, 200)
}

// Many commits need several answers.
func TestTangledPages(t *testing.T) {
	_, w, _, root, amy := startReef(t)
	root.federate("any")
	for i := range 120 {
		w.git("commit", "-q", "--allow-empty", "-m", fmt.Sprintf("Wave %03d.", i))
	}
	at := samAt + "/kelp/commits/main?page="
	lacks(t, "page 1", amy.get(at+"1").want(t, 200, "Wave 119.", "Wave 070.", "Older"), "Wave 069.", "Newer")
	lacks(t, "page 2", amy.get(at+"2").want(t, 200, "Wave 069.", "Wave 020.", "Older"), "Wave 070.", "Wave 019.")
	lacks(t, "page 3", amy.get(at+"3").want(t, 200, "Wave 019.", "Plant kelp"), "Wave 020.", "Older")
}

// The index and knots can say anything.
func TestTangledLies(t *testing.T) {
	c, w, _, root, amy := startReef(t)
	forget := func() { c.stop(); c.start() } // answers are kept for a moment
	root.federate("any")
	kelp := samAt + "/kelp"
	for _, host := range []string{"10.0.0.1", "169.254.169.254", "localhost:22", "evil.example/x", "u@evil.example", "", "evil.example?x="} {
		v := w.manifest()
		v["knot"] = host
		b, _ := json.Marshal(v)
		w.say("repo.getRepoByName", string(b))
		if pg := amy.get(kelp + "?" + url.QueryEscape(host)); pg.status != 422 || !strings.Contains(pg.body, "does not answer") {
			t.Fatalf("knot %q: %d", host, pg.status)
		}
		forget()
	}
	w.say("repo.getRepoByName", "")
	forget()

	try := func(method, answer string, path string, status int) page {
		t.Helper()
		w.say(method, answer)
		forget()
		defer w.say(method, "")
		return amy.get(path).want(t, status)
	}
	good := strings.TrimSpace(w.git("rev-parse", "HEAD"))
	try("git.listBranches", `{"branches":[{"name":"main","oid":"--upload-pack=x"},{"name":"../../x","oid":"`+good+`"}]}`, kelp, 200) // as if it were empty
	try("git.listBranches", `not JSON`, kelp, 422)
	try("git.listBranches", `[]`, kelp, 422)
	lacks(t, "the files", try("git.getTree", `{"entries":[{"name":"../../../-/settings","mode":"0100644"},{"name":"a/b","mode":"0100644"},{"name":"ok.txt","mode":"0100644"}]}`, kelp, 200).want(t, 200, "ok.txt"), "/-/settings\"><", "a/b")
	try("git.getDiff", `{"diffs":[{"lhsSrc":{"path":"a\nb"},"rhsSrc":{"path":"../x"}}]}`, kelp+"/commit/"+good, 200).want(t, 200, "Open it on Tangled")
	try("git.listCommits", `{"commits":[{"hash":"`+strings.Repeat("a", 40)+`","message":"other"}]}`, kelp+"/commit/"+good, 422)

	// The repo of someone else under this name, and one that is private.
	other := w.manifest()
	other["value"].(map[string]any)["declaration"] = map[string]string{"name": "kelp", "owner": newDID()}
	b, _ := json.Marshal(other)
	try("repo.getRepoByName", string(b), kelp, 404)
	hidden := w.manifest()
	hidden["value"].(map[string]any)["visibility"] = "private"
	b, _ = json.Marshal(hidden)
	try("repo.getRepoByName", string(b), kelp, 404)
	b, _ = json.Marshal(map[string]any{"items": []any{hidden, other}})
	lacks(t, "the profile", try("repo.listRepos", string(b), samAt, 200), "/kelp")
}

// allow lets Amy use her account to write.
func (b *browser) allow(p *provider, handle, back string) page {
	b.t.Helper()
	pg := b.post("/-/connect", "name", handle, "write", "1", "back", back).want(b.t, 200, "Taking you to")
	m := continueRE.FindStringSubmatch(pg.body)
	return b.answer(p.approve(strings.ReplaceAll(m[1], "&amp;", "&")))
}

const (
	followed = "org.tangled.graph.follow"
	vouched  = "org.tangled.graph.vouch"
	starred  = "org.tangled.feed.star"
)

func TestTangledWrites(t *testing.T) {
	c, w, p, root, amy := startReef(t)
	root.federate("any")
	did := newDID()
	name("amy.reef.net", did)
	document(did, "amy.reef.net", p.URL)
	kelp := samAt + "/kelp"

	// Without permission, every button leads to the page that asks for it.
	for _, x := range [][2]string{{"/-/follow" + samAt, "Link your account to use Tangled"}, {"/-/vouch" + samAt, "Link your account"}, {kelp + "/bookmark", "Link your account"}} {
		amy.post(x[0], "on", "1").want(t, 200, x[1], `name="write" value="1"`)
	}
	amy.answer(p.approve(amy.leave("amy.reef.net"))).want(t, 200, "Accounts linked")
	if p.live() != 0 {
		t.Error("only linking left access")
	}
	amy.post("/-/follow"+samAt, "on", "1").want(t, 200, "Follow, star and vouch on Tangled", "Allow", "@amy.reef.net")
	if p.writes != 0 {
		t.Fatal("wrote without permission")
	}

	// A mark that she made on Tangled itself comes along.
	pat := newDID()
	name("pat.reef.net", pat)
	document(pat, "pat.reef.net", p.URL)
	p.put(did, followed, pat, `{"createdAt":"2026-01-02T03:04:05Z"}`)
	amy.allow(p, "", samAt).want(t, 200, "Accounts linked", `href="`+samAt+`"`)
	lacks(t, "another site", amy.get("/-/connect?back=https://evil.example/").want(t, 200), "evil.example")
	amy.get("/-/following").want(t, 200, "pat.reef.net@tangled")

	amy.post("/-/follow"+samAt, "on", "1").want(t, 200)
	amy.get(samAt).want(t, 200, "Following")
	if list := p.has(did, followed); len(list) != 2 || !strings.Contains(string(list[w.owner]), `"$type":"`+followed+`"`) {
		t.Fatalf("records: %s", list)
	}
	amy.get("/-/following").want(t, 200, "sam.reef.net@tangled")
	amy.get("/").want(t, 200, "started a new repo", "sam.reef.net@tangled/kelp")

	p.end(false) // the access token ran out
	amy.post(kelp+"/bookmark", "on", "1").want(t, 200, "Remove your star")
	amy.post(kelp+"/bookmark", "on", "1").want(t, 200)
	if list := p.has(did, starred); len(list) != 1 {
		t.Fatalf("stars: %s", list)
	} else {
		for _, v := range list {
			if !strings.Contains(string(v), `"identity":"`+w.repo+`"`) {
				t.Errorf("star: %s", v)
			}
		}
	}
	amy.get("/-/bookmarks").want(t, 200, "sam.reef.net@tangled/kelp")
	amy.post("/-/vouch"+samAt, "on", "1").want(t, 200, "Vouched", "1 person")
	if v := string(p.has(did, vouched)[w.owner]); !strings.Contains(v, `"kind":"vouch"`) {
		t.Errorf("vouch: %s", v)
	}
	root.get(samAt+"?tab=vouches").want(t, 200, `href="/amy"`)

	// A denouncement is not lost.
	p.put(did, vouched, pat, `{"kind":"denounce","createdAt":"2026-01-02T03:04:05Z"}`)
	w.say("actor.getProfile", `{"value":{}}`)
	amy.post("/-/vouch/pat.reef.net@tangled", "on", "1").want(t, 422, "You denounced pat.reef.net")
	w.say("actor.getProfile", "")
	if v := string(p.has(did, vouched)[pat]); !strings.Contains(v, "denounce") {
		t.Errorf("it is lost: %s", v)
	}

	// When their server fails, nothing is claimed.
	p.mu.Lock()
	p.broken = true
	p.mu.Unlock()
	amy.post("/-/follow"+samAt).want(t, 422, "does not answer")
	amy.get(samAt).want(t, 200, "Following")
	p.mu.Lock()
	p.broken = false
	p.mu.Unlock()
	for _, at := range []string{"/-/follow" + samAt, "/-/vouch" + samAt, kelp + "/bookmark"} {
		amy.post(at).want(t, 200)
	}
	if n := len(p.has(did, followed)) + len(p.has(did, vouched)) + len(p.has(did, starred)); n != 2 { // both of Pat
		t.Errorf("%d records are left", n)
	}

	// Nothing that could be used is in the database, or in a backup.
	var tokens []string
	p.mu.Lock()
	for token := range p.grants {
		tokens = append(tokens, token)
	}
	p.mu.Unlock()
	raw := c.row("SELECT hex(sealed) FROM atproto_access")
	for _, token := range tokens {
		if strings.Contains(raw, strings.ToUpper(fmt.Sprintf("%x", token))) {
			t.Error("a token is stored as it is")
		}
	}
	filepath.Walk(c.cfg.BackupDir, func(at string, _ os.FileInfo, _ error) error {
		if strings.Contains(at, "atproto.key") {
			t.Error("the key is in a backup")
		}
		return nil
	})
	if info, err := os.Stat(filepath.Join(c.cfg.DataDir, "atproto.key")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the key: %v %v", info, err)
	}

	// It works after a restart, and ends when she takes it back at her provider.
	c.stop()
	c.start()
	amy.post("/-/follow"+samAt, "on", "1").want(t, 200)
	p.end(true)
	amy.post("/-/follow"+samAt).want(t, 200, "Allow")
	if n := c.row("SELECT COUNT(*) FROM atproto_access") + c.row("SELECT COUNT(*) FROM tangled_marks"); n != "00" {
		t.Errorf("left: %s", n)
	}
	amy.get("/-/settings").want(t, 200, "@amy.reef.net", "Follow, star and vouch on Tangled", "Allow")

	// So it does when she takes it back here, or unlinks the account.
	amy.allow(p, "", "").want(t, 200, "Accounts linked")
	if p.live() != 1 {
		t.Error("no access")
	}
	amy.post("/-/connect/stop").want(t, 200, "Allow", "@amy.reef.net")
	if p.live() != 0 {
		t.Error("access was not given back")
	}
	amy.allow(p, "", "")
	lacks(t, "the settings", amy.post("/-/connect/remove").want(t, 200), "amy.reef.net")
	if n := c.row("SELECT COUNT(*) FROM atproto_access"); p.live() != 0 || n != "0" {
		t.Error("unlinking left access")
	}
}

func TestTangledAccessAttacks(t *testing.T) {
	c, _, p, root, amy := startReef(t)
	root.federate("any")
	eve := root.invite("eve")
	did, evil := newDID(), newDID()
	name("amy.cove.net", did)
	document(did, "amy.cove.net", p.URL)
	name("eve.cove.net", evil)
	document(evil, "eve.cove.net", p.URL)
	none := func(what string) {
		t.Helper()
		if n := c.row("SELECT COUNT(*) FROM atproto_access"); n != "0" || p.live() != 0 {
			t.Fatalf("%s: there is access", what)
		}
	}

	// A provider that gives less than was asked for.
	p.scope = "atproto"
	amy.allow(p, "amy.cove.net", "").want(t, 422, "did not allow this Cast to follow")
	none("less scope")
	p.scope = ""

	// Allowing it with another account than the linked one.
	p.account = evil
	amy.allow(p, "", "").want(t, 422, "another account")
	none("another account")
	p.account = ""

	// The answer for Eve in the browser of Amy.
	back := p.approve(eve.leave("eve.cove.net"))
	amy.answer(back).want(t, 422, "did not start here")
	none("a foreign answer")

	// A row that is moved to someone else opens nothing.
	amy.allow(p, "", "").want(t, 200, "Accounts linked")
	eve.allow(p, "eve.cove.net", "").want(t, 200, "Accounts linked")
	c.exec("UPDATE atproto_access SET sealed = (SELECT sealed FROM atproto_access x JOIN users u ON u.id = x.user_id WHERE u.username = 'amy') WHERE user_id = (SELECT id FROM users WHERE username = 'eve')")
	eve.post("/-/follow"+samAt, "on", "1").want(t, 200, "Allow")
	if len(p.has(did, followed)) != 0 {
		t.Error("Eve wrote as Amy")
	}
	amy.post("/-/follow"+samAt, "on", "1").want(t, 200, "Following")

	// Many clicks at once use up no token twice.
	p.end(false)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() { amy.post(samAt+"/kelp/bookmark", "on", strconv.Itoa(i%2)) })
	}
	wg.Wait()
	if p.live() != 1 {
		t.Error("access was lost")
	}
	amy.post("/-/follow"+samAt).want(t, 200, "Follow")

	// Without the key, as after a restore, people allow it again.
	c.stop()
	os.Remove(filepath.Join(c.cfg.DataDir, "atproto.key"))
	c.start()
	amy.post("/-/follow"+samAt, "on", "1").want(t, 200, "Allow")

	// Nothing stays of a deleted account.
	p.end(true)
	amy.allow(p, "", "").want(t, 200)
	root.post("/-/admin/users/"+root.userID("amy")+"/delete").want(t, 200)
	none("a deleted person")
}

// What happens there shows up for those who want to know, and only for them.
func TestTangledNews(t *testing.T) {
	c, w, p, root, amy := startReef(t)
	root.federate("any")
	did, repo := newDID(), newDID()
	name("amy.bay.net", did)
	document(did, "amy.bay.net", p.URL)
	amy.allow(p, "amy.bay.net", "")
	amy.post("/-/follow"+samAt, "on", "1").want(t, 200)
	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }
	event := func(kind, who, handle, slug, when string) any {
		a := map[string]any{"did": who, "handle": handle}
		return map[string]any{"eventAt": when, "event": map[string]any{"$type": "org.tangled.feed.getTimeline#" + kind, "actor": a, "repo": map[string]any{"did": repo, "slug": slug, "owner": map[string]any{"did": pick(kind == "starEvent", newDID(), who), "handle": pick(kind == "starEvent", "pat.reef.net", handle)}}}}
	}
	w.mu.Lock()
	w.feed = []any{
		event("starEvent", w.owner, "sam.reef.net", "tide", at(-time.Minute)),
		event("repoEvent", w.owner, "sam.reef.net", "future", at(1000*time.Hour)),
		event("repoEvent", w.owner, "sam.reef.net", "../bad", at(-time.Minute)),
		event("repoEvent", newDID(), "nobody.reef.net", "noise", at(-time.Minute)),
	}
	w.mu.Unlock()
	c.stop()
	c.start() // it reads them when it starts
	c.eventually("the star", func() bool { return strings.Contains(amy.get("/").body, "pat.reef.net@tangled/tide") })
	lacks(t, "the home page", amy.get("/").want(t, 200, "starred"), "future", "bad", "noise")
	lacks(t, "the home page of someone else", root.get("/").want(t, 200), "@tangled")
}

func pick[T any](a bool, x, y T) T {
	if a {
		return x
	}
	return y
}
