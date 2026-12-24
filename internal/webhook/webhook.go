// Package webhook tells other programs what happens in a repo, by sending it to
// an address that an owner of the repo chose.
//
// What to send is written down first, in order with everything else that
// happens; sending is separate, so that a slow address only delays itself.
package webhook

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/wire"
)

// Groups of events that a webhook can ask for.
const (
	Pushes   = "push"
	Pulls    = "pull"
	Reviews  = "review"
	Comments = "comment"
	Releases = "release"
	Checks   = "check"
)

// Groups lists them in the order to show them.
var Groups = []string{Pushes, Pulls, Reviews, Comments, Releases, Checks}

const (
	maxHooks   = 10
	maxURL     = 1000
	maxPending = 500 // for one webhook
	maxDone    = 200 // kept to look at
	maxText    = 8 << 10
	maxRefs    = 100 // told of one push
	Shown      = 30  // deliveries
	keepFor    = 14 * 24 * time.Hour
	secretMark = "whsec_"
)

type Service struct {
	db       *db.DB
	pulls    *pull.Service
	releases *release.Service
	settings *settings.Store
	log      *slog.Logger
	site     wire.Site
	client   *http.Client
	private  bool // addresses on private networks can be used, too
	wake     chan struct{}
}

func New(d *db.DB, pulls *pull.Service, releases *release.Service, st *settings.Store, log *slog.Logger, base string, networks []netip.Prefix) *Service {
	return &Service{
		db: d, pulls: pulls, releases: releases, settings: st, log: log, site: wire.Site(base), private: len(networks) > 0, wake: make(chan struct{}, 1),
		client: &http.Client{Transport: netsafe.Transport(netsafe.Within(networks), nil), CheckRedirect: netsafe.Stay, Timeout: sendTimeout},
	}
}

// Hook is a webhook without its secret.
type Hook struct {
	dbq.Webhook
	Events []string
}

func hook(w dbq.Webhook) Hook {
	w.Secret = ""
	return Hook{w, strings.Fields(w.Events)}
}

// Host is the short way to name it.
func (h Hook) Host() string {
	u, err := url.Parse(h.Url)
	if err != nil {
		return h.Url
	}
	return u.Host
}

func (h Hook) Wants(group string) bool { return slices.Contains(h.Events, group) }

func (s *Service) List(ctx context.Context, r *repo.Repo) ([]Hook, error) {
	if r.Access < repo.Own {
		return nil, fail.ErrForbidden
	}
	rows, err := s.db.Read().Webhooks(ctx, r.ID)
	out := make([]Hook, len(rows))
	for i, w := range rows {
		out[i] = hook(w)
	}
	return out, err
}

// Get returns a webhook and what was sent to it lately.
func (s *Service) Get(ctx context.Context, r *repo.Repo, wid string) (Hook, []dbq.DeliveriesRow, error) {
	if r.Access < repo.Own {
		return Hook{}, nil, fail.ErrForbidden
	}
	w, err := s.db.Read().Webhook(ctx, dbq.WebhookParams{RepoID: r.ID, ID: wid})
	if errors.Is(err, sql.ErrNoRows) {
		return Hook{}, nil, fail.ErrNotFound
	} else if err != nil {
		return Hook{}, nil, err
	}
	list, err := s.db.Read().Deliveries(ctx, dbq.DeliveriesParams{WebhookID: wid, Limit: Shown})
	return hook(w), list, err
}

// Delivery returns all of one, to look at what was sent.
func (s *Service) Delivery(ctx context.Context, r *repo.Repo, wid, did string) (dbq.WebhookDelivery, error) {
	if _, _, err := s.Get(ctx, r, wid); err != nil {
		return dbq.WebhookDelivery{}, err
	}
	d, err := s.db.Read().Delivery(ctx, dbq.DeliveryParams{WebhookID: wid, ID: did})
	if errors.Is(err, sql.ErrNoRows) {
		err = fail.ErrNotFound
	}
	return d, err
}

func (s *Service) clean(address string, groups []string) (string, string, error) {
	address = strings.TrimSpace(address)
	u, err := url.Parse(address)
	switch {
	case err != nil || u.Hostname() == "" || len(address) > maxURL || u.Scheme != "https" && u.Scheme != "http":
		return "", "", fail.Invalid("Enter the whole address, like https://ci.example.com/hook.")
	case u.User != nil:
		return "", "", fail.Invalid("Leave the name and password out of the address. Check the signature instead.")
	case !s.private && (u.Scheme != "https" || u.Port() != "" && u.Port() != "443"):
		return "", "", fail.Invalid("The address must start with https:// and use the usual port.")
	}
	u.Fragment, u.RawFragment = "", ""
	var want []string
	for _, g := range Groups {
		if slices.Contains(groups, g) {
			want = append(want, g)
		}
	}
	if len(want) == 0 {
		return "", "", fail.Invalid("Choose at least one thing to send.")
	}
	return u.String(), strings.Join(want, " "), nil
}

func newSecret() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails: crypto/rand aborts the program instead
	return secretMark + base64.StdEncoding.EncodeToString(b)
}

