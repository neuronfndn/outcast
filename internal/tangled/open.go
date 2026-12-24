package tangled

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

// A push request there needs a branch in a repo on Tangled. People here work in
// a fork on this Cast, so the Cast keeps a second fork in their account there
// and pushes the branches to it that they offer. What they push here later
// follows by itself.

const (
	manifestKind = "org.tangled.repo.manifest"
	patchKind    = "org.tangled.review.patch"

	delivering = 3 * time.Minute // for a branch and all around it
	maxTarget  = 244             // bytes in the name of a branch
	maxThreads = 2000            // that one person takes part in
)

// Knot is the server that Tangled runs for everyone. Forks go there if the one
// of the original does not take them. Tests replace it.
var Knot = "https://knot1.tangled.sh"

// address is where Git finds a repo: at its knot, under its DID.
func (r *Repo) address() string { return r.knot + "/" + r.ID }

// There is the name of the repo as threads have it.
func (r *Repo) There() (host, path string) {
	return Host, strings.TrimSuffix(r.Owner, At) + "/" + r.Name
}

// Fork copies a repo from there into a new one here.
func (s *Service) Fork(ctx context.Context, a repo.Actor, r *Repo, owner dbq.User, name string) error {
	return s.repos.ForkFar(ctx, a, repo.Far{Host: Host, Owner: strings.TrimSuffix(r.Owner, At), Name: r.Name, DID: r.ID, Address: r.address()}, owner, name)
}

// Forks are the names of those here that someone can offer branches of.
func (s *Service) Forks(ctx context.Context, userID string, r *Repo) ([]string, error) {
	rows, err := s.db.Read().TangledForksOf(ctx, dbq.TangledForksOfParams{UserID: userID, Did: r.ID})
	var out []string
	for _, f := range rows {
		out = append(out, f.Owner+"/"+f.Name)
	}
	return out, err
}

// fork finds a public fork of r that someone can push to.
func (s *Service) fork(ctx context.Context, u dbq.User, r *Repo, full string) (*repo.Repo, error) {
	owner, name, _ := strings.Cut(full, "/")
	f, err := s.repos.Find(ctx, repo.Actor{UserID: u.ID, Username: u.Username}, owner, name, repo.Write)
	if err != nil {
		return nil, err
	}
	from, err := s.repos.FarOf(ctx, f)
	if err != nil {
		return nil, err
	}
	if from == nil || from.Host != Host || from.Did != r.ID {
		return nil, fail.Invalidf("%s is not a fork of %s.", f.Path(), strings.Replace(r.Path(), At, "", 1))
	}
	if f.Private == 1 {
		return nil, fail.Invalidf("%s is private, and everything on Tangled is public.", f.Path())
	}
	return f, nil
}

