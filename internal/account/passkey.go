package account

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/settings"
)

const (
	ceremonySignup = "signup"
	ceremonyLogin  = "login"
	ceremonyReauth = "reauth"
	ceremonyAdd    = "add"
	typePasskey    = "passkey"
)

var errPasskey = fail.Invalid("That passkey did not work. Please try again.")

// waUser adapts an account to the webauthn library.
type waUser struct {
	handle []byte
	name   string
	creds  []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte                         { return u.handle }
func (u *waUser) WebAuthnName() string                       { return u.name }
func (u *waUser) WebAuthnDisplayName() string                { return u.name }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func loadWAUser(ctx context.Context, q *dbq.Queries, u dbq.User) (*waUser, error) {
	rows, err := q.ListPasskeys(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	w := &waUser{handle: u.WebauthnID, name: u.Username}
	for _, r := range rows {
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(r.Credential), &c); err != nil {
			return nil, err
		}
		w.creds = append(w.creds, c)
	}
	return w, nil
}

func subject(credID []byte) string { return base64.RawURLEncoding.EncodeToString(credID) }

// ceremony is what the server remembers between begin and finish.
type ceremony struct {
	WebAuthn webauthn.SessionData `json:"webauthn"`
	Session  string               `json:"session,omitempty"` // hash of the session that began it

	// Signup only
	Via      Via    `json:"via,omitzero"`
	Username string `json:"username,omitempty"`
	Handle   []byte `json:"handle,omitempty"`
}

func (s *Service) saveCeremony(ctx context.Context, kind string, userID *string, c ceremony) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	secret := id.Secret()
	return secret, s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.CreateCeremony(ctx, dbq.CreateCeremonyParams{
			Hash: id.Hash(secret), Kind: kind, UserID: userID, Data: string(b), ExpiresAt: s.now().Add(ceremonyLife).Unix(),
		})
	})
}

// takeCeremony consumes a ceremony, so each challenge works at most once.
func (s *Service) takeCeremony(ctx context.Context, kind, secret string) (*ceremony, error) {
	var row dbq.Ceremony
	err := s.db.Tx(ctx, func(q *dbq.Queries) (err error) {
		row, err = q.TakeCeremony(ctx, dbq.TakeCeremonyParams{Hash: id.Hash(secret), Kind: kind})
		return err
	})
	if err = notFound(err); err == fail.ErrNotFound || err == nil && row.ExpiresAt <= s.unix() {
		return nil, fail.Invalid("That took too long. Please try again.")
	} else if err != nil {
		return nil, err
	}
	var c ceremony
	return &c, json.Unmarshal([]byte(row.Data), &c)
}

// Via says what allows a signup: an invite or a setup link.
type Via struct {
	Kind string `json:"kind"` // "invite" or "setup"
	Hash string `json:"hash"`
}

func ViaInvite(code string) Via { return Via{"invite", id.Hash(code)} }
func ViaSetup(code string) Via  { return Via{linkSetup, id.Hash(code)} }

// CheckVia returns fail.ErrNotFound unless the invite or setup link still works.
func (s *Service) CheckVia(ctx context.Context, v Via) error {
	var err error
	switch v.Kind {
	case "invite":
		_, err = s.db.Read().OpenInvite(ctx, dbq.OpenInviteParams{Hash: v.Hash, ExpiresAt: s.unix()})
	case linkSetup:
		_, err = s.db.Read().OpenLink(ctx, dbq.OpenLinkParams{Hash: v.Hash, Kind: linkSetup, ExpiresAt: s.unix()})
	default:
		return fail.ErrNotFound
	}
	return notFound(err)
}

func (s *Service) BeginSignup(ctx context.Context, v Via, username string) (*protocol.CredentialCreation, string, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if err := s.CheckVia(ctx, v); err != nil {
		return nil, "", err
	}
	if err := CheckUsername(username); err != nil {
		return nil, "", err
	}
	if _, err := s.db.Read().UserByName(ctx, username); err == nil {
		return nil, "", errTaken
	} else if notFound(err) != fail.ErrNotFound {
		return nil, "", err
	}
	handle := make([]byte, 32)
	rand.Read(handle)
	opts, sd, err := s.wa.BeginRegistration(&waUser{handle: handle, name: username})
	if err != nil {
		return nil, "", err
	}
	secret, err := s.saveCeremony(ctx, ceremonySignup, nil, ceremony{WebAuthn: *sd, Via: v, Username: username, Handle: handle})
	return opts, secret, err
}

const errTaken = fail.Invalid("That username is taken.")

