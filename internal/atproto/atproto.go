// Package atproto connects accounts that people have on the AT Protocol, such as
// those of Bluesky and Tangled, by the OAuth profile of https://atproto.com/specs/oauth.
//
// Linking proves whose account it is and nothing else: the Cast keeps no token
// then. Whoever wants to follow, star and vouch on Tangled from here allows
// that apart from it, for these kinds of records only (access.go). Everyone can
// run a provider, so nothing one says counts for accounts of others.
package atproto

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/netsafe"
)

const (
	// MetadataPath and CallbackPath are pages of the Cast. The address of the first
	// is also its name for providers, so it must not change.
	MetadataPath = "/-/connect/client.json"
	CallbackPath = "/-/connect/callback"

	typeAtproto = "atproto"

	timeout  = 8 * time.Second  // for one answer
	patience = 25 * time.Second // for all that one page needs
	expiry   = 15 * time.Minute // for the person to approve
	maxAtOne = 6                // people connecting at the same moment

	recheck  = 24 * time.Hour
	giveUp   = 7 * 24 * time.Hour // on a name that nobody answers for
	maxStale = 50
)

var errSilent = errors.New("does not answer")

type Service struct {
	db       *db.DB
	log      *slog.Logger
	self     *url.URL
	networks []netip.Prefix
	client   *http.Client
	follow   *http.Client // for the websites of handles and for pictures, which may redirect
	shrink   Shrink
	places   chan struct{}
	clientID string // the address of Metadata
	callback string
	keys     *keys
	locks    Locks
	people   *cache.Cache

	mu       sync.Mutex
	attempts map[string]*attempt // one for each user
}

// New returns a Service for the Cast at self. Providers are on the public
// internet or in one of the networks.
func New(d *db.DB, log *slog.Logger, self *url.URL, networks []netip.Prefix, keyFile string, shrink Shrink) (*Service, error) {
	k, err := loadKeys(keyFile)
	if err != nil {
		return nil, err
	}
	t := netsafe.Transport(netsafe.Within(networks), nil)
	// Connecting asks one provider several times in a row.
	t.DisableKeepAlives, t.MaxIdleConns, t.IdleConnTimeout = false, maxAtOne, 20*time.Second
	return &Service{
		db: d, log: log, shrink: shrink, self: self, networks: networks, places: make(chan struct{}, maxAtOne), clientID: self.String() + MetadataPath, callback: self.String() + CallbackPath, attempts: map[string]*attempt{}, keys: k, people: cache.New(8 << 20),
		client: &http.Client{Transport: t, CheckRedirect: netsafe.Stay, Timeout: timeout},
		follow: &http.Client{Transport: t, Timeout: timeout, CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || r.URL.Scheme != "https" {
				return http.ErrUseLastResponse
			}
			return nil
		}},
	}, nil
}

func (s *Service) near(host string) bool { return netsafe.Near(s.networks, host) }

// Available tells whether providers can reach this Cast, which they have to.
// They accept no port in its address.
func (s *Service) Available() bool {
	return s.self.Scheme == "https" && s.self.Port() == "" || s.near(s.self.Host)
}

// Metadata describes this Cast to providers.
func (s *Service) Metadata(name string) map[string]any {
	return map[string]any{
		"client_id": s.clientID, "client_name": name, "client_uri": s.self.String(), "application_type": "web",
		"redirect_uris": []string{s.callback}, "scope": widest, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": "private_key_jwt", "token_endpoint_auth_signing_alg": "ES256", "jwks": map[string]any{"keys": []any{s.keys.jwk()}}, "dpop_bound_access_tokens": true,
	}
}

// Account is one that someone connected. Handle is empty while its name does
// not lead back to it.
type Account = dbq.AtprotoAccountRow