// tip asks a knot where a branch is right now. It is empty without one.
func (s *Service) tip(ctx context.Context, knot, did, branch string) (string, error) {
	data, err := s.fetch(ctx, knot+"/xrpc/org.tangled.git.getBranch?"+url.Values{"repo": {did}, "name": {branch}}.Encode(), 1<<20)
	if missing(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	b, _ := decode[wireCommit](data)
	c, ok := commit(b)
	if !ok || b.Name != branch {
		return "", errSilent
	}
	return c.OID, nil
}

// Propose previews a push request from a fork here.
func (s *Service) Propose(ctx context.Context, u dbq.User, r *Repo, fork, source, target string) (*pull.Proposal, error) {
	pr := &pull.Proposal{Source: source, Target: target}
	var err error
	if pr.Repos, err = s.Forks(ctx, u.ID, r); err != nil || len(pr.Repos) == 0 {
		return pr, err
	}
	pr.From = cmp.Or(fork, pr.Repos[0])
	f, err := s.fork(ctx, u, r, pr.From)
	if err != nil {
		return nil, err
	}
	tips, _, err := s.Branches(ctx, r)
	if err != nil {
		return nil, err
	}
	for _, t := range tips {
		pr.Branches = append(pr.Branches, t.Name)
		if pr.Target == "" && t.Default {
			pr.Target = t.Name
		}
	}
	onto := ""
	if pr.Source != "" && clean.Branch(pr.Target) {
		if onto, err = s.tip(ctx, r.knot, r.ID, pr.Target); err != nil {
			return nil, err
		}
	}
	return pr, s.pulls.ProposeFar(ctx, u.ID, f, pr, onto, r.address())
}

// Open offers a branch of a fork here to a repo there.
func (s *Service) Open(ctx context.Context, u dbq.User, r *Repo, fork, source, target, title, body string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, delivering)
	defer cancel()
	named, err := titleFor(title)
	if err != nil {
		return 0, err
	}
	if body, err = pull.CleanBody(body, false); err != nil {
		return 0, err
	}
	me, err := s.me(ctx, u.ID)
	if err != nil {
		return 0, err
	}
	f, err := s.fork(ctx, u, r, fork)
	if err != nil {
		return 0, err
	}
	if !clean.Branch(target) || len(target) > maxTarget || len(source) > maxTarget {
		return 0, fail.Invalid("Tangled cannot take a branch with this name.")
	}
	if !s.opens.Allow(u.ID) {
		return 0, fail.ErrBusy
	}
	x, err := s.prepare(ctx, u.ID, me, r, f, source, target)
	if err != nil {
		return 0, err
	}
	if x.head == "" {
		return 0, fail.Invalid("Choose a branch that exists.")
	}
	ticket := map[string]any{"$type": ticketKind, "title": named, "state": "open", "targetBranch": target, "createdAt": stamp()}
	if body != "" {
		ticket["body"] = markdown(body)
	}
	var w written
	if err := s.write(ctx, u.ID, r, "com.atproto.repo.createRecord", map[string]any{"collection": ticketKind, "record": ticket}, &w); err != nil {
		return 0, err
	}
	key, _ := strings.CutPrefix(w.URI, "at://"+r.ID+"/"+ticketKind+"/")
	number := numberOf(key)
	if number == 0 {
		return 0, errSilent
	}
	if err := s.submit(ctx, u.ID, r, number, x); err != nil {
		// Without commits it would be an issue.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), patient)
		defer cancel()
		if err := s.write(ctx, u.ID, r, "com.atproto.repo.deleteRecord", map[string]any{"collection": ticketKind, "rkey": key, "swapRecord": w.CID}, nil); err != nil {
			s.log.Warn("a push request on Tangled is left without commits", "ticket", w.URI, "err", err)
		}
		return 0, err
	}
	_, path := r.There()
	now := time.Now().Unix()
	// It is open there, so it has to be known here, too, even if they left.
	err = s.db.Tx(context.WithoutCancel(ctx), func(q *dbq.Queries) error {
		return q.OpenTangledThread(ctx, dbq.OpenTangledThreadParams{UserID: u.ID, Repo: path, Number: number, ForkID: f.ID, Source: source, Title: named["text"].(string), At: now, Did: r.ID, Head: x.head, Newest: now})
	})
	s.done(ctx, u.ID, r, w, holds(ticket))
	return number, err
}

// offer is a branch that is on Tangled now.
type offer struct {
	base, head, source string
	fork               string // DID of the one there
}