// FinishSignup creates the account. The returned codes are shown once.
//
// Whoever sets up a Cast also chooses whether it opens others.
func (s *Service) FinishSignup(ctx context.Context, ceremonySecret string, response []byte, federate bool) (session string, codes []string, err error) {
	c, err := s.takeCeremony(ctx, ceremonySignup, ceremonySecret)
	if err != nil {
		return "", nil, err
	}
	cred, err := s.createCredential(&waUser{handle: c.Handle, name: c.Username}, c.WebAuthn, response)
	if err != nil {
		return "", nil, err
	}
	st := s.settings.Get()
	choose := c.Via.Kind == linkSetup && st.Federation == ""
	if st.Federation = settings.NoCasts; federate {
		st.Federation = settings.AnyCast
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		uid := id.New()
		var admin int64
		if c.Via.Kind == linkSetup {
			admin = 1
		}
		if err := q.CreateUser(ctx, dbq.CreateUserParams{ID: uid, Username: c.Username, WebauthnID: c.Handle, IsAdmin: admin, CreatedAt: s.unix()}); err != nil {
			if db.IsUnique(err) {
				return errTaken
			}
			return err
		}
		if c.Via.Kind == linkSetup {
			if _, err := q.TakeLink(ctx, dbq.TakeLinkParams{Hash: c.Via.Hash, Kind: linkSetup, ExpiresAt: s.unix()}); err != nil {
				return notFound(err)
			}
			if err := s.audit(ctx, q, nil, "admin.setup", c.Username, nil); err != nil {
				return err
			}
			if choose {
				if err := s.settings.Save(ctx, q, st); err != nil {
					return err
				}
			}
		} else {
			inv, err := q.OpenInvite(ctx, dbq.OpenInviteParams{Hash: c.Via.Hash, ExpiresAt: s.unix()})
			if err != nil {
				return notFound(err)
			}
			now := s.unix()
			if err := oneRow(q.UseInvite(ctx, dbq.UseInviteParams{UsedAt: &now, UsedBy: &uid, ID: inv.ID})); err != nil {
				return err
			}
		}
		if err := s.storePasskey(ctx, q, uid, "First passkey", cred); err != nil {
			return err
		}
		if codes, err = s.newCodes(ctx, q, uid); err != nil {
			return err
		}
		session, err = s.newSession(ctx, q, uid, false)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	if choose {
		s.settings.Apply(st)
	}
	return session, codes, nil
}

func (s *Service) createCredential(u *waUser, sd webauthn.SessionData, response []byte) (*webauthn.Credential, error) {
	p, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return nil, errPasskey
	}
	cred, err := s.wa.CreateCredential(u, sd, p)
	if err != nil {
		s.log.Info("passkey registration refused", "err", err)
		return nil, errPasskey
	}
	return cred, nil
}

func (s *Service) storePasskey(ctx context.Context, q *dbq.Queries, userID, name string, cred *webauthn.Credential) error {
	b, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	iid := id.New()
	err = q.CreateIdentity(ctx, dbq.CreateIdentityParams{ID: iid, UserID: userID, Type: typePasskey, Subject: subject(cred.ID), CreatedAt: s.unix()})
	if db.IsUnique(err) {
		return fail.Invalid("That passkey is already registered.")
	} else if err != nil {
		return err
	}
	return q.CreatePasskey(ctx, dbq.CreatePasskeyParams{IdentityID: iid, Name: name, Credential: string(b)})
}

func (s *Service) BeginLogin(ctx context.Context) (*protocol.CredentialAssertion, string, error) {
	opts, sd, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	secret, err := s.saveCeremony(ctx, ceremonyLogin, nil, ceremony{WebAuthn: *sd})
	return opts, secret, err
}

func (s *Service) FinishLogin(ctx context.Context, ceremonySecret string, response []byte) (session string, err error) {
	c, err := s.takeCeremony(ctx, ceremonyLogin, ceremonySecret)
	if err != nil {
		return "", err
	}
	p, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return "", errPasskey
	}
	var user dbq.User
	find := func(_, handle []byte) (webauthn.User, error) {
		var err error
		if user, err = s.db.Read().UserByWebauthnID(ctx, handle); err != nil {
			return nil, err
		}
		return loadWAUser(ctx, s.db.Read(), user)
	}
	_, cred, err := s.wa.ValidatePasskeyLogin(find, c.WebAuthn, p)
	if err != nil {
		s.log.Info("passkey login refused", "err", err)
		return "", errPasskey
	}
	if user.State != "active" {
		return "", fail.Invalid("This account is suspended. Ask an admin of this Cast.")
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := s.touchPasskey(ctx, q, cred); err != nil {
			return err
		}
		session, err = s.newSession(ctx, q, user.ID, false)
		return err
	})
	return session, err
}

func (s *Service) touchPasskey(ctx context.Context, q *dbq.Queries, cred *webauthn.Credential) error {
	if cred.Authenticator.CloneWarning {
		s.log.Warn("passkey counter went backwards, it may be cloned", "credential", subject(cred.ID))
	}
	b, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	now := s.unix()
	return q.TouchPasskey(ctx, dbq.TouchPasskeyParams{Credential: string(b), LastUsedAt: &now, Subject: subject(cred.ID)})
}

