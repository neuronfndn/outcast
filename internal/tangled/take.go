package tangled

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

// People take part in push requests on Tangled with the account they linked.
// What they write goes to the knot of the repo, which decides whether they may.
// It asks for a token of their account server, that is good for one method on
// that repo and for some minutes.

const (
	markdownKind = "org.tangled.markup.markdown"
	showsUp      = 6 * time.Second // to wait until the index knows what was written
)

// written is what a knot says about a record it took.
type written struct {
	URI    string `json:"uri"`
	CID    string `json:"cid"`
	Change string `json:"x-tngl-change"`
}

// wrong is what an answer other than OK means for people.
type wrong struct {
	status  int
	Code    string `json:"error"`
	Message string `json:"message"`
}

func (w *wrong) Error() string { return "status " + strconv.Itoa(w.status) + " " + w.Code }

func (w *wrong) say() error {
	switch why := clean.Line(w.Message, 300); {
	case w.status == http.StatusConflict:
		return fail.Invalid("Someone else changed this at the same moment. Look at it again.")
	case w.status == http.StatusUnauthorized:
		return fail.Invalid("Tangled did not accept your account. Try again in a moment.")
	case w.status == http.StatusForbidden:
		return fail.Invalid("Tangled does not let you do that.")
	case w.status == http.StatusNotFound:
		return fail.ErrNotFound
	case w.status == http.StatusTooManyRequests:
		return fail.Invalid("Tangled has too much to do right now. Wait a moment and try again.")
	case w.status >= 500 || why == "":
		return errSilent
	default:
		return fail.Invalidf("Tangled says: %s", why)
	}
}

// send makes one request that is not cached. Only an answer of 200 is no error,
// and any other is a *wrong.
func (s *Service) send(ctx context.Context, method, at, token string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, at, body)
	if err != nil {
		return nil, fail.ErrNotFound
	}
	req.Header.Set("User-Agent", "Outcast")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if err := s.begin(req.URL.Host); err != nil {
		return nil, err
	}
	down := false
	defer func() { s.end(req.URL.Host, down) }()
	client := s.client
	if strings.HasSuffix(at, "/org.tangled.repo.createRepo") || strings.HasSuffix(at, "/org.tangled.review.submitPatch") {
		client = s.slow // these copy commits
	}
	res, err := client.Do(req)
	if err != nil {
		down = ctx.Err() == nil
		return nil, errSilent
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, errSilent
	}
	if res.StatusCode != http.StatusOK {
		w := &wrong{}
		json.Unmarshal(data, w)
		w.status = res.StatusCode
		return nil, w
	}
	return data, nil
}

// audience is whom a token for a repo is for. The index names the knot, but the
// token could be used on another one, so the repo itself has to name it, too.
func (s *Service) audience(ctx context.Context, did, knot string) (string, error) {
	home, err := s.people.Host(ctx, did)
	if err != nil {
		return "", err
	}
	if home != knot {
		return "", fail.Invalid("Tangled does not agree on where this repo is, so nothing was sent.")
	}
	about, err := get[struct {
		Can []string `json:"capabilities"`
	}](ctx, s, knot, "org.tangled.knot.describeKnot", nil, time.Now().Unix()/int64(fresh.Seconds()))
	if err != nil && !missing(err) {
		return "", err
	}
	if err == nil && slices.Contains(about.Can, "knot-repo-write-tokens") {
		return did, nil
	}
	return hostDID(knot), nil
}

// hostDID is the DID of a knot itself.
func hostDID(knot string) string {
	_, host, _ := strings.Cut(knot, "://")
	return "did:web:" + strings.ReplaceAll(host, ":", "%3A")
}

// call does something at a knot in the name of someone here.
func (s *Service) call(ctx context.Context, userID, knot, audience, method string, in map[string]any, out any) error {
	err := s.try(ctx, userID, knot, audience, method, in, out)
	if w := (*wrong)(nil); errors.As(err, &w) {
		return w.say()
	}
	return err
}

