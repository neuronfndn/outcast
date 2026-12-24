// Package repo manages repositories: who may use them, their Git data through
// a Store, and the events that pushes cause.
package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/starter"
)

const (
	EventCreated = "repo.created"
	EventDeleted = "repo.deleted"
	EventPush    = "repo.push"
	EventFilled  = "repo.filled" // a fork or an import has arrived

	maxRefsPerPush   = 5000
	maxCollaborators = 100
	// keepDeletedUsers is how long repos outlive their deleted owner.
	keepDeletedUsers = 7 * 24 * time.Hour
	abandoned        = 10 * time.Minute
)

type Manager struct {
	db       *db.DB
	store    Store
	settings *settings.Store
	accounts *account.Service
	log      *slog.Logger
	wake     func()

	onOptions func(ctx context.Context, a Actor, r *Repo, moved []RefUpdate, options []string) string
	onLand    func(ctx context.Context, f dbq.Fill, max int64) (branch string, err error)

	mu     sync.Mutex
	active map[string]bool // IDs of pushes running in this process

	forks, imports, pods chan struct{} // wake the workers that fill repos
}

// New returns a Manager. wake tells event workers that there is something new.
func New(d *db.DB, store Store, st *settings.Store, acc *account.Service, log *slog.Logger, wake func()) *Manager {
	return &Manager{db: d, store: store, settings: st, accounts: acc, log: log, wake: wake, active: map[string]bool{}, forks: make(chan struct{}, 1), imports: make(chan struct{}, 1), pods: make(chan struct{}, 1)}
}

func (m *Manager) Find(ctx context.Context, a Actor, owner, name string, need Access) (*Repo, error) {
	return Find(ctx, m.db, a, owner, name, need)
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)

func checkName(name string) error {
	lower := strings.ToLower(name)
	if !nameRE.MatchString(name) || strings.HasSuffix(lower, ".git") || strings.HasSuffix(name, ".") {
		return fail.Invalid("Repo names use letters, digits, “-”, “_” and “.”, up to 100 characters. They cannot start with “-” or “.”, or end in “.git” or “.”.")
	}
	return nil
}

const errNoPublic = fail.Invalid("This Cast does not allow new public repos. Make it private.")

const errNameTaken = fail.Invalid("There is already a repo with that name.")

// verifiedOrg is how much more a verified organization can have by default.
const verifiedOrg = 4

// limits returns how many repos and bytes an owner can have.
func limits(u dbq.User, st settings.Values) (repos, bytes int64) {
	repos, bytes = st.MaxReposPerUser, st.MaxBytesPerUser
	if u.Kind == "org" && u.VerifiedAt != nil {
		repos, bytes = repos*verifiedOrg, bytes*verifiedOrg
	}
	return or(u.MaxRepos, repos), or(u.MaxBytes, bytes)
}

// Space is how many bytes an owner can have in all.
func (m *Manager) Space(u dbq.User) int64 {
	_, n := limits(u, m.settings.Get())
	return n
}

// Create makes a repo for owner, which is the actor or an organization that the
// actor is an owner of.
func (m *Manager) Create(ctx context.Context, a Actor, owner dbq.User, n NewRepo) error {
	about, err := plain.Line(n.About, "A description", maxAbout)
	if err != nil {
		return err
	}
	if err := n.Start.Check(); err != nil {
		return err
	}
	rid, err := m.create(ctx, a.UserID, owner, n.Name, n.Private, about, nil)
	if err != nil || n.Start.Empty() {
		return err
	}
	now := time.Now()
	first, objs, err := n.Start.Commit(n.Name, about, owner.Username, gitobj.Ident(a.Username, a.Username+"@users.noreply."+n.Host, now), now)
	if err == nil {
		err = m.store.WriteObjects(ctx, rid, objs)
	}
	if err == nil {
		err = m.MoveRefs(ctx, a.UserID, rid, Move{Branches: []RefUpdate{{Ref: heads + "main", Old: ZeroOID, New: first}}})
	}
	if err != nil { // so that the name is free for another try
		return errors.Join(err, m.remove(context.WithoutCancel(ctx), rid, a.UserID))
	}
	return nil
}

// NewRepo is what someone chose for a repo.
type NewRepo struct {
	Name, About string
	Private     bool
	Start       starter.Options
	Host        string // of this Cast, for the address in the first commit
}

const maxAbout = 200

