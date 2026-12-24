package repo

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
)

// Forks, imports and repos from pods are new ones that a worker fills. Until it is done they
// are there, but empty, and refuse pushes.

const (
	fillFork   = "fork"
	fillImport = "import"
	fillPod    = "pod"

	importWorkers = 2
	fillTimeout   = 2 * time.Hour

	// What one person without write access can put into a repo with push
	// requests, at once and in total. All of them together get half of what the
	// repo can hold, so they can never stop its own people from pushing.
	maxOutsideCopy   = 32 << 20
	maxOutsidePerson = 128 << 20
)

type filling struct {
	kind, source string
	parent, root string
	size         int64 // known in advance, or 0
	far          *Far  // the original, if that is on another Cast
}

func (f *filling) save(ctx context.Context, q *dbq.Queries, rid, actorID string) error {
	if f.parent != "" {
		if err := q.SetRepoParent(ctx, dbq.SetRepoParentParams{ParentID: f.parent, RootID: f.root, ID: rid}); err != nil {
			return err
		}
	}
	if f.far != nil {
		if err := q.AddCastFork(ctx, dbq.AddCastForkParams{RepoID: rid, Host: f.far.Host, Owner: f.far.Owner, Name: f.far.Name, Did: f.far.DID}); err != nil {
			return err
		}
	}
	return q.CreateFill(ctx, dbq.CreateFillParams{RepoID: rid, ActorID: actorID, Kind: f.kind, Source: f.source, CreatedAt: time.Now().Unix()})
}

// family is shared by a repo and all forks that come from it.
func family(r dbq.Repo) string {
	if r.RootID != "" {
		return r.RootID
	}
	return r.ID
}

// Related reports whether a push request can go from one repo to the other.
func Related(a, b *Repo) bool { return a.ID != b.ID && family(a.Repo) == family(b.Repo) }

// Fork copies the branches and tags of src into a new repo. Whoever can read a
// repo can do that. Forks of private repos start private.
func (m *Manager) Fork(ctx context.Context, a Actor, src *Repo, owner dbq.User, name string, private bool) error {
	if a.Anonymous() || a.ReadOnly {
		return fail.ErrForbidden
	}
	if !m.settings.Get().Forks {
		return fail.Invalid("Forks are turned off on this Cast.")
	}
	_, err := m.create(ctx, a.UserID, owner, name, private || src.Private == 1, "", &filling{kind: fillFork, source: src.ID, parent: src.ID, root: family(src.Repo), size: src.SizeBytes})
	m.wakeFills()
	return err
}

// Far is a public repo on another Cast, or on Tangled, where it has a DID.
// Address is where Git finds it.
type Far struct{ Host, Owner, Name, DID, Address string }

// ForkFar copies the branches and tags of a repo on another Cast into a new
// one, and remembers where it is from.
func (m *Manager) ForkFar(ctx context.Context, a Actor, src Far, owner dbq.User, name string) error {
	if a.Anonymous() || a.ReadOnly {
		return fail.ErrForbidden
	}
	if !m.settings.Get().Forks {
		return fail.Invalid("Forks are turned off on this Cast.")
	}
	_, err := m.create(ctx, a.UserID, owner, name, false, "", &filling{kind: fillImport, source: src.Address, far: &src})
	m.wakeFills()
	return err
}

// FarOf tells which repo of another Cast this one is a fork of, or nil.
func (m *Manager) FarOf(ctx context.Context, r *Repo) (*dbq.CastFork, error) {
	f, err := m.db.Read().CastForkOf(ctx, r.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &f, err
}

// Import copies the branches and tags of a public repo elsewhere.
func (m *Manager) Import(ctx context.Context, actorID string, owner dbq.User, name string, private bool, address string) error {
	if !m.settings.Get().Imports {
		return fail.Invalid("Imports are turned off on this Cast.")
	}
	address, err := cleanAddress(address)
	if err != nil {
		return err
	}
	_, err = m.create(ctx, actorID, owner, name, private, "", &filling{kind: fillImport, source: address})
	m.wakeFills()
	return err
}

// Land makes a repo that is filled from a pod. source says from where in it,
// for the function given to OnLand, and size how much that is.
func (m *Manager) Land(ctx context.Context, actorID string, owner dbq.User, name string, private bool, source string, size int64) error {
	_, err := m.create(ctx, actorID, owner, name, private, "", &filling{kind: fillPod, source: source, size: size})
	m.wakeFills()
	return err
}

// OnLand sets what fills a repo from a pod with up to max bytes. It may run
// again for the same repo after a crash.
func (m *Manager) OnLand(fn func(ctx context.Context, f dbq.Fill, max int64) (branch string, err error)) {
	m.onLand = fn
}

func cleanAddress(s string) (string, error) {
	const bad = fail.Invalid("Enter the https address of a public Git repo, such as https://example.com/kelp/tide.git.")
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || len(s) > 500 || u.Host == "" || !strings.HasPrefix(u.Path, "/") || u.Path == "/" || u.Fragment != "" || u.RawQuery != "" {
		return "", bad
	}
	if u.User != nil {
		return "", fail.Invalid("Leave out usernames, passwords and tokens. Only public repos can be imported. For a private one, clone it and push it here.")
	}
	if u.Scheme != "https" || u.Port() != "" && u.Port() != "443" {
		return "", bad
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", bad
	}
	return u.String(), nil
}

// Fill tells how far a new repo is. It is nil once a repo is done.
func (m *Manager) Fill(ctx context.Context, r *Repo) (*dbq.Fill, error) {
	f, err := m.db.Read().FillOf(ctx, r.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &f, err
}

func (m *Manager) RetryFill(ctx context.Context, r *Repo) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	err := m.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.RetryFill(ctx, r.ID)
		if err == nil && n == 0 {
			return fail.Invalid("There is nothing to try again.")
		}
		return err
	})
	m.wakeFills()
	return err
}