const errOff = fail.Invalid("Webhooks are turned off on this Cast.")

// Add returns the new webhook's ID and its secret, which is not shown again.
func (s *Service) Add(ctx context.Context, r *repo.Repo, address string, groups []string) (wid, secret string, err error) {
	if r.Access < repo.Own {
		return "", "", fail.ErrForbidden
	}
	if !s.settings.Get().Webhooks {
		return "", "", errOff
	}
	address, want, err := s.clean(address, groups)
	if err != nil {
		return "", "", err
	}
	wid, secret = id.New(), newSecret()
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		have, err := q.Webhooks(ctx, r.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxHooks {
			return fail.Invalidf("A repo can have up to %d webhooks.", maxHooks)
		}
		return q.AddWebhook(ctx, dbq.AddWebhookParams{ID: wid, RepoID: r.ID, Url: address, Secret: secret, Events: want, CreatedAt: time.Now().Unix()})
	})
	return wid, secret, err
}

// change runs something on one webhook of a repo.
func (s *Service) change(ctx context.Context, r *repo.Repo, fn func(q *dbq.Queries) (int64, error)) error {
	if r.Access < repo.Own {
		return fail.ErrForbidden
	}
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := fn(q)
		if err == nil && n == 0 {
			return fail.ErrNotFound
		}
		return err
	})
	if err == nil {
		s.Wake()
	}
	return err
}

func (s *Service) Edit(ctx context.Context, r *repo.Repo, wid, address string, groups []string) error {
	address, want, err := s.clean(address, groups)
	if err != nil {
		return err
	}
	return s.change(ctx, r, func(q *dbq.Queries) (int64, error) {
		return q.EditWebhook(ctx, dbq.EditWebhookParams{Url: address, Events: want, RepoID: r.ID, ID: wid})
	})
}

func (s *Service) NewSecret(ctx context.Context, r *repo.Repo, wid string) (string, error) {
	secret := newSecret()
	return secret, s.change(ctx, r, func(q *dbq.Queries) (int64, error) {
		return q.SetWebhookSecret(ctx, dbq.SetWebhookSecretParams{Secret: secret, RepoID: r.ID, ID: wid})
	})
}

func (s *Service) SetPaused(ctx context.Context, r *repo.Repo, wid string, on bool) error {
	var at *int64
	if on {
		now := time.Now().Unix()
		at = &now
	}
	return s.change(ctx, r, func(q *dbq.Queries) (int64, error) {
		return q.PauseWebhook(ctx, dbq.PauseWebhookParams{At: at, RepoID: r.ID, ID: wid})
	})
}

func (s *Service) Remove(ctx context.Context, r *repo.Repo, wid string) error {
	return s.change(ctx, r, func(q *dbq.Queries) (int64, error) {
		return q.RemoveWebhook(ctx, dbq.RemoveWebhookParams{RepoID: r.ID, ID: wid})
	})
}

func (s *Service) running(ctx context.Context, r *repo.Repo, wid string) error {
	h, _, err := s.Get(ctx, r, wid)
	switch {
	case err != nil:
		return err
	case !s.settings.Get().Webhooks:
		return errOff
	case h.PausedAt != nil:
		return fail.Invalid("This webhook is paused. Turn it on first.")
	}
	return nil
}

// Resend sends a delivery again, with the same ID and text.
func (s *Service) Resend(ctx context.Context, r *repo.Repo, wid, did string) error {
	if err := s.running(ctx, r, wid); err != nil {
		return err
	}
	now := time.Now().Unix()
	return s.change(ctx, r, func(q *dbq.Queries) (int64, error) {
		if err := q.ReleaseWebhook(ctx, wid); err != nil {
			return 0, err
		}
		return q.ResendDelivery(ctx, dbq.ResendDeliveryParams{NextAt: &now, WebhookID: wid, ID: did})
	})
}

// Test sends something that only says hello.
func (s *Service) Test(ctx context.Context, a repo.Actor, r *repo.Repo, wid string) error {
	if err := s.running(ctx, r, wid); err != nil {
		return err
	}
	now := time.Now().Unix()
	body, err := json.Marshal(Message{Type: "test", Timestamp: wire.Time(now), Data: Data{Repo: s.site.Repo(r.Repo, r.Owner), Actor: a.Username}})
	if err != nil {
		return err
	}
	return s.change(ctx, r, func(q *dbq.Queries) (int64, error) {
		if err := q.ReleaseWebhook(ctx, wid); err != nil {
			return 0, err
		}
		return 1, q.QueueDelivery(ctx, dbq.QueueDeliveryParams{ID: id.New(), WebhookID: wid, Type: "test", Body: string(body), CreatedAt: now, NextAt: &now, Most: maxPending})
	})
}

func (s *Service) Prune(ctx context.Context) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.PruneDeliveries(ctx, dbq.PruneDeliveriesParams{Before: time.Now().Add(-keepFor).Unix(), Keep: maxDone})
	})
}

// Wake makes the sender look for work now.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
