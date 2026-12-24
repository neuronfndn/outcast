package casts

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// A note tells another Cast what someone here did there. The whole of it is
// signed with the key of this Cast, which speaks for its own people only.
type Note struct {
	Type string `json:"type"` // vouch, pull or news
	From string `json:"from"` // host of the Cast that sends it
	To   string `json:"to"`   // host of the Cast that it is for
	Sent int64  `json:"sent"`

	By  string `json:"by"`            // username there
	For string `json:"for,omitempty"` // username here
	On  bool   `json:"on,omitempty"`  // or it is taken back
	// Changed grows with every change, so that the newest note counts, no
	// matter in which order they arrive.
	Changed int64 `json:"changed,omitempty"`

	*PullNote // of the other types
}

const (
	NotesPath       = "/-/api/v1/notes"
	SignatureHeader = "Outcast-Signature"

	keyPath    = "/-/outport/key"   // outport.KeyPath
	noteDomain = "outcast note 1\n" // what is signed starts with it
	noteAge    = 10 * time.Minute   // also how far clocks may be apart
	atOnce     = 2                  // notes on their way

	maxVouches     = 500 // of one person, for people elsewhere
	maxPeers       = 5000
	maxGuests      = 2000 // for one person
	maxGuestsThere = 200  // of these, from one Cast
)

var (
	waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 24 * time.Hour}

	errNote   = fail.Invalid("This note is not signed by the Cast that it names.")
	errNewKey = fail.Invalid("This Cast signs with another key than before. An admin has to accept the new one.")
)

// Receive checks a note from another Cast and does what it says.
func (s *Service) Receive(ctx context.Context, body, sig []byte) (Answer, error) {
	var n Note
	if err := s.check(ctx, body, sig, &n); err != nil {
		return Answer{}, err
	}
	switch {
	case n.Type == "vouch":
		return Answer{}, s.takeVouch(ctx, n)
	case n.PullNote == nil || !idRE.MatchString(n.ID):
	case n.Type == "pull":
		return s.takeAct(ctx, n)
	case n.Type == "news":
		return Answer{}, s.takeNews(ctx, n)
	}
	return Answer{}, fail.Invalid("This Cast does not know this kind of note.")
}

func (s *Service) check(ctx context.Context, body, sig []byte, n *Note) error {
	if !s.settings.Get().Federated() {
		return fail.ErrNotFound
	}
	if err := json.Unmarshal(body, n); err != nil {
		return fail.Invalid("This is not a note.")
	}
	if n.To != s.self.Host {
		return fail.Invalid("This note is for another Cast.")
	}
	if age := time.Since(time.Unix(n.Sent, 0)); age > noteAge || age < -noteAge {
		return fail.Invalid("This note is too old, or a clock is wrong.")
	}
	if host, err := s.Host(n.From); err != nil || host != n.From || host == s.self.Host {
		return errNote
	}
	if err := s.allow(ctx, n.From); err != nil {
		return fail.ErrForbidden // who is blocked does not have to know
	}
	return s.verify(ctx, n.From, body, sig)
}

func (s *Service) takeVouch(ctx context.Context, n Note) error {
	if account.CheckUsername(n.By) != nil || n.Changed < 0 || n.Changed > time.Now().Add(24*time.Hour).Unix() {
		return fail.Invalid("This is not a note.")
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		id, err := q.GuestTarget(ctx, n.For)
		if errors.Is(err, sql.ErrNoRows) {
			return fail.ErrNotFound
		} else if err != nil {
			return err
		}
		if !n.On { // of a vouch that never came, there is nothing to keep
			return q.EndGuestVouch(ctx, dbq.EndGuestVouchParams{ChangedAt: n.Changed, ArrivedAt: time.Now().Unix(), UserID: id, Host: n.From, ByName: n.By})
		}
		c, err := q.CountGuestVouches(ctx, dbq.CountGuestVouchesParams{Host: n.From, UserID: id, ByName: n.By})
		if err != nil {
			return err
		}
		if c.Everywhere >= maxGuests || c.There >= maxGuestsThere {
			return fail.Invalid("Too many people of other Casts vouch for them already.")
		}
		return q.SetGuestVouch(ctx, dbq.SetGuestVouchParams{UserID: id, Host: n.From, ByName: n.By, Valid: 1, ChangedAt: n.Changed, ArrivedAt: time.Now().Unix()})
	})
}