// create returns the ID of the repo. It also takes what a worker should fill the new repo with, if anything.
func (m *Manager) create(ctx context.Context, actorID string, owner dbq.User, name string, private bool, about string, f *filling) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	if !private && !m.settings.Get().PublicRepos {
		return "", errNoPublic
	}
	rid := id.New()
	err := m.db.Tx(ctx, func(q *dbq.Queries) error {
		u, err := q.UserByID(ctx, owner.ID)
		if err != nil {
			return err
		}
		if u.State != "active" {
			return fail.ErrNotFound
		}
		if u.ID != actorID {
			if by, err := q.MemberOf(ctx, dbq.MemberOfParams{OrgID: u.ID, UserID: actorID}); errors.Is(err, sql.ErrNoRows) || err == nil && (by.AcceptedAt == nil || Access(by.Role) < Own) {
				return fail.ErrForbidden
			} else if err != nil {
				return err
			}
		}
		use, err := q.OwnerUsage(ctx, u.ID)
		if err != nil {
			return err
		}
		limit, space := limits(u, m.settings.Get())
		if use.Repos >= limit {
			return fail.Invalidf("%s has reached the limit of %d repos.", u.Username, limit)
		}
		if f != nil && use.Bytes+f.size > space {
			return fail.Invalidf("%s does not have enough storage left for this.", u.Username)
		}
		err = q.CreateRepo(ctx, dbq.CreateRepoParams{ID: rid, OwnerID: u.ID, Name: name, Private: flag(private), CreatedAt: time.Now().Unix()})
		if db.IsUnique(err) {
			return errNameTaken
		}
		if err == nil && about != "" {
			err = q.SetRepoDescription(ctx, dbq.SetRepoDescriptionParams{Description: about, ID: rid})
		}
		if err != nil || f == nil {
			return err
		}
		return f.save(ctx, q, rid, actorID)
	})
	if err != nil {
		return "", err
	}
	// From here a crash leaves a row in state "creating", which Reconcile removes.
	if err := m.store.Create(ctx, rid); err != nil {
		ctx := context.WithoutCancel(ctx)
		return "", errors.Join(err, m.remove(ctx, rid, actorID))
	}
	err = m.db.Tx(ctx, func(q *dbq.Queries) error {
		if n, err := q.SetRepoState(ctx, dbq.SetRepoStateParams{State: "active", ID: rid, FromState: "creating"}); err != nil {
			return err
		} else if n == 0 {
			return errors.New("repo vanished while it was being created")
		}
		return events.Emit(ctx, q, EventCreated, rid, actorID, nil)
	})
	m.wake()
	return rid, err
}

func or(v *int64, def int64) int64 {
	if v != nil {
		return *v
	}
	return def
}

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (m *Manager) ListFor(ctx context.Context, userID string) ([]dbq.ListReposForRow, error) {
	return m.db.Read().ListReposFor(ctx, userID)
}

func (m *Manager) Rename(ctx context.Context, r *Repo, name string) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	if err := checkName(name); err != nil {
		return err
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		err := q.RenameRepo(ctx, dbq.RenameRepoParams{Name: name, ID: r.ID})
		if db.IsUnique(err) {
			return errNameTaken
		}
		return err
	})
}

func (m *Manager) SetPrivate(ctx context.Context, r *Repo, private bool) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	if !private && r.Private == 1 && !m.settings.Get().PublicRepos {
		return errNoPublic
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetRepoPrivate(ctx, dbq.SetRepoPrivateParams{Private: flag(private), ID: r.ID})
	})
}

// SetDescription changes the line of text shown with a repo.
func (m *Manager) SetDescription(ctx context.Context, r *Repo, text string) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	text, err := plain.Line(text, "A description", maxAbout)
	if err != nil {
		return err
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetRepoDescription(ctx, dbq.SetRepoDescriptionParams{Description: text, ID: r.ID})
	})
}

// SetBotsMerge lets bots change the default branch, or stops them.
func (m *Manager) SetBotsMerge(ctx context.Context, r *Repo, on bool) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetBotsMerge(ctx, dbq.SetBotsMergeParams{BotsMerge: flag(on), ID: r.ID})
	})
}

// SetGuests lets people of other Casts take part in a repo, or stops them.
func (m *Manager) SetGuests(ctx context.Context, r *Repo, on bool) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetRepoGuests(ctx, dbq.SetRepoGuestsParams{Guests: flag(on), ID: r.ID})
	})
}

func (m *Manager) Delete(ctx context.Context, a Actor, r *Repo) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	return m.remove(ctx, r.ID, a.UserID)
}

// remove hides a repo at once and frees its name. A worker deletes the data.
func (m *Manager) remove(ctx context.Context, rid, actorID string) error {
	err := m.db.Tx(ctx, func(q *dbq.Queries) error { return markDeleting(ctx, q, rid, actorID) })
	m.wake()
	return err
}

func markDeleting(ctx context.Context, q *dbq.Queries, rid, actorID string) error {
	n, err := q.MarkRepoDeleting(ctx, rid)
	if err != nil || n == 0 {
		return err
	}
	return events.Emit(ctx, q, EventDeleted, rid, actorID, nil)
}

type Collaborator = dbq.ListCollaboratorsRow

