package casts

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/ratelimit"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/wire"
)

// People take part in push requests on other Casts through notes. Each is
// answered at once: the Cast with the repo decides, by the same rules that hold
// for visitors with an account there.

// PullNote says what By did with a push request of a repo on the Cast that the
// note is for, or, in news, on the one that it is from.
type PullNote struct {
	ID     string `json:"id"` // each note has another one
	Repo   string `json:"repo"`
	Number int64  `json:"number,omitempty"`

	Do       string `json:"do,omitempty"`
	Title    string `json:"title,omitempty"`
	Body     string `json:"body,omitempty"`
	Comment  string `json:"comment,omitempty"`
	ReplyTo  string `json:"reply_to,omitempty"`
	Revision int    `json:"revision,omitempty"`
	Path     string `json:"path,omitempty"`
	Side     string `json:"side,omitempty"` // old or new
	Start    int    `json:"start,omitempty"`
	End      int    `json:"end,omitempty"`
	Verdict  string `json:"verdict,omitempty"`
	Head     string `json:"head,omitempty"`
	Fork     string `json:"fork,omitempty"` // owner/name on the Cast that sends it
	Source   string `json:"source,omitempty"`
	Target   string `json:"target,omitempty"`

	What  string `json:"what,omitempty"` // in news
	State string `json:"state,omitempty"`
}

// Answer is what a Cast says to a note that it took.
type Answer struct {
	Number int64 `json:"number,omitempty"` // of the new push request
}

const (
	maxThreads = 2000 // that one person here takes part in elsewhere
	maxOutbox  = 1000 // for one Cast
	keepSeen   = 2*noteAge + time.Minute
	oldThread  = 180 * 24 * time.Hour
)

// opens is for new push requests: of a person, and of all on one Cast.
type guestLimits struct{ person, cast, opens, castOpens *ratelimit.Limiter }

func newGuestLimits() guestLimits {
	return guestLimits{person: ratelimit.New(30, 10*time.Second), cast: ratelimit.New(300, time.Second), opens: ratelimit.New(10, 5*time.Minute), castOpens: ratelimit.New(60, time.Minute)}
}

// once tells whether a note is new. Its age is checked, so old ones can go.
func (s *Service) once(host, noteID string) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, at := range s.seen {
		if now.Sub(at) > keepSeen {
			delete(s.seen, k)
		}
	}
	key := host + " " + noteID
	if _, ok := s.seen[key]; ok {
		return false
	}
	s.seen[key] = now
	return true
}

// stale forgets what a Cast said before.
func (s *Service) stale(host string) {
	s.mu.Lock()
	s.turn[host]++
	s.mu.Unlock()
}