// prepare brings a branch to Tangled. The head is empty if it is gone here.
func (s *Service) prepare(ctx context.Context, userID, me string, r *Repo, f *repo.Repo, source, target string) (offer, error) {
	x := offer{source: source}
	onto, err := s.tip(ctx, r.knot, r.ID, target)
	if err != nil {
		return x, err
	}
	if onto == "" {
		return x, fail.Invalidf("There is no branch named %q on Tangled.", clean.Line(target, 100))
	}
	if x.base, x.head, err = s.pulls.RangeFar(ctx, userID, f, source, target, onto, r.address()); err != nil || x.head == "" {
		return x, err
	}
	to, err := s.home(ctx, userID, me, r)
	if err != nil {
		return x, err
	}
	x.fork = to.Did
	was, err := s.tip(ctx, to.Knot, to.Did, source)
	if err != nil || was == x.head {
		return x, err
	}
	if was != "" {
		// Nothing gets lost that someone pushed only there.
		if known, err := s.pulls.Knows(ctx, f.ID, was); err != nil {
			return x, err
		} else if !known {
			return x, fail.Invalidf("Your fork on Tangled already has a branch %q with other commits. Give yours another name.", clean.Line(source, 100))
		}
	}
	aud, err := s.audience(ctx, to.Did, to.Knot)
	if err != nil {
		return x, err
	}
	token, err := s.people.Token(ctx, userID, aud, "org.tangled.git.receivePack")
	if err != nil {
		return x, err
	}
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-tangled-token:"+token))
	return x, s.repos.Send(ctx, f.Repo, repo.Remote{Address: to.Knot + "/" + to.Did, Auth: auth}, x.head, source, was)
}

// submit makes what was brought there the newest revision.
func (s *Service) submit(ctx context.Context, userID string, r *Repo, number int64, x offer) error {
	oid := func(s string) map[string]any { return map[string]any{"oid": s} }
	var w written
	err := s.write(ctx, userID, r, "org.tangled.review.submitPatch", map[string]any{"patch": map[string]any{
		"ticket": fmt.Sprint(number), "base": oid(x.base), "head": oid(x.head), "sourceRepo": x.fork, "sourceBranch": x.source,
	}}, &w)
	if err != nil {
		return err
	}
	s.done(ctx, userID, r, w, func(v map[string]any) bool {
		base, _ := v["base"].(map[string]any)
		head, _ := v["head"].(map[string]any)
		from, _ := v["source"].(map[string]any)
		return v["$type"] == patchKind && v["ticket"] == fmt.Sprint(number) && base["oid"] == x.base && head["oid"] == x.head && from["repo"] == x.fork && from["branch"] == x.source
	})
	return nil
}