func number(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// verify checks a signature with the key that a Cast had the first time. When
// the key changed, someone else may have taken over the domain.
func (s *Service) verify(ctx context.Context, host string, body, sig []byte) error {
	signed := append([]byte(noteDomain), body...)
	good := func(key []byte) bool { return len(key) == ed25519.PublicKeySize && ed25519.Verify(key, signed, sig) }
	known, err := s.db.Read().PeerKey(ctx, host)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if good(known) {
		return nil
	}
	// Anyone can make this Cast ask for keys, so that must not keep it busy.
	select {
	case s.keys <- struct{}{}:
		defer func() { <-s.keys }()
	default:
		return fail.ErrBusy
	}
	data, _, err := s.fetch(ctx, host, keyPath, 4<<10)
	if err != nil {
		return err
	}
	var now struct {
		Key []byte `json:"key"`
	}
	if json.Unmarshal(data, &now) != nil || !good(now.Key) {
		return errNote
	}
	if known == nil {
		return s.db.Tx(ctx, func(q *dbq.Queries) error {
			if n, err := q.CountPeers(ctx); err != nil {
				return err
			} else if n >= maxPeers {
				return fail.ErrBusy // those without use go within a minute
			}
			return q.SetPeerKey(ctx, dbq.SetPeerKeyParams{Host: host, Key: now.Key})
		})
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.OfferPeerKey(ctx, dbq.OfferPeerKeyParams{NewKey: now.Key, Host: host})
	})
	if err != nil {
		return err
	}
	return errNewKey
}

// NewKeys lists the Casts that want to sign with another key.
func (s *Service) NewKeys(ctx context.Context) ([]string, error) {
	return s.db.Read().PeersWithNewKey(ctx)
}

func (s *Service) AcceptKey(ctx context.Context, acc *account.Service, sess *account.Session, host string) error {
	return acc.AdminTx(ctx, sess, "cast.key", host, nil, func(q *dbq.Queries) error {
		if n, err := q.AcceptPeerKey(ctx, host); err != nil {
			return err
		} else if n == 0 {
			return fail.ErrNotFound
		}
		return nil
	})
}

// sendDue tells other Casts about vouches for their people.
func (s *Service) sendDue(ctx context.Context) error {
	for {
		now := time.Now().Unix()
		due, err := s.db.Read().DueCastVouches(ctx, dbq.DueCastVouchesParams{Now: &now, Most: 50})
		if err != nil || len(due) == 0 {
			return err
		}
		if err := each(due, atOnce, func(v dbq.DueCastVouchesRow) error { return s.sendVouch(ctx, v) }); err != nil {
			return err
		}
	}
}

func (s *Service) sendVouch(ctx context.Context, v dbq.DueCastVouchesRow) error {
	err := s.allow(ctx, v.Host)
	if err == nil {
		err = s.post(ctx, v.Host, Note{Type: "vouch", From: s.self.Host, To: v.Host, Sent: time.Now().Unix(), By: v.ByName, For: v.Username, On: v.Valid == 1, Changed: v.ChangedAt})
	}
	if ctx.Err() != nil {
		return ctx.Err() // it goes out after the restart
	}
	done := dbq.CastVouchSentParams{UserID: v.UserID, Host: v.Host, Username: v.Username, ChangedAt: v.ChangedAt}
	switch {
	case err == nil:
	case errors.Is(err, errRefused) || int(v.Tries) >= len(waits):
		done.Refused = 1
	default:
		wait := waits[v.Tries]
		done.NextAt = ptr(time.Now().Add(wait + rand.N(wait/5+1)).Unix())
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.CastVouchSent(ctx, done); err != nil {
			return err
		}
		return q.PruneCastVouches(ctx)
	})
}

