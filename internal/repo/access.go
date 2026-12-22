package repo

import (
	"context"
	"database/sql"
	"errors"

	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// Actor is whoever makes a request. The zero value is an anonymous visitor.
type Actor struct {
	UserID, Username string
	// ReadOnly is set for access tokens without write scope.
	ReadOnly bool
}

func (a Actor) Anonymous() bool { return a.UserID == "" }

type Access int

const (
	Read Access = iota + 1
	Write
	Own
)

// Repo is a repository the actor is known to be allowed to see.
type Repo struct {
	dbq.Repo
	Owner       string
	OwnerAvatar string
	OwnerBadge  badge.Badge
	Access      Access
}

func (r *Repo) Path() string { return r.Owner + "/" + r.Name }

const errDisabled = fail.Invalid("An admin of this Cast disabled this repo.")

// Find is the only way from a name to a repository, and so the one place that
// decides access. Whatever the actor may not read is fail.ErrNotFound, exactly
// like a repo that does not exist. Admins get no special access.
func Find(ctx context.Context, d *db.DB, a Actor, owner, name string, need Access) (*Repo, error) {
	row, err := d.Read().RepoAccess(ctx, dbq.RepoAccessParams{UserID: a.UserID, Owner: owner, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	r := &Repo{Repo: row.Repo, Owner: row.Owner, OwnerAvatar: row.OwnerAvatar, OwnerBadge: badge.Of(row.OwnerVerifiedAt, row.OwnerVouches)}
	switch {
	case !a.Anonymous() && r.OwnerID == a.UserID:
		r.Access = Own
	case !a.Anonymous() && row.GrantLevel == 2:
		r.Access = Write
	case !a.Anonymous() && row.GrantLevel == 1, r.Private == 0:
		r.Access = Read
	default:
		return nil, fail.ErrNotFound
	}
	if a.ReadOnly {
		r.Access = min(r.Access, Read)
	}
	if r.Access < need {
		return nil, fail.ErrForbidden
	}
	if r.State == "disabled" && need != Own { // owners can still delete it
		return nil, errDisabled
	}
	return r, nil
}
