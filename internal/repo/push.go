package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
)

// Need is the access a Git service requires.
func (s Service) Need() Access {
	if s == ReceivePack {
		return Write
	}
	return Read
}

// Advertise answers the first request of the smart HTTP protocol.
func (m *Manager) Advertise(ctx context.Context, r *Repo, svc Service, s Stream) error {
	if r.Access < svc.Need() {
		return fail.ErrForbidden
	}
	return m.store.AdvertiseRefs(ctx, r.ID, svc, s)
}

// Serve runs one Git service for a client.
func (m *Manager) Serve(ctx context.Context, a Actor, r *Repo, svc Service, s Stream) error {
	if r.Access < svc.Need() {
		return fail.ErrForbidden
	}
	if svc == UploadPack {
		return m.store.UploadPack(ctx, r.ID, s)
	}
	pushID := id.New()
	m.setActive(pushID, true)
	defer m.setActive(pushID, false)
	err := m.store.ReceivePack(ctx, r.ID, Push{
		ID:       pushID,
		MaxBytes: m.settings.Get().MaxPushBytes,
		Before: func(ctx context.Context, u []RefUpdate, in Incoming) (string, error) {
			for _, x := range u { // before anything that takes longer
				if err := checkPushRef(x.Ref); err != nil {
					return "", err
				}
			}
			note, err := m.checkSecrets(ctx, a, r.ID, u, in)
			if err != nil {
				return "", err
			}
			if err := m.beforePush(ctx, a, r.ID, pushID, u, in.Bytes, ""); err != nil {
				return "", err
			}
			return note, nil
		},
		After: func(ctx context.Context, u []RefUpdate, options []string) (string, error) {
			if err := m.finishPush(ctx, pushID, u, nil); err != nil || len(options) == 0 || m.onOptions == nil {
				return "", err
			}
			return m.onOptions(ctx, a, r, u, options), nil
		},
	}, s)
	// Usually After has already closed the intent and this finds nothing.
	if serr := m.settle(context.WithoutCancel(ctx), pushID, true); serr != nil {
		m.log.Error("settle push", "push", pushID, "err", serr)
	}
	return err
}

// OnOptions sets what reads the options of git push -o. It runs while the
// person who pushed still waits, and answers with a note for them.
func (m *Manager) OnOptions(fn func(ctx context.Context, a Actor, r *Repo, moved []RefUpdate, options []string) string) {
	m.onOptions = fn
}

func (m *Manager) setActive(pushID string, on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if on {
		m.active[pushID] = true
	} else {
		delete(m.active, pushID)
	}
}

// checkPushRef limits client pushes to branches and tags. Everything else,
// pull request data included, belongs to the server.
func checkPushRef(ref string) error {
	if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/tags/") {
		return fail.Invalidf("You can only push branches and tags, not %q.", ref)
	}
	return nil
}

func (m *Manager) beforePush(ctx context.Context, a Actor, repoID, pushID string, updates []RefUpdate, incoming int64, reviewed string) error {
	if len(updates) > maxRefsPerPush {
		return fail.Invalidf("A push can change up to %d refs.", maxRefsPerPush)
	}
	for _, u := range updates {
		if err := checkPushRef(u.Ref); err != nil {
			return err
		}
	}
	b, err := json.Marshal(updates)
	if err != nil {
		return err
	}
	who, err := m.db.Read().UserByID(ctx, a.UserID)
	if err != nil {
		return err
	}
	guarded := false
	if who.Kind == "bot" {
		if guarded, err = m.movesDefault(ctx, repoID, updates); err != nil {
			return err
		}
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		// Look again: access or limits may have changed during a long upload.
		row, err := q.RepoByID(ctx, repoID)
		if err != nil {
			return err
		}
		owner, err := q.UserByID(ctx, row.OwnerID)
		if err != nil {
			return err
		}
		if row.State != "active" || owner.State != "active" {
			return errDisabled
		}
		got, err := q.RepoAccess(ctx, dbq.RepoAccessParams{UserID: a.UserID, Owner: owner.Username, Name: row.Name})
		if err != nil {
			return err
		}
		if a.Anonymous() || Access(got.Level) < Write {
			return fail.Invalid("You no longer have write access to this repo.")
		}
		if guarded {
			if may, err := q.BotsMayMerge(ctx, repoID); err != nil {
				return err
			} else if may == 0 {
				return errBotDefault
			}
		}
		if f, err := q.FillOf(ctx, repoID); err == nil && f.State != "failed" {
			return fail.Invalid("This repo is still being filled. Try again when that is done.")
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rules, err := q.ReviewRules(ctx, repoID)
		if err != nil {
			return err
		}
		if err := checkRules(rules, updates, reviewed); err != nil {
			return err
		}
		if err := m.checkQuota(ctx, q, row, owner, incoming); err != nil {
			return err
		}
		return q.CreatePushIntent(ctx, dbq.CreatePushIntentParams{
			ID: pushID, RepoID: repoID, ActorID: a.UserID, Updates: string(b), Incoming: incoming, CreatedAt: time.Now().Unix(),
		})
	})
}