// takeAct does what someone on another Cast wants to do here.
func (s *Service) takeAct(ctx context.Context, n Note) (Answer, error) {
	if account.CheckUsername(n.By) != nil {
		return Answer{}, fail.Invalid("This is not a note.")
	}
	a := pull.Guest(n.By, n.From)
	if !s.guests.cast.Allow(n.From) || !s.guests.person.Allow(a.UserID) || strings.HasPrefix(n.Do, "open") && (!s.guests.opens.Allow(a.UserID) || !s.guests.castOpens.Allow(n.From)) {
		return Answer{}, fail.ErrBusy
	}
	if !s.once(n.From, n.ID) {
		return Answer{}, fail.Invalid("This note arrived before.")
	}
	owner, name, _ := strings.Cut(n.Repo, "/")
	r, err := s.repos.Find(ctx, a, owner, name, repo.Read)
	if err != nil {
		return Answer{}, err
	}
	if r.Guests == 0 {
		return Answer{}, errNoGuests
	}
	if blocked, err := s.db.Read().GuestBlocked(ctx, dbq.GuestBlockedParams{OwnerID: r.OwnerID, Host: n.From, Name: n.By}); err != nil {
		return Answer{}, err
	} else if blocked {
		return Answer{}, fail.ErrForbidden
	}
	switch n.Do {
	case "comment":
		var at *pull.LineRef
		if n.Path != "" {
			at = &pull.LineRef{Revision: n.Revision, Path: n.Path, Old: n.Side == "old", Start: n.Start, End: max(n.End, n.Start)}
		}
		err = s.pulls.Comment(ctx, a, r, n.Number, n.Body, n.ReplyTo, at)
	case "comment-edit":
		err = s.pulls.EditComment(ctx, a, r, n.Number, n.Comment, n.Body)
	case "comment-delete":
		err = s.pulls.DeleteComment(ctx, a, r, n.Number, n.Comment)
	case "review":
		err = s.pulls.Review(ctx, a, r, n.Number, n.Verdict, n.Body, n.Head)
	case "edit":
		err = s.pulls.Edit(ctx, a, r, n.Number, n.Title, n.Body, n.Target)
	case "close":
		err = s.pulls.Close(ctx, a, r, n.Number)
	case "reopen":
		err = s.pulls.Reopen(ctx, a, r, n.Number)
	case "open", "open-stack":
		if n.Fork == "" {
			return Answer{}, fail.ErrForbidden
		}
		fork := strings.Replace(n.Fork, "/", "@"+n.From+"/", 1)
		if n.Do == "open" {
			n.Number, err = s.pulls.Open(ctx, a, r, fork, n.Source, n.Target, n.Title, n.Body)
		} else {
			n.Number, err = s.pulls.OpenStack(ctx, a, r, fork, n.Source, n.Target)
		}
	case "pushed":
		err = s.pulls.CatchUp(ctx, a, r, n.Number)
		if err != nil && !errors.Is(err, fail.ErrForbidden) && !errors.Is(err, fail.ErrNotFound) {
			s.log.Info("push to a fork elsewhere", "cast", n.From, "err", err)
			err = fail.ErrBusy // so that they try again later
		}
	default:
		err = fail.Invalid("This Cast does not know how to do that.")
	}
	return Answer{Number: n.Number}, err
}

const errNoGuests = fail.Invalid("This repo does not take part with other Casts.")

// TakesGuests tells whether people of other Casts can take part in a repo here.
func (s *Service) TakesGuests(r *repo.Repo) bool {
	return s.settings.Get().Federated() && r.Private == 0 && r.Guests == 1
}

// Act does something there in the name of someone here.
func (s *Service) Act(ctx context.Context, u dbq.User, r *Repo, p PullNote) (Answer, error) {
	var out Answer
	if err := s.allow(ctx, r.host); err != nil {
		return out, err
	}
	p.ID, p.Repo = id.New(), strings.TrimPrefix(r.path, "/repos/")
	status, answer, err := s.tell(ctx, s.patient, r.host, Note{Type: "pull", From: s.self.Host, To: r.host, Sent: time.Now().Unix(), By: u.Username, PullNote: &p})
	s.stale(r.host)
	switch {
	case err == nil:
		if json.Unmarshal(answer, &out) != nil || out.Number < 1 {
			return out, silent(r.host)
		}
	case status == http.StatusNotFound:
		return out, fail.ErrNotFound
	case status == http.StatusForbidden:
		return out, fail.Invalidf("%s does not let you do that.", r.host)
	case status == http.StatusTooManyRequests:
		return out, fail.Invalidf("%s has too much to do right now. Wait a moment and try again.", r.host)
	case errors.Is(err, errRefused):
		var why struct {
			Error string `json:"error"`
		}
		json.Unmarshal(answer, &why)
		return out, fail.Invalidf("%s says: %s", r.host, cmp.Or(clean.Line(why.Error, 300), "No."))
	default:
		return out, err
	}
	return out, s.join(ctx, u.ID, r, out.Number, func(q *dbq.Queries, title string) error {
		return q.JoinCastThread(ctx, dbq.JoinCastThreadParams{UserID: u.ID, Host: r.host, Repo: p.Repo, Number: out.Number, Title: title, At: time.Now().Unix()})
	})
}

// join remembers that someone here takes part in a push request there, so that
// its news reach them.
func (s *Service) join(ctx context.Context, userID string, r *Repo, number int64, save func(q *dbq.Queries, title string) error) error {
	at := dbq.CastThreadParams{UserID: userID, Host: r.host, Repo: strings.TrimPrefix(r.path, "/repos/"), Number: number}
	if t, err := s.db.Read().CastThread(ctx, at); err == nil && t.Mine == 1 {
		return nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	title := ""
	if p, err := s.Pull(ctx, r, number); err == nil { // the news bring it otherwise
		title = p.Title
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if n, err := q.CountCastThreads(ctx, userID); err != nil || n >= maxThreads {
			return err
		}
		return save(q, title)
	})
}

