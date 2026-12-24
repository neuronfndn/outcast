package account

import (
	"context"
	"crypto/rsa"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/mail"
)

const (
	ScopeRead   = "repo:read"
	ScopeWrite  = "repo:write"
	ScopeMerge  = "repo:merge"   // also approve and merge, over the API
	ScopeChecks = "checks:write" // read, and report checks
	tokenPrefix = "outcast_"
)

func parseKey(line string) (ssh.PublicKey, string, error) {
	line = strings.TrimSpace(line)
	if len(line) > 16<<10 || strings.ContainsAny(line, "\r\n") {
		return nil, "", fail.Invalid("Paste one public key, on one line.")
	}
	k, comment, opts, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || len(opts) > 0 {
		return nil, "", fail.Invalid("That is not an SSH public key. It should start with something like “ssh-ed25519”.")
	}
	switch k.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
	case ssh.KeyAlgoRSA:
		if ck, ok := k.(ssh.CryptoPublicKey); !ok || ck.CryptoPublicKey().(*rsa.PublicKey).N.BitLen() < 2048 {
			return nil, "", fail.Invalid("RSA keys must have at least 2048 bits.")
		}
	default:
		return nil, "", fail.Invalid("That key type is not supported. Use an Ed25519 key.")
	}
	return k, comment, nil
}

func (s *Service) AddSSHKey(ctx context.Context, sess *Session, name, line string) error {
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	k, comment, err := parseKey(line)
	if err != nil {
		return err
	}
	if comment == "" {
		comment = "SSH key"
	}
	if name, err = label(name, comment); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		have, err := q.ListSSHKeys(ctx, sess.User.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxKeys {
			return fail.Invalidf("You can have up to %d SSH keys.", maxKeys)
		}
		err = q.CreateSSHKey(ctx, dbq.CreateSSHKeyParams{
			ID: id.New(), UserID: sess.User.ID, Name: name, Fingerprint: ssh.FingerprintSHA256(k),
			PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), CreatedAt: s.unix(),
		})
		if db.IsUnique(err) {
			return fail.Invalid("That key cannot be used because it is already registered on this Cast.")
		}
		if err != nil {
			return err
		}
		return s.notify(ctx, q, sess.User.ID, "The SSH key “"+name+"” was added to your account.")
	})
}

func (s *Service) SSHKeys(ctx context.Context, userID string) ([]dbq.SshKey, error) {
	return s.db.Read().ListSSHKeys(ctx, userID)
}

func (s *Service) RemoveSSHKey(ctx context.Context, sess *Session, keyID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return oneRow(q.DeleteSSHKey(ctx, dbq.DeleteSSHKeyParams{ID: keyID, UserID: sess.User.ID}))
	})
}

// UserForKey finds the active user an SSH key belongs to. Set used only once
// the client has proved that it holds the key.
func (s *Service) UserForKey(ctx context.Context, k ssh.PublicKey, used bool) (dbq.User, error) {
	r, err := s.db.Read().SSHKeyUser(ctx, ssh.FingerprintSHA256(k))
	if err != nil {
		return dbq.User{}, notFound(err)
	}
	now := s.unix()
	if used && stale(r.SshKey.LastUsedAt, now) {
		err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.TouchSSHKey(ctx, dbq.TouchSSHKeyParams{LastUsedAt: &now, ID: r.SshKey.ID})
		})
		if err != nil {
			s.log.Warn("record key use", "err", err)
		}
	}
	return r.User, nil
}

// stale limits "last used" writes to one per hour.
func stale(last *int64, now int64) bool { return last == nil || now-*last > 3600 }

// CreateToken returns the secret, which is shown once. days 0 never expires.
func (s *Service) CreateToken(ctx context.Context, sess *Session, name, scope string, days int) (string, error) {
	if err := s.requireFresh(sess); err != nil {
		return "", err
	}
	name, err := label(name, "Access token")
	if err != nil {
		return "", err
	}
	if !slices.Contains([]string{ScopeRead, ScopeChecks, ScopeWrite, ScopeMerge}, scope) {
		return "", fail.Invalid("Choose what the token can do.")
	}
	if days < 0 || days > 3650 {
		return "", fail.Invalid("Tokens can last up to 3650 days.")
	}
	var exp *int64
	if days > 0 {
		t := s.now().AddDate(0, 0, days).Unix()
		exp = &t
	}
	secret := tokenPrefix + id.Secret()
	return secret, s.db.Tx(ctx, func(q *dbq.Queries) error {
		have, err := q.ListTokens(ctx, sess.User.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxTokens {
			return fail.Invalidf("You can have up to %d access tokens.", maxTokens)
		}
		return q.CreateToken(ctx, dbq.CreateTokenParams{ID: id.New(), UserID: sess.User.ID, Name: name, Hash: id.Hash(secret), Scope: scope, CreatedAt: s.unix(), ExpiresAt: exp})
	})
}

func (s *Service) Tokens(ctx context.Context, userID string) ([]dbq.AccessToken, error) {
	return s.db.Read().ListTokens(ctx, userID)
}

func (s *Service) RevokeToken(ctx context.Context, sess *Session, tokenID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return oneRow(q.DeleteToken(ctx, dbq.DeleteTokenParams{ID: tokenID, UserID: sess.User.ID}))
	})
}

