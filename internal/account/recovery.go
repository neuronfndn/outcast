package account

import (
	"context"
	"strings"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/mail"
)

const (
	linkSetup    = "setup"
	linkRecovery = "recovery"
	linkVerify   = "verify-email"
	codeCount    = 10
)

// SetupLink returns a new link for creating an admin and voids earlier ones.
func (s *Service) SetupLink(ctx context.Context) (string, error) {
	secret := id.Secret()
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.DeleteLinks(ctx, linkSetup); err != nil {
			return err
		}
		if err := s.audit(ctx, q, nil, "admin.setup-link", "", nil); err != nil {
			return err
		}
		return q.CreateLink(ctx, dbq.CreateLinkParams{Hash: id.Hash(secret), Kind: linkSetup, CreatedAt: s.unix(), ExpiresAt: s.now().Add(setupLife).Unix()})
	})
	return s.cfg.PublicURL + "/-/setup/" + secret, err
}

// NeedsAdmin reports whether the Cast has no active admin.
func (s *Service) NeedsAdmin(ctx context.Context) (bool, error) {
	n, err := s.db.Read().CountActiveAdmins(ctx)
	return n == 0, err
}

// HasSetupLink reports whether a setup link is still valid.
func (s *Service) HasSetupLink(ctx context.Context) (bool, error) {
	n, err := s.db.Read().CountLinks(ctx, dbq.CountLinksParams{Kind: linkSetup, ExpiresAt: s.unix()})
	return n > 0, err
}

// normalizeCode accepts codes however they were copied.
func normalizeCode(c string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, strings.ToLower(c))
}

// newCodes replaces the user's recovery codes. Each has 80 bits of entropy.
func (s *Service) newCodes(ctx context.Context, q *dbq.Queries, userID string) ([]string, error) {
	if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
		return nil, err
	}
	var out []string
	for range codeCount {
		c := id.New()[:16]
		if err := q.CreateRecoveryCode(ctx, dbq.CreateRecoveryCodeParams{UserID: userID, Hash: id.Hash(c)}); err != nil {
			return nil, err
		}
		out = append(out, c[:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:])
	}
	return out, nil
}

func (s *Service) RegenerateCodes(ctx context.Context, sess *Session) (codes []string, err error) {
	if err := s.requireFresh(sess); err != nil {
		return nil, err
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		codes, err = s.newCodes(ctx, q, sess.User.ID)
		return err
	})
	return codes, err
}

func (s *Service) CodesLeft(ctx context.Context, userID string) (int64, error) {
	return s.db.Read().CountRecoveryCodes(ctx, userID)
}

// RecoverWithCode starts a recovery session. Every failure looks the same.
func (s *Service) RecoverWithCode(ctx context.Context, username, code string) (session string, err error) {
	const bad = fail.Invalid("That username and recovery code do not match, or the code was already used.")
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		u, err := q.UserByName(ctx, strings.TrimSpace(username))
		if notFound(err) == fail.ErrNotFound || err == nil && u.State != "active" {
			return bad
		} else if err != nil {
			return err
		}
		now := s.unix()
		n, err := q.UseRecoveryCode(ctx, dbq.UseRecoveryCodeParams{UsedAt: &now, UserID: u.ID, Hash: id.Hash(normalizeCode(code))})
		if err != nil {
			return err
		}
		if n == 0 {
			return bad
		}
		if err := s.notify(ctx, q, u.ID, "A recovery code was used to sign in to your account."); err != nil {
			return err
		}
		session, err = s.startRecovery(ctx, q, u.ID)
		return err
	})
	return session, err
}

func (s *Service) startRecovery(ctx context.Context, q *dbq.Queries, userID string) (string, error) {
	if err := q.DeleteUserSessions(ctx, dbq.DeleteUserSessionsParams{UserID: userID}); err != nil {
		return "", err
	}
	return s.newSession(ctx, q, userID, true)
}

func (s *Service) newRecoveryLink(ctx context.Context, q *dbq.Queries, userID string) (string, error) {
	if err := q.DeleteUserLinks(ctx, dbq.DeleteUserLinksParams{Kind: linkRecovery, UserID: &userID}); err != nil {
		return "", err
	}
	secret := id.Secret()
	return s.cfg.PublicURL + "/-/recover/" + secret, q.CreateLink(ctx, dbq.CreateLinkParams{
		Hash: id.Hash(secret), Kind: linkRecovery, UserID: &userID, CreatedAt: s.unix(), ExpiresAt: s.now().Add(recoveryLife).Unix(),
	})
}