// Open offers a branch of a fork here to a repo there. stack opens one push
// request for each commit.
func (s *Service) Open(ctx context.Context, u dbq.User, r *Repo, fork, source, target, title, body string, stack bool) (int64, error) {
	f, err := s.fork(ctx, u, r, fork)
	if err != nil {
		return 0, err
	}
	p := PullNote{Do: "open", Fork: f.Path(), Source: source, Target: target, Title: title, Body: body}
	if stack {
		p.Do, p.Title, p.Body = "open-stack", "", ""
	}
	// What is pushed there belongs to all of a stack, so its bottom is enough.
	out, err := s.Act(ctx, u, r, p)
	if err != nil {
		return 0, err
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.OpenCastThread(ctx, dbq.OpenCastThreadParams{UserID: u.ID, Host: r.host, Repo: strings.TrimPrefix(r.path, "/repos/"), Number: out.Number, ForkID: f.ID, Source: source, Title: clean.Line(cmp.Or(title, source), 256), At: time.Now().Unix()})
	})
	return out.Number, err
}

// fork finds a public fork of r that the user can push to.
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
	if from == nil || from.Host != r.host || !strings.EqualFold("/repos/"+from.Owner+"/"+from.Name, r.path) {
		return nil, fail.Invalidf("%s is not a fork of %s.", f.Path(), r.Path())
	}
	if f.Private == 1 {
		return nil, fail.Invalidf("%s cannot see %s, because it is private.", r.host, f.Path())
	}
	return f, nil
}

// Forks are the names of those that the user can offer branches of.
func (s *Service) Forks(ctx context.Context, userID string, r *Repo) ([]string, error) {
	owner, name, _ := strings.Cut(strings.TrimPrefix(r.path, "/repos/"), "/")
	rows, err := s.db.Read().CastForksOf(ctx, dbq.CastForksOfParams{UserID: userID, Host: r.host, Owner: owner, Name: name})
	var out []string
	for _, f := range rows {
		out = append(out, f.Owner+"/"+f.Name)
	}
	return out, err
}

// Fork copies a repo from there into a new one here.
func (s *Service) Fork(ctx context.Context, a repo.Actor, r *Repo, owner dbq.User, name string) error {
	from, repoName, _ := strings.Cut(strings.TrimPrefix(r.path, "/repos/"), "/")
	return s.repos.ForkFar(ctx, a, repo.Far{Host: r.host, Owner: from, Name: repoName, Address: s.Address(from, r.host, repoName)}, owner, name)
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
	tips, _, _, err := s.Branches(ctx, r)
	if err != nil {
		return nil, err
	}
	onto := ""
	for _, t := range tips {
		pr.Branches = append(pr.Branches, t.Name)
		if pr.Target == "" && t.Default {
			pr.Target = t.Name
		}
		if t.Name == pr.Target {
			onto = t.Branch.OID
		}
	}
	owner, name, _ := strings.Cut(strings.TrimPrefix(r.path, "/repos/"), "/")
	return pr, s.pulls.ProposeFar(ctx, u.ID, f, pr, onto, s.Address(owner, r.host, name))
}

// Address is where Git finds a repo on another Cast.
func (s *Service) Address(owner, host, name string) string {
	return s.base(host) + "/" + owner + "/" + name + ".git"
}

// Tip asks another Cast where a branch is now, or returns nothing if there is
// no such branch.
func (s *Service) Tip(ctx context.Context, owner, host, name, branch string) (string, error) {
	if good, err := s.Host(host); err != nil || good != host || host == s.self.Host || !clean.Branch(branch) {
		return "", fail.ErrNotFound
	}
	if err := s.allow(ctx, host); err != nil {
		return "", err
	}
	data, _, err := s.fetch(ctx, host, "/-/api/v1/repos/"+owner+"/"+name+"/branches?"+url.Values{"name": {branch}}.Encode(), maxAnswer)
	if errors.Is(err, fail.ErrNotFound) {
		return "", fail.Invalid("The fork is gone, or it is private.")
	} else if err != nil {
		return "", err
	}
	var list wire.Branches
	if json.Unmarshal(data, &list) != nil {
		return "", silent(host)
	}
	for _, b := range list.Branches {
		if b.Name == branch && oidRE.MatchString(b.Commit) {
			return b.Commit, nil
		}
	}
	return "", nil
}

