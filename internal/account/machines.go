package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
)

// Programs sign in with OAuth 2: the authorization code flow with PKCE when
// they can open a browser on the same machine (RFC 8252), and the device flow
// when they cannot (RFC 8628). They have no secret of their own, because
// anyone could take it out of the program.

const (
	loginPrefix   = "outcast_login_"
	refreshPrefix = "outcast_refresh_"

	// TokenLife is how long an access token works before it must be renewed.
	TokenLife   = time.Hour
	machineLife = 90 * 24 * time.Hour // without any use
	codeLife    = time.Minute         // for the program to pick up its answer
	// DeviceLife is how long someone has to type in a code.
	DeviceLife = 10 * time.Minute

	maxMachines = 50
	maxWaiting  = 10_000 // sign-ins of everyone together
	refreshRace = time.Minute
)

// clients are the programs that may ask, by client_id.
var clients = map[string]string{
	"outcast": "the outcast program",
	"git":     "a Git login helper",
}

// OAuth errors, with the codes from the standards.
type OAuthError string

func (e OAuthError) Error() string { return string(e) }

const (
	ErrInvalidGrant   = OAuthError("invalid_grant")
	ErrInvalidClient  = OAuthError("invalid_client")
	ErrInvalidScope   = OAuthError("invalid_scope")
	ErrInvalidRequest = OAuthError("invalid_request")
	ErrPending        = OAuthError("authorization_pending")
	ErrDenied         = OAuthError("access_denied")
	ErrExpired        = OAuthError("expired_token")
	ErrSlowDown       = OAuthError("slow_down")
)

// MachineRequest is a program that asks to be signed in.
type MachineRequest struct {
	Client      string
	Name        string // what the machine calls itself
	Scope       string
	RedirectURI string // empty in the device flow
	Challenge   string
	Address     string // where a device flow was started from
	CreatedAt   int64
}

// Program describes the client to people.
func (r MachineRequest) Program() string { return clients[r.Client] }

func (r *MachineRequest) check() error {
	if clients[r.Client] == "" {
		return ErrInvalidClient
	}
	switch r.Scope {
	case "":
		r.Scope = ScopeWrite
	case ScopeRead, ScopeWrite:
	case ScopeRead + " " + ScopeWrite, ScopeWrite + " " + ScopeRead:
		r.Scope = ScopeWrite
	default:
		return ErrInvalidScope
	}
	var err error
	if r.Name, err = label(r.Name, "Unnamed machine"); err != nil {
		return ErrInvalidRequest
	}
	return nil
}

var challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// CheckBrowser validates a request that arrives in the browser.
func (r *MachineRequest) CheckBrowser() error {
	if _, ok := loopback(r.RedirectURI); !ok || !challengeRE.MatchString(r.Challenge) {
		return ErrInvalidRequest
	}
	return r.check()
}

// loopback accepts only addresses on the visitor's own machine, so a code can
// never be sent to another site.
func loopback(uri string) (*url.URL, bool) {
	u, err := url.Parse(uri)
	if err != nil || len(uri) > 500 || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, false
	}
	return u, true
}

func (s *Service) roomForMachine(ctx context.Context, q *dbq.Queries, userID string) error {
	n, err := q.CountMachines(ctx, dbq.CountMachinesParams{UserID: userID, Now: s.unix()})
	if err != nil {
		return err
	}
	if n >= maxMachines {
		return fail.Invalidf("You can be signed in on up to %d machines. Sign one out in your settings first.", maxMachines)
	}
	return nil
}

// AllowBrowser answers yes to a program on the same machine as the browser.
// It returns the code that goes back to the program.
func (s *Service) AllowBrowser(ctx context.Context, sess *Session, r MachineRequest) (string, error) {
	if err := s.requireFresh(sess); err != nil {
		return "", err
	}
	if err := r.CheckBrowser(); err != nil {
		return "", err
	}
	code := id.Secret()
	return code, s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := s.roomForMachine(ctx, q, sess.User.ID); err != nil {
			return err
		}
		return q.CreateMachineLogin(ctx, dbq.CreateMachineLoginParams{
			Hash: id.Hash(code), Client: r.Client, Name: r.Name, Scope: r.Scope, RedirectUri: r.RedirectURI, Challenge: r.Challenge,
			State: "allowed", UserID: &sess.User.ID, CreatedAt: s.unix(), ExpiresAt: s.now().Add(codeLife).Unix(),
		})
	})
}