// try is call for those who care what is *wrong.
func (s *Service) try(ctx context.Context, userID, knot, audience, method string, in map[string]any, out any) error {
	token, err := s.people.Token(ctx, userID, audience, method)
	if err != nil {
		return err
	}
	data, err := s.send(ctx, http.MethodPost, knot+"/xrpc/"+method, token, in)
	if w := (*wrong)(nil); errors.As(err, &w) {
		s.log.Info("a knot refused", "knot", knot, "method", method, "status", w.status, "error", clean.Line(w.Code, 100), "message", clean.Line(w.Message, 200))
		return err
	} else if err != nil {
		return err
	}
	if out != nil && json.Unmarshal(data, out) != nil {
		return errSilent
	}
	return nil
}

func (s *Service) write(ctx context.Context, userID string, r *Repo, method string, in map[string]any, out any) error {
	to, err := s.audience(ctx, r.ID, r.knot)
	if err != nil {
		return err
	}
	in["repo"] = r.ID
	return s.call(ctx, userID, r.knot, to, method, in, out)
}

// record reads the current version of one in the account of a repo.
func (s *Service) record(ctx context.Context, r *Repo, kind, key string) (value map[string]any, cid string, err error) {
	at := r.knot + "/xrpc/com.atproto.repo.getRecord?" + url.Values{"repo": {r.ID}, "collection": {kind}, "rkey": {key}}.Encode()
	data, err := s.fetch(ctx, at, 1<<20)
	if err != nil {
		return nil, "", err
	}
	var v struct {
		CID   string         `json:"cid"`
		Value map[string]any `json:"value"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&v) != nil || v.Value == nil || !atproto.ValidCID(v.CID) {
		return nil, "", errSilent
	}
	return v.Value, v.CID, nil
}

// done finishes what someone wrote. In their own account it says that the
// record is by them, as Tangled does. A knot can store what it likes, so that is
// only said of one that has what they sent. Then it waits a little until the
// index has it, for the page that comes next. Nothing here undoes the write.
func (s *Service) done(ctx context.Context, userID string, r *Repo, w written, right func(value map[string]any) bool) {
	defer s.changed(r)
	rest, ok := strings.CutPrefix(w.URI, "at://"+r.ID+"/")
	kind, key, _ := strings.Cut(rest, "/")
	if !ok || key == "" || strings.Contains(key, "/") || !atproto.ValidCID(w.CID) {
		return
	}
	each(2, 2, func(i int) error {
		if i == 0 {
			s.settle(ctx, url.Values{"uri": {w.URI}, "cid": {w.CID}})
			return nil
		}
		value, cid, err := s.record(ctx, r, kind, key)
		if err != nil || cid != w.CID {
			return err
		}
		if real, err := atproto.CID(value); err != nil || real != cid || !right(value) {
			s.log.Warn("a knot stored something else than was sent", "knot", r.knot, "record", w.URI)
			return nil
		}
		a := map[string]any{"subject": map[string]any{"uri": w.URI, "cid": w.CID}, "createdAt": stamp()}
		if oidRE.MatchString(w.Change) {
			a["change"] = w.Change
		}
		if _, err := s.people.Create(ctx, userID, atproto.Attest, a); err != nil {
			s.log.Debug("attest", "err", err)
		}
		return nil
	})
}

// holds tells whether a record has all that was sent.
func holds(sent map[string]any) func(value map[string]any) bool {
	return func(value map[string]any) bool { return same(value, sent) }
}

func same(value, sent map[string]any) bool {
	b, err := json.Marshal(sent)
	if err != nil {
		return false
	}
	var want map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&want) != nil {
		return false
	}
	for k, v := range want {
		if !reflect.DeepEqual(value[k], v) {
			return false
		}
	}
	// Nor may there be more, except for what Tangled itself notes.
	for k := range value {
		if _, ok := want[k]; !ok && !strings.HasPrefix(k, "x-tngl-") {
			return false
		}
	}
	return true
}

// settle waits until the index knows a record, or no longer has one.
func (s *Service) settle(ctx context.Context, q url.Values) {
	ctx, cancel := context.WithTimeout(ctx, showsUp)
	defer cancel()
	for wait := 200 * time.Millisecond; ; wait = min(2*wait, 2*time.Second) {
		data, err := s.send(ctx, http.MethodGet, Index+"/xrpc/org.tangled.bobbin.awaitRecord?"+q.Encode(), "", nil)
		var v struct {
			Status string `json:"status"`
		}
		if err == nil && json.Unmarshal(data, &v) == nil && (v.Status == "indexed") == q.Has("cid") {
			return
		}
		if w := (*wrong)(nil); err != nil && (!errors.As(err, &w) || w.status == http.StatusNotFound) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Actor is someone here as Tangled knows them, or nobody if they have not
// allowed this Cast to take part for them.
func (s *Service) Actor(ctx context.Context, userID string) (repo.Actor, error) {
	if ok, err := s.people.Takes(ctx, userID); err != nil || !ok {
		return repo.Actor{}, err
	}
	a, err := s.people.Account(ctx, userID)
	if err != nil || a == nil {
		return repo.Actor{}, err
	}
	return repo.Actor{UserID: a.Did, Username: cmp.Or(a.Handle, a.Did)}, nil
}

// me is the DID of someone who takes part.
func (s *Service) me(ctx context.Context, userID string) (string, error) {
	a, err := s.Actor(ctx, userID)
	if err == nil && a.Anonymous() {
		return "", atproto.ErrNoAccess
	}
	return a.UserID, err
}

func markdown(text string) map[string]any {
	return map[string]any{"$type": markdownKind, "text": text}
}

// begun is for all that changes a push request. The rounds tell that it is one,
// as issues are the same kind of record.
func (s *Service) begun(ctx context.Context, userID string, r *Repo, number int64) (me string, rounds []round, err error) {
	if number < 1 {
		return "", nil, fail.ErrNotFound
	}
	if me, err = s.me(ctx, userID); err != nil {
		return "", nil, err
	}
	rounds, err = s.rounds(ctx, r, number)
	return me, rounds, err
}

// Comment says something about a push request, or about lines in one of its
// revisions.
func (s *Service) Comment(ctx context.Context, userID string, r *Repo, number int64, body string, at *pull.LineRef) error {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	body, err := pull.CleanBody(body, true)
	if err != nil {
		return err
	}
	_, rounds, err := s.begun(ctx, userID, r, number)
	if err != nil {
		return err
	}
	if at != nil {
		if at.Revision < 1 || at.Revision > len(rounds) {
			return fail.ErrNotFound
		}
		x := rounds[at.Revision-1]
		files, _, err := s.apart(ctx, r.ID, x.Base, x.repo, x.Head, nil)
		if err != nil {
			return err
		}
		text := linesLink(r, number, at) + body
		if back, rev, _, rest := onLines(text, number, len(rounds)); back == nil || rev != at.Revision || back.Path != at.Path || rest != body {
			return fail.Invalid("Tangled cannot take comments on lines of a file with this name.")
		}
		if !pull.Shown(files, at) {
			return fail.Invalid("You can only comment on lines that the diff shows.")
		}
		body = text
	}
	ticket, version, err := s.record(ctx, r, ticketKind, strconv.FormatInt(number, 10))
	if err != nil {
		return err
	}
	err = s.create(ctx, userID, r, commentKind, map[string]any{
		"$type": commentKind, "subject": map[string]any{"$type": "com.atproto.repo.strongRef", "uri": r.ticket(number), "cid": version}, "body": markdown(body), "createdAt": stamp(),
	})
	if err != nil {
		return err
	}
	return s.join(ctx, userID, r, number, ticket)
}

func (s *Service) create(ctx context.Context, userID string, r *Repo, kind string, record map[string]any) error {
	var w written
	if err := s.write(ctx, userID, r, "com.atproto.repo.createRecord", map[string]any{"collection": kind, "record": record}, &w); err != nil {
		return err
	}
	s.done(ctx, userID, r, w, holds(record))
	return nil
}

// change writes a record again after change has edited it.
func (s *Service) change(ctx context.Context, userID string, r *Repo, kind, key string, change func(value map[string]any) error) error {
	value, version, err := s.record(ctx, r, kind, key)
	if err != nil {
		return err
	}
	if err := change(value); err != nil {
		return err
	}
	for k := range value {
		if strings.HasPrefix(k, "x-tngl-") { // these are for the knot to set
			delete(value, k)
		}
	}
	var w written
	if err := s.write(ctx, userID, r, "com.atproto.repo.putRecord", map[string]any{"collection": kind, "rkey": key, "swapRecord": version, "record": value}, &w); err != nil {
		return err
	}
	s.done(ctx, userID, r, w, holds(value))
	return nil
}

// mine checks that a comment is by someone, and about a push request.
func (s *Service) mine(value map[string]any, r *Repo, number int64, me string) error {
	about, _ := value["subject"].(map[string]any)
	if about["uri"] != r.ticket(number) {
		return fail.ErrNotFound
	}
	if value["x-tngl-editor"] != me {
		return fail.ErrForbidden
	}
	return nil
}

// EditComment keeps the lines that a comment is about.
func (s *Service) EditComment(ctx context.Context, userID string, r *Repo, number int64, key, body string) error {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	body, err := pull.CleanBody(body, true)
	if err != nil {
		return err
	}
	if !keyRE.MatchString(key) {
		return fail.ErrNotFound
	}
	me, rounds, err := s.begun(ctx, userID, r, number)
	if err != nil {
		return err
	}
	return s.change(ctx, userID, r, commentKind, key, func(v map[string]any) error {
		if err := s.mine(v, r, number, me); err != nil {
			return err
		}
		said, _ := v["body"].(map[string]any)
		if said == nil {
			return errSilent
		}
		old, _ := said["text"].(string)
		_, _, link, _ := onLines(old, number, len(rounds))
		said["text"] = link + body
		delete(said, "mentions") // they are places in the old text
		return nil
	})
}

func (s *Service) DeleteComment(ctx context.Context, userID string, r *Repo, number int64, key string) error {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	if !keyRE.MatchString(key) {
		return fail.ErrNotFound
	}
	me, _, err := s.begun(ctx, userID, r, number)
	if err != nil {
		return err
	}
	v, version, err := s.record(ctx, r, commentKind, key)
	if err != nil {
		return err
	}
	if err := s.mine(v, r, number, me); err != nil {
		return err
	}
	if err := s.write(ctx, userID, r, "com.atproto.repo.deleteRecord", map[string]any{"collection": commentKind, "rkey": key, "swapRecord": version}, nil); err != nil {
		return err
	}
	s.settle(ctx, url.Values{"uri": {"at://" + r.ID + "/" + commentKind + "/" + key}})
	s.changed(r)
	return nil
}

func (s *Service) changeTicket(ctx context.Context, userID string, r *Repo, number int64, change func(v map[string]any) error) error {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	if _, _, err := s.begun(ctx, userID, r, number); err != nil {
		return err
	}
	var now map[string]any
	err := s.change(ctx, userID, r, ticketKind, strconv.FormatInt(number, 10), func(v map[string]any) error { now = v; return change(v) })
	if err != nil {
		return err
	}
	if err := s.join(ctx, userID, r, number, now); err != nil {
		return err
	}
	_, path := r.There()
	state, _ := now["state"].(string)
	return s.know(ctx, dbq.KnowTangledThreadParams{Title: titleOf(now), State: stateOf(state), UserID: userID, Repo: path, Number: number})
}

const (
	maxTitleBytes = 1024
	inlineKind    = markdownKind + "#inline"
)

func titleFor(title string) (map[string]any, error) {
	title, err := pull.CleanTitle(title)
	if err == nil && len(title) > maxTitleBytes {
		err = fail.Invalid("This title is too long for Tangled.")
	}
	return map[string]any{"$type": inlineKind, "text": title}, err
}

func (s *Service) Edit(ctx context.Context, userID string, r *Repo, number int64, title, body string) error {
	named, err := titleFor(title)
	if err != nil {
		return err
	}
	if body, err = pull.CleanBody(body, false); err != nil {
		return err
	}
	return s.changeTicket(ctx, userID, r, number, func(v map[string]any) error {
		v["title"] = named
		if delete(v, "body"); body != "" {
			v["body"] = markdown(body)
		}
		return nil
	})
}

// SetOpen closes or reopens a push request. What is merged stays so.
func (s *Service) SetOpen(ctx context.Context, userID string, r *Repo, number int64, open bool) error {
	return s.changeTicket(ctx, userID, r, number, func(v map[string]any) error {
		now, _ := v["state"].(string)
		if stateOf(now) == pull.Merged {
			return fail.Invalid("This push request was merged already.")
		}
		if v["state"] = "closed"; open {
			v["state"] = "open"
		}
		return nil
	})
}