func (m *Manager) wakeFills() {
	for _, c := range []chan struct{}{m.forks, m.imports, m.pods} {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// RunFills fills new repos until ctx ends. Slow servers elsewhere can only
// hold up other imports, not forks.
func (m *Manager) RunFills(ctx context.Context) {
	if err := m.db.Tx(ctx, func(q *dbq.Queries) error { return q.ResumeFills(ctx) }); err != nil {
		m.log.Error("resume fills", "err", err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { m.fillLoop(ctx, fillFork, m.forks) })
	wg.Go(func() { m.fillLoop(ctx, fillPod, m.pods) })
	for range importWorkers {
		wg.Go(func() { m.fillLoop(ctx, fillImport, m.imports) })
	}
	wg.Wait()
}

func (m *Manager) fillLoop(ctx context.Context, kind string, wake chan struct{}) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		for {
			var f dbq.Fill
			err := m.db.Tx(ctx, func(q *dbq.Queries) (err error) { f, err = q.TakeFill(ctx, kind); return err })
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					m.log.Error("next fill", "err", err)
				}
				break
			}
			m.runFill(ctx, f)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-wake:
		}
	}
}

func (m *Manager) runFill(ctx context.Context, f dbq.Fill) {
	fctx, cancel := context.WithTimeout(ctx, fillTimeout)
	defer cancel()
	err := m.fill(fctx, f)
	if ctx.Err() != nil {
		return // shutting down; ResumeFills picks it up again
	}
	if err == nil {
		m.wake()
		return
	}
	msg := "Something went wrong on this Cast. Try again later."
	var inv fail.Invalid
	switch {
	case errors.As(err, &inv):
		msg = inv.Error()
	case errors.Is(err, fail.ErrBusy):
		msg = "This Cast was too busy. Try again later."
	case errors.Is(err, context.DeadlineExceeded):
		msg = "This took too long."
	default:
		m.log.Error("fill repo", "repo", f.RepoID, "kind", f.Kind, "err", err)
	}
	if err := m.db.Tx(ctx, func(q *dbq.Queries) error { return q.FailFill(ctx, dbq.FailFillParams{Message: msg, RepoID: f.RepoID}) }); err != nil {
		m.log.Error("fail fill", "repo", f.RepoID, "err", err)
	}
}

func (m *Manager) fill(ctx context.Context, f dbq.Fill) error {
	q := m.db.Read()
	r, err := q.RepoByID(ctx, f.RepoID)
	if err != nil {
		return err
	}
	max, err := m.room(ctx, q, r)
	if err != nil {
		return err
	}
	branch := ""
	switch f.Kind {
	case fillFork:
		err = m.fillFork(ctx, f, max)
	case fillPod:
		branch, err = m.onLand(ctx, f, max)
	default:
		branch, err = m.store.Import(ctx, f.RepoID, f.Source, max)
	}
	if err != nil {
		return err
	}
	size, err := m.store.Size(ctx, f.RepoID)
	if err != nil {
		return err
	}
	if branch != "" && branch != "HEAD" {
		err = m.store.SetHead(ctx, f.RepoID, branch)
	} else {
		err = m.fixHead(ctx, f.RepoID)
	}
	if err != nil {
		return err
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		now := time.Now().Unix()
		if err := q.SetRepoFilled(ctx, dbq.SetRepoFilledParams{SizeBytes: size, Now: &now, ID: f.RepoID}); err != nil {
			return err
		}
		if err := q.FinishFill(ctx, f.RepoID); err != nil {
			return err
		}
		return events.Emit(ctx, q, EventFilled, f.RepoID, f.ActorID, nil)
	})
}

func (m *Manager) fillFork(ctx context.Context, f dbq.Fill, max int64) error {
	// Look again: the fork may have waited for a while.
	if level, err := m.Level(ctx, f.ActorID, f.Source); err != nil {
		return err
	} else if level < Read {
		return fail.Invalid("The original repo is gone.")
	}
	refs, err := m.store.Refs(ctx, f.Source, "refs/")
	if err != nil {
		return err
	}
	refs = slices.DeleteFunc(refs, func(r Ref) bool { return checkPushRef(r.Name) != nil })
	if len(refs) == 0 {
		return nil
	}
	oids, updates := make([]string, len(refs)), make([]RefUpdate, len(refs))
	for i, r := range refs {
		oids[i], updates[i] = r.OID, RefUpdate{Ref: r.Name, Old: ZeroOID, New: r.OID}
	}
	if _, err := m.store.Copy(ctx, f.Source, f.RepoID, oids, max); errors.Is(err, ErrTooLarge) {
		return fail.Invalid("There is not enough storage left for this fork.")
	} else if err != nil {
		return err
	}
	have, err := m.store.Refs(ctx, f.RepoID, "refs/")
	if err != nil || len(have) > 0 { // a crash came right after this step
		return err
	}
	return m.store.UpdateRefs(ctx, f.RepoID, updates)
}