// movesDefault reports whether updates change the default branch, or make
// another one the default. The first branch of an empty repo does not count.
func (m *Manager) movesDefault(ctx context.Context, repoID string, updates []RefUpdate) (bool, error) {
	refs, err := m.store.Refs(ctx, repoID, heads)
	if err != nil || len(refs) == 0 {
		return false, err
	}
	find := func(refs []Ref) (name, oid string) {
		if len(refs) == 0 {
			return "", ""
		}
		name = defaultBranch(refs)
		return name, refs[slices.IndexFunc(refs, func(r Ref) bool { return r.Name == heads+name })].OID
	}
	name, oid := find(refs)
	after := slices.Clone(refs)
	for _, u := range updates {
		if !strings.HasPrefix(u.Ref, heads) {
			continue
		}
		after = slices.DeleteFunc(after, func(r Ref) bool { return r.Name == u.Ref })
		if u.New != ZeroOID {
			after = append(after, Ref{Name: u.Ref, OID: u.New})
		}
	}
	slices.SortFunc(after, func(a, b Ref) int { return strings.Compare(a.Name, b.Name) }) // as Git lists them
	newName, newOID := find(after)
	return newName != name || newOID != oid, nil
}

const errBotDefault = fail.Invalid("Bots cannot change the default branch here. Push to another branch and open a push request, or have an owner of the repo allow it.")

func (m *Manager) checkQuota(ctx context.Context, q *dbq.Queries, r dbq.Repo, owner dbq.User, incoming int64) error {
	if incoming == 0 {
		return nil // deleting branches must work when full
	}
	st := m.settings.Get()
	if r.SizeBytes+incoming > st.MaxBytesPerRepo {
		return fail.Invalidf("This push would take the repo over its limit of %d MB.", st.MaxBytesPerRepo/settingsMB)
	}
	use, err := q.OwnerUsage(ctx, owner.ID)
	if err != nil {
		return err
	}
	pending, err := q.OwnerIncoming(ctx, owner.ID)
	if err != nil {
		return err
	}
	if _, limit := limits(owner, st); use.Bytes+pending+incoming > limit {
		return fail.Invalidf("This push would take %s over the storage limit of %d MB.", owner.Username, limit/settingsMB)
	}
	return nil
}

const settingsMB = 1 << 20

