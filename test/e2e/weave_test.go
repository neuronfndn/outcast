package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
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

// find returns the record at a place, with what changes it.
func (w *weave) find(kind, key string) (value map[string]any, cid string, change func(map[string]any)) {
	if n, _ := strconv.Atoi(key); kind == "org.tangled.track.ticket" && w.tickets[n] != nil {
		t := w.tickets[n]
		value, cid = t.stored()
		return value, cid, func(v map[string]any) {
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
	me := w.who(token, method, w.audience())
	if me == "" {
		refuse(401, "AuthMissing", "no")
		return
	}
	w.tokens = append(w.tokens, token)
	if w.no != "" {
		refuse(400, "InvalidRequest", w.no)
		return
	}
	var in struct {
		Repo, Collection, Rkey, SwapRecord string
		Record                             map[string]any
	}
	d := json.NewDecoder(r.Body)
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

	list := amy.get(kelp+"/pulls").want(t, 200, "Louder &lt;b&gt;kelp", "#3 by pat.reef.net", `href="`+kelp+`/pulls/3"`)
	lacks(t, "the open ones", list, "Only an issue", "Done already", "/pulls/new")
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
	for _, x := range []string{"/review", "/merge", "/mute", "/assign", "/nope"} {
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
