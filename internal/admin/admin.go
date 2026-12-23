// Package admin holds what the staff of a Cast works with: reports, background
// jobs, backups and the logo.
package admin

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/update"
)

type Service struct {
	db       *db.DB
	accounts *account.Service
	settings *settings.Store
	log      *slog.Logger
	dir      string // for backups
	hostKey  string // file of the SSH host key
	repos    Repos
	wake     func()
	saving   atomic.Bool   // a backup is being made
	asked    chan struct{} // for one, by an admin
	failed   atomic.Bool   // the last backup
	space    func() (free, need uint64)
	source   update.Source

	upMu        sync.Mutex // guards what follows
	latest      *update.Release
	checked     time.Time
	checkFailed bool
}

// New returns a Service. backups is the folder for them, hostKey and repos go in there; space tells how much
// the disk has left and how large the database is. source is where updates come from. wake tells event workers that there is something new.
func New(d *db.DB, acc *account.Service, st *settings.Store, log *slog.Logger, backups, hostKey string, repos Repos, space func() (free, need uint64), source update.Source, wake func()) *Service {
	return &Service{db: d, accounts: acc, settings: st, log: log, dir: backups, hostKey: hostKey, repos: repos, asked: make(chan struct{}, 1), space: space, source: source, wake: wake}
}

func (s *Service) Totals(ctx context.Context) (dbq.CastTotalsRow, error) {
	return s.db.Read().CastTotals(ctx)
}

// Jobs lists what waits or was given up, the latter first.
func (s *Service) Jobs(ctx context.Context) ([]dbq.ListJobsRow, error) {
	return s.db.Read().ListJobs(ctx)
}

// RetryJob gives a job that was given up another round of attempts.
func (s *Service) RetryJob(ctx context.Context, sess *account.Session, consumer string, event int64) error {
	err := s.accounts.AdminTx(ctx, sess, "job.retry", consumer, event, func(q *dbq.Queries) error {
		return one(q.RetryJob(ctx, dbq.RetryJobParams{NextAt: time.Now().Unix(), Consumer: consumer, EventID: event}))
	})
	s.wake()
	return err
}

// DropJob forgets a job that was given up.
func (s *Service) DropJob(ctx context.Context, sess *account.Session, consumer string, event int64) error {
	return s.accounts.AdminTx(ctx, sess, "job.drop", consumer, event, func(q *dbq.Queries) error {
		return one(q.DropJob(ctx, dbq.DropJobParams{Consumer: consumer, EventID: event}))
	})
}

func one(n int64, err error) error {
	if err == nil && n == 0 {
		return fail.ErrNotFound
	}
	return err
}

func (s *Service) Logo(ctx context.Context, hash string) (profile.Picture, error) {
	l, err := s.db.Read().LogoByHash(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return profile.Picture{}, fail.ErrNotFound
	}
	return profile.Picture{Type: l.Type, Data: l.Data}, err
}

// SetLogo replaces the star. Without a picture the star comes back.
func (s *Service) SetLogo(ctx context.Context, sess *account.Session, p *profile.Picture) error {
	v := s.settings.Get()
	v.Logo = ""
	if p != nil {
		sum := sha256.Sum256(p.Data)
		v.Logo = hex.EncodeToString(sum[:16])
	}
	err := s.accounts.AdminTx(ctx, sess, "settings.logo", "", nil, func(q *dbq.Queries) error {
		err := q.DeleteLogo(ctx)
		if p != nil && err == nil {
			err = q.SaveLogo(ctx, dbq.SaveLogoParams{Hash: v.Logo, Type: p.Type, Data: p.Data})
		}
		return errors.Join(err, s.settings.Save(ctx, q, v))
	})
	if err == nil {
		s.settings.Apply(v)
	}
	return err
}