// home finds the fork of r in the account of someone, or makes one.
func (s *Service) home(ctx context.Context, userID, me string, r *Repo) (*dbq.TangledFork, error) {
	if r.by == me { // it is their own
		return &dbq.TangledFork{Did: r.ID, Knot: r.knot}, nil
	}
	unlock, err := s.making.Lock(ctx, me)
	if err != nil {
		return nil, err
	}
	defer unlock()
	at := dbq.TangledForkParams{UserID: userID, Owner: me, Source: r.ID}
	f, err := s.db.Read().TangledFork(ctx, at)
	if err == nil {
		_, _, err := s.record(ctx, &Repo{Repo: &repo.Repo{Repo: dbq.Repo{ID: f.Did}}, knot: f.Knot}, manifestKind, "self")
		if !missing(err) {
			return &f, err
		}
		err = s.db.Tx(ctx, func(q *dbq.Queries) error { return q.DropTangledFork(ctx, dbq.DropTangledForkParams(at)) })
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	did, knot, err := s.theirs(ctx, me, r)
	if err != nil {
		return nil, err
	}
	if did == "" {
		if did, knot, err = s.make(ctx, userID, me, r); err != nil {
			return nil, err
		}
	}
	f = dbq.TangledFork{UserID: userID, Owner: me, Source: r.ID, Did: did, Knot: knot}
	return &f, s.db.Tx(context.WithoutCancel(ctx), func(q *dbq.Queries) error { return q.SetTangledFork(ctx, dbq.SetTangledForkParams(f)) })
}

// theirs looks for a fork that someone made on Tangled itself.
func (s *Service) theirs(ctx context.Context, me string, r *Repo) (did, knot string, err error) {
	cursor := ""
	for range maxRepos / 100 {
		q := url.Values{"subject": {me}, "limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		page, err := index[manifests](ctx, s, "repo.listRepos", q)
		if missing(err) {
			return "", "", nil
		} else if err != nil {
			return "", "", err
		}
		for _, m := range first(page.Items, 100) {
			row, ok := s.row(m)
			if !ok || m.Value.Declaration.Owner != me || m.Value.Source.DID != r.ID {
				continue
			}
			f, err := s.Repo(ctx, me+At, row.Name)
			if missing(err) {
				continue
			} else if err != nil {
				return "", "", err
			}
			return f.ID, f.knot, nil
		}
		if page.Cursor == "" || page.Cursor == cursor {
			break
		}
		cursor = page.Cursor
	}
	return "", "", nil
}

// make creates a fork in the account of someone.
func (s *Service) make(ctx context.Context, userID, me string, r *Repo) (did, knot string, err error) {
	have, err := s.people.Records(ctx, me, atproto.Fork)
	if err != nil {
		return "", "", err
	}
	taken := map[string]bool{}
	for _, x := range have {
		taken[strings.ToLower(x.Key)] = true
	}
	knots := []string{r.knot}
	if r.knot != Knot {
		knots = append(knots, Knot)
	}
	for _, knot := range knots {
		for i := 1; i <= 5; i++ {
			name := r.Name
			if i > 1 {
				name = fmt.Sprintf("%.90s-%d", r.Name, i)
			}
			if taken[strings.ToLower(name)] {
				continue
			}
			did, err := s.makeAt(ctx, userID, knot, name, r.ID)
			w := (*wrong)(nil)
			if !errors.As(err, &w) {
				return did, knot, err
			}
			if w.status == http.StatusConflict {
				continue // the knot has one with this name that is not declared
			}
			if w.status != http.StatusForbidden {
				return "", "", w.say()
			}
			break // only members can have repos there
		}
	}
	return "", "", fail.Invalid("Tangled did not let this Cast make a fork in your account. Fork the repo on Tangled yourself, and try again.")
}

func (s *Service) makeAt(ctx context.Context, userID, knot, name, source string) (string, error) {
	now := stamp()
	var made struct {
		DID string `json:"did"`
	}
	err := s.try(ctx, userID, knot, hostDID(knot), "org.tangled.repo.createRepo", map[string]any{
		"name": name, "createdAt": now, "source": map[string]any{"$type": "org.tangled.repo.defs#sourceTangled", "did": source},
	}, &made)
	if err != nil {
		return "", err
	}
	if !s.people.ValidDID(made.DID) {
		return "", errSilent
	}
	// Nobody finds a repo that its owner does not declare.
	err = s.people.Put(ctx, userID, atproto.Fork, strings.ToLower(name), map[string]any{"repo": made.DID, "createdAt": now})
	if err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), patient)
		defer cancel()
		if aud, err := s.audience(ctx, made.DID, knot); err != nil {
			s.log.Warn("a fork on Tangled is left over", "fork", made.DID, "err", err)
		} else if err := s.call(ctx, userID, knot, aud, "org.tangled.repo.deleteRepo", map[string]any{"repo": made.DID}, nil); err != nil {
			s.log.Warn("a fork on Tangled is left over", "fork", made.DID, "err", err)
		}
	}
	return made.DID, err
}

// join remembers that someone here takes part in a push request there, so that
// its news reach them.
func (s *Service) join(ctx context.Context, userID string, r *Repo, number int64, ticket map[string]any) error {
	_, path := r.There()
	now := time.Now().Unix()
	if _, err := s.db.Read().CastThread(ctx, dbq.CastThreadParams{UserID: userID, Host: Host, Repo: path, Number: number}); !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return s.db.Tx(context.WithoutCancel(ctx), func(q *dbq.Queries) error {
		if n, err := q.CountCastThreads(ctx, userID); err != nil || n >= maxThreads {
			return err
		}
		return q.JoinTangledThread(ctx, dbq.JoinTangledThreadParams{UserID: userID, Repo: path, Number: number, Title: titleOf(ticket), At: now, Did: r.ID, Newest: now})
	})
}

