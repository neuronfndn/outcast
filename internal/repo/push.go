package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
		Before: func(ctx context.Context, u []RefUpdate, incoming int64) error {
			return m.beforePush(ctx, a, r.ID, pushID, u, incoming)
		},
		After: func(ctx context.Context, u []RefUpdate) error { return m.finishPush(ctx, pushID, u) },
	}, s)
	// Usually After has already closed the intent and this finds nothing.
	if serr := m.settle(context.WithoutCancel(ctx), pushID, true); serr != nil {
		m.log.Error("settle push", "push", pushID, "err", serr)
	}
	return err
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

func (m *Manager) beforePush(ctx context.Context, a Actor, repoID, pushID string, updates []RefUpdate, incoming int64) error {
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
		ok := a.UserID == row.OwnerID
		if !ok {
			got, err := q.RepoAccess(ctx, dbq.RepoAccessParams{UserID: a.UserID, Owner: owner.Username, Name: row.Name})
			if err != nil {
				return err
			}
			ok = got.GrantLevel == 2
		}
		if !ok {
			return fail.Invalid("You no longer have write access to this repo.")
		}
		if err := m.checkQuota(ctx, q, row, owner, incoming); err != nil {
			return err
		}
		return q.CreatePushIntent(ctx, dbq.CreatePushIntentParams{
			ID: pushID, RepoID: repoID, ActorID: a.UserID, Updates: string(b), Incoming: incoming, CreatedAt: time.Now().Unix(),
		})
	})
}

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
	if limit := or(owner.MaxBytes, st.MaxBytesPerUser); use.Bytes+pending+incoming > limit {
		return fail.Invalidf("This push would take %s over the storage limit of %d MB.", owner.Username, limit/settingsMB)
	}
	return nil
}

const settingsMB = 1 << 20

// finishPush records the push event and closes the intent in one transaction,
// so a push produces its event exactly once however often this runs.
func (m *Manager) finishPush(ctx context.Context, pushID string, moved []RefUpdate) error {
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
		now := time.Now().Unix()
		if err := q.AddRepoSize(ctx, dbq.AddRepoSizeParams{Incoming: in.Incoming, PushedAt: &now, ID: in.RepoID}); err != nil {
			return err
		}
		return events.Emit(ctx, q, EventPush, in.RepoID, in.ActorID, PushEvent{PushID: pushID, Updates: moved})
	})
	m.wake()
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
	return m.finishPush(ctx, pushID, moved)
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

// MoveRefs changes refs for the server itself, all or none. Moves of branches
// are recorded and announced like a push by actorID.
func (m *Manager) MoveRefs(ctx context.Context, actorID, repoID string, branches, others []RefUpdate) error {
	all := append(append([]RefUpdate{}, branches...), others...)
	if len(branches) == 0 {
		return m.store.UpdateRefs(ctx, repoID, all)
	}
	pushID := id.New()
	m.setActive(pushID, true)
	defer m.setActive(pushID, false)
	if err := m.beforePush(ctx, Actor{UserID: actorID}, repoID, pushID, branches, 0); err != nil {
		return err
	}
	err := m.store.UpdateRefs(ctx, repoID, all)
	done := context.WithoutCancel(ctx)
	if err != nil {
		return errors.Join(err, m.settle(done, pushID, true))
	}
	return m.finishPush(done, pushID, branches)
}
