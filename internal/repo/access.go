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
	// Checks lets a read-only token report checks.
	Checks bool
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
	OwnerOrg    bool // the owner is an organization
	Access      Access
	// Cast is the host of another Cast if the repo is there. Then Owner is
	// written like sam@cast.example.com, and nothing about it is in the
	// database, so it must not be given to services that look there.
	Cast string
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
	r := &Repo{Repo: row.Repo, Owner: row.Owner, OwnerAvatar: row.OwnerAvatar, OwnerOrg: row.OwnerKind == "org", OwnerBadge: badge.Of(row.OwnerKind, row.OwnerVerifiedAt, row.OwnerVouches)}
	if !a.Anonymous() {
		r.Access = Access(row.Level)
	}
	if r.Private == 0 {
		r.Access = max(r.Access, Read)
	}
	if r.Access < Read {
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
