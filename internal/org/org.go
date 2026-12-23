// Package org manages organizations: names that own repos together with other
// people. An organization is a row in users that nothing can sign in as.
package org

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
)

const maxMembers = 200

type Service struct {
	db       *db.DB
	accounts *account.Service
	settings *settings.Store
}

func New(d *db.DB, acc *account.Service, st *settings.Store) *Service {
	return &Service{db: d, accounts: acc, settings: st}
}

// role is what someone may do with every repo of an organization. Owners also
// manage the organization. An invitation counts for nothing until accepted.
func role(ctx context.Context, q *dbq.Queries, orgID, userID string) (repo.Access, error) {
	m, err := q.MemberOf(ctx, dbq.MemberOfParams{OrgID: orgID, UserID: userID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && m.AcceptedAt == nil {
		return 0, nil
	}
	return repo.Access(m.Role), err
}

func find(ctx context.Context, q *dbq.Queries, name string) (dbq.User, error) {
	o, err := q.UserByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (o.Kind != "org" || o.State != "active") {
		return o, fail.ErrNotFound
	}
	return o, err
}

func owned(ctx context.Context, q *dbq.Queries, userID, name string) (dbq.User, error) {
	o, err := find(ctx, q, name)
	if err != nil {
		return o, err
	}
	r, err := role(ctx, q, o.ID, userID)
	if err == nil && r < repo.Own {
		err = fail.ErrForbidden
	}
	return o, err
}

// Owned returns an organization that the user is an owner of.
func (s *Service) Owned(ctx context.Context, userID, name string) (dbq.User, error) {
	return owned(ctx, s.db.Read(), userID, name)
}

// change runs fn for an owner, whose rights it checks in the transaction.
func (s *Service) change(ctx context.Context, userID, name string, fn func(q *dbq.Queries, o dbq.User) error) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		o, err := owned(ctx, q, userID, name)
		if err != nil {
			return err
		}
		if err := fn(q, o); err != nil {
			return err
		}
		return needOwner(ctx, q, o)
	})
}

func needOwner(ctx context.Context, q *dbq.Queries, o dbq.User) error {
	n, err := q.CountOwners(ctx, o.ID)
	if err == nil && n == 0 {
		return fail.Invalidf("%s needs an owner. Make someone else an owner first.", o.Username)
	}
	return err
}

func (s *Service) Create(ctx context.Context, sess *account.Session, name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if err := account.CheckUsername(name); err != nil {
		return "", err
	}
	if !s.settings.Get().NewOrgs && !sess.IsAdmin() {
		return "", fail.Invalid("Only admins can create organizations on this Cast.")
	}
	handle := make([]byte, 32) // the column is required; no passkey ever has it
	rand.Read(handle)
	return name, s.db.Tx(ctx, func(q *dbq.Queries) error {
		// Each organization has storage of its own, so their number is limited.
		have, err := q.CountOwned(ctx, sess.User.ID)
		if err != nil {
			return err
		}
		if limit := s.settings.Get().MaxOrgsPerUser; have >= limit && !sess.IsAdmin() {
			return fail.Invalidf("You can own up to %d organizations on this Cast.", limit)
		}
		oid, now := id.New(), time.Now().Unix()
		err = q.CreateOrg(ctx, dbq.CreateOrgParams{ID: oid, Username: name, WebauthnID: handle, CreatedAt: now})
		if db.IsUnique(err) {
			return fail.Invalid("That name is taken.")
		} else if err != nil {
			return err
		}
		return q.AddMember(ctx, dbq.AddMemberParams{OrgID: oid, UserID: sess.User.ID, Role: int64(repo.Own), InvitedBy: sess.User.ID, CreatedAt: now, AcceptedAt: &now})
	})
}

func (s *Service) Members(ctx context.Context, orgID string) ([]dbq.MembersRow, error) {
	return s.db.Read().Members(ctx, orgID)
}

// Of lists the organizations and open invitations of a user.
func (s *Service) Of(ctx context.Context, userID string) ([]dbq.OrgsOfRow, error) {
	return s.db.Read().OrgsOf(ctx, userID)
}