// Of returns the account of a user, or nil.
func Of(ctx context.Context, q *dbq.Queries, userID string) (*Account, error) {
	a, err := q.AtprotoAccount(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Service) Account(ctx context.Context, userID string) (*Account, error) {
	return Of(ctx, s.db.Read(), userID)
}

const errTwo = fail.Invalid("You already linked an account. Unlink it first.")

// say turns what went wrong into something for people. It never tells why a
// server could not be reached, which could reveal networks.
func say(err error, none string) error {
	switch {
	case errors.Is(err, errNone):
		return fail.Invalid(none)
	case errors.Is(err, errSilent):
		return fail.Invalid("The server of that account does not answer right now. Try again in a moment.")
	}
	return err
}

// Want is what someone who links an account wants besides.
type Want struct {
	Write bool   // let this Cast follow, star and vouch on Tangled
	Take  bool   // and take part in push requests there; not without Write
	Back  string // the page to return to
}

// Begin looks for the account with a name, and returns the address where its
// owner can approve. The name does not matter if they already linked one.
func (s *Service) Begin(ctx context.Context, userID, name string, want Want) (string, error) {
	if !s.Available() {
		return "", fail.ErrNotFound
	}
	if a, err := s.Account(ctx, userID); err != nil {
		return "", err
	} else if a != nil && !want.Write {
		return "", errTwo
	} else if a != nil {
		name = a.Did
	}
	select {
	case s.places <- struct{}{}:
		defer func() { <-s.places }()
	default:
		return "", fail.ErrBusy
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()

	name = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(name), "at://"), "@")
	did := name
	if !strings.HasPrefix(name, "did:") {
		if name = strings.ToLower(name); !validHandle(name) {
			return "", fail.Invalid("That is not the name of an account. It looks like sam.bsky.social.")
		}
		var err error
		if did, err = s.did(ctx, name); err != nil {
			return "", say(err, fmt.Sprintf("There is no account named %s.", name))
		}
	}
	doc, err := s.document(ctx, did)
	if err != nil {
		return "", say(err, "There is no such account.")
	}
	handle := doc.handle()
	if did == name {
		if handle, err = s.confirmed(ctx, doc); err != nil {
			return "", say(err, "")
		}
	} else if handle != name {
		return "", fail.Invalidf("%s leads to an account that has another name.", name)
	}
	const unfit = "The server of that account cannot connect it to this Cast."
	// How it looks is nice to have, so it neither takes extra time nor stops anything.
	seen := make(chan face, 1)
	go func() {
		f, _ := s.look(ctx, doc.server(), did, "")
		seen <- f
	}()
	p, err := s.provider(ctx, doc.server())
	if err != nil {
		return "", say(err, unfit)
	}
	a, err := newAttempt(p, strings.TrimSuffix(doc.server(), "/"), did, handle)
	if err != nil {
		return "", err
	}
	a.want = want
	to, err := s.push(ctx, a, name)
	if err != nil {
		return "", say(err, unfit)
	}
	select {
	case a.face = <-seen:
	case <-time.After(3 * time.Second):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts[userID] = a
	return to, nil
}

const errStale = fail.Invalid("That took too long, or it did not start here. Try again.")

// take ends the attempt of a user if state is its own. An answer to an attempt
// of someone else does nothing.
func (s *Service) take(userID, state string) *attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.attempts[userID]
	if a == nil || a.state != state {
		return nil
	}
	delete(s.attempts, userID)
	if time.Since(a.started) > expiry {
		return nil
	}
	return a
}

const (
	errNarrow   = fail.Invalid("Your account is linked, but its server did not allow this Cast to follow, star and vouch for you.")
	errNarrower = fail.Invalid("The server of your account did not allow this Cast to take part in push requests for you.")
)

// Finish reads the answer that the browser brought from the provider. It
// returns what they wanted, also with an error.
func (s *Service) Finish(ctx context.Context, userID string, get func(string) string) (want Want, err error) {
	a := s.take(userID, get("state"))
	if a == nil || get("iss") != a.provider.Issuer {
		return want, errStale
	}
	want = a.want
	if e := get("error"); e == "access_denied" {
		return want, fail.Invalid("You did not approve it, so nothing was linked.")
	} else if e != "" || get("code") == "" {
		s.log.Warn("an account provider refused", "issuer", a.provider.Issuer, "error", short(e))
		return want, fail.Invalid("The server of that account did not allow it.")
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	did, got, err := s.redeem(ctx, a, get("code"))
	if err != nil {
		return want, say(err, "The server of that account did not confirm it. Try again.")
	}
	// The provider was looked up from this DID. For any other it proves nothing.
	if did != a.did {
		return want, fail.Invalid("You approved it with another account than the one you named.")
	}
	var sealed []byte
	if got != nil {
		if sealed, err = s.sealAccess(did, got); err != nil {
			return want, err
		}
	}
	// Nobody else uses or replaces the old access meanwhile.
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return want, err
	}
	defer unlock()
	var before *access // that this replaces
	if sealed != nil {
		if of, a, err := s.load(ctx, userID); err == nil && of == did {
			before = a
		} else if err != nil && !errors.Is(err, ErrNoAccess) {
			return want, err
		}
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		old, err := Of(ctx, q, userID)
		if err != nil {
			return err
		}
		var iid string
		if old != nil && (!a.want.Write || old.Did != did) {
			return errTwo
		} else if old != nil {
			iid = old.IdentityID
		} else if iid, err = s.link(ctx, q, userID, a); err != nil {
			return err
		}
		if sealed == nil {
			return nil
		}
		return q.SetAtprotoAccess(ctx, dbq.SetAtprotoAccessParams{IdentityID: iid, UserID: userID, Sealed: sealed})
	})
	if err != nil {
		if got != nil {
			s.giveBack(ctx, a.prover, got.Issuer, got.Revoke, got.Refresh)
		}
		return want, err
	}
	if before != nil {
		if p, err := before.prover(); err == nil {
			s.giveBack(ctx, p, before.Issuer, before.Revoke, before.Refresh)
		}
	}
	if a.want.Take && got == nil {
		return want, errNarrower
	} else if a.want.Write && got == nil {
		return want, errNarrow
	}
	return want, nil
}

