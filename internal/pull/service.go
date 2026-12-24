package pull

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/trust"
)

const (
	// EventChanged says that a pull request changed. Its payload is Changed.
	EventChanged = "pull.changed"

	// indexVersion is raised whenever the meaning of the index changes; all
	// repos are then indexed again from Git.
	indexVersion = 3

	maxTitle   = 256
	maxBody    = 64 << 10
	maxChanges = 10_000
	maxBytes   = 8 << 20 // of all text in one pull request
	MaxCommits = 250
	MaxStack   = 50

	pageTimeout = 30 * time.Second
	workTimeout = 5 * time.Minute
)

type Changed struct {
	Numbers []int64 `json:"numbers"`
	News    []News  `json:"news,omitempty"`
}

type Service struct {
	db       *db.DB
	repos    *repo.Manager
	store    repo.Store
	far      Far
	settings *settings.Store
	host     string
	base     string // address of this Cast
	log      *slog.Logger
	wake     func()
	locks    locks
	cache    *cache.Cache
}

func New(d *db.DB, repos *repo.Manager, store repo.Store, st *settings.Store, cfg *config.Config, log *slog.Logger, wake func()) *Service {
	return &Service{db: d, repos: repos, store: store, settings: st, host: cfg.Host(), base: cfg.PublicURL, log: log, wake: wake,
		locks: locks{m: map[string]*lock{}}, cache: cache.New(32 << 20)}
}

// locks lets one writer at a time change the pull requests of a repo.
type locks struct {
	mu sync.Mutex
	m  map[string]*lock
}

type lock struct {
	ch   chan struct{}
	refs int
}