func titleOf(ticket map[string]any) string {
	named, _ := ticket["title"].(map[string]any)
	s, _ := named["text"].(string)
	return title(words{Text: s})
}

// know keeps what a push request is like now. If it is open again, what was
// pushed meanwhile goes there.
func (s *Service) know(ctx context.Context, p dbq.KnowTangledThreadParams) error {
	now := time.Now().UnixMilli()
	p.Now = &now
	err := s.db.Tx(context.WithoutCancel(ctx), func(q *dbq.Queries) error { return q.KnowTangledThread(ctx, p) })
	s.poke()
	return err
}

func (s *Service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Follower notices pushes to branches that are offered on Tangled.
func (s *Service) Follower() events.Consumer { return follower{s} }

type follower struct{ s *Service }

func (follower) Name() string { return "tangled" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	if e.Type != repo.EventPush {
		return nil
	}
	var push repo.PushEvent
	if err := json.Unmarshal(e.Payload, &push); err != nil {
		return err
	}
	var branches []string
	for _, u := range push.Updates {
		if b, ok := strings.CutPrefix(u.Ref, "refs/heads/"); ok {
			branches = append(branches, b)
		}
	}
	far, err := f.s.db.Read().CastForkOf(ctx, e.RepoID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && far.Host != Host || len(branches) == 0 {
		return nil
	} else if err != nil {
		return err
	}
	due := int64(0)
	err = f.s.db.Tx(ctx, func(q *dbq.Queries) error {
		now := time.Now().UnixMilli()
		for _, b := range branches {
			n, err := q.PushedForTangled(ctx, dbq.PushedForTangledParams{Now: &now, ForkID: e.RepoID, Source: b})
			if err != nil {
				return err
			}
			due += n
		}
		return nil
	})
	if due > 0 {
		f.s.poke()
	}
	return err
}

// waits are the pauses before a push is sent once more.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 8 * time.Hour}

// Run sends what was pushed here to Tangled.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if s.On() {
			if err := s.sendDue(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("send pushes to Tangled", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

func (s *Service) sendDue(ctx context.Context) error {
	now := time.Now().UnixMilli()
	due, err := s.db.Read().DueForTangled(ctx, dbq.DueForTangledParams{Now: &now, Most: 50})
	if err != nil {
		return err
	}
	return each(len(due), 3, func(i int) error { return s.follow(ctx, due[i]) })
}

const errGone = fail.Invalid("You can no longer push to the fork that this comes from, or it is private now.")

// follow sends the newest commits of one push request.
func (s *Service) follow(ctx context.Context, t dbq.CastThread) error {
	head, err := s.catchUp(ctx, t)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err == nil {
			return q.SentToTangled(ctx, dbq.SentToTangledParams{Head: head, Was: t.SendAt, UserID: t.UserID, Repo: t.Repo, Number: t.Number})
		}
		x := dbq.NotSentToTangledParams{Problem: "Something went wrong.", Was: t.SendAt, UserID: t.UserID, Repo: t.Repo, Number: t.Number}
		var inv fail.Invalid
		switch {
		case errors.Is(err, atproto.ErrNoAccess):
			x.Problem = "This Cast can no longer take part for you."
		case errors.As(err, &inv):
			x.Problem = inv.Error()
		default:
			s.log.Warn("send a push to Tangled", "repo", t.Repo, "number", t.Number, "err", err)
		}
		if int(t.Tries) < len(waits) && !errors.Is(err, atproto.ErrNoAccess) && !errors.Is(err, errGone) {
			next := time.Now().Add(waits[t.Tries]).UnixMilli()
			x.Next = &next
		}
		return q.NotSentToTangled(ctx, x)
	})
}

func (s *Service) catchUp(ctx context.Context, t dbq.CastThread) (head string, err error) {
	ctx, cancel := context.WithTimeout(ctx, delivering)
	defer cancel()
	unlock, err := s.making.Lock(ctx, fmt.Sprint(t.UserID, " ", t.Did, " ", t.Number))
	if err != nil {
		return "", err
	}
	defer unlock()
	// It can have been sent while this waited.
	was, err := s.db.Read().CastThread(ctx, dbq.CastThreadParams{UserID: t.UserID, Host: Host, Repo: t.Repo, Number: t.Number})
	if err != nil {
		return "", err
	}
	t.Head = was.Head
	names, err := s.repos.Names(ctx, repo.Actor{}, t.ForkID)
	if err != nil {
		return "", err
	}
	u, err := s.db.Read().UserByID(ctx, t.UserID)
	if err != nil {
		return "", err
	}
	owner, name, _ := strings.Cut(t.Repo, "/")
	r, err := s.Repo(ctx, owner+At, name)
	if missing(err) || err == nil && r.ID != t.Did {
		return "", fail.Invalid("The repo is no longer where it was on Tangled.")
	} else if err != nil {
		return "", err
	}
	if names[t.ForkID] == "" || u.State != "active" {
		return "", errGone
	}
	f, err := s.fork(ctx, u, r, names[t.ForkID])
	if missing(err) || errors.Is(err, fail.ErrForbidden) {
		return "", errGone
	} else if err != nil {
		return "", err
	}
	me, err := s.me(ctx, t.UserID)
	if err != nil {
		return "", err
	}
	v, _, err := s.record(ctx, r, ticketKind, fmt.Sprint(t.Number))
	if err != nil {
		return "", err
	}
	if state, _ := v["state"].(string); stateOf(state) != pull.Open {
		return t.Head, nil
	}
	target, _ := v["targetBranch"].(string)
	if !clean.Branch(target) {
		return "", errSilent
	}
	x, err := s.prepare(ctx, t.UserID, me, r, f, t.Source, target)
	if err != nil {
		return "", err
	}
	if x.head == "" || x.head == t.Head {
		return t.Head, nil // the branch was deleted, which changes nothing there
	}
	if err := s.submit(ctx, t.UserID, r, t.Number, x); err != nil {
		return "", err
	}
	return x.head, s.db.Tx(context.WithoutCancel(ctx), func(q *dbq.Queries) error {
		return q.SentToTangled(ctx, dbq.SentToTangledParams{Head: x.head, Was: new(int64), UserID: t.UserID, Repo: t.Repo, Number: t.Number})
	})
}

// Resend tries at once again to send what was pushed.
func (s *Service) Resend(ctx context.Context, userID string, r *Repo, number int64) error {
	_, path := r.There()
	t, err := s.db.Read().CastThread(ctx, dbq.CastThreadParams{UserID: userID, Host: Host, Repo: path, Number: number})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (t.Mine == 0 || t.Problem == "") {
		return fail.ErrNotFound
	} else if err != nil {
		return err
	}
	if t.SendAt == nil {
		t.SendAt = new(int64)
	}
	head, err := s.catchUp(ctx, t)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SentToTangled(ctx, dbq.SentToTangledParams{Head: head, Was: t.SendAt, UserID: userID, Repo: path, Number: number})
	})
}