// takeNews keeps what happened in a push request there for the inbox of someone
// here who takes part in it.
func (s *Service) takeNews(ctx context.Context, n Note) error {
	if !s.guests.cast.Allow(n.From + " news") {
		return fail.ErrBusy
	}
	by := s.fullName(n.By, n.From)
	if n.State != pull.Open && n.State != pull.Closed && n.State != pull.Merged || !happens[n.What] || account.CheckUsername(n.For) != nil {
		return fail.Invalid("This is not a note.")
	}
	u, err := s.db.Read().UserByName(ctx, n.For)
	if errors.Is(err, sql.ErrNoRows) {
		return fail.ErrNotFound
	} else if err != nil {
		return err
	}
	at := dbq.CastThreadParams{UserID: u.ID, Host: n.From, Repo: n.Repo, Number: n.Number}
	old, err := s.db.Read().CastThread(ctx, at)
	if errors.Is(err, sql.ErrNoRows) {
		return fail.ErrNotFound // nobody hears of what they have no part in
	} else if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		_, err := q.CastThreadNews(ctx, dbq.CastThreadNewsParams{What: n.What, Actor: by, Title: clean.Line(n.Title, 256), State: n.State, At: time.Now().Unix(), UserID: u.ID, Host: n.From, Repo: n.Repo, Number: n.Number})
		return err
	})
	if err != nil {
		return err
	}
	s.stale(n.From)
	// One mail until they have looked, as for what happens here.
	if s.onNews != nil && old.Muted == 0 && (old.What == "" || old.ReadAt != nil) {
		s.onNews(ctx, u.ID, n.From+"/"+n.Repo, n.Number)
	}
	return nil
}

// OnNews is called when there is something new for someone about a push request
// on another Cast, whose place is host/owner/name.
func (s *Service) OnNews(fn func(ctx context.Context, userID, place string, number int64)) {
	s.onNews = fn
}

// happens are the kinds of news that go to other Casts.
var happens = map[string]bool{"commented": true, "approved": true, "changes": true, "pushed": true, "merged": true, "closed": true, "reopened": true}

// local leaves out the host for people of this Cast.
func (s *Service) local(full string) string { return strings.TrimSuffix(full, "@"+s.self.Host) }

// InboxItem is a thread as an entry of the inbox. Its repo ID is the place on
// the other Cast after an @, which no ID here has.
func InboxItem(t dbq.CastThread) dbq.InboxRow {
	owner, name, _ := strings.Cut(t.Repo, "/")
	it := dbq.InboxRow{RepoID: "@" + t.Host + "/" + t.Repo, Kind: "pull", Item: strconv.FormatInt(t.Number, 10), What: t.What, At: t.At, Unread: t.ReadAt == nil, Repo: name, Owner: owner + "@" + t.Host, Actor: t.Actor, Title: t.Title, State: t.State}
	// The badge of the repo is enough for people of the same Cast.
	it.Actor = strings.TrimSuffix(it.Actor, "@"+t.Host)
	return it
}

// Inbox lists threads with news, newest first.
func (s *Service) Inbox(ctx context.Context, userID string, everything bool, most int64) ([]dbq.CastThread, error) {
	casts, tangled := s.shown()
	if casts+tangled == 0 {
		return nil, nil
	}
	return s.db.Read().CastInbox(ctx, dbq.CastInboxParams{UserID: userID, Everything: number(everything), Casts: casts, Tangled: tangled, Most: most})
}

func (s *Service) Unread(ctx context.Context, userID string) (int64, error) {
	casts, tangled := s.shown()
	if casts+tangled == 0 {
		return 0, nil
	}
	return s.db.Read().CountCastUnread(ctx, dbq.CountCastUnreadParams{UserID: userID, Casts: casts, Tangled: tangled})
}

// shown tells which threads people see now. Those on Tangled are in the same
// table, see package tangled.
func (s *Service) shown() (casts, tangled int64) {
	st := s.settings.Get()
	return number(st.Federated()), number(st.OnTangled())
}