func (l *locks) take(ctx context.Context, key string) (func(), error) {
	l.mu.Lock()
	k := l.m[key]
	if k == nil {
		k = &lock{ch: make(chan struct{}, 1)}
		l.m[key] = k
	}
	k.refs++
	l.mu.Unlock()
	drop := func() {
		l.mu.Lock()
		if k.refs--; k.refs == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
	select {
	case k.ch <- struct{}{}:
		return func() { <-k.ch; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

// busy turns running out of time into an answer for the user.
func busy(ctx context.Context, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fail.ErrBusy
	}
	return err
}

// write runs fn as the only writer of a repo's pull requests, with an
// up-to-date index.
func (s *Service) write(ctx context.Context, repoID, actor string, fn func(ctx context.Context, b *batch) error) error {
	ctx, cancel := context.WithTimeout(ctx, workTimeout)
	defer cancel()
	unlock, err := s.locks.take(ctx, repoID)
	if err != nil {
		return busy(ctx, err)
	}
	defer unlock()
	r, err := s.db.Read().RepoByID(ctx, repoID)
	if err != nil {
		return err
	}
	if r.PullsIndex != indexVersion {
		if err := s.reindex(ctx, repoID, r.PullsIndex != -indexVersion); err != nil {
			return busy(ctx, err)
		}
	}
	return busy(ctx, fn(ctx, &batch{
		s: s, repo: r, actor: actor, now: time.Now(), have: map[string]bool{},
		tips: map[string]string{}, pulls: map[string]*Pull{}, stacks: map[string]*Stack{}, problems: map[string]string{},
	}))
}

// batch collects changes that become visible together.
type batch struct {
	s        *Service
	repo     dbq.Repo
	actor    string
	now      time.Time
	objs     []gitobj.Object
	have     map[string]bool
	tips     map[string]string // ref to its value before the batch
	order    []string          // refs in the order they were touched
	pulls    map[string]*Pull
	stacks   map[string]*Stack
	problems map[string]string // by object; empty clears
	reviewed string            // the branch that approvals were checked for
	credit   *repo.Credit      // for the branches that move
	news     []News
	pushed   map[string]*Pull // that have new code
}

func (b *batch) add(objs ...gitobj.Object) {
	for _, o := range objs {
		if !b.have[o.OID] {
			b.have[o.OID] = true
			b.objs = append(b.objs, o)
		}
	}
}

// flush stores objects early, for Git commands that need them.
func (b *batch) flush(ctx context.Context) error {
	err := b.s.store.WriteObjects(ctx, b.repo.ID, b.objs)
	if err == nil {
		b.objs = nil
	}
	return err
}

func (b *batch) touch(kind, id, tip string) {
	r := ref(kind, id)
	if _, ok := b.tips[r]; !ok {
		if tip == "" {
			tip = repo.ZeroOID
		}
		b.tips[r] = tip
		b.order = append(b.order, r)
	}
}

func (b *batch) change(kind, prev string, actions []Action) (change, error) {
	c := change{prev: prev, kind: kind, repo: b.repo.ID, actor: b.actor, at: b.now, actions: actions}
	for _, a := range actions {
		if a.Type == "revision" {
			c.keep = append(c.keep, a.Head, a.Base)
		}
	}
	objs, err := c.encode()
	if err != nil {
		return c, err
	}
	b.add(objs...)
	return c, nil
}

func (b *batch) pull(p *Pull, actions ...Action) error {
	if p.Unreadable {
		return errNewer
	}
	if p.Changes >= maxChanges || p.Bytes >= maxBytes {
		return fail.Invalid("This push request has reached its size limit.")
	}
	old, items, names := p.Tip, len(p.Items), p.Mentions
	c, err := b.change(kindPull, old, actions)
	if err != nil {
		return err
	}
	p.apply(c)
	for _, a := range actions {
		if a.Type == "revision" && a.Match != "restack" {
			if b.pushed == nil {
				b.pushed = map[string]*Pull{}
			}
			b.pushed[p.ID] = p
		}
	}
	b.news = append(b.news, newsOf(p, items, names, old == "")...)
	b.touch(kindPull, p.ID, old)
	b.pulls[p.ID] = p
	return nil
}

func (b *batch) stack(st *Stack, a Action) error {
	if st.Unreadable {
		return errNewer
	}
	old := st.Tip
	c, err := b.change(kindStack, old, []Action{a})
	if err != nil {
		return err
	}
	st.apply(c)
	b.touch(kindStack, st.ID, old)
	b.stacks[st.ID] = st
	return nil
}

const errMoved = fail.Invalid("Someone changed this at the same moment. Reload the page and try again.")

const errNewer = fail.Invalid("This push request was changed by a newer version of Outcast, so this Cast can only show it.")

// commit writes to Git, then to the index. If the server stops in between, the
// repo stays marked and Reconcile indexes it again.
func (b *batch) commit(ctx context.Context, branches ...repo.RefUpdate) error {
	s := b.s
	if len(b.order) == 0 {
		return b.saveProblems(ctx)
	}
	b.owners(ctx)
	if b.repo.SizeBytes > s.settings.Get().MaxBytesPerRepo {
		return fail.Invalid("This repo is over its storage limit.")
	}
	if err := b.flush(ctx); err != nil {
		return err
	}
	var updates []repo.RefUpdate
	for _, r := range b.order {
		u := repo.RefUpdate{Ref: r, Old: b.tips[r]}
		kind, id, _ := strings.Cut(strings.TrimPrefix(r, refPrefix), "/")
		if kind == kindPull {
			u.New = b.pulls[id].Tip
		} else {
			u.New = b.stacks[id].Tip
		}
		updates = append(updates, u)
	}
	// A negative version means that a write may not have reached the index.
	mark := func(v int64) func(q *dbq.Queries) error {
		return func(q *dbq.Queries) error {
			return q.SetPullsIndex(ctx, dbq.SetPullsIndexParams{PullsIndex: v, ID: b.repo.ID})
		}
	}
	if err := s.db.Tx(ctx, mark(-indexVersion)); err != nil {
		return err
	}
	if err := s.repos.MoveRefs(ctx, b.actor, b.repo.ID, repo.Move{Branches: branches, Others: updates, Reviewed: b.reviewed, Credit: b.credit}); err != nil {
		if errors.Is(err, repo.ErrStale) {
			return errMoved
		}
		return err
	}
	// Git has it now, so finish even if the client is gone.
	ctx = context.WithoutCancel(ctx)
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := b.index(ctx, q); err != nil {
			return err
		}
		return mark(indexVersion)(q)
	})
	s.wake()
	return err
}

// owners asks for reviews where there is new code. A push counts even if this
// does not work.
func (b *batch) owners(ctx context.Context) {
	if len(b.pushed) == 0 {
		return
	}
	branches, err := b.s.branches(ctx, b.repo.ID)
	for _, p := range b.pushed {
		if err == nil && p.State == Open {
			err = b.s.askOwners(ctx, b, p, branches)
		}
	}
	if err != nil && ctx.Err() == nil {
		b.s.log.Warn("ask code owners", "repo", b.repo.ID, "err", err)
	}
}

func (b *batch) index(ctx context.Context, q *dbq.Queries) error {
	var numbers []int64
	for _, r := range b.order {
		kind, id, _ := strings.Cut(strings.TrimPrefix(r, refPrefix), "/")
		if kind != kindPull {
			continue
		}
		p := b.pulls[id]
		if err := savePull(ctx, q, b.repo.ID, p); err != nil {
			return err
		}
		numbers = append(numbers, p.Number)
	}
	for _, st := range b.stacks {
		if err := saveStack(ctx, q, b.repo.ID, st); err != nil {
			return err
		}
	}
	if err := setProblems(ctx, q, b.repo.ID, b.problems); err != nil {
		return err
	}
	return events.Emit(ctx, q, EventChanged, b.repo.ID, b.actor, Changed{Numbers: numbers, News: b.news})
}

func (b *batch) saveProblems(ctx context.Context) error {
	if len(b.problems) == 0 {
		return nil
	}
	return b.s.db.Tx(ctx, func(q *dbq.Queries) error { return setProblems(ctx, q, b.repo.ID, b.problems) })
}

func setProblems(ctx context.Context, q *dbq.Queries, repoID string, m map[string]string) error {
	for id, msg := range m {
		var err error
		if msg == "" {
			err = q.ClearPullProblem(ctx, dbq.ClearPullProblemParams{RepoID: repoID, ObjectID: id})
		} else {
			err = q.SetPullProblem(ctx, dbq.SetPullProblemParams{RepoID: repoID, ObjectID: id, Message: msg})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func savePull(ctx context.Context, q *dbq.Queries, repoID string, p *Pull) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var mergedBy string
	var mergedAt int64
	if i := len(p.Items) - 1; p.State == Merged {
		for i > 0 && p.Items[i].Type != "merge" {
			i--
		}
		mergedBy, mergedAt = p.Items[i].Actor, p.Items[i].At
	}
	err = q.UpsertPull(ctx, dbq.UpsertPullParams{
		RepoID: repoID, ID: p.ID, Tip: p.Tip, Number: p.Number, State: p.State, Title: p.Title, AuthorID: p.Author,
		Target: p.Target, Source: p.Source, SourceRepo: p.From, ChangeID: p.ChangeID, CreatedAt: p.Created, UpdatedAt: p.Updated,
		MergedBy: mergedBy, MergedAt: mergedAt, Comments: p.comments(), Data: string(data),
	})
	if err != nil {
		return err
	}
	if err := saveVerdicts(ctx, q, repoID, p); err != nil {
		return err
	}
	return savePeople(ctx, q, repoID, p)
}

func saveStack(ctx context.Context, q *dbq.Queries, repoID string, st *Stack) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	open := int64(0)
	if len(st.Entries) > 0 {
		open = 1
	}
	if err := q.UpsertStack(ctx, dbq.UpsertStackParams{RepoID: repoID, ID: st.ID, Tip: st.Tip, Source: st.Source, SourceRepo: st.From, Open: open, Data: string(data)}); err != nil {
		return err
	}
	for _, id := range st.Known {
		if err := q.SetPullStack(ctx, dbq.SetPullStackParams{StackID: st.ID, RepoID: repoID, ID: id}); err != nil {
			return err
		}
	}
	return nil
}

func loadPull(row dbq.Pull) (*Pull, error) {
	p := &Pull{}
	return p, json.Unmarshal([]byte(row.Data), p)
}

func loadStack(row dbq.Stack) (*Stack, error) {
	st := &Stack{}
	return st, json.Unmarshal([]byte(row.Data), st)
}

func (s *Service) byNumber(ctx context.Context, repoID string, n int64) (*Pull, string, error) {
	row, err := s.db.Read().PullByNumber(ctx, dbq.PullByNumberParams{RepoID: repoID, Number: n})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", fail.ErrNotFound
	} else if err != nil {
		return nil, "", err
	}
	p, err := loadPull(row)
	if err != nil {
		return nil, "", err
	}
	behind, err := s.behind(ctx, p.Author)
	p.Keeper = behind(p.Author)
	return p, row.StackID, err
}

func (s *Service) byID(ctx context.Context, repoID, id string) (*Pull, error) {
	row, err := s.db.Read().PullByID(ctx, dbq.PullByIDParams{RepoID: repoID, ID: id})
	if err != nil {
		return nil, err
	}
	return loadPull(row)
}

// stackByID is nil for a pull request without a stack.
func (s *Service) stackByID(ctx context.Context, repoID, id string) (*Stack, error) {
	if id == "" {
		return nil, nil
	}
	row, err := s.db.Read().StackByID(ctx, dbq.StackByIDParams{RepoID: repoID, ID: id})
	if err != nil {
		return nil, err
	}
	return loadStack(row)
}

// Reconcile indexes repos whose index is missing or was left unfinished.
func (s *Service) Reconcile(ctx context.Context) error {
	ids, err := s.db.Read().ReposToIndex(ctx, indexVersion)
	errs := []error{err}
	for _, id := range ids {
		err := s.write(ctx, id, "", func(context.Context, *batch) error { return nil })
		if err != nil && ctx.Err() == nil {
			errs = append(errs, fmt.Errorf("index pull requests of %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// reindex makes the index match Git. Unless all is set, objects that are
// already indexed up to their last change are left alone.
func (s *Service) reindex(ctx context.Context, repoID string, all bool) error {
	indexed := map[string]string{}
	if !all {
		rows, err := s.db.Read().PullTips(ctx, repoID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			indexed[r.ID] = r.Tip
		}
	}
	refs, err := s.store.Refs(ctx, repoID, refPrefix)
	if err != nil {
		return err
	}
	pulls, stacks := []*Pull{}, []*Stack{}
	for _, r := range refs {
		kind, id, _ := strings.Cut(strings.TrimPrefix(r.Name, refPrefix), "/")
		if indexed[id] == r.OID {
			continue
		}
		history, err := s.history(ctx, repoID, r.OID)
		if err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
		if history[0].oid != id || history[0].repo != repoID {
			return fmt.Errorf("%s: history belongs to another object", r.Name)
		}
		switch kind {
		case kindPull:
			p := &Pull{}
			for _, c := range history {
				p.apply(c)
			}
			pulls = append(pulls, p)
		case kindStack:
			st := &Stack{}
			for _, c := range history {
				st.apply(c)
			}
			stacks = append(stacks, st)
		}
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if all {
			if err := errors.Join(q.DeletePullsOf(ctx, repoID), q.DeleteStacksOf(ctx, repoID)); err != nil {
				return err
			}
		}
		var numbers []int64
		for _, p := range pulls {
			if err := savePull(ctx, q, repoID, p); err != nil {
				return err
			}
			numbers = append(numbers, p.Number)
		}
		for _, st := range stacks {
			if err := saveStack(ctx, q, repoID, st); err != nil {
				return err
			}
		}
		if len(numbers) > 0 {
			if err := events.Emit(ctx, q, EventChanged, repoID, "", Changed{Numbers: numbers}); err != nil {
				return err
			}
		}
		return q.SetPullsIndex(ctx, dbq.SetPullsIndexParams{PullsIndex: indexVersion, ID: repoID})
	})
}

const historyPage = 500

// history returns the changes that lead to tip, oldest first.
func (s *Service) history(ctx context.Context, repoID, tip string) ([]change, error) {
	return s.readHistory(ctx, repoID, tip, math.MaxInt32)
}

// readHistory reads up to max bytes of text at a time.
func (s *Service) readHistory(ctx context.Context, repoID, tip string, max int) ([]change, error) {
	var out []change
	for next := tip; next != ""; {
		oids, err := s.store.RevList(ctx, repoID, repo.RevQuery{To: next, FirstParent: true, Max: historyPage})
		if err != nil {
			return nil, err
		}
		commits, err := s.store.ReadObjects(ctx, repoID, oids, historyPage*(maxBody+4096))
		if err != nil {
			return nil, err
		}
		var page []change
		var trees []string
		// The first parent of the first change can be a code commit, which is
		// why outcast-prev decides where the history goes on.
		for _, o := range commits {
			if o.OID != next {
				break
			}
			c, tree, err := decodeHead(o)
			if err != nil {
				return nil, err
			}
			page, trees, next = append(page, c), append(trees, tree), c.prev
			if next == "" {
				break
			}
		}
		if len(page) == 0 || len(out)+len(page) > 2*maxChanges {
			return nil, errors.New("broken history")
		}
		if err := s.bodies(ctx, repoID, page, trees, max); err != nil {
			return nil, err
		}
		out = append(out, page...)
	}
	slices.Reverse(out)
	return out, nil
}

func (s *Service) bodies(ctx context.Context, repoID string, page []change, trees []string, max int) error {
	objs, err := s.store.ReadObjects(ctx, repoID, trees, max)
	if err != nil {
		return err
	}
	var oids []string
	var counts []int
	for _, t := range objs {
		entries, err := gitobj.ParseTree(t.Data)
		if err != nil {
			return err
		}
		for _, e := range entries {
			oids = append(oids, e.OID)
		}
		counts = append(counts, len(entries))
	}
	blobs, err := s.store.ReadObjects(ctx, repoID, oids, max)
	if err != nil {
		return err
	}
	for i := range page {
		if err := page[i].decodeBody(blobs[:counts[i]]); err != nil {
			return fmt.Errorf("change %s: %w", page[i].oid, err)
		}
		blobs = blobs[counts[i]:]
	}
	return nil
}

// behind tells who answers for the work of some users: the person who owns a
// bot, and everyone else for themselves. That includes bots of organizations,
// which reach only the repos of their organization: whoever runs one there
// could change the rules of the repo too.
func (s *Service) behind(ctx context.Context, ids ...string) (func(string) string, error) {
	return behind(ctx, s.db.Read(), ids...)
}

func behind(ctx context.Context, q *dbq.Queries, ids ...string) (func(string) string, error) {
	rows, err := q.PeopleBehind(ctx, ids)
	owners := map[string]string{}
	for _, r := range rows {
		owners[r.ID] = r.OwnerID
	}
	return func(id string) string { return cmp.Or(owners[id], id) }, err
}

// Person is someone who did something here.
type Person struct {
	Name   string
	Avatar string
	Badge  badge.Badge
	At     badge.Affiliation // beside their name, or empty
	// Distrust warns the reader. Only pages about one thing have it, not lists.
	Distrust badge.Distrust

	// For someone on another Cast, who takes part from there or did before the
	// repo came here.
	From string
	Sure bool // that Cast confirmed it
}

// Full is the name in the form that other Casts understand, or empty. A ? in
// front means that nobody confirmed it.
func (p Person) Full() string {
	switch {
	case p.From == "":
		return p.Name
	case !p.Sure:
		return "?" + p.Name + "@" + p.From
	}
	return p.Name + "@" + p.From
}

// String tells people on other Casts apart from those here.
func (p Person) String() string {
	if p.From != "" {
		return p.Name + " (" + p.From + ")"
	}
	return p.Name
}

// people looks up users by ID. Deleted users are missing.
func (s *Service) people(ctx context.Context, ids map[string]bool) (map[string]Person, error) {
	return People(ctx, s.db.Read(), slices.Collect(maps.Keys(ids)))
}

// Warn adds whom the viewer has reason not to trust.
func Warn(ctx context.Context, q *dbq.Queries, viewer string, people map[string]Person) error {
	seen, err := trust.Warnings(ctx, q, viewer)
	for id, d := range seen {
		if p, ok := people[id]; ok {
			p.Distrust = d
			people[id] = p
		}
	}
	return err
}

// People is for other packages that name people.
func People(ctx context.Context, q *dbq.Queries, ids []string) (map[string]Person, error) {
	out := map[string]Person{}
	rows, err := q.UserNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	at, err := q.AffiliationsByName(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = Person{Name: r.Username, Avatar: r.Avatar, Badge: badge.Of(r.Kind, r.VerifiedAt, r.Vouches)}
	}
	for _, id := range ids {
		if p, ok := stranger(id); ok {
			out[id] = p
		}
	}
	for _, a := range at {
		if p, ok := out[a.UserID]; ok {
			p.At = badge.Affiliation{Org: a.Username, Avatar: a.Avatar, Title: a.Title}
			out[a.UserID] = p
		}
	}
	return out, nil
}