func (m *Manager) Collaborators(ctx context.Context, r *Repo) ([]Collaborator, error) {
	return m.db.Read().ListCollaborators(ctx, r.ID)
}

func (m *Manager) SetCollaborator(ctx context.Context, r *Repo, username string, write bool) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		u, err := q.UserByName(ctx, strings.TrimSpace(username))
		if errors.Is(err, sql.ErrNoRows) || err == nil && (u.State != "active" || u.Kind != "person") {
			return fail.Invalid("There is no user with that name.")
		} else if err != nil {
			return err
		}
		if u.ID == r.OwnerID {
			return fail.Invalid("The owner already has full access.")
		}
		have, err := q.ListCollaborators(ctx, r.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxCollaborators {
			return fail.Invalidf("A repo can have up to %d collaborators.", maxCollaborators)
		}
		return q.SetCollaborator(ctx, dbq.SetCollaboratorParams{RepoID: r.ID, UserID: u.ID, CanWrite: flag(write), CreatedAt: time.Now().Unix()})
	})
}

func (m *Manager) RemoveCollaborator(ctx context.Context, r *Repo, userID string) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.RemoveCollaborator(ctx, dbq.RemoveCollaboratorParams{RepoID: r.ID, UserID: userID})
		if err == nil && n == 0 {
			return fail.ErrNotFound
		}
		return err
	})
}

// Usage counts the repos that someone owns and their size.
func (m *Manager) Usage(ctx context.Context, ownerID string) (repos, bytes int64, err error) {
	u, err := m.db.Read().OwnerUsage(ctx, ownerID)
	return u.Repos, u.Bytes, err
}

// AdminList shows admins that repos exist and how large they are, nothing of
// their contents. only narrows them down; "largest" puts the largest first.
func (m *Manager) AdminList(ctx context.Context, search, only, after string, n int64) ([]dbq.ListAllReposRow, error) {
	search = strings.TrimSpace(search)
	if only != "largest" {
		return m.db.Read().ListAllRepos(ctx, dbq.ListAllReposParams{Search: search, Only: only, After: after, N: n})
	}
	rows, err := m.db.Read().LargestRepos(ctx, dbq.LargestReposParams{Search: search, N: n})
	var out []dbq.ListAllReposRow
	for _, r := range rows {
		out = append(out, dbq.ListAllReposRow(r))
	}
	return out, err
}

// pathOf is the name of a repo for the audit log, where it outlives the repo.
func (m *Manager) pathOf(ctx context.Context, rid string) (string, error) {
	r, err := m.db.Read().RepoByID(ctx, rid)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.State == "deleting" {
		return "", fail.ErrNotFound
	} else if err != nil {
		return "", err
	}
	o, err := m.db.Read().UserByID(ctx, r.OwnerID)
	return o.Username + "/" + r.Name, err
}

// SetDisabled is for all staff.
func (m *Manager) SetDisabled(ctx context.Context, sess *account.Session, rid string, disabled bool) error {
	action, from, to := "repo.enable", "disabled", "active"
	if disabled {
		action, from, to = "repo.disable", "active", "disabled"
	}
	path, err := m.pathOf(ctx, rid)
	if err != nil {
		return err
	}
	return m.accounts.StaffTx(ctx, sess, action, path, nil, func(q *dbq.Queries) error {
		n, err := q.SetRepoState(ctx, dbq.SetRepoStateParams{State: to, ID: rid, FromState: from})
		if err == nil && n == 0 {
			return fail.ErrNotFound
		}
		return err
	})
}

func (m *Manager) AdminDelete(ctx context.Context, sess *account.Session, rid string) error {
	path, err := m.pathOf(ctx, rid)
	if err != nil {
		return err
	}
	err = m.accounts.AdminTx(ctx, sess, "repo.delete", path, nil, func(q *dbq.Queries) error {
		return markDeleting(ctx, q, rid, sess.User.ID)
	})
	m.wake()
	return err
}

// Consumer: removes the data of deleted repos.

type deleter struct{ m *Manager }

func (m *Manager) Deleter() events.Consumer { return deleter{m} }

func (deleter) Name() string { return "repo-delete" }

func (d deleter) Handle(ctx context.Context, e events.Event) error {
	if e.Type != EventDeleted {
		return nil
	}
	if err := d.m.store.Delete(ctx, e.RepoID); err != nil {
		return err
	}
	return d.m.db.Tx(ctx, func(q *dbq.Queries) error { return q.DeleteRepoRow(ctx, e.RepoID) })
}

// PushEvent is the payload of EventPush.
type PushEvent struct {
	PushID  string      `json:"push_id"`
	Updates []RefUpdate `json:"updates"`
	Credit  *Credit     `json:"credit,omitempty"`
}

func decodeUpdates(s string) (u []RefUpdate, err error) {
	err = json.Unmarshal([]byte(s), &u)
	return u, err
}