// room is how many bytes a repo can still take.
func (m *Manager) room(ctx context.Context, q *dbq.Queries, r dbq.Repo) (int64, error) {
	owner, err := q.UserByID(ctx, r.OwnerID)
	if err != nil {
		return 0, err
	}
	use, err := q.OwnerUsage(ctx, owner.ID)
	if err != nil {
		return 0, err
	}
	pending, err := q.OwnerIncoming(ctx, owner.ID)
	if err != nil {
		return 0, err
	}
	st := m.settings.Get()
	_, limit := limits(owner, st)
	return max(0, min(st.MaxBytesPerRepo-r.SizeBytes, limit-use.Bytes-pending)), nil
}

// Level is what someone can do in a repo known by its ID; 0 is nothing. Repos
// that are not in use give no access.
func (m *Manager) Level(ctx context.Context, userID, repoID string) (Access, error) {
	row, err := m.db.Read().RepoLevel(ctx, dbq.RepoLevelParams{UserID: userID, ID: repoID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.State != "active" {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	if row.Private == 0 {
		return max(Access(row.Level), Read), nil
	}
	return Access(row.Level), nil
}

// Bring copies a commit from a related repo, for a push request by actorID.
func (m *Manager) Bring(ctx context.Context, actorID, from string, to dbq.Repo, commit string) error {
	return m.take(ctx, actorID, to, func(limit int64) (int64, error) { return m.store.Copy(ctx, from, to.ID, []string{commit}, limit) })
}

// BringFar does the same with a branch of a fork on another Cast.
func (m *Manager) BringFar(ctx context.Context, actorID, address, branch string, to dbq.Repo) error {
	return m.take(ctx, actorID, to, func(limit int64) (int64, error) { return m.store.Fetch(ctx, to.ID, address, branch, limit) })
}

// Send pushes a commit from r to a branch on another server. was is where the
// branch has to be there, or empty if it must not exist yet.
func (m *Manager) Send(ctx context.Context, r dbq.Repo, to Remote, commit, branch, was string) error {
	return m.store.Send(ctx, r.ID, to, commit, branch, was)
}

func (m *Manager) take(ctx context.Context, actorID string, to dbq.Repo, get func(limit int64) (int64, error)) error {
	level, err := m.Level(ctx, actorID, to.ID)
	if err != nil {
		return err
	}
	if level < Read {
		return fail.ErrForbidden
	}
	q, st := m.db.Read(), m.settings.Get()
	limit, err := m.room(ctx, q, to)
	if err != nil {
		return err
	}
	limit = min(limit, st.MaxPushBytes)
	outside := level < Write
	if outside {
		used, err := q.OutsideBytes(ctx, dbq.OutsideBytesParams{UserID: actorID, RepoID: to.ID})
		if err != nil {
			return err
		}
		limit = max(0, min(limit, maxOutsideCopy, maxOutsidePerson-used.Own, st.MaxBytesPerRepo/2-used.Total))
	}
	n, err := get(limit)
	if errors.Is(err, ErrTooLarge) {
		return fail.Invalid("These commits are too large for this repo to take from a fork.")
	} else if err != nil || n == 0 {
		return err
	}
	return m.db.Tx(context.WithoutCancel(ctx), func(q *dbq.Queries) error {
		if outside {
			if err := q.AddOutsideBytes(ctx, dbq.AddOutsideBytesParams{RepoID: to.ID, UserID: actorID, Bytes: n}); err != nil {
				return err
			}
		}
		return q.GrowRepo(ctx, dbq.GrowRepoParams{Bytes: n, ID: to.ID})
	})
}

// Relatives are the repos of the same family that someone can push to.
func (m *Manager) Relatives(ctx context.Context, a Actor, r *Repo) ([]string, error) {
	rows, err := m.db.Read().WritableRelatives(ctx, dbq.WritableRelativesParams{Root: family(r.Repo), Repo: r.ID, UserID: a.UserID})
	out := make([]string, len(rows))
	for i, x := range rows {
		out[i] = x.Owner + "/" + x.Name
	}
	return out, err
}

// Names returns the full names of those repos that someone can see, by ID.
func (m *Manager) Names(ctx context.Context, a Actor, ids ...string) (map[string]string, error) {
	out := map[string]string{}
	ids = slices.DeleteFunc(ids, func(id string) bool { return id == "" })
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := m.db.Read().VisibleNames(ctx, dbq.VisibleNamesParams{Viewer: a.UserID, Ids: ids})
	for _, r := range rows {
		out[r.ID] = r.Owner + "/" + r.Name
	}
	return out, err
}