func (s *Service) link(ctx context.Context, q *dbq.Queries, userID string, a *attempt) (identity string, err error) {
	now, iid := time.Now().Unix(), id.New()
	err = q.CreateIdentity(ctx, dbq.CreateIdentityParams{ID: iid, UserID: userID, Type: typeAtproto, Subject: a.did, CreatedAt: now})
	if db.IsUnique(err) {
		return "", fail.Invalid("That account is already linked to someone on this Cast.")
	} else if err != nil {
		return "", err
	}
	return iid, q.AddAtprotoAccount(ctx, dbq.AddAtprotoAccountParams{IdentityID: iid, UserID: userID, Handle: a.handle, CheckedAt: now, Name: a.face.name, Picture: a.face.picture, PictureType: a.face.kind, PictureData: a.face.data})
}

// Disconnect unlinks the account of someone and gives back all access to it.
func (s *Service) Disconnect(ctx context.Context, userID string) error {
	if err := s.Stop(ctx, userID); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		a, err := Of(ctx, q, userID)
		if err != nil || a == nil {
			return err
		}
		_, err = q.DeleteIdentity(ctx, dbq.DeleteIdentityParams{ID: a.IdentityID, UserID: userID})
		return err
	})
}

// Recheck looks whether names still belong to their accounts, because someone
// else can get a name that was given up. It also gets new pictures.
func (s *Service) Recheck(ctx context.Context) error {
	s.mu.Lock()
	for u, a := range s.attempts {
		if time.Since(a.started) > expiry {
			delete(s.attempts, u)
		}
	}
	s.mu.Unlock()
	list, err := s.db.Read().StaleAtprotoAccounts(ctx, dbq.StaleAtprotoAccountsParams{CheckedAt: time.Now().Add(-recheck).Unix(), Limit: maxStale})
	if err != nil {
		return err
	}
	for _, a := range list {
		handle, f, err := s.again(ctx, a.Did, a.Picture)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errNone) {
			handle = ""
		} else if err != nil {
			if time.Since(time.Unix(a.CheckedAt, 0)) < giveUp {
				continue
			}
			handle = ""
		}
		if err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			if err := q.SetAtprotoHandle(ctx, dbq.SetAtprotoHandleParams{Handle: handle, CheckedAt: time.Now().Unix(), IdentityID: a.IdentityID}); err != nil || f == nil {
				return err
			}
			if err := q.SetAtprotoName(ctx, dbq.SetAtprotoNameParams{Name: f.name, IdentityID: a.IdentityID}); err != nil || f.picture == a.Picture {
				return err
			}
			return q.SetAtprotoPicture(ctx, dbq.SetAtprotoPictureParams{Picture: f.picture, PictureType: f.kind, PictureData: f.data, IdentityID: a.IdentityID})
		}); err != nil {
			return err
		}
	}
	return nil
}

// again looks at an account that was linked before. The face is nil if it could
// not be seen now.
func (s *Service) again(ctx context.Context, did, picture string) (handle string, f *face, err error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	doc, err := s.document(ctx, did)
	if err != nil {
		return "", nil, err
	}
	if handle, err = s.confirmed(ctx, doc); err != nil {
		return "", nil, err
	}
	if now, err := s.look(ctx, doc.server(), did, picture); err == nil {
		f = &now
	}
	return handle, f, nil
}
