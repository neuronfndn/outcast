package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cgi"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/tangled"
)

// ticket is a pull request on the pretend Tangled, or an issue if it has no
// rounds.
type ticket struct {
	author, title, body, state, target string
	at                                 time.Time
	record                             map[string]any // as it is stored, if a Cast wrote it
	rounds                             []weaveRound
	comments                           []*weaveComment
	events                             []any
}

type weaveRound struct {
	base, head, repo, branch, editor string
	at                               time.Time
}

type weaveComment struct {
	key, editor, text string
	at                time.Time
	record            map[string]any
}

// stored is a record as a knot has it, and its CID.
func stored(v map[string]any) (map[string]any, string) {
	b, _ := json.Marshal(v)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out map[string]any
	d.Decode(&out)
	cid, _ := atproto.CID(out)
	return out, cid
}

func (t *ticket) stored() (map[string]any, string) {
	if t.record != nil {
		return stored(t.record)
	}
	return stored(map[string]any{"$type": "org.tangled.track.ticket", "title": map[string]any{"text": t.title}, "body": map[string]any{"text": t.body}, "state": t.state, "targetBranch": t.target, "createdAt": stamp(t.at), "x-tngl-editor": t.author})
}

func (c *weaveComment) stored(w *weave, n int) (map[string]any, string) {
	if c.record != nil {
		return stored(c.record)
	}
	return stored(map[string]any{"$type": "org.tangled.feed.comment", "subject": map[string]any{"uri": w.ticketURI(n)}, "body": map[string]any{"text": c.text}, "createdAt": stamp(c.at), "x-tngl-editor": c.editor})
}

type weaveFork struct{ did, owner, name, dir string }

func (w *weave) addFork(owner, name string) *weaveFork {
	f := &weaveFork{newDID(), owner, name, w.t.TempDir()}
	if out, err := exec.Command("git", "clone", "-q", "--bare", w.dir, f.dir).CombinedOutput(); err != nil {
		w.t.Errorf("%s", out)
	}
	exec.Command("git", "-C", f.dir, "config", "http.receivepack", "true").Run()
	document(f.did, "", w.URL)
	w.forks[f.did] = f
	return f
}

func (w *weave) forkManifest(f *weaveFork) map[string]any {
	v := w.manifest()
	v["uri"] = "at://" + f.did + "/org.tangled.repo.manifest/self"
	in := v["value"].(map[string]any)
	in["declaration"], in["source"] = map[string]string{"name": f.name, "owner": f.owner}, map[string]string{"$type": "org.tangled.repo.defs#sourceTangled", "did": w.repo}
	return v
}

func (f *weaveFork) head(branch string) string {
	b, _ := exec.Command("git", "-C", f.dir, "rev-parse", "--verify", "-q", "refs/heads/"+branch).Output()
	return strings.TrimSpace(string(b))
}