func (s *Service) RecoverWithLink(ctx context.Context, secret string) (session string, err error) {
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		l, err := q.TakeLink(ctx, dbq.TakeLinkParams{Hash: id.Hash(secret), Kind: linkRecovery, ExpiresAt: s.unix()})
		if err != nil {
			return notFound(err)
		}
		u, err := q.UserByID(ctx, *l.UserID)
		if err != nil {
			return err
		}
		if u.State != "active" {
			return fail.ErrNotFound
		}
		if err := s.notify(ctx, q, u.ID, "A recovery link was used to sign in to your account."); err != nil {
			return err
		}
		session, err = s.startRecovery(ctx, q, u.ID)
		return err
	})
	return session, err
}

// Email is optional and exists only for recovery and invites.

func (s *Service) MailEnabled() bool { return s.mail.Enabled() }

func (s *Service) Emails(ctx context.Context, userID string) ([]dbq.Email, error) {
	return s.db.Read().ListEmails(ctx, userID)
}

func (s *Service) AddEmail(ctx context.Context, sess *Session, address string) error {
	if !s.mail.Enabled() {
		return fail.ErrNotFound
	}
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	address, err := mail.Address(address)
	if err != nil {
		return fail.Invalid("That is not a valid email address.")
	}
	secret := id.Secret()
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		have, err := q.ListEmails(ctx, sess.User.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxEmails {
			return fail.Invalidf("You can have up to %d addresses.", maxEmails)
		}
		eid := id.New()
		if err := q.AddEmail(ctx, dbq.AddEmailParams{ID: eid, UserID: sess.User.ID, Address: address, CreatedAt: s.unix()}); err != nil {
			if db.IsUnique(err) {
				return fail.Invalid("You already added that address. Remove it first to get a new link.")
			}
			return err
		}
		return q.CreateLink(ctx, dbq.CreateLinkParams{
			Hash: id.Hash(secret), Kind: linkVerify, UserID: &sess.User.ID, EmailID: &eid, CreatedAt: s.unix(), ExpiresAt: s.now().Add(verifyLife).Unix(),
		})
	})
	if err != nil {
		return err
	}
	s.mail.Send(mail.Message{To: address, Subject: "Confirm your email address",
		Body: "Open this link while signed in as " + sess.User.Username + " to confirm this address:\n\n" + s.cfg.PublicURL + "/-/verify-email/" + secret + "\n\nIf you did not ask for this, ignore this message."})
	return nil
}

// VerifyEmail requires the owner's session, so a stranger who receives a
// mistyped confirmation cannot verify it.
func (s *Service) VerifyEmail(ctx context.Context, sess *Session, secret string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		l, err := q.TakeLink(ctx, dbq.TakeLinkParams{Hash: id.Hash(secret), Kind: linkVerify, ExpiresAt: s.unix()})
		if err != nil {
			return notFound(err)
		}
		if l.UserID == nil || *l.UserID != sess.User.ID || l.EmailID == nil {
			return fail.ErrNotFound
		}
		now := s.unix()
		err = oneRow(q.VerifyEmail(ctx, dbq.VerifyEmailParams{VerifiedAt: &now, ID: *l.EmailID, UserID: sess.User.ID}))
		if db.IsUnique(err) {
			return fail.Invalid("That address cannot be used.")
		}
		return err
	})
}

func (s *Service) RemoveEmail(ctx context.Context, sess *Session, emailID string) error {
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return oneRow(q.DeleteEmail(ctx, dbq.DeleteEmailParams{ID: emailID, UserID: sess.User.ID}))
	})
}

// RecoverByEmail never reports whether the address belongs to an account.
func (s *Service) RecoverByEmail(ctx context.Context, address string) error {
	if !s.mail.Enabled() {
		return fail.ErrNotFound
	}
	address, err := mail.Address(address)
	if err != nil {
		return fail.Invalid("That is not a valid email address.")
	}
	// Do the lookup in the background so response time says nothing either.
	go func() {
		ctx := context.WithoutCancel(ctx)
		var link, name string
		err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			u, err := q.UserByVerifiedEmail(ctx, address)
			if err != nil {
				return notFound(err)
			}
			name = u.Username
			link, err = s.newRecoveryLink(ctx, q, u.ID)
			return err
		})
		if err == fail.ErrNotFound {
			return
		} else if err != nil {
			s.log.Error("email recovery", "err", err)
			return
		}
		s.mail.Send(mail.Message{To: address, Subject: "Recover your account",
			Body: "Open this link within an hour to add a new passkey for " + name + ":\n\n" + link + "\n\nIf you did not ask for this, ignore this message."})
	}()
	return nil
}