// codeLetters leaves out vowels, so codes are never words, and has nothing
// that is easy to mistake for something else.
const codeLetters = "BCDFGHJKLMNPQRSTVWXZ"

func userCode() string {
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(codeLetters)))) // cannot fail
		b[i] = codeLetters[n.Int64()]
	}
	return string(b)
}

// CleanCode undoes how people type a code.
func CleanCode(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(codeLetters, r) {
			return r
		}
		return -1
	}, strings.ToUpper(s[:min(len(s), 100)]))
}

// BeginDevice starts a sign-in for a machine without a browser. It returns
// the program's secret and the code for the person.
func (s *Service) BeginDevice(ctx context.Context, r MachineRequest) (secret, code string, err error) {
	if err := r.check(); err != nil {
		return "", "", err
	}
	secret, code = id.Secret(), userCode()
	return secret, code, s.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.CountMachineLogins(ctx)
		if err != nil {
			return err
		}
		if n >= maxWaiting {
			return fail.ErrBusy
		}
		return q.CreateMachineLogin(ctx, dbq.CreateMachineLoginParams{
			Hash: id.Hash(secret), UserCode: &code, Client: r.Client, Name: r.Name, Scope: r.Scope, Address: r.Address,
			State: "waiting", CreatedAt: s.unix(), ExpiresAt: s.now().Add(DeviceLife).Unix(),
		})
	})
}

const errNoCode = fail.Invalid("That code is not right, or it has expired. Check it, or start again on the other machine.")

// Device finds the request behind a code that someone typed in.
func (s *Service) Device(ctx context.Context, sess *Session, code string) (MachineRequest, error) {
	if err := s.requireFresh(sess); err != nil {
		return MachineRequest{}, err
	}
	r, err := s.device(ctx, s.db.Read(), code)
	return MachineRequest{Client: r.Client, Name: r.Name, Scope: r.Scope, Address: r.Address, CreatedAt: r.CreatedAt}, err
}

func (s *Service) device(ctx context.Context, q *dbq.Queries, code string) (dbq.MachineLogin, error) {
	code = CleanCode(code)
	r, err := q.MachineLoginByCode(ctx, dbq.MachineLoginByCodeParams{UserCode: &code, Now: s.unix()})
	if errors.Is(err, sql.ErrNoRows) {
		err = errNoCode
	}
	return r, err
}

// AnswerDevice allows or refuses the request behind a code.
func (s *Service) AnswerDevice(ctx context.Context, sess *Session, code string, allow bool) error {
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		r, err := s.device(ctx, q, code)
		if err != nil {
			return err
		}
		state := "denied"
		if allow {
			state = "allowed"
			if err := s.roomForMachine(ctx, q, sess.User.ID); err != nil {
				return err
			}
		}
		return oneRow(q.AnswerMachineLogin(ctx, dbq.AnswerMachineLoginParams{State: state, UserID: &sess.User.ID, Hash: r.Hash}))
	})
}

// Grant is what a program gets.
type Grant struct {
	Access, Refresh string
	Scope, Username string
}

// refused is an answer that must not undo what its transaction wrote.
type refused struct{ OAuthError }

func refuse(err error) error {
	if err != nil {
		return err
	}
	return refused{ErrInvalidGrant}
}

func (s *Service) grantTx(ctx context.Context, fn func(q *dbq.Queries) (Grant, error)) (Grant, error) {
	var g Grant
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		var err error
		g, err = fn(q)
		if err == error(refused{ErrInvalidGrant}) {
			return nil
		}
		return err
	})
	if err != nil {
		return Grant{}, err
	}
	if g.Access == "" {
		return Grant{}, ErrInvalidGrant
	}
	return g, nil
}

