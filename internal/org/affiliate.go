package org

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/plain"
)

const maxTitle = 40

var errUnverified = fail.Invalid("Only organizations that an admin verified can confirm people.")

// Affiliates lists the people an organization confirms, and whether visitors
// can see that yet: it takes a public repo, like the organization itself.
func (s *Service) Affiliates(ctx context.Context, orgID string) ([]dbq.AffiliatesRow, bool, error) {
	list, err := s.db.Read().Affiliates(ctx, orgID)
	if err != nil {
		return nil, false, err
	}
	public, err := s.db.Read().IsPublicOrg(ctx, orgID)
	return list, public, err
}

// AffiliationsOf lists who confirms a user, and who wants to.
func (s *Service) AffiliationsOf(ctx context.Context, userID string) ([]dbq.AffiliationsOfRow, error) {
	return s.db.Read().AffiliationsOf(ctx, userID)
}

// Affiliate asks someone to be shown as part of an organization. It gives them
// no access to anything.
func (s *Service) Affiliate(ctx context.Context, by *account.Session, name, username, title string) error {
	title, err := plain.Line(title, "A title", maxTitle)
	if err != nil {
		return err
	}
	if badge.LooksLike(title) {
		return fail.Invalid("A title cannot have a checkmark.")
	}
	return s.change(ctx, by.User.ID, name, func(q *dbq.Queries, o dbq.User) error {
		if o.VerifiedAt == nil {
			return errUnverified
		}
		u, err := q.UserByName(ctx, strings.TrimSpace(username))
		if errors.Is(err, sql.ErrNoRows) || err == nil && (u.State != "active" || u.Kind != "person") {
			return fail.Invalid("There is no user with that name.")
		} else if err != nil {
			return err
		}
		if n, err := q.CountAffiliates(ctx, o.ID); err != nil {
			return err
		} else if n >= maxMembers {
			return fail.Invalidf("An organization can have up to %d affiliates.", maxMembers)
		}
		now := time.Now().Unix()
		err = q.AddAffiliate(ctx, dbq.AddAffiliateParams{OrgID: o.ID, UserID: u.ID, Title: title, CreatedAt: now})
		if db.IsUnique(err) {
			return fail.Invalidf("%s is an affiliate or was asked already.", u.Username)
		} else if err != nil {
			return err
		}
		if u.ID == by.User.ID {
			return nil // the settings page they are on says it
		}
		return q.CreateNotice(ctx, dbq.CreateNoticeParams{ID: id.New(), UserID: u.ID, CreatedAt: now,
			Body: o.Username + " wants to confirm you as an affiliate. You can accept or decline in your settings, under Organizations."})
	})
}

// Unaffiliate is for owners of the organization.
func (s *Service) Unaffiliate(ctx context.Context, by, name, userID string) error {
	return s.change(ctx, by, name, func(q *dbq.Queries, o dbq.User) error {
		return one(q.RemoveAffiliate(ctx, dbq.RemoveAffiliateParams{OrgID: o.ID, UserID: userID}))
	})
}

// mine runs fn on an organization for someone who changes only what is theirs.
func (s *Service) mine(ctx context.Context, name string, fn func(q *dbq.Queries, o dbq.User) error) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		o, err := find(ctx, q, name)
		if err != nil {
			return err
		}
		return fn(q, o)
	})
}

// AcceptAffiliation takes the title that the person was shown, so that they
// cannot agree to another one.
func (s *Service) AcceptAffiliation(ctx context.Context, userID, name, title string) error {
	return s.mine(ctx, name, func(q *dbq.Queries, o dbq.User) error {
		if o.VerifiedAt == nil {
			return errUnverified
		}
		now := time.Now().Unix()
		return one(q.AcceptAffiliate(ctx, dbq.AcceptAffiliateParams{AcceptedAt: &now, OrgID: o.ID, UserID: userID, Title: title}))
	})
}

// EndAffiliation also declines.
func (s *Service) EndAffiliation(ctx context.Context, userID, name string) error {
	return s.mine(ctx, name, func(q *dbq.Queries, o dbq.User) error {
		return one(q.RemoveAffiliate(ctx, dbq.RemoveAffiliateParams{OrgID: o.ID, UserID: userID}))
	})
}

// SetByName puts an organization beside the name of someone it confirms, in
// place of any other, or takes it away from there.
func (s *Service) SetByName(ctx context.Context, userID, name string, on bool) error {
	return s.mine(ctx, name, func(q *dbq.Queries, o dbq.User) error {
		if !on {
			return one(q.HideByName(ctx, dbq.HideByNameParams{OrgID: o.ID, UserID: userID}))
		}
		if err := q.ClearByName(ctx, userID); err != nil {
			return err
		}
		return one(q.SetByName(ctx, dbq.SetByNameParams{OrgID: o.ID, UserID: userID}))
	})
}

// ShowMembership is for a member to say whether their profile tells.
func (s *Service) ShowMembership(ctx context.Context, userID, name string, on bool) error {
	var shown int64
	if on {
		shown = 1
	}
	return s.mine(ctx, name, func(q *dbq.Queries, o dbq.User) error {
		return one(q.SetMemberShown(ctx, dbq.SetMemberShownParams{Shown: shown, OrgID: o.ID, UserID: userID}))
	})
}