// BeginReauth starts the passkey check that sensitive actions need.
func (s *Service) BeginReauth(ctx context.Context, sess *Session) (*protocol.CredentialAssertion, string, error) {
	u, err := loadWAUser(ctx, s.db.Read(), sess.User)
	if err != nil {
		return nil, "", err
	}
	if len(u.creds) == 0 {
		return nil, "", fail.Invalid("This account has no passkey.")
	}
	opts, sd, err := s.wa.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	secret, err := s.saveCeremony(ctx, ceremonyReauth, &sess.User.ID, ceremony{WebAuthn: *sd, Session: sess.hash})
	return opts, secret, err
}

func (s *Service) FinishReauth(ctx context.Context, sess *Session, ceremonySecret string, response []byte) error {
	c, err := s.takeCeremony(ctx, ceremonyReauth, ceremonySecret)
	if err != nil {
		return err
	}
	if c.Session != sess.hash {
		return errPasskey
	}
	p, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return errPasskey
	}
	u, err := loadWAUser(ctx, s.db.Read(), sess.User)
	if err != nil {
		return err
	}
	cred, err := s.wa.ValidateLogin(u, c.WebAuthn, p)
	if err != nil {
		s.log.Info("passkey check refused", "err", err)
		return errPasskey
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := s.touchPasskey(ctx, q, cred); err != nil {
			return err
		}
		return q.MarkSessionPasskey(ctx, dbq.MarkSessionPasskeyParams{PasskeyAt: s.unix(), Hash: sess.hash})
	})
}

// BeginAddPasskey needs a recent passkey check, or a recovery session.
func (s *Service) BeginAddPasskey(ctx context.Context, sess *Session) (*protocol.CredentialCreation, string, error) {
	if !sess.Recovery {
		if err := s.requireFresh(sess); err != nil {
			return nil, "", err
		}
	}
	u, err := loadWAUser(ctx, s.db.Read(), sess.User)
	if err != nil {
		return nil, "", err
	}
	if len(u.creds) >= maxPasskeys {
		return nil, "", fail.Invalidf("You can have up to %d passkeys.", maxPasskeys)
	}
	var exclude []protocol.CredentialDescriptor
	for _, c := range u.creds {
		exclude = append(exclude, c.Descriptor())
	}
	opts, sd, err := s.wa.BeginRegistration(u, webauthn.WithExclusions(exclude))
	if err != nil {
		return nil, "", err
	}
	secret, err := s.saveCeremony(ctx, ceremonyAdd, &sess.User.ID, ceremony{WebAuthn: *sd, Session: sess.hash})
	return opts, secret, err
}

func (s *Service) FinishAddPasskey(ctx context.Context, sess *Session, ceremonySecret, name string, response []byte) error {
	c, err := s.takeCeremony(ctx, ceremonyAdd, ceremonySecret)
	if err != nil {
		return err
	}
	if c.Session != sess.hash {
		return errPasskey
	}
	if name, err = label(name, "Passkey"); err != nil {
		return err
	}
	u, err := loadWAUser(ctx, s.db.Read(), sess.User)
	if err != nil {
		return err
	}
	if !bytes.Equal(u.handle, c.WebAuthn.UserID) {
		return errPasskey
	}
	cred, err := s.createCredential(u, c.WebAuthn, response)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := s.storePasskey(ctx, q, sess.User.ID, name, cred); err != nil {
			return err
		}
		if err := s.notify(ctx, q, sess.User.ID, "The passkey “"+name+"” was added to your account."); err != nil {
			return err
		}
		if !sess.Recovery {
			return nil
		}
		// Recovery is complete: this becomes a normal session.
		if err := q.DeleteSession(ctx, sess.hash); err != nil {
			return err
		}
		return q.CreateSession(ctx, dbq.CreateSessionParams{
			Hash: sess.hash, UserID: sess.User.ID, CreatedAt: s.unix(), ExpiresAt: s.now().Add(sessionLife).Unix(), PasskeyAt: s.unix(),
		})
	})
}

type Passkey struct {
	ID, Name string
	Created  time.Time
	LastUsed time.Time
}

func (s *Service) Passkeys(ctx context.Context, userID string) ([]Passkey, error) {
	rows, err := s.db.Read().ListPasskeys(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []Passkey
	for _, r := range rows {
		p := Passkey{ID: r.ID, Name: r.Name, Created: time.Unix(r.CreatedAt, 0)}
		if r.LastUsedAt != nil {
			p.LastUsed = time.Unix(*r.LastUsedAt, 0)
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) RemovePasskey(ctx context.Context, sess *Session, passkeyID string) error {
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		rows, err := q.ListPasskeys(ctx, sess.User.ID)
		if err != nil {
			return err
		}
		if len(rows) <= 1 {
			return fail.Invalid("You cannot remove your only passkey. Add another one first.")
		}
		return oneRow(q.DeleteIdentity(ctx, dbq.DeleteIdentityParams{ID: passkeyID, UserID: sess.User.ID}))
	})
}