// Thread is what is known here of someone's part in a push request there, or
// nil if they have none.
func (s *Service) Thread(ctx context.Context, userID, host, repo string, number int64) (*dbq.CastThread, error) {
	t, err := s.db.Read().CastThread(ctx, dbq.CastThreadParams{UserID: userID, Host: host, Repo: repo, Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// Path is the name of the repo on its own Cast.
func (r *Repo) There() (host, path string) { return r.host, strings.TrimPrefix(r.path, "/repos/") }

func (s *Service) Seen(ctx context.Context, userID, host, repo string, n int64) error {
	t, err := s.Thread(ctx, userID, host, repo, n)
	if err != nil || t == nil || t.ReadAt != nil || t.What == "" {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SeeCastThread(ctx, dbq.SeeCastThreadParams{Now: ptr(time.Now().Unix()), UserID: userID, Host: host, Repo: repo, Number: n})
	})
}

func (s *Service) SeenAll(ctx context.Context, userID string, until int64) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SeeCastThreads(ctx, dbq.SeeCastThreadsParams{Now: ptr(time.Now().Unix()), UserID: userID, Until: until})
	})
}

func (s *Service) Mute(ctx context.Context, userID, host, repo string, n int64, on bool) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.MuteCastThread(ctx, dbq.MuteCastThreadParams{Muted: number(on), UserID: userID, Host: host, Repo: repo, Number: n})
	})
}

// Mine are the open push requests on other Casts that someone here opened.
func (s *Service) Mine(ctx context.Context, userID string, most int64) ([]dbq.CastThread, error) {
	casts, tangled := s.shown()
	if casts+tangled == 0 {
		return nil, nil
	}
	return s.db.Read().MyCastThreads(ctx, dbq.MyCastThreadsParams{UserID: userID, Casts: casts, Tangled: tangled, Most: most})
}

// Follower tells other Casts what happens here that is about their people.
func (s *Service) Follower() events.Consumer { return follower{s} }

type follower struct{ s *Service }

func (follower) Name() string { return "casts" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	if !f.s.settings.Get().Federated() {
		return nil
	}
	var out []Note
	var err error
	switch e.Type {
	case pull.EventChanged:
		out, err = f.s.newsFor(ctx, e)
	case repo.EventPush:
		out, err = f.s.pushedTo(ctx, e)
	}
	if err != nil || len(out) == 0 {
		return err
	}
	err = f.s.db.Tx(ctx, func(q *dbq.Queries) error {
		for _, n := range out {
			if have, err := q.CountCastOutbox(ctx, n.To); err != nil {
				return err
			} else if have >= maxOutbox {
				continue
			}
			b, err := json.Marshal(n)
			if err != nil {
				return err
			}
			if err := q.AddCastOutbox(ctx, dbq.AddCastOutboxParams{Host: n.To, Note: string(b), NextAt: time.Now().Unix()}); err != nil {
				return err
			}
		}
		return nil
	})
	poke(f.s.wakeOut)
	return err
}

// where is the name of a public repo, or empty.
func (s *Service) where(ctx context.Context, repoID string) (string, error) {
	names, err := s.repos.Names(ctx, repo.Actor{}, repoID)
	return names[repoID], err
}

// newsFor finds the people of other Casts who take part in a push request.
func (s *Service) newsFor(ctx context.Context, e events.Event) ([]Note, error) {
	var c pull.Changed
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return nil, err
	}
	var out []Note
	for _, n := range c.News {
		if !happens[n.What] {
			continue
		}
		crowd, err := s.pulls.Crowd(ctx, e.RepoID, n.Number)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, err
		}
		people := crowd.Reviewers // those who have to look again
		if n.What != "pushed" {
			people = append([]string{crowd.Author}, crowd.Others...)
		}
		told := map[string]bool{e.ActorID: true}
		for _, p := range people {
			name, host, ok := pull.GuestOf(p)
			if !ok || told[p] || host == s.self.Host {
				continue
			}
			told[p] = true
			out = append(out, Note{Type: "news", To: host, For: name, PullNote: &PullNote{Number: n.Number, What: n.What, Title: crowd.Title, State: crowd.State}})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	at, err := s.where(ctx, e.RepoID)
	if err != nil || at == "" {
		return nil, err
	}
	names, err := pull.People(ctx, s.db.Read(), []string{e.ActorID})
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Repo, out[i].By = at, names[e.ActorID].Full()
	}
	return out, nil
}