// TradeCode turns the code of a browser sign-in into tokens.
func (s *Service) TradeCode(ctx context.Context, client, code, redirect, verifier string) (Grant, error) {
	return s.grantTx(ctx, func(q *dbq.Queries) (Grant, error) {
		r, err := s.login(ctx, q, client, code)
		if err != nil {
			return Grant{}, err
		}
		sum := sha256.Sum256([]byte(verifier))
		if r.UserCode != nil || r.State != "allowed" || r.ExpiresAt <= s.unix() || r.RedirectUri != redirect ||
			subtle.ConstantTimeCompare([]byte(r.Challenge), []byte(base64.RawURLEncoding.EncodeToString(sum[:]))) != 1 {
			// Someone else got hold of the code. It is of no use to anyone now.
			_, err := q.UseMachineLogin(ctx, dbq.UseMachineLoginParams{Hash: r.Hash})
			return Grant{}, refuse(err)
		}
		return s.signIn(ctx, q, r)
	})
}

// TradeDevice turns the secret of a device sign-in into tokens, once someone
// allowed it.
func (s *Service) TradeDevice(ctx context.Context, client, secret string) (Grant, error) {
	// Programs ask again and again, so look before taking the write lock.
	r, err := s.db.Read().MachineLogin(ctx, id.Hash(secret))
	if err == nil && r.State == "waiting" {
		return Grant{}, s.deviceState(r)
	}
	return s.grantTx(ctx, func(q *dbq.Queries) (Grant, error) {
		r, err := s.login(ctx, q, client, secret)
		if err != nil {
			return Grant{}, err
		}
		if err := s.deviceState(r); err != nil {
			return Grant{}, err
		}
		return s.signIn(ctx, q, r)
	})
}

func (s *Service) deviceState(r dbq.MachineLogin) error {
	switch {
	case r.UserCode == nil || r.State == "used":
		return ErrInvalidGrant
	case r.State == "denied":
		return ErrDenied
	case r.ExpiresAt <= s.unix():
		return ErrExpired
	case r.State == "waiting":
		return ErrPending
	}
	return nil
}

func (s *Service) login(ctx context.Context, q *dbq.Queries, client, secret string) (dbq.MachineLogin, error) {
	r, err := q.MachineLogin(ctx, id.Hash(secret))
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.Client != client {
		return r, ErrInvalidGrant
	} else if err != nil {
		return r, err
	}
	if r.State == "used" && r.MachineID != nil && r.UserID != nil {
		// The code came twice, so one of the two senders is not the program.
		_, err := q.DeleteMachine(ctx, dbq.DeleteMachineParams{ID: *r.MachineID, UserID: *r.UserID})
		return r, refuse(err)
	}
	return r, nil
}

func (s *Service) signIn(ctx context.Context, q *dbq.Queries, r dbq.MachineLogin) (Grant, error) {
	u, err := q.UserByID(ctx, *r.UserID)
	if err != nil {
		return Grant{}, err
	}
	if u.State != "active" || u.Kind != "person" {
		return Grant{}, ErrInvalidGrant
	}
	mid, refresh, now := id.New(), refreshPrefix+id.Secret(), s.unix()
	err = q.CreateMachine(ctx, dbq.CreateMachineParams{
		ID: mid, UserID: u.ID, Name: r.Name, Client: r.Client, Scope: r.Scope, RefreshHash: id.Hash(refresh),
		RenewedAt: now, CreatedAt: now, ExpiresAt: s.now().Add(machineLife).Unix(),
	})
	if err != nil {
		return Grant{}, err
	}
	if err := oneRow(q.UseMachineLogin(ctx, dbq.UseMachineLoginParams{MachineID: &mid, Hash: r.Hash})); err != nil {
		return Grant{}, err
	}
	if err := s.notify(ctx, q, u.ID, "“"+r.Name+"” was signed in to your account. If that was not you, sign it out in your settings."); err != nil {
		return Grant{}, err
	}
	return s.access(ctx, q, mid, Grant{Refresh: refresh, Scope: r.Scope, Username: u.Username})
}

func (s *Service) access(ctx context.Context, q *dbq.Queries, machineID string, g Grant) (Grant, error) {
	g.Access = loginPrefix + id.Secret()
	return g, q.CreateMachineToken(ctx, dbq.CreateMachineTokenParams{Hash: id.Hash(g.Access), MachineID: machineID, ExpiresAt: s.now().Add(TokenLife).Unix()})
}