var errRefused = errors.New("the other Cast refused a note")

func (s *Service) post(ctx context.Context, host string, n Note) error {
	_, _, err := s.tell(ctx, s.client, host, n)
	return err
}

// tell sends a note and returns the answer, also with errRefused.
func (s *Service) tell(ctx context.Context, client *http.Client, host string, n Note) (status int, answer []byte, err error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // it would make some comments six times as long
	if err := enc.Encode(n); err != nil {
		return 0, nil, err
	}
	body := b.Bytes()
	if err := s.begin(host); err != nil {
		return 0, nil, err
	}
	down := false
	defer func() { s.end(host, down) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base(host)+NotesPath, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errRefused
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Outcast")
	req.Header.Set(SignatureHeader, encode(s.sign(append([]byte(noteDomain), body...))))
	res, err := client.Do(req)
	if err != nil {
		down = ctx.Err() == nil
		return 0, nil, silent(host)
	}
	defer res.Body.Close()
	answer, _ = io.ReadAll(io.LimitReader(res.Body, 4<<10))
	switch c := res.StatusCode; {
	case c >= 200 && c < 300:
		return c, answer, nil
	case c >= 400 && c < 500 && c != http.StatusTooManyRequests && c != http.StatusRequestTimeout:
		return c, answer, errRefused
	}
	return res.StatusCode, nil, silent(host)
}

// SetVouch says that someone here knows and trusts someone there, or takes it
// back. The latter works even when that Cast is gone.
func (s *Service) SetVouch(ctx context.Context, userID, owner string, on bool) error {
	name, host, _ := Split(owner)
	if on {
		p, err := s.Profile(ctx, userID, owner)
		if err != nil {
			return err
		}
		if p.BotOf != "" || p.Kind == "bot" {
			return fail.Invalid("You can vouch for people and organizations, but not bots.")
		}
	}
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		if on {
			if n, err := q.CountCastVouches(ctx, userID); err != nil {
				return err
			} else if n >= maxVouches {
				return fail.Invalidf("You can vouch for up to %d people on other Casts.", maxVouches)
			}
		} else if _, err := q.CastVouch(ctx, dbq.CastVouchParams{UserID: userID, Host: host, Username: name}); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if err := q.SetCastVouch(ctx, dbq.SetCastVouchParams{UserID: userID, Host: host, Username: name, Valid: number(on), Now: time.Now().Unix()}); err != nil || !on {
			return err
		}
		return askSoon(ctx, q, host)
	})
	poke(s.wakeNotes)
	poke(s.wakeNews)
	return err
}

// Guests lists people of other Casts who vouch for someone here.
func (s *Service) Guests(ctx context.Context, viewer, userID string, mine bool) ([]dbq.GuestVouchesRow, error) {
	if !s.settings.Get().Federated() {
		return nil, nil
	}
	return s.db.Read().GuestVouches(ctx, dbq.GuestVouchesParams{Viewer: viewer, UserID: userID, Mine: number(mine), ListedOnly: s.listedOnly(), Most: 100})
}

// HideGuest keeps others from seeing a vouch from elsewhere, for the one it is
// about.
func (s *Service) HideGuest(ctx context.Context, userID, by string, on bool) error {
	name, host, _ := Split(by)
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if n, err := q.HideGuestVouch(ctx, dbq.HideGuestVouchParams{Hidden: number(on), UserID: userID, Host: host, ByName: name}); err != nil {
			return err
		} else if n == 0 {
			return fail.ErrNotFound
		}
		return nil
	})
}