// pushedTo finds the push requests on other Casts that come from a branch here.
func (s *Service) pushedTo(ctx context.Context, e events.Event) ([]Note, error) {
	var push repo.PushEvent
	if err := json.Unmarshal(e.Payload, &push); err != nil {
		return nil, err
	}
	var out []Note
	for _, u := range push.Updates {
		branch, ok := strings.CutPrefix(u.Ref, "refs/heads/")
		if !ok {
			continue
		}
		list, err := s.db.Read().CastThreadsFrom(ctx, dbq.CastThreadsFromParams{ForkID: e.RepoID, Source: branch})
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			continue
		}
		names, err := pull.People(ctx, s.db.Read(), []string{e.ActorID})
		if err != nil {
			return nil, err
		}
		by := names[e.ActorID].Name
		if account.CheckUsername(by) != nil {
			continue
		}
		for _, t := range list {
			out = append(out, Note{Type: "pull", To: t.Host, By: by, PullNote: &PullNote{Do: "pushed", Repo: t.Repo, Number: t.Number}})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	if at, err := s.where(ctx, e.RepoID); err != nil || at == "" {
		return nil, err
	}
	return out, nil
}

// sendOut sends notes that nobody waits for, until the other Cast takes them.
func (s *Service) sendOut(ctx context.Context) error {
	for {
		due, err := s.db.Read().DueCastOutbox(ctx, dbq.DueCastOutboxParams{Now: time.Now().Unix(), Most: 50})
		if err != nil || len(due) == 0 {
			return err
		}
		if err := each(due, atOnce, func(o dbq.CastOutbox) error { return s.sendOne(ctx, o) }); err != nil {
			return err
		}
	}
}

func (s *Service) sendOne(ctx context.Context, o dbq.CastOutbox) error {
	var n Note
	err := json.Unmarshal([]byte(o.Note), &n)
	if err == nil && n.PullNote != nil {
		if err = s.allow(ctx, o.Host); err == nil {
			n.From, n.Sent, n.ID = s.self.Host, time.Now().Unix(), id.New()
			_, _, err = s.tell(ctx, s.patient, o.Host, n)
			if n.Do == "pushed" {
				s.stale(o.Host) // it follows the branch now
			}
		}
	} else {
		err = errRefused
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err == nil || errors.Is(err, errRefused) || int(o.Tries) >= len(waits) {
			return q.DropCastOutbox(ctx, o.ID)
		}
		wait := waits[o.Tries]
		return q.DelayCastOutbox(ctx, dbq.DelayCastOutboxParams{NextAt: time.Now().Add(wait + rand.N(wait/5+1)).Unix(), ID: o.ID})
	})
}

// Blocks lists who cannot take part in the repos of an owner here.
func (s *Service) Blocks(ctx context.Context, ownerID string) ([]dbq.GuestBlock, error) {
	return s.db.Read().GuestBlocks(ctx, ownerID)
}

const maxBlocks = 1000

// SetBlock keeps someone, written like sam@cast.example.com, or everyone on a
// Cast from taking part in all repos of an owner, or lets them again.
func (s *Service) SetBlock(ctx context.Context, r *repo.Repo, who string, on bool) error {
	if r.Access < repo.Own {
		return fail.ErrForbidden
	}
	who = strings.ToLower(strings.TrimSpace(who))
	name, host, ok := Split(who)
	if !ok {
		name, host = "", who
	}
	host, err := s.Host(host)
	if err != nil {
		return err
	}
	if ok && account.CheckUsername(name) != nil || host == s.self.Host {
		return fail.Invalid("Enter someone like sam@cast.example.com, or only cast.example.com for everyone there.")
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if !on {
			return q.UnblockGuest(ctx, dbq.UnblockGuestParams{OwnerID: r.OwnerID, Host: host, Name: name})
		}
		if n, err := q.CountGuestBlocks(ctx, r.OwnerID); err != nil {
			return err
		} else if n >= maxBlocks {
			return fail.Invalidf("You can block up to %d.", maxBlocks)
		}
		return q.BlockGuest(ctx, dbq.BlockGuestParams{OwnerID: r.OwnerID, Host: host, Name: name, CreatedAt: time.Now().Unix()})
	})
}