// Renew trades a refresh token for new tokens.
func (s *Service) Renew(ctx context.Context, client, refresh string) (Grant, error) {
	if !strings.HasPrefix(refresh, refreshPrefix) {
		return Grant{}, ErrInvalidGrant
	}
	hash := id.Hash(refresh)
	return s.grantTx(ctx, func(q *dbq.Queries) (Grant, error) {
		r, err := q.MachineByRefresh(ctx, dbq.MachineByRefreshParams{Hash: hash, Now: s.unix()})
		if errors.Is(err, sql.ErrNoRows) || err == nil && r.Machine.Client != client {
			return Grant{}, ErrInvalidGrant
		} else if err != nil {
			return Grant{}, err
		}
		m := r.Machine
		// An older token is fine if the answer with the new one got lost, or if
		// two programs renewed at once. Otherwise there is a copy of it, and
		// there is no telling who has the real one.
		if m.RefreshHash != hash && m.InUse == 1 && s.unix()-m.RenewedAt > int64(refreshRace.Seconds()) {
			_, err := q.DeleteMachine(ctx, dbq.DeleteMachineParams{ID: m.ID, UserID: m.UserID})
			err = errors.Join(err, s.notify(ctx, q, m.UserID, "“"+m.Name+"” was signed out, because an old copy of its sign-in was used. If you did not restore that machine from a backup, somebody may have copied files from it."))
			return Grant{}, refuse(err)
		}
		if r.User.State != "active" {
			return Grant{}, ErrInvalidGrant
		}
		g := Grant{Refresh: refreshPrefix + id.Secret(), Scope: m.Scope, Username: r.User.Username}
		err = q.RenewMachine(ctx, dbq.RenewMachineParams{Previous: &hash, Refresh: id.Hash(g.Refresh), Now: s.unix(), ExpiresAt: s.now().Add(machineLife).Unix(), ID: m.ID})
		if err != nil {
			return Grant{}, err
		}
		return s.access(ctx, q, m.ID, g)
	})
}

// EndMachine signs out the machine that a token belongs to. Unknown tokens
// are fine: they no longer work, which is what the program wanted.
func (s *Service) EndMachine(ctx context.Context, token string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		var m dbq.Machine
		if strings.HasPrefix(token, refreshPrefix) {
			r, err := q.MachineByRefresh(ctx, dbq.MachineByRefreshParams{Hash: id.Hash(token), Now: s.unix()})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			m = r.Machine
		} else {
			r, err := q.MachineByToken(ctx, dbq.MachineByTokenParams{Hash: id.Hash(token), Now: s.unix()})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			m = r.Machine
		}
		_, err := q.DeleteMachine(ctx, dbq.DeleteMachineParams{ID: m.ID, UserID: m.UserID})
		return err
	})
}

// MachineForToken finds the machine and active user of an access token.
func (s *Service) MachineForToken(ctx context.Context, secret string) (dbq.User, dbq.Machine, error) {
	if !strings.HasPrefix(secret, loginPrefix) {
		return dbq.User{}, dbq.Machine{}, fail.ErrNotFound
	}
	now := s.unix()
	r, err := s.db.Read().MachineByToken(ctx, dbq.MachineByTokenParams{Hash: id.Hash(secret), Now: now})
	if err != nil {
		return dbq.User{}, dbq.Machine{}, notFound(err)
	}
	if r.Machine.InUse == 0 || stale(r.Machine.LastUsedAt, now) {
		err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.TouchMachine(ctx, dbq.TouchMachineParams{LastUsedAt: &now, ID: r.Machine.ID})
		})
		if err != nil {
			s.log.Warn("record machine use", "err", err)
		}
	}
	return r.User, r.Machine, nil
}

func (s *Service) Machines(ctx context.Context, userID string) ([]dbq.Machine, error) {
	return s.db.Read().ListMachines(ctx, dbq.ListMachinesParams{UserID: userID, Now: s.unix()})
}

func (s *Service) RemoveMachine(ctx context.Context, sess *Session, machineID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return oneRow(q.DeleteMachine(ctx, dbq.DeleteMachineParams{ID: machineID, UserID: sess.User.ID}))
	})
}