// OnNews is called when there is something new for someone about a push request.
func (s *Service) OnNews(fn func(ctx context.Context, userID, place string, number int64)) {
	s.onNews = fn
}

const (
	lookEvery = 15 * time.Minute
	lookLong  = 14 * 24 * time.Hour // after the last news of closed ones
	lookMost  = 20                  // each minute
)

// Watch looks for news in the push requests that people here take part in.
// Tangled does not send any.
func (s *Service) Watch(ctx context.Context) error {
	if !s.On() {
		return nil
	}
	now := time.Now()
	list, err := s.db.Read().TangledThreadsToLook(ctx, dbq.TangledThreadsToLookParams{Before: now.Add(-lookEvery).Unix(), Since: now.Add(-lookLong).Unix(), Most: lookMost})
	if err != nil {
		return err
	}
	for _, t := range list { // one by one, since nobody waits for it
		if err := s.look(ctx, t); err != nil && ctx.Err() == nil {
			s.log.Debug("look for news on Tangled", "repo", t.Repo, "number", t.Number, "err", err)
		}
		err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.LookedAtTangled(ctx, dbq.LookedAtTangledParams{Now: now.Unix(), Did: t.Did, Number: t.Number})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) look(ctx context.Context, t dbq.TangledThreadsToLookRow) error {
	owner, name, _ := strings.Cut(t.Repo, "/")
	r, err := s.Repo(ctx, owner+At, name)
	if err != nil {
		return err
	}
	if r.ID != t.Did {
		return fail.ErrNotFound
	}
	v, err := s.Pull(ctx, r, t.Number)
	if err != nil {
		return err
	}
	threads, err := s.db.Read().TangledThreadsAt(ctx, dbq.TangledThreadsAtParams{Did: t.Did, Number: t.Number})
	if err != nil {
		return err
	}
	for _, x := range threads {
		me, err := s.people.Account(ctx, x.UserID)
		if err != nil {
			return err
		}
		if me == nil {
			continue
		}
		what, by, newest := news(v, x.Newest, me.Did)
		err = s.db.Tx(ctx, func(q *dbq.Queries) error {
			if what != "" {
				_, err := q.CastThreadNews(ctx, dbq.CastThreadNewsParams{What: what, Actor: v.Person(by).Name + At, Title: v.Title, State: v.State, At: time.Now().Unix(), UserID: x.UserID, Host: Host, Repo: x.Repo, Number: x.Number})
				if err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			err = s.know(ctx, dbq.KnowTangledThreadParams{Newest: newest, Title: v.Title, State: v.State, UserID: x.UserID, Repo: x.Repo, Number: x.Number})
		}
		if err != nil {
			return err
		}
		// One mail until they have looked, as for what happens here.
		if what != "" && s.onNews != nil && x.Muted == 0 && (x.What == "" || x.ReadAt != nil) {
			s.onNews(ctx, x.UserID, x.Repo+" on Tangled", x.Number)
		}
	}
	return nil
}

// news finds the newest thing that someone else did after a time. Dates are
// what others claim: one that is yet to come waits until then, so that it
// neither hides what is really new nor is new each time.
func news(v *pull.View, after int64, me string) (what, by string, newest int64) {
	now := time.Now().Unix()
	newest = after
	for _, it := range v.Items {
		if it.At <= after || it.At > now {
			continue
		}
		kind := ""
		switch {
		case it.Type == "comment":
			kind = "commented"
		case it.Type == "state":
			kind = map[string]string{pull.Merged: "merged", pull.Closed: "closed", pull.Open: "reopened"}[it.State]
		}
		if kind == "" {
			continue
		}
		newest = max(newest, it.At)
		if it.Actor != me && it.Actor != "" {
			what, by = kind, it.Actor
		}
	}
	return what, by, newest
}

// Seen is for someone who has the page of a push request open.
func (s *Service) Seen(ctx context.Context, t *dbq.CastThread, v *pull.View) error {
	_, _, newest := news(v, t.Newest, "")
	if newest == t.Newest && (t.ReadAt != nil || t.What == "") {
		return nil
	}
	if err := s.know(ctx, dbq.KnowTangledThreadParams{Newest: newest, Title: v.Title, State: v.State, UserID: t.UserID, Repo: t.Repo, Number: t.Number}); err != nil {
		return err
	}
	now := time.Now().Unix()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SeeCastThread(ctx, dbq.SeeCastThreadParams{Now: &now, UserID: t.UserID, Host: Host, Repo: t.Repo, Number: t.Number})
	})
}
