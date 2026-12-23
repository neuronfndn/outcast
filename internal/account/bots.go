package account

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
)

// A bot is an account for a program. It has no way to sign in. Whoever manages
// it uses their own sign-in to Git with the name of the bot as the username.
// It can read and write where its owner can (see the view repo_access), but
// cannot approve anything, nor change a default branch unless the repo allows
// it. These limits keep honest programs in check. They are no wall: whoever
// holds the sign-in can also leave out the name.

const maxBots = 10 // per owner

// Git clients often send one of these as the username beside a token, so a
// bot with such a name would get in the way of everybody.
var notForBots = []string{"git", "x", "token", "oauth2", "x-access-token", "x-token-auth", "gitlab-ci-token", "user", "username", "anonymous"}

// Bot is a bot with whoever answers for it.
type Bot struct {
	dbq.User
	Owner dbq.User
}

// manages reports whether someone is the owner of a bot, or an owner of the
// organization that is.
func manages(ctx context.Context, q *dbq.Queries, userID string, owner dbq.User) (bool, error) {
	if owner.Kind != "org" {
		return owner.ID == userID, nil
	}
	m, err := q.MemberOf(ctx, dbq.MemberOfParams{OrgID: owner.ID, UserID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return m.Role == 3 && m.AcceptedAt != nil, err
}

// FindBot returns an active bot, and whether the user manages it.
func FindBot(ctx context.Context, q *dbq.Queries, userID, name string) (Bot, bool, error) {
	u, err := q.UserByName(ctx, strings.TrimSpace(name))
	if errors.Is(err, sql.ErrNoRows) || err == nil && (u.State != "active" || u.Kind != "bot") {
		return Bot{}, false, fail.ErrNotFound
	} else if err != nil {
		return Bot{}, false, err
	}
	o, err := q.UserByID(ctx, *u.OwnerID)
	if err != nil {
		return Bot{}, false, err
	}
	if o.State != "active" {
		return Bot{}, false, fail.ErrNotFound
	}
	ok, err := manages(ctx, q, userID, o)
	return Bot{User: u, Owner: o}, ok, err
}

func managed(ctx context.Context, q *dbq.Queries, userID, name string) (Bot, error) {
	b, ok, err := FindBot(ctx, q, userID, name)
	if err == nil && !ok {
		err = fail.ErrForbidden
	}
	return b, err
}

// Bot returns a bot that the user manages.
func (s *Service) Bot(ctx context.Context, userID, name string) (Bot, error) {
	return managed(ctx, s.db.Read(), userID, name)
}

func (s *Service) Bots(ctx context.Context, ownerID string) ([]dbq.User, error) {
	return s.db.Read().BotsOf(ctx, &ownerID)
}

// CreateBot makes a bot for owner, which is the user or an organization that
// they are an owner of.
func (s *Service) CreateBot(ctx context.Context, sess *Session, owner, name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if err := CheckUsername(name); err != nil {
		return "", err
	}
	if slices.Contains(notForBots, name) {
		return "", fail.Invalid("Bots cannot have that name, because Git uses it for other things.")
	}
	handle := make([]byte, 32) // the column is required; no passkey ever has it
	rand.Read(handle)
	return name, s.db.Tx(ctx, func(q *dbq.Queries) error {
		o, err := q.UserByName(ctx, owner)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (o.State != "active" || o.Kind == "bot") {
			return fail.ErrNotFound
		} else if err != nil {
			return err
		}
		if ok, err := manages(ctx, q, sess.User.ID, o); err != nil {
			return err
		} else if !ok {
			return fail.ErrForbidden
		}
		have, err := q.BotsOf(ctx, &o.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxBots {
			return fail.Invalidf("%s can have up to %d bots.", o.Username, maxBots)
		}
		err = q.CreateBot(ctx, dbq.CreateBotParams{ID: id.New(), Username: name, WebauthnID: handle, OwnerID: &o.ID, CreatedAt: s.unix()})
		if db.IsUnique(err) {
			return fail.Invalid("That name is taken.")
		}
		return err
	})
}

// DeleteBot removes a bot. What it did stays, and so does its name.
func (s *Service) DeleteBot(ctx context.Context, sess *Session, name string) error {
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		b, err := managed(ctx, q, sess.User.ID, name)
		if err != nil {
			return err
		}
		return Retire(ctx, q, b.ID, sess.User.ID)
	})
}

// ActAs is who acts when someone signed in to Git gives a username. With the
// name of a bot that they manage, it is that bot. The sign-in stays theirs, so
// bots need none of their own. Other names mean nothing here, as before.
func (s *Service) ActAs(ctx context.Context, u dbq.User, username string) (dbq.User, error) {
	if username == "" || strings.EqualFold(username, u.Username) {
		return u, nil
	}
	named, err := s.db.Read().UserByName(ctx, username)
	if errors.Is(err, sql.ErrNoRows) || err == nil && named.Kind != "bot" {
		return u, nil
	} else if err != nil {
		return dbq.User{}, err
	}
	b, err := s.Bot(ctx, u.ID, username)
	if errors.Is(err, fail.ErrForbidden) || errors.Is(err, fail.ErrNotFound) {
		// Not as the person instead: they asked for the limits of a bot.
		err = fail.Invalidf("%s is not a bot that you can use now.", named.Username)
	}
	return b.User, err
}
