// Package account manages users and everything they sign in with.
package account

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/mail"
	"github.com/neuronfndn/outcast/internal/settings"
)

const (
	sessionLife  = 30 * 24 * time.Hour
	recoveryLife = time.Hour
	setupLife    = time.Hour
	ceremonyLife = 5 * time.Minute
	verifyLife   = 24 * time.Hour
	// FreshFor is how long a passkey check covers sensitive actions.
	FreshFor = 10 * time.Minute

	maxPasskeys = 20
	maxKeys     = 50
	maxTokens   = 50
	maxEmails   = 5
	maxInvites  = 10 // open invites per user who is not an admin
)

type Service struct {
	db       *db.DB
	cfg      *config.Config
	settings *settings.Store
	mail     *mail.Mailer
	log      *slog.Logger
	wa       *webauthn.WebAuthn
	now      func() time.Time
}

func New(d *db.DB, cfg *config.Config, st *settings.Store, m *mail.Mailer, log *slog.Logger) (*Service, error) {
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          cfg.Host(),
		RPDisplayName: "Outcast (" + cfg.Host() + ")",
		RPOrigins:     []string{cfg.PublicURL},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
	})
	if err != nil {
		return nil, err
	}
	return &Service{db: d, cfg: cfg, settings: st, mail: m, log: log, wa: wa, now: time.Now}, nil
}

func (s *Service) unix() int64 { return s.now().Unix() }

// Session is a signed-in browser.
type Session struct {
	User      dbq.User
	hash      string
	PasskeyAt time.Time
	// Recovery sessions come from a recovery code or link. All they may do is
	// register a new passkey.
	Recovery bool
}

func (s *Session) IsAdmin() bool { return s.User.IsAdmin == 1 }

// IsStaff also covers moderators, who handle reports.
func (s *Session) IsStaff() bool { return s.User.IsAdmin == 1 || s.User.IsModerator == 1 }

func (s *Service) Fresh(sess *Session) bool { return s.now().Sub(sess.PasskeyAt) < FreshFor }

func (s *Service) requireFresh(sess *Session) error {
	if !s.Fresh(sess) {
		return fail.ErrReauth
	}
	return nil
}

// newSession creates a session and returns its secret, which goes in a cookie.
func (s *Service) newSession(ctx context.Context, q *dbq.Queries, userID string, recovery bool) (string, error) {
	secret := id.Secret()
	p := dbq.CreateSessionParams{Hash: id.Hash(secret), UserID: userID, CreatedAt: s.unix(), PasskeyAt: s.unix(), ExpiresAt: s.now().Add(sessionLife).Unix()}
	if recovery {
		p.PasskeyAt, p.Recovery, p.ExpiresAt = 0, 1, s.now().Add(recoveryLife).Unix()
	}
	return secret, q.CreateSession(ctx, p)
}

// Session returns the session for a cookie value, or fail.ErrNotFound.
func (s *Service) Session(ctx context.Context, secret string) (*Session, error) {
	if secret == "" {
		return nil, fail.ErrNotFound
	}
	r, err := s.db.Read().SessionUser(ctx, dbq.SessionUserParams{Hash: id.Hash(secret), ExpiresAt: s.unix()})
	if err != nil {
		return nil, notFound(err)
	}
	return &Session{User: r.User, hash: r.Session.Hash, PasskeyAt: time.Unix(r.Session.PasskeyAt, 0), Recovery: r.Session.Recovery == 1}, nil
}

func (s *Service) Logout(ctx context.Context, sess *Session) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error { return q.DeleteSession(ctx, sess.hash) })
}

func (s *Service) LogoutOthers(ctx context.Context, sess *Session) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.DeleteUserSessions(ctx, dbq.DeleteUserSessionsParams{UserID: sess.User.ID, Keep: sess.hash})
	})
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fail.ErrNotFound
	}
	return err
}

func oneRow(n int64, err error) error {
	if err == nil && n == 0 {
		return fail.ErrNotFound
	}
	return err
}

var usernameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckUsername also covers organizations, which share the names of users.
func CheckUsername(name string) error {
	if len(name) > 39 || !usernameRE.MatchString(name) {
		return fail.Invalid("Names use lowercase letters, digits and single hyphens, up to 39 characters.")
	}
	return nil
}

// label cleans a short user-chosen name such as a key title.
func label(s, fallback string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		s = fallback
	}
	if len(s) > 100 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", fail.Invalid("Names can be up to 100 characters, without control characters.")
	}
	return s, nil
}

func (s *Service) notify(ctx context.Context, q *dbq.Queries, userID, body string) error {
	return q.CreateNotice(ctx, dbq.CreateNoticeParams{ID: id.New(), UserID: userID, Body: body, CreatedAt: s.unix()})
}

func (s *Service) Notices(ctx context.Context, userID string) ([]dbq.Notice, error) {
	return s.db.Read().ListNotices(ctx, userID)
}

func (s *Service) DismissNotice(ctx context.Context, sess *Session, noticeID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.DeleteNotice(ctx, dbq.DeleteNoticeParams{ID: noticeID, UserID: sess.User.ID})
	})
}

// audit records an action. sess is nil for actions of the server itself.
func (s *Service) audit(ctx context.Context, q *dbq.Queries, sess *Session, action, target string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	p := dbq.InsertAuditParams{ActorName: "(server)", Action: action, Target: target, Detail: string(b), CreatedAt: s.unix()}
	if sess != nil {
		p.ActorID, p.ActorName = &sess.User.ID, sess.User.Username
	}
	return q.InsertAudit(ctx, p)
}

// Prune removes expired rows. The app calls it now and then.
func (s *Service) Prune(ctx context.Context) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		now := s.unix()
		return errors.Join(q.PruneSessions(ctx, now), q.PruneCeremonies(ctx, now), q.PruneLinks(ctx, now),
			q.PruneMachineLogins(ctx, now), q.PruneMachineTokens(ctx, now), q.PruneMachines(ctx, now))
	})
}