// finishPush records the push event and closes the intent in one transaction,
// so a push produces its event exactly once however often this runs.
func (m *Manager) finishPush(ctx context.Context, pushID string, moved []RefUpdate, credit *Credit) error {
	repoID := ""
	err := m.db.Tx(ctx, func(q *dbq.Queries) error {
		in, err := q.TakePushIntent(ctx, pushID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if len(moved) == 0 {
			return nil
		}
		repoID = in.RepoID
		now := time.Now().Unix()
		if err := q.AddRepoSize(ctx, dbq.AddRepoSizeParams{Incoming: in.Incoming, PushedAt: &now, ID: in.RepoID}); err != nil {
			return err
		}
		return events.Emit(ctx, q, EventPush, in.RepoID, in.ActorID, PushEvent{PushID: pushID, Updates: moved, Credit: credit})
	})
	m.wake()
	if err == nil && repoID != "" && slices.ContainsFunc(moved, func(u RefUpdate) bool {
		return strings.HasPrefix(u.Ref, heads) && (u.Old == ZeroOID || u.New == ZeroOID)
	}) {
		if herr := m.fixHead(ctx, repoID); herr != nil {
			m.log.Error("choose default branch", "repo", repoID, "err", herr)
		}
	}
	return err
}

// settle closes an intent whose push did not report back, by checking which
// refs moved. If none did and the process may still be running, it is left
// for later unless final is set.
func (m *Manager) settle(ctx context.Context, pushID string, final bool) error {
	in, err := m.db.Read().PushIntent(ctx, pushID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	updates, err := decodeUpdates(in.Updates)
	if err != nil {
		return err
	}
	refs, err := m.store.Refs(ctx, in.RepoID, "refs/")
	if err != nil {
		return err
	}
	now := map[string]string{}
	for _, r := range refs {
		now[r.Name] = r.OID
	}
	var moved []RefUpdate
	for _, u := range updates {
		cur, ok := now[u.Ref]
		if !ok {
			cur = ZeroOID
		}
		// A ref that is neither old nor new has moved on since; reporting this
		// step too is harmless because consumers read the current state.
		if cur != u.Old {
			moved = append(moved, u)
		}
	}
	if len(moved) == 0 && !final {
		return nil
	}
	return m.finishPush(ctx, pushID, moved, nil)
}

// Reconcile repairs what a crash may have left behind. The app runs it at
// startup and then regularly.
func (m *Manager) Reconcile(ctx context.Context) error {
	var errs []error
	intents, err := m.db.Read().ListPushIntents(ctx)
	errs = append(errs, err)
	for _, in := range intents {
		m.mu.Lock()
		running := m.active[in.ID]
		m.mu.Unlock()
		if !running {
			old := time.Since(time.Unix(in.CreatedAt, 0)) > abandoned
			errs = append(errs, m.settle(ctx, in.ID, old))
		}
	}
	stale, err := m.db.Read().StaleCreating(ctx, time.Now().Add(-abandoned).Unix())
	errs = append(errs, err)
	cutoff := time.Now().Add(-keepDeletedUsers).Unix()
	orphans, err := m.db.Read().ReposOfDeletedUsers(ctx, &cutoff)
	errs = append(errs, err)
	for _, rid := range append(stale, orphans...) {
		errs = append(errs, m.remove(ctx, rid, ""))
	}
	return errors.Join(errs...)
}

// Move is a change of refs by the server itself.
type Move struct {
	Branches []RefUpdate // recorded and announced like a push
	Others   []RefUpdate
	Reviewed string // the branch that a push request with enough approvals changes
	Credit   *Credit
}

// Credit names whose work a push brings, when that is not the pusher.
type Credit struct {
	UserID string `json:"user_id"`
	Commit string `json:"commit"` // one they made, which shows the address they use
}

// MoveRefs changes refs for the server, all or none.
func (m *Manager) MoveRefs(ctx context.Context, actorID, repoID string, mv Move) error {
	all := append(append([]RefUpdate{}, mv.Branches...), mv.Others...)
	if len(mv.Branches) == 0 {
		return m.store.UpdateRefs(ctx, repoID, all)
	}
	pushID := id.New()
	m.setActive(pushID, true)
	defer m.setActive(pushID, false)
	if err := m.beforePush(ctx, Actor{UserID: actorID}, repoID, pushID, mv.Branches, 0, mv.Reviewed); err != nil {
		return err
	}
	err := m.store.UpdateRefs(ctx, repoID, all)
	done := context.WithoutCancel(ctx)
	if err != nil {
		return errors.Join(err, m.settle(done, pushID, true))
	}
	return m.finishPush(done, pushID, mv.Branches, mv.Credit)
}

const heads = "refs/heads/"

// fixHead points clones at a branch that exists.
func (m *Manager) fixHead(ctx context.Context, repoID string) error {
	refs, err := m.store.Refs(ctx, repoID, heads)
	if err != nil || len(refs) == 0 {
		return err
	}
	return m.store.SetHead(ctx, repoID, defaultBranch(refs))
}

// defaultBranch is the one that the pages of a repo open with too.
func defaultBranch(refs []Ref) string {
	first := strings.TrimPrefix(refs[0].Name, heads)
	for _, want := range []string{"main", "master"} {
		if slices.ContainsFunc(refs, func(r Ref) bool { return r.Name == heads+want }) {
			return want
		}
	}
	return first
}

// Wake makes the workers look at new events now.
func (m *Manager) Wake() { m.wake() }

// DefaultBranch returns its name and newest commit, or nothing if the repo has
// no branches.
func (m *Manager) DefaultBranch(ctx context.Context, repoID string) (name, oid string, err error) {
	refs, err := m.store.Refs(ctx, repoID, heads)
	if err != nil || len(refs) == 0 {
		return "", "", err
	}
	name = defaultBranch(refs)
	return name, refs[slices.IndexFunc(refs, func(r Ref) bool { return r.Name == heads+name })].OID, nil
}

// Room is how many bytes a repo can still grow.
func (m *Manager) Room(ctx context.Context, repoID string) (int64, error) {
	q := m.db.Read()
	r, err := q.RepoByID(ctx, repoID)
	if err != nil {
		return 0, err
	}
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