func checkRole(r repo.Access) error {
	if r < repo.Read || r > repo.Own {
		return fail.Invalid("Choose what they may do.")
	}
	return nil
}

// Invite asks someone to join. They have to agree, so that nobody can be shown
// as part of something they are not.
func (s *Service) Invite(ctx context.Context, by *account.Session, name, username string, r repo.Access) error {
	if err := checkRole(r); err != nil {
		return err
	}
	return s.change(ctx, by.User.ID, name, func(q *dbq.Queries, o dbq.User) error {
		u, err := q.UserByName(ctx, strings.TrimSpace(username))
		if errors.Is(err, sql.ErrNoRows) || err == nil && (u.State != "active" || u.Kind != "person") {
			return fail.Invalid("There is no user with that name.")
		} else if err != nil {
			return err
		}
		if n, err := q.CountMembers(ctx, o.ID); err != nil {
			return err
		} else if n >= maxMembers {
			return fail.Invalidf("An organization can have up to %d people.", maxMembers)
		}
		now := time.Now().Unix()
		err = q.AddMember(ctx, dbq.AddMemberParams{OrgID: o.ID, UserID: u.ID, Role: int64(r), InvitedBy: by.User.ID, CreatedAt: now})
		if db.IsUnique(err) {
			return fail.Invalidf("%s is a member or invited already.", u.Username)
		} else if err != nil {
			return err
		}
		return q.CreateNotice(ctx, dbq.CreateNoticeParams{ID: id.New(), UserID: u.ID, CreatedAt: now,
			Body: by.User.Username + " invited you to join " + o.Username + ". You can accept or decline in your settings, under Organizations."})
	})
}

// Answer accepts or declines an invitation.
func (s *Service) Answer(ctx context.Context, userID, name string, accept bool) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		o, err := find(ctx, q, name)
		if err != nil {
			return err
		}
		m, err := q.MemberOf(ctx, dbq.MemberOfParams{OrgID: o.ID, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) || err == nil && m.AcceptedAt != nil {
			return fail.ErrNotFound
		} else if err != nil {
			return err
		}
		if accept {
			now := time.Now().Unix()
			_, err = q.AcceptMember(ctx, dbq.AcceptMemberParams{AcceptedAt: &now, OrgID: o.ID, UserID: userID})
		} else {
			_, err = q.RemoveMember(ctx, dbq.RemoveMemberParams{OrgID: o.ID, UserID: userID})
		}
		return err
	})
}

func (s *Service) SetRole(ctx context.Context, by, name, userID string, r repo.Access) error {
	if err := checkRole(r); err != nil {
		return err
	}
	return s.change(ctx, by, name, func(q *dbq.Queries, o dbq.User) error {
		return one(q.SetMemberRole(ctx, dbq.SetMemberRoleParams{Role: int64(r), OrgID: o.ID, UserID: userID}))
	})
}

func (s *Service) Remove(ctx context.Context, by, name, userID string) error {
	return s.change(ctx, by, name, func(q *dbq.Queries, o dbq.User) error {
		return one(q.RemoveMember(ctx, dbq.RemoveMemberParams{OrgID: o.ID, UserID: userID}))
	})
}

func (s *Service) Leave(ctx context.Context, userID, name string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		o, err := find(ctx, q, name)
		if err != nil {
			return err
		}
		if err := one(q.RemoveMember(ctx, dbq.RemoveMemberParams{OrgID: o.ID, UserID: userID})); err != nil {
			return err
		}
		return needOwner(ctx, q, o)
	})
}

// Delete hides an organization and its repos at once. The data goes later, as
// for people. The name stays taken.
func (s *Service) Delete(ctx context.Context, sess *account.Session, name string) error {
	if !s.accounts.Fresh(sess) {
		return fail.ErrReauth
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		o, err := owned(ctx, q, sess.User.ID, name)
		if err != nil {
			return err
		}
		return account.Retire(ctx, q, o.ID, sess.User.ID)
	})
}

func one(n int64, err error) error {
	if err == nil && n == 0 {
		return fail.ErrNotFound
	}
	return err
}