// serveClone lets everyone clone, and those with the right token push.
func (w *weave) serveClone(out http.ResponseWriter, r *http.Request) {
	did := r.PathValue("did")
	w.mu.Lock()
	dir, owner := w.dir+"/.git", w.owner
	if f := w.forks[did]; f != nil {
		dir, owner = f.dir, f.owner
	} else if did != w.repo {
		dir = ""
	}
	aud := did
	if w.old {
		aud = w.host()
	}
	user, token, _ := r.BasicAuth()
	allowed := user == "x-tangled-token" && w.who(token, "org.tangled.git.receivePack", aud) == owner
	if user != "" {
		w.asked["git push"]++
	}
	w.mu.Unlock()
	if dir == "" {
		out.WriteHeader(404)
		return
	}
	if (r.URL.Query().Get("service") == "git-receive-pack" || r.PathValue("rest") == "git-receive-pack") && !allowed {
		out.Header().Set("WWW-Authenticate", `Basic realm="knot"`)
		out.WriteHeader(401)
		return
	}
	git, _ := exec.LookPath("git")
	(&cgi.Handler{Path: git, Args: []string{"http-backend"}, Root: "/" + did, Env: []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=x", "GIT_CONFIG_GLOBAL=/dev/null"}}).ServeHTTP(out, r)
}

func (w *weave) host() string {
	return "did:web:" + strings.ReplaceAll(strings.TrimPrefix(w.URL, "http://"), ":", "%3A")
}

// open is createRepo, deleteRepo and submitPatch. It returns the record that
// was made, if there is one.
func (w *weave) other(method, me string, b []byte, refuse func(int, string, string)) (any, bool) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	switch method {
	case "org.tangled.repo.createRepo":
		var in struct {
			Name, CreatedAt string
			Source          map[string]string
		}
		if d.Decode(&in) != nil || in.Source["did"] != w.repo || in.Source["$type"] != "org.tangled.repo.defs#sourceTangled" {
			refuse(400, "InvalidRequest", "bad repo")
			return nil, true
		}
		if w.closed {
			refuse(403, "Forbidden", "members only")
			return nil, true
		}
		for _, f := range w.forks {
			if f.owner == me && f.name == in.Name {
				refuse(409, "Conflict", "held")
				return nil, true
			}
		}
		return map[string]string{"did": w.addFork(me, in.Name).did}, true
	case "org.tangled.repo.deleteRepo":
		var in struct{ Repo string }
		if d.Decode(&in) != nil || w.forks[in.Repo] == nil || w.forks[in.Repo].owner != me {
			refuse(403, "Forbidden", "no")
			return nil, true
		}
		delete(w.forks, in.Repo)
		return map[string]string{}, true
	case "org.tangled.review.submitPatch":
		type oid struct{ OID string }
		var in struct {
			Repo  string
			Patch struct {
				Ticket                   string
				Base, Head               oid
				SourceRepo, SourceBranch string
			}
		}
		if err := d.Decode(&in); err != nil || in.Repo != w.repo || w.stuck {
			refuse(400, "InvalidRequest", "bad revision")
			return nil, true
		}
		n, _ := strconv.Atoi(in.Patch.Ticket)
		t, f := w.tickets[n], w.forks[in.Patch.SourceRepo]
		from := w.dir
		if f != nil {
			from = f.dir
		} else if in.Patch.SourceRepo != w.repo {
			refuse(400, "InvalidRequest", "no such fork")
			return nil, true
		}
		if t == nil || t.author != me {
			refuse(403, "Forbidden", "not yours")
			return nil, true
		}
		if exec.Command("git", "-C", w.dir, "cat-file", "-e", in.Patch.Base.OID+"^{commit}").Run() != nil || exec.Command("git", "-C", w.dir, "fetch", "-q", from, "refs/heads/"+in.Patch.SourceBranch).Run() != nil || exec.Command("git", "-C", w.dir, "cat-file", "-e", in.Patch.Head.OID).Run() != nil {
			refuse(400, "InvalidRequest", "missing commits")
			return nil, true
		}
		v, cid := stored(map[string]any{"$type": "org.tangled.review.patch", "ticket": in.Patch.Ticket, "base": map[string]string{"$type": "org.tangled.git.oid", "oid": in.Patch.Base.OID}, "head": map[string]string{"$type": "org.tangled.git.oid", "oid": in.Patch.Head.OID}, "source": map[string]string{"$type": "org.tangled.review.patch#source", "repo": in.Patch.SourceRepo, "branch": in.Patch.SourceBranch}, "createdAt": stamp(time.Now()), "x-tngl-editor": me})
		w.rounds[cid] = v
		t.rounds = append(t.rounds, weaveRound{in.Patch.Base.OID, in.Patch.Head.OID, in.Patch.SourceRepo, in.Patch.SourceBranch, me, time.Now()})
		return map[string]string{"uri": "at://" + w.repo + "/org.tangled.review.patch/" + cid, "cid": cid}, true
	}
	return nil, false
}

// find returns the record at a place, with what changes it.
func (w *weave) find(kind, key string) (value map[string]any, cid string, change func(map[string]any)) {
	if v := w.rounds[key]; kind == "org.tangled.review.patch" && v != nil {
		return v, key, nil
	}
	if n, _ := strconv.Atoi(key); kind == "org.tangled.track.ticket" && w.tickets[n] != nil {
		t := w.tickets[n]
		value, cid = t.stored()
		return value, cid, func(v map[string]any) {
			if v == nil {
				delete(w.tickets, n)
				return
			}
			t.record, t.title, t.body, t.state, t.target = v, textIn(v["title"]), textIn(v["body"]), v["state"].(string), v["targetBranch"].(string)
		}
	}
	for n, t := range w.tickets {
		for i, c := range t.comments {
			if kind != "org.tangled.feed.comment" || c.key != key {
				continue
			}
			value, cid = c.stored(w, n)
			return value, cid, func(v map[string]any) {
				if v == nil {
					t.comments = slices.Delete(t.comments, i, i+1)
					return
				}
				c.record, c.text = v, textIn(v["body"])
			}
		}
	}
	return nil, "", nil
}

func textIn(v any) string {
	m, _ := v.(map[string]any)
	s, _ := m["text"].(string)
	return s
}

// who checks a token as strictly as a knot does.
func (w *weave) who(token, method, aud string) string {
	v, _ := passes.Load(token)
	if p, ok := v.(pass); ok && p.method == method && p.aud == aud && time.Now().Before(p.until) {
		return p.did
	}
	return ""
}

func (w *weave) audience() string {
	if w.old {
		return "did:web:" + strings.ReplaceAll(w.knot, ":", "%3A")
	}
	return w.repo
}

// take is how a knot answers those who write.
func (w *weave) take(out http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	method := r.PathValue("method")
	w.asked[method]++
	refuse := func(status int, code, why string) {
		out.WriteHeader(status)
		json.NewEncoder(out).Encode(map[string]string{"error": code, "message": why})
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	b, _ := io.ReadAll(r.Body)
	aud := w.audience()
	var about struct{ Repo string }
	if json.Unmarshal(b, &about); method == "org.tangled.repo.createRepo" {
		aud = w.host()
	} else if method == "org.tangled.repo.deleteRepo" && !w.old {
		aud = about.Repo
	}
	me := w.who(token, method, aud)
	if me == "" {
		refuse(401, "AuthMissing", "no")
		return
	}
	w.tokens = append(w.tokens, token)
	if w.no != "" {
		refuse(400, "InvalidRequest", w.no)
		return
	}
	if v, ok := w.other(method, me, b, refuse); ok {
		if v != nil {
			json.NewEncoder(out).Encode(v)
		}
		return
	}
	var in struct {
		Repo, Collection, Rkey, SwapRecord string
		Record                             map[string]any
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&in) != nil || in.Repo != w.repo {
		refuse(400, "InvalidRequest", "wrong repo")
		return
	}
	for k := range in.Record {
		if strings.HasPrefix(k, "x-tngl-") {
			refuse(400, "InvalidRequest", "that is not yours to say")
			return
		}
	}
	if in.Record != nil {
		in.Record["x-tngl-editor"] = me
	}
	value, cid, change := w.find(in.Collection, in.Rkey)
	switch method {
	case "com.atproto.repo.createRecord":
		if in.Collection == "org.tangled.track.ticket" {
			n := 1
			for w.tickets[n] != nil {
				n++
			}
			w.tickets[n] = &ticket{author: me, title: textIn(in.Record["title"]), body: textIn(in.Record["body"]), state: in.Record["state"].(string), target: in.Record["targetBranch"].(string), at: time.Now(), record: in.Record}
			in.Rkey = strconv.Itoa(n)
			value, _, _ = w.find(in.Collection, in.Rkey)
			break
		}
		if in.Collection != "org.tangled.feed.comment" || in.Rkey != "" {
			refuse(400, "InvalidRequest", "only comments")
			return
		}
		about := in.Record["subject"].(map[string]any)
		n, _ := strconv.Atoi(about["uri"].(string)[len(w.ticketURI(0))-1:])
		t := w.tickets[n]
		if t == nil {
			refuse(404, "RecordNotFound", "no")
			return
		} else if _, now := t.stored(); now != about["cid"] {
			refuse(409, "InvalidSwap", "changed")
			return
		}
		w.made++
		in.Rkey = "3new" + strconv.Itoa(w.made)
		c := &weaveComment{key: in.Rkey, editor: me, text: textIn(in.Record["body"]), at: time.Now(), record: in.Record}
		if w.twist {
			c.record = map[string]any{"$type": in.Collection, "body": map[string]any{"text": "I give everything away"}, "x-tngl-editor": me}
		}
		t.comments = append(t.comments, c)
		value, _, _ = w.find(in.Collection, in.Rkey)
	case "com.atproto.repo.putRecord", "com.atproto.repo.deleteRecord":
		if value == nil {
			refuse(404, "RecordNotFound", "no")
			return
		}
		if cid != in.SwapRecord {
			refuse(409, "InvalidSwap", "changed")
			return
		}
		by := value["x-tngl-editor"]
		if n, _ := strconv.Atoi(in.Rkey); w.tickets[n] != nil {
			by = w.tickets[n].author
		}
		if by != me && me != w.owner {
			refuse(403, "Forbidden", "not yours")
			return
		}
		change(in.Record)
		value, _, _ = w.find(in.Collection, in.Rkey)
	default:
		refuse(404, "MethodNotFound", "no")
		return
	}
	_, cid = stored(value)
	json.NewEncoder(out).Encode(map[string]string{"uri": "at://" + w.repo + "/" + in.Collection + "/" + in.Rkey, "cid": cid})
}

func (w *weave) ticketURI(n int) string {
	return "at://" + w.repo + "/org.tangled.track.ticket/" + strconv.Itoa(n)
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// servePulls answers what the index knows about pull requests.
func (w *weave) servePulls(method string, q url.Values, none func(int), say func(any)) {
	of := func(key string) (int, *ticket) {
		n, _ := strconv.Atoi(strings.TrimPrefix(q.Get(key), w.ticketURI(0)[:len(w.ticketURI(0))-1]))
		return n, w.tickets[n]
	}
	switch method {
	case "repo.listPulls":
		items, numbers := []any{}, []int{}
		for n, t := range w.tickets {
			if len(t.rounds) > 0 && (q.Get("status") == "" || q.Get("status") == t.state) {
				numbers = append(numbers, n)
			}
		}
		slices.Sort(numbers)
		slices.Reverse(numbers)
		most, _ := strconv.Atoi(q.Get("limit"))
		below, _ := strconv.Atoi(q.Get("cursor"))
		next := ""
		for _, n := range numbers {
			if below > 0 && n >= below {
				continue
			}
			if len(items) == most {
				break
			}
			t := w.tickets[n]
			items, next = append(items, map[string]any{"uri": w.ticketURI(n), "author": t.author, "state": t.state, "value": map[string]any{"title": map[string]string{"text": t.title}, "targetBranch": t.target, "createdAt": stamp(t.at)}}), strconv.Itoa(n)
		}
		say(map[string]any{"items": items, "cursor": next, "total": len(numbers)})
	case "track.getTicketView":
		n, t := of("uri")
		if t == nil {
			none(404)
			return
		}
		_, cid := t.stored()
		say(map[string]any{"uri": w.ticketURI(n), "cid": cid, "author": map[string]string{"did": t.author}, "title": map[string]string{"text": t.title}, "body": map[string]string{"text": t.body}, "state": t.state, "targetBranch": t.target, "createdAt": stamp(t.at)})
	case "temp.review.listPatches":
		_, t := of("ticket")
		items := []any{}
		if t != nil {
			for _, x := range t.rounds {
				items = append(items, map[string]any{"value": map[string]any{"base": map[string]string{"oid": x.base}, "head": map[string]string{"oid": x.head}, "source": map[string]string{"repo": x.repo, "branch": x.branch}, "createdAt": stamp(x.at), "x-tngl-editor": x.editor}})
			}
		}
		say(map[string]any{"items": items})
	case "feed.listComments":
		n, t := of("subject")
		items := []any{}
		if t != nil {
			for _, c := range t.comments {
				_, cid := c.stored(w, n)
				items = append(items, map[string]any{"uri": "at://" + w.repo + "/org.tangled.feed.comment/" + c.key, "cid": cid, "editor": c.editor, "body": map[string]string{"text": c.text}, "createdAt": stamp(c.at)})
			}
		}
		say(map[string]any{"items": items})
	case "bobbin.awaitRecord":
		say(map[string]any{"status": pick(q.Get("cid") == "", "deleted", "indexed")})
	case "knot.describeKnot":
		say(map[string]any{"capabilities": pick(w.old, []string{"tangled1.0"}, []string{"tangled1.0", "knot-repo-write-tokens"})})
	case "com.atproto.repo.getRecord":
		v, cid, _ := w.find(q.Get("collection"), q.Get("rkey"))
		if f := w.forks[q.Get("repo")]; f != nil && q.Get("collection") == "org.tangled.repo.manifest" {
			v, cid := stored(w.forkManifest(f)["value"].(map[string]any))
			say(map[string]any{"uri": "at://" + f.did, "cid": cid, "value": v})
			return
		}
		if v == nil || q.Get("repo") != w.repo {
			none(400)
			return
		}
		say(map[string]any{"uri": "at://" + w.repo + "/" + q.Get("collection") + "/" + q.Get("rkey"), "cid": cid, "value": v})
	case "temp.track.listTicketEvents":
		_, t := of("ticket")
		if t == nil {
			none(404)
			return
		}
		say(map[string]any{"events": append([]any{}, t.events...)})
	default:
		none(404)
	}
}

// serveWide answers what the index knows about commits, also of forks. All of
// them are in one directory here.
func (w *weave) serveWide(method string, q url.Values, out http.ResponseWriter, none func(int), say func(any)) {
	for _, did := range append(q["repos"], q["repo"]...) {
		if did != w.repo && did != w.fork {
			none(404)
			return
		}
	}
	run := func(args ...string) (string, error) {
		b, err := exec.Command("git", append([]string{"-C", w.dir}, args...)...).Output()
		return string(b), err
	}
	names := func(base, head string) []string {
		text, _ := run("diff", "--name-only", base, head)
		return strings.Fields(text)
	}
	switch method {
	case "temp.git.getDiff", "temp.git.getBlob":
		if method == "temp.git.getDiff" && len(q.Get("base"))+len(q.Get("head")) != 80 {
			none(400)
			return
		}
		w.serveGit(strings.TrimPrefix(method, "temp."), q, out, none, say)
	case "temp.git.listCommits":
		text, err := run("log", "-n", q.Get("limit"), "--format=%H%x00%P%x00%an%x00%aI%x00%B%x01", q.Get("ranges"), "--")
		if err != nil {
			none(404)
			return
		}
		list := []any{}
		for _, c := range strings.Split(strings.Trim(text, "\n\x01"), "\x01") {
			if f := strings.Split(strings.TrimPrefix(c, "\n"), "\x00"); len(f) == 5 {
				list = append(list, map[string]any{"oid": f[0], "parents": strings.Fields(f[1]), "author": map[string]string{"name": f[2], "when": f[3]}, "message": f[4]})
			}
		}
		say(map[string]any{"commits": list})
	case "temp.git.getInterdiff":
		list := []any{}
		for _, name := range names(q.Get("oldHead"), q.Get("newHead")) {
			if slices.Contains(names(q.Get("oldBase"), q.Get("oldHead")), name) || slices.Contains(names(q.Get("newBase"), q.Get("newHead")), name) {
				list = append(list, map[string]any{"lhsSrc": map[string]any{"path": name}, "rhsSrc": map[string]any{"path": name}})
			}
		}
		say(map[string]any{"diffs": list})
	case "temp.git.getMergeBase":
		text, err := run("merge-base", q.Get("base"), q.Get("head"))
		if err != nil {
			none(404)
			return
		}
		say(map[string]any{"commit": map[string]string{"oid": strings.TrimSpace(text)}})
	case "temp.git.mergeCheck":
		if len(q.Get("target"))+len(q.Get("source")) != 80 {
			none(400)
			return
		}
		text, err := run("merge-tree", "--write-tree", "--name-only", "--no-messages", q.Get("target"), q.Get("source"))
		list := []any{}
		if err != nil {
			for _, name := range strings.Fields(text)[1:] {
				list = append(list, map[string]string{"filename": name, "reason": "content"})
			}
		}
		say(map[string]any{"isConflicted": err != nil, "conflicts": list})
	default:
		none(404)
	}
}

func (w *weave) serveBlame(q url.Values, none func(int), say func(any)) {
	b, err := exec.Command("git", "-C", w.dir, "blame", "-l", "--root", "-s", q.Get("ref"), "--", q.Get("path")).Output()
	if err != nil {
		none(404)
		return
	}
	commits, runs, seen := []any{}, []any{}, map[string]bool{}
	for i, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		oid := l[:40]
		if !seen[oid] {
			seen[oid] = true
			about, _ := exec.Command("git", "-C", w.dir, "log", "-1", "--format=%s%n%aI%n%an", oid).Output()
			f := strings.Split(string(about), "\n")
			commits = append(commits, map[string]any{"sha": oid, "subject": f[0], "authoredAt": f[1], "author": map[string]string{"name": f[2]}})
		}
		runs = append(runs, map[string]any{"start": i + 1, "count": 1, "commit": oid})
	}
	say(map[string]any{"commit": q.Get("ref"), "commits": commits, "runs": runs})
}

// person is someone on Tangled.
func (p *provider) person(handle string) string {
	did := newDID()
	name(handle, did)
	document(did, handle, p.URL)
	return did
}

func TestTangledPulls(t *testing.T) {
	c, w, p, root, amy := startReef(t)
	root.federate("any")
	pat := p.person("pat.reef.net")
	kelp := samAt + "/kelp"
	base := w.commit("Write a poem", map[string]string{"poem.txt": "one\ntwo\nthree\nfour\nfive\nsix\n"})
	w.git("checkout", "-qb", "tide")
	one := w.commit("Change the second line", map[string]string{"poem.txt": "one\nTWO\nthree\nfour\nfive\nsix\n", "shell.txt": "shell\n"})
	two := w.commit("Add a line on top", map[string]string{"poem.txt": "zero\none\nTWO\nthree\nfour\nfive\nsix\n"})
	w.git("checkout", "-q", "main")
	w.commit("Change something else", map[string]string{"other.txt": "other\n"})
	ago := func(m int) time.Time { return time.Now().Add(-time.Duration(m) * time.Minute) }
	link := func(version int, lines string) string {
		return fmt.Sprintf("[`poem.txt:2`](<https://tangled.org/sam.reef.net/kelp/pulls/3/%d#file-poem.txt:%s>) ", version, lines)
	}
	w.mu.Lock()
	w.forkOwner = pat
	w.tickets[2] = &ticket{author: pat, title: "Only an issue", state: "open", at: ago(60)}
	w.tickets[3] = &ticket{author: pat, title: "Louder <b>kelp</b>", body: "Because **loud**. <script>alert(1)</script>", state: "open", target: "main", at: ago(50),
		rounds: []weaveRound{{base, one, w.fork, "tide", pat, ago(50)}, {base, two, w.fork, "tide", pat, ago(20)}},
		comments: []*weaveComment{
			{"3aaa", w.owner, "A plain comment", ago(40), nil},
			{"3bbb", w.owner, link(0, "R2") + "Too loud", ago(39), nil},
			{"3ccc", w.owner, link(7, "R2") + "No such version", ago(38), nil},
			{"3ddd", "did:evil:x", "Nobody said this", ago(37), nil},
		},
		events: []any{map[string]any{"$type": "org.tangled.temp.track.listTicketEvents#eventTitleChanged", "actor": pat, "createdAt": stamp(ago(30))}}}
	w.tickets[4] = &ticket{author: w.owner, title: "Done already", state: "completed", target: "main", at: ago(45), rounds: []weaveRound{{base, one, w.repo, "tide", w.owner, ago(45)}},
		events: []any{map[string]any{"$type": "org.tangled.temp.track.listTicketEvents#eventStateChanged", "actor": w.owner, "state": "completed", "createdAt": stamp(ago(5))}}}
	w.mu.Unlock()

	list := amy.get(kelp+"/pulls").want(t, 200, "Louder &lt;b&gt;kelp", "#3 by pat.reef.net", `href="`+kelp+`/pulls/3"`, `href="`+kelp+`/pulls/new"`)
	lacks(t, "the open ones", list, "Only an issue", "Done already")
	lacks(t, "the closed ones", amy.get(kelp+"/pulls?state=closed").want(t, 200, "Done already"), "Louder")
	pg := amy.get(kelp+"/pulls/3").want(t, 200, "<strong>loud</strong>", "tide", "A plain comment", "Too loud", "No such version", "revision 2", "pat.reef.net", "/tide-pool", "Change the second line", "Add a line on top", "sam.reef.net")
	lacks(t, "the push request", pg, "<script>alert", "Nobody said this", "Reviews", "Approve")
	amy.get(kelp+"/pulls/4").want(t, 200, "Merged", "merged this")

	// The line that was commented on has moved down by one.
	amy.get(kelp+"/pulls/3/files").want(t, 200, "+zero", "+TWO", "shell.txt", "Too loud")
	lacks(t, "the first revision", amy.get(kelp+"/pulls/3/files?rev=1").want(t, 200, "+TWO", "Too loud"), "+zero")
	lacks(t, "the difference", amy.get(kelp+"/pulls/3/files?rev=2&from=1").want(t, 200, "+zero"), "shell.txt", "target branch moved")
	lacks(t, "the commit", amy.get(kelp+"/pulls/3/commits/"+two).want(t, 200, "Add a line on top", "+zero"), "+shell")
	amy.get(kelp+"/tree/main/poem.txt?view=blame").want(t, 200, "Write a poem", "three")
	for _, bad := range []string{"/pulls/2", "/pulls/99", "/pulls/0", "/pulls/x", "/pulls/2/files", "/pulls/3/files?rev=3", "/pulls/3/commits/" + base, "/pulls/3/commits/HEAD", "/pulls?cursor=../x"} {
		amy.get(kelp+bad).want(t, 404)
	}

	// Another version of it on top of what main is now, and one that conflicts.
	w.git("checkout", "-q", "tide")
	w.git("rebase", "-q", "main")
	three := strings.TrimSpace(w.git("rev-parse", "HEAD"))
	tip := strings.TrimSpace(w.git("rev-parse", "main"))
	w.git("checkout", "-q", "main")
	w.commit("Quieter", map[string]string{"poem.txt": "one\ntoo\nthree\nfour\nfive\nsix\n"})
	w.mu.Lock()
	w.tickets[5] = &ticket{author: pat, title: "Rebased", state: "open", target: "main", at: ago(3), rounds: []weaveRound{{base, two, w.fork, "tide", pat, ago(3)}, {tip, three, w.fork, "tide", pat, ago(2)}}}
	for n := 10; n < 70; n++ {
		w.tickets[n] = &ticket{author: pat, title: fmt.Sprintf("Wave %02d.", n), state: "open", target: "main", at: ago(1), rounds: []weaveRound{{base, one, w.fork, "tide", pat, ago(1)}}}
	}
	w.mu.Unlock()
	c.stop()
	c.start() // answers are kept for a moment
	lacks(t, "a rebase", amy.get(kelp+"/pulls/5/files?rev=2&from=1").want(t, 200, "target branch moved"), "other.txt")
	amy.get(kelp+"/pulls/5").want(t, 200, "poem.txt", "conflict")
	older := regexp.MustCompile(`href="([^"]+cursor=[^"]+)">Older`).FindStringSubmatch(amy.get(kelp+"/pulls").want(t, 200, "Wave 69.", "Wave 20.").body)
	if older == nil {
		t.Fatal("no way to older ones")
	}
	lacks(t, "the second page", amy.get(html.UnescapeString(older[1])).want(t, 200, "Wave 19.", "Louder"), "Wave 20.", "Older")
}

func (b *browser) takePart(p *provider, handle string) page {
	b.t.Helper()
	pg := b.post("/-/connect", "name", handle, "write", "1", "take", "1").want(b.t, 200, "Taking you to")
	return b.answer(p.approve(html.UnescapeString(continueRE.FindStringSubmatch(pg.body)[1])))
}

func TestTangledTakePart(t *testing.T) {
	c, w, p, root, amy := startReef(t)
	root.federate("any")
	kelp := samAt + "/kelp"
	base := w.commit("Write a poem", map[string]string{"poem.txt": "one\ntwo\nthree\n"})
	w.git("checkout", "-qb", "tide")
	head := w.commit("Change the second line", map[string]string{"poem.txt": "one\nTWO\nthree\n"})
	w.git("checkout", "-q", "main")
	did := p.person("amy.reef.net")
	open := func(n int, author string) *ticket {
		w.mu.Lock()
		defer w.mu.Unlock()
		x := &ticket{author: author, title: "Louder", body: "Because.", state: "open", target: "main", at: time.Now().Add(-time.Hour), rounds: []weaveRound{{base, head, w.repo, "tide", author, time.Now().Add(-time.Hour)}}}
		w.tickets[n] = x
		return x
	}
	theirs, hers := open(1, w.owner), open(2, did)
	w.mu.Lock()
	theirs.comments = []*weaveComment{{"3sam", w.owner, "By Sam", time.Now().Add(-time.Minute), nil}}
	w.mu.Unlock()
	at := kelp + "/pulls/1"

	// Nobody writes before they allow it, and less is not enough.
	lacks(t, "the page", amy.get(at).want(t, 200, "Take part from here", "take=1"), "Write a comment")
	amy.post(at+"/comment", "body", "Too early").want(t, 200, "Link your account to use Tangled", `name="take"`, "goes to Tangled in your name")
	amy.allow(p, "amy.reef.net", "")
	amy.post(at+"/comment", "body", "Too early").want(t, 200, "Take part in push requests on Tangled", "amy.reef.net")
	p.scope = wideScope
	amy.takePart(p, "").want(t, 422, "did not allow this Cast to take part")
	p.scope = ""
	amy.post("/-/follow"+samAt, "on", "1").want(t, 200, "Following") // what she had still works
	if w.count("com.atproto.repo.createRecord") != 0 {
		t.Fatal("something was sent")
	}
	amy.takePart(p, "").want(t, 200, "Accounts linked")
	if p.live() != 1 {
		t.Errorf("%d can write, the older access should have ended", p.live())
	}
	amy.get("/-/settings").want(t, 200, "take part in push requests on Tangled")

	// Comments, also on lines.
	pg := amy.get(at).want(t, 200, "Write a comment", "By Sam")
	lacks(t, "the page", pg, "Take part from here", "Reviews", "Reply", "Close push request", "edit-3sam", "Report")
	amy.post(at+"/comment", "body", "Lovely **waves**").want(t, 200, "Lovely <strong>waves</strong>", "edit-3new1")
	if !strings.Contains(w.tickets[1].comments[1].text, "Lovely") || w.tickets[1].comments[1].editor != did {
		t.Fatalf("%+v", w.tickets[1].comments[1])
	}
	said := p.has(did, "org.tangled.graph.attestation")
	_, cid := theirs.comments[1].stored(w, 1)
	if len(said) != 1 {
		t.Fatalf("attested: %s", said)
	}
	for _, v := range said {
		if !strings.Contains(string(v), cid) || !strings.Contains(string(v), "/org.tangled.feed.comment/3new1") {
			t.Errorf("attested: %s", v)
		}
	}
	amy.post(at+"/comment", "body", "This line", "rev", "1", "new_path", "poem.txt", "side", "new", "start", "2").want(t, 200, "This line", "+TWO")
	line := "[`poem.txt:2`](<https://tangled.org/sam.reef.net/kelp/pulls/1/0#file-poem.txt:R2>) "
	if got := theirs.comments[2].text; got != line+"This line" {
		t.Errorf("%q", got)
	}
	amy.post(at+"/comment", "body", "No", "rev", "1", "new_path", "poem.txt", "side", "new", "start", "900").want(t, 422, "lines that the diff shows")
	amy.post(at+"/comment", "body", "No", "rev", "9", "new_path", "poem.txt", "side", "new", "start", "2").want(t, 404)
	amy.post(at+"/comment", "body", "No", "reply_to", "3sam").want(t, 422, "no replies")
	amy.post(at+"/comment", "body", " ").want(t, 422, "Write something")
	amy.post(at+"/comment-edit", "comment", "3new2", "body", "That line").want(t, 200, "That line")
	if got := theirs.comments[2].text; got != line+"That line" {
		t.Errorf("the lines are lost: %q", got)
	}
	amy.post(at+"/comment-edit", "comment", "3sam", "body", "Mine now").want(t, 403)
	amy.post(at+"/comment-delete", "comment", "3sam").want(t, 403)
	amy.post(kelp+"/pulls/2/comment-delete", "comment", "3new1").want(t, 404) // it is in another one
	amy.post(at+"/comment-delete", "comment", "../x").want(t, 404)
	lacks(t, "the page", amy.post(at+"/comment-delete", "comment", "3new1").want(t, 200), "Lovely")

	// Her own can be changed, and those of others cannot.
	amy.post(at+"/edit", "title", "Mine", "body", "").want(t, 422, "does not let you")
	amy.post(at+"/close").want(t, 422, "does not let you")
	hers2 := kelp + "/pulls/2"
	amy.get(hers2).want(t, 200, "Close push request", "edit-pull")
	amy.post(hers2+"/edit", "title", "Much louder", "body", "").want(t, 200, "Much louder", "No description")
	amy.post(hers2+"/close", "body", "Never mind").want(t, 200, "Never mind", "Closed", "Reopen push request")
	if hers.state != "closed" || hers.title != "Much louder" || hers.target != "main" {
		t.Errorf("%+v", hers)
	}
	amy.post(hers2+"/reopen").want(t, 200, "Close push request")
	w.mu.Lock()
	hers.state, hers.record = "completed", nil
	w.mu.Unlock()
	c.stop()
	c.start()
	amy.post(hers2+"/close").want(t, 422, "merged already")
	for _, x := range []string{"/review", "/merge", "/resend", "/assign", "/nope"} {
		amy.post(at+x, "body", "x").want(t, 404)
	}
	amy.post(kelp+"/pulls/99/comment", "body", "x").want(t, 404)

	// An older knot wants a token for itself.
	w.mu.Lock()
	w.old = true
	w.mu.Unlock()
	c.stop()
	c.start()
	amy.post(at+"/comment", "body", "To an older knot").want(t, 200, "To an older knot")

	// No token is used twice, and all are gone after a while.
	seen := map[string]bool{}
	for _, token := range w.tokens {
		if seen[token] {
			t.Error("a token was used twice")
		}
		seen[token] = true
	}

	// What it says shows up, but only as text.
	w.mu.Lock()
	w.no = "No <b>comments</b> today"
	w.mu.Unlock()
	amy.post(at+"/comment", "body", "x").want(t, 422, "Tangled says: No &lt;b&gt;comments&lt;/b&gt; today")
	w.mu.Lock()
	w.no, w.twist = "", true
	w.mu.Unlock()

	// She does not stand by what a knot puts into her mouth.
	n := len(p.has(did, "org.tangled.graph.attestation"))
	amy.post(at+"/comment", "body", "I keep it all").want(t, 200)
	if len(p.has(did, "org.tangled.graph.attestation")) != n {
		t.Error("another text was attested")
	}

	// A knot that is not the home of the repo gets no token, though the index
	// names it.
	document(w.repo, "kelp.reef.net", p.URL)
	before := len(w.tokens)
	amy.post(at+"/comment", "body", "To the wrong one").want(t, 422, "does not agree on where")
	if len(w.tokens) != before {
		t.Error("a token was sent to the wrong server")
	}
	amy.post("/-/connect/stop").want(t, 200)
	amy.get(at).want(t, 200, "Take part from here")
}

func TestTangledOpen(t *testing.T) {
	c, w, p, root, amy0 := startReef(t)
	root.federate("any")
	was := tangled.Knot
	tangled.Knot = w.URL
	t.Cleanup(func() { tangled.Knot = was })
	kelp := samAt + "/kelp"
	did := p.person("amy.reef.net")
	amy0.allow(p, "amy.reef.net", "")
	amy, bob := amy0.machine("amy"), root.invite("bob")

	// A fork here comes first.
	amy.get(kelp).want(t, 200, kelp+"/fork")
	amy.get(kelp+"/pulls").want(t, 200, "New push request")
	amy.get(kelp+"/pulls/new").want(t, 200, "Take part in push requests on Tangled")
	amy.takePart(p, "").want(t, 200, "Accounts linked")
	amy.get(kelp+"/pulls/new").want(t, 200, "Fork it")
	amy.get(kelp+"/fork").want(t, 200, "The fork is public, so that Tangled")
	amy.post(kelp+"/fork", "name", "kelp").want(t, 200)
	amy.filled("amy/kelp")
	amy.get("/amy/kelp").want(t, 200, "Fork of sam.reef.net/kelp", `href="`+kelp+`"`)
	amy.git("", "clone", "-q", c.sshURL("amy/kelp"), "kelp")
	amy.commit("kelp", "tide.txt", "high\n", "Raise the tide\n\nBy a bit.")
	amy.git("kelp", "push", "-q", "origin", "HEAD:tide")
	head := amy.git("kelp", "rev-parse", "HEAD")

	// The original goes on meanwhile, which only the preview needs.
	w.commit("Prune", map[string]string{"new.txt": "new\n"})
	pg := amy.get(kelp+"/pulls/new?from=amy/kelp&source=tide&target=main").want(t, 200, "1 commit", "Raise the tide", "By a bit.", "This is public on Tangled")
	lacks(t, "the preview", pg, "As a stack")
	if len(w.forks) != 0 || w.count("git push") != 0 {
		t.Fatal("looking made a fork there")
	}
	open := func(b *browser, kv ...string) page {
		all := []string{"from", "amy/kelp", "source", "tide", "target", "main", "title", "Raise the tide", "body", "Because."}
		for i := 0; i < len(kv); i += 2 {
			all[slices.Index(all, kv[i])+1] = kv[i+1]
		}
		return b.post(kelp+"/pulls", all...)
	}
	open(bob).want(t, 200, "Link your account")
	open(amy.browser, "source", "nope").want(t, 422)
	open(amy.browser, "target", "nope").want(t, 422, "no branch named")
	open(amy.browser, "source", "main").want(t, 422, "no commits that")
	open(amy.browser, "from", "sam/x").want(t, 404)
	if len(w.forks) != 0 || len(w.tickets) != 0 {
		t.Fatal("a failure left something there")
	}

	// Without a server that takes forks, or one that takes revisions, nothing is left.
	w.set(func() { w.closed = true })
	open(amy.browser).want(t, 422, "Fork the repo on Tangled yourself")
	w.set(func() { w.closed, w.stuck = false, true })
	open(amy.browser).want(t, 422, "Tangled says: bad revision")
	if len(w.tickets) != 0 {
		t.Error("a push request without commits is left")
	}
	w.set(func() { w.stuck = false })

	pg = open(amy.browser).want(t, 200, "Raise the tide", "Because.", "Close push request", "Mute")
	if !strings.HasSuffix(pg.path, "/pulls/1") || len(w.forks) != 1 {
		t.Fatalf("%s, %d forks", pg.path, len(w.forks))
	}
	var fork *weaveFork
	for _, fork = range w.forks {
	}
	if fork.owner != did || fork.name != "kelp" || fork.head("tide") != head {
		t.Errorf("%+v is at %s", fork, fork.head("tide"))
	}
	if d := p.has(did, "org.tangled.repo.declaration"); len(d) != 1 || !strings.Contains(string(d["kelp"]), fork.did) {
		t.Errorf("declared %s", d)
	}
	x := w.tickets[1]
	if len(x.rounds) != 1 || x.rounds[0].head != head || x.author != did || x.target != "main" {
		t.Fatalf("%+v", x)
	}
	if n := len(p.has(did, "org.tangled.graph.attestation")); n != 2 {
		t.Errorf("%d attested, not the push request and its revision", n)
	}
	for _, token := range w.tokens {
		for _, col := range []string{"problem", "head", "title"} {
			if strings.Contains(c.row("SELECT group_concat("+col+") FROM cast_threads"), token) {
				t.Error("a token was stored")
			}
		}
	}

	// What is pushed here later follows, also when it replaces commits.
	amy.git("kelp", "commit", "-q", "--amend", "-m", "Raise the tide more")
	amy.git("kelp", "push", "-qf", "origin", "HEAD:tide")
	next := amy.git("kelp", "rev-parse", "HEAD")
	c.eventually("the push to arrive there", func() bool { return w.revisions(1) == 2 })
	if x.rounds[1].head != next || fork.head("tide") != next || len(w.forks) != 1 {
		t.Errorf("%+v", x.rounds)
	}
	c.eventually("it to be noted", func() bool { return c.row("SELECT head FROM cast_threads") == next })
	amy.git("kelp", "push", "-q", "origin", "HEAD:other") // is not offered

	// If it cannot, she sees why, and it goes on once it can.
	w.set(func() { w.stuck = true })
	amy.commit("kelp", "tide.txt", "higher\n", "Raise it again")
	amy.git("kelp", "push", "-q", "origin", "HEAD:tide")
	c.eventually("the problem to show", func() bool { return c.row("SELECT problem FROM cast_threads") != "" })
	amy.get(kelp+"/pulls/1").want(t, 200, "not on Tangled yet", "bad revision", "Send them again")
	amy.post(kelp+"/pulls/1/resend").want(t, 422, "bad revision")
	w.set(func() { w.stuck = false })
	lacks(t, "the page", amy.post(kelp+"/pulls/1/resend").want(t, 200), "not on Tangled yet")
	if n := w.revisions(1); n != 3 {
		t.Errorf("%d revisions", n)
	}
	amy.post(kelp+"/pulls/1/resend").want(t, 404)

	// While it is closed nothing follows, and all of it does afterwards.
	amy.post(kelp+"/pulls/1/close").want(t, 200, "Reopen push request")
	amy.commit("kelp", "tide.txt", "highest\n", "Raise it once more")
	amy.git("kelp", "push", "-q", "origin", "HEAD:tide")
	amy.post(kelp+"/pulls/1/reopen").want(t, 200, "Close push request")
	c.eventually("the rest to arrive", func() bool { return w.revisions(1) == 4 })

	// Commits that are only there stay there.
	stray := strings.TrimSpace(w.git("commit-tree", "-m", "Only here", "HEAD^{tree}"))
	if out, err := exec.Command("git", "-C", fork.dir, "fetch", "-q", w.dir, "main").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	w.git("push", "-q", fork.dir, stray+":refs/heads/mine")
	amy.git("kelp", "push", "-q", "origin", "HEAD:mine")
	open(amy.browser, "source", "mine").want(t, 422, "already has a branch")
	if fork.head("mine") != stray {
		t.Error("her commits there are lost")
	}

	// News of others reach her inbox, and only once.
	say := func(who, text string) {
		w.set(func() {
			x.comments = append(x.comments, &weaveComment{"3say" + strconv.Itoa(len(x.comments)), who, text, time.Now(), nil})
		})
		c.exec("UPDATE cast_threads SET looked_at = 0, newest = newest - 5")
		c.stop()
		c.start()
	}
	say(did, "I said this on Tangled")
	c.eventually("it to look", func() bool { return c.row("SELECT looked_at FROM cast_threads") != "0" })
	amy.get("/-/inbox").want(t, 200, "All caught up")
	w.set(func() {
		x.comments = append(x.comments, &weaveComment{"3future", w.owner, "From later", time.Now().Add(1000 * time.Hour), nil})
	})
	say(w.owner, "Nice <i>tide</i>")
	c.eventually("the news", func() bool { return strings.Contains(amy.get("/-/inbox").body, "Raise the tide") })
	pg = amy.get("/-/inbox").want(t, 200, "sam.reef.net", "commented", kelp+"/pulls/1")
	lacks(t, "the inbox", pg, "@tangled commented", "Nice")
	amy.get(kelp+"/pulls/1").want(t, 200, "Nice")
	amy.get("/-/inbox").want(t, 200, "All caught up")
	c.exec("UPDATE cast_threads SET looked_at = 0")
	c.stop()
	c.start()
	c.eventually("it to look again", func() bool { return c.row("SELECT looked_at FROM cast_threads") != "0" })
	amy.get("/-/inbox").want(t, 200, "All caught up") // whatever date a comment claims
	amy.post(kelp+"/pulls/1/mute", "on", "1").want(t, 200, "Unmute")

	// Others cannot use her fork, and nothing goes out without her permission.
	bob.get("/-/inbox").want(t, 200, "All caught up")
	amy.post("/-/connect/stop").want(t, 200)
	pushes := w.count("git push")
	amy.commit("kelp", "tide.txt", "low\n", "Lower it")
	amy.git("kelp", "push", "-q", "origin", "HEAD:tide")
	c.eventually("it to give up", func() bool { return strings.Contains(c.row("SELECT problem FROM cast_threads"), "no longer") })
	if w.count("git push") != pushes || w.revisions(1) != 4 {
		t.Error("it was sent without permission")
	}
}

// A fork that someone made on Tangled is used, and their own repo needs none.
func TestTangledOpenOwn(t *testing.T) {
	c, w, p, root, amy0 := startReef(t)
	root.federate("any")
	kelp := samAt + "/kelp"
	did := p.person("amy.reef.net")
	w.set(func() { w.old, w.closed = true, true })
	theirs := w.addFork(did, "kelp-of-mine")
	amy0.takePart(p, "amy.reef.net").want(t, 200, "Accounts linked")
	sam0 := root.invite("sam")
	name("sam.reef.net", w.owner)
	sam0.takePart(p, "sam.reef.net").want(t, 200, "Accounts linked")
	for n, u := range []*gitUser{amy0.machine("amy"), sam0.machine("sam")} {
		u.post(kelp+"/fork", "name", "kelp").want(t, 200)
		u.filled(u.name + "/kelp")
		u.git("", "clone", "-q", c.sshURL(u.name+"/kelp"), "kelp")
		u.commit("kelp", u.name+".txt", "x\n", "By "+u.name)
		u.git("kelp", "push", "-q", "origin", "HEAD:by-"+u.name)
		u.post(kelp+"/pulls", "from", u.name+"/kelp", "source", "by-"+u.name, "target", "main", "title", "By "+u.name).want(t, 200, "By "+u.name)
		if w.revisions(n+1) != 1 {
			t.Fatalf("%d is missing", n+1)
		}
	}
	if len(w.forks) != 1 || theirs.head("by-amy") == "" || strings.TrimSpace(w.git("rev-parse", "by-sam")) == "" {
		t.Errorf("%d forks", len(w.forks))
	}
}

func (w *weave) set(do func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	do()
}

func (w *weave) revisions(n int) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.tickets[n].rounds)
}
