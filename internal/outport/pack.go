// Package outport packs everything a person has on this Cast into one file, a
// pod, and lands pods from other Casts here.
package outport

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/pod"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
)

const atOnce = 2 // pods on their way out, and as many on their way in

type Service struct {
	db       *db.DB
	store    repo.Store
	repos    *repo.Manager
	pulls    *pull.Service
	profiles *profile.Service
	accounts *account.Service
	settings *settings.Store
	log      *slog.Logger
	cast     string // address of this one
	dir      string // of pods that arrived
	space    func() (free, need uint64)
	key      ed25519.PrivateKey

	out, in chan struct{} // one place for each that runs

	reach func(netip.AddrPort) bool // where other Casts may be; only tests change these
	tls   *http.Transport
}

// New returns a Service that keeps what arrives in dir. space tells how much
// of the disk is free and how much the database takes.
func New(ctx context.Context, d *db.DB, store repo.Store, repos *repo.Manager, pulls *pull.Service, profiles *profile.Service, accounts *account.Service, st *settings.Store, log *slog.Logger, cast, dir string, space func() (free, need uint64)) (*Service, error) {
	s := &Service{db: d, store: store, repos: repos, pulls: pulls, profiles: profiles, accounts: accounts, settings: st, log: log, cast: cast, dir: dir, space: space,
		out: make(chan struct{}, atOnce), in: make(chan struct{}, atOnce), reach: netsafe.Public}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_, fresh, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	var seed []byte
	err = d.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.MakePodKey(ctx, fresh.Seed()); err != nil {
			return err
		}
		seed, err = q.PodKey(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("the key for pods in the database is damaged")
	}
	s.key = ed25519.NewKeyFromSeed(seed)
	repos.OnLand(s.fill)
	return s, nil
}

// Key is the public key that this Cast signs pods with.
func (s *Service) Key() []byte { return s.key.Public().(ed25519.PublicKey) }

// Sign signs something other than a pod with the same key. It has to start with
// words that no pod starts with.
func (s *Service) Sign(b []byte) []byte { return ed25519.Sign(s.key, b) }

// Parcel is a pod that can be packed.
type Parcel struct {
	s    *Service
	pod  pod.Pod
	Mark string // changes whenever the contents do
}

func (p *Parcel) Repos() int { return len(p.pod.Repos) }

// Prepare gathers what belongs to a user: their own repos, and those of
// organizations they are an owner of.
func (s *Service) Prepare(ctx context.Context, u dbq.User) (*Parcel, error) {
	q := s.db.Read()
	p := pod.Pod{Cast: s.cast, User: pod.User{ID: u.ID, Name: u.Username, Pronouns: u.Pronouns, Bio: u.Bio, Location: u.Location}}
	for _, l := range profile.Links(u) {
		p.User.Links = append(p.User.Links, l.URL)
	}
	if u.Avatar != "" {
		a, err := q.AvatarByHash(ctx, u.Avatar)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		p.User.Picture = a.Data
	}
	cards, err := q.Showcase(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range cards {
		o := pod.Card{Kind: c.Kind, Pull: c.PullID, Title: c.Title, About: c.About, URL: c.Url}
		if c.RepoID != nil {
			o.Repo = *c.RepoID
		}
		p.User.Showcase = append(p.User.Showcase, o)
	}
	keys, err := q.ListSSHKeys(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		p.User.Keys = append(p.User.Keys, pod.Key{Name: k.Name, Line: k.PublicKey})
	}
	marks, err := s.repos.Bookmarks(ctx, u.ID, repo.MaxBookmarks)
	if err != nil {
		return nil, err
	}
	for _, b := range marks {
		p.User.Bookmarks = append(p.User.Bookmarks, s.cast+"/"+b.Owner+"/"+b.Repo.Name)
	}
	rows, err := q.PodRepos(ctx, dbq.PodReposParams{UserID: u.ID, Most: pod.MaxRepos + 1})
	if err != nil {
		return nil, err
	}
	if len(rows) > pod.MaxRepos {
		return nil, fail.Invalidf("A pod holds up to %d repos.", pod.MaxRepos)
	}
	sum := sha256.New()
	enc := json.NewEncoder(sum)
	for _, r := range rows {
		o := pod.Repo{ID: r.Repo.ID, Owner: r.Owner, Name: r.Repo.Name, Description: r.Repo.Description, Private: r.Repo.Private == 1}
		if o.Hidden, err = q.HiddenComments(ctx, o.ID); err != nil {
			return nil, err
		}
		tips, err := q.PullTips(ctx, o.ID)
		if err != nil {
			return nil, err
		}
		if err := enc.Encode([]any{r.Repo.PushedAt, tips}); err != nil {
			return nil, err
		}
		p.Repos = append(p.Repos, o)
	}
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return &Parcel{s: s, pod: p, Mark: hex.EncodeToString(sum.Sum(nil)[:16])}, nil
}

// Pack writes the pod. If it fails halfway, what was written is not a pod.
func (p *Parcel) Pack(ctx context.Context, w io.Writer) error {
	select {
	case p.s.out <- struct{}{}:
		defer func() { <-p.s.out }()
	default:
		return fail.ErrBusy
	}
	p.pod.Made = time.Now().Unix()
	z := pod.NewWriter(w)
	for i := range p.pod.Repos {
		if err := p.s.packRepo(ctx, z, &p.pod.Repos[i]); err != nil {
			return err
		}
	}
	return z.Close(&p.pod, p.s.key)
}

func (s *Service) packRepo(ctx context.Context, z *pod.Writer, r *pod.Repo) error {
	refs, err := patient(ctx, func() ([]repo.Ref, error) { return s.store.Refs(ctx, r.ID, "refs/") })
	if err != nil || len(refs) == 0 {
		return err
	}
	if err := z.Bundle(r, func(w io.Writer) error {
		started := &begun{w: w}
		_, err := patient(ctx, func() (struct{}, error) {
			err := s.store.Export(ctx, r.ID, started)
			if started.yes && errors.Is(err, fail.ErrBusy) {
				err = errors.New("stopped in the middle of a repo")
			}
			return struct{}{}, err
		})
		return err
	}); err != nil {
		return err
	}
	r.People, r.Pulls, err = s.pulls.PeopleIn(ctx, r.ID)
	return err
}

type begun struct {
	w   io.Writer
	yes bool
}

func (b *begun) Write(p []byte) (int, error) { b.yes = true; return b.w.Write(p) }

// patient tries again while the Cast is busy with other Git work, because one
// busy moment should not spoil a pod with a hundred repos.
func patient[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	for try := 0; ; try++ {
		v, err := fn()
		if !errors.Is(err, fail.ErrBusy) || try == 20 {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}