// UserForToken finds the active user a token belongs to, and its scope. It
// takes access tokens that people made and those of signed-in machines.
func (s *Service) UserForToken(ctx context.Context, secret string) (dbq.User, string, error) {
	if strings.HasPrefix(secret, loginPrefix) {
		u, m, err := s.MachineForToken(ctx, secret)
		return u, m.Scope, err
	}
	if !strings.HasPrefix(secret, tokenPrefix) {
		return dbq.User{}, "", fail.ErrNotFound
	}
	now := s.unix()
	r, err := s.db.Read().TokenUser(ctx, dbq.TokenUserParams{Hash: id.Hash(secret), Now: &now})
	if err != nil {
		return dbq.User{}, "", notFound(err)
	}
	if stale(r.AccessToken.LastUsedAt, now) {
		err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.TouchToken(ctx, dbq.TouchTokenParams{LastUsedAt: &now, ID: r.AccessToken.ID})
		})
		if err != nil {
			s.log.Warn("record token use", "err", err)
		}
	}
	return r.User, r.AccessToken.Scope, nil
}

// CanInvite reports whether the user may create invites.
func (s *Service) CanInvite(sess *Session) bool {
	return sess.IsAdmin() || s.settings.Get().UsersCanInvite
}

// CreateInvite returns a link to share. If to is set, it is emailed as well.
func (s *Service) CreateInvite(ctx context.Context, sess *Session, note, to string) (string, error) {
	if !s.CanInvite(sess) {
		return "", fail.ErrForbidden
	}
	if err := s.requireFresh(sess); err != nil {
		return "", err
	}
	note, err := label(note, "Invite")
	if err != nil {
		return "", err
	}
	if to != "" {
		if !s.mail.Enabled() {
			return "", fail.Invalid("This Cast does not send email. Copy the link instead.")
		}
		if to, err = mail.Address(to); err != nil {
			return "", fail.Invalid("That is not a valid email address.")
		}
	}
	secret := id.Secret()
	link := s.cfg.PublicURL + "/-/invite/" + secret
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		if !sess.IsAdmin() {
			n, err := q.CountOpenInvites(ctx, dbq.CountOpenInvitesParams{CreatedBy: sess.User.ID, ExpiresAt: s.unix()})
			if err != nil {
				return err
			}
			if n >= maxInvites {
				return fail.Invalidf("You can have up to %d open invites.", maxInvites)
			}
		} else if err := s.audit(ctx, q, sess, "invite.create", note, nil); err != nil {
			return err
		}
		return q.CreateInvite(ctx, dbq.CreateInviteParams{
			ID: id.New(), Hash: id.Hash(secret), CreatedBy: sess.User.ID, Note: note, CreatedAt: s.unix(),
			ExpiresAt: s.now().Add(time.Duration(s.settings.Get().InviteDays) * 24 * time.Hour).Unix(),
		})
	})
	if err != nil {
		return "", err
	}
	if to != "" {
		s.mail.Send(mail.Message{To: to, Subject: "You are invited to " + s.settings.Get().Name,
			Body: sess.User.Username + " invited you to " + s.settings.Get().Name + ". Create your account here:\n\n" + link})
	}
	return link, nil
}

func (s *Service) MyInvites(ctx context.Context, sess *Session) ([]dbq.Invite, error) {
	return s.db.Read().ListUserInvites(ctx, sess.User.ID)
}

// RevokeInvite works on your own invites, or on any invite for admins.
func (s *Service) RevokeInvite(ctx context.Context, sess *Session, inviteID string) error {
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		inv, err := q.InviteByID(ctx, inviteID)
		if err != nil {
			return notFound(err)
		}
		if inv.CreatedBy != sess.User.ID {
			if !sess.IsAdmin() {
				return fail.ErrNotFound
			}
			if err := s.audit(ctx, q, sess, "invite.revoke", inv.Note, nil); err != nil {
				return err
			}
		}
		now := s.unix()
		return oneRow(q.RevokeInvite(ctx, dbq.RevokeInviteParams{RevokedAt: &now, ID: inviteID}))
	})
}
