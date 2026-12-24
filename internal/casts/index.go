package casts

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/wire"
)

const (
	indexEvery = 6 * time.Hour
	indexPages = 6 // of a directory, the newest first
	maxIndexed = 3000
	maxFound   = 50
)

func sortSaid(list []Said) {
	slices.SortStableFunc(list, func(a, b Said) int { return int(a.At - b.At) })
}

// Run keeps the lists and news of other Casts up to date, and tells them who
// vouches for their people. One that is slow holds up only its own kind of work.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, x := range []struct {
		what string
		wake chan struct{}
		do   func(context.Context) error
	}{{"index", s.wake, s.indexDue}, {"notes", s.wakeNotes, s.sendDue}, {"news", s.wakeNews, s.newsDue}, {"prune", nil, s.prune}} {
		wg.Go(func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for {
				if s.settings.Get().Federated() {
					if err := x.do(ctx); err != nil && ctx.Err() == nil {
						s.log.Error("other Casts", "doing", x.what, "err", err)
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				case <-x.wake:
				}
			}
		})
	}
	wg.Wait()
}

func (s *Service) indexDue(ctx context.Context) error {
	for s.settings.Get().Federated() {
		due, err := s.db.Read().DueCasts(ctx, dbq.DueCastsParams{ListedOnly: s.listedOnly(), Now: time.Now().Unix()})
		if err != nil || len(due) == 0 {
			return err
		}
		for _, c := range due { // one by one, since nobody waits for it
			if err := s.index(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// index loads the directory of a Cast. The error is one of this Cast only.
func (s *Service) index(ctx context.Context, c dbq.Cast) error {
	var all wire.Directory
	for page := 1; page <= indexPages; page++ {
		d, err := get[wire.Directory](ctx, s, c.Host, fmt.Sprint("/directory?page=", page))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			wait := min(10*time.Minute<<min(c.Failures, 10), 24*time.Hour)
			return s.db.Tx(ctx, func(q *dbq.Queries) error {
				return q.CastFailed(ctx, dbq.CastFailedParams{NextAt: time.Now().Add(wait).Unix(), Host: c.Host})
			})
		}
		all.Repos, all.People = append(all.Repos, d.Repos...), append(all.People, d.People...)
		if !d.More || len(all.Repos) >= maxIndexed {
			break
		}
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if now, err := q.CastByHost(ctx, c.Host); errors.Is(err, sql.ErrNoRows) || err == nil && now.State == "blocked" {
			return nil // forgotten or blocked meanwhile
		} else if err != nil {
			return err
		}
		if err := q.ClearCastRepos(ctx, c.Host); err != nil {
			return err
		}
		if err := q.ClearCastPeople(ctx, c.Host); err != nil {
			return err
		}
		for _, r := range first(all.Repos, maxIndexed) {
			row, ok := rowOf(r)
			if !ok || account.CheckUsername(r.Owner) != nil {
				continue
			}
			if err := q.AddCastRepo(ctx, dbq.AddCastRepoParams{Host: c.Host, Owner: r.Owner, Name: row.Name, Description: row.Description, CreatedAt: row.CreatedAt, PushedAt: row.PushedAt}); err != nil {
				return err
			}
		}
		for _, p := range first(all.People, maxIndexed) {
			if account.CheckUsername(p.Username) != nil {
				continue
			}
			if err := q.AddCastPerson(ctx, dbq.AddCastPersonParams{Host: c.Host, Username: p.Username, Kind: kindOf(p.Kind), Bio: clean.Line(p.Bio, 200)}); err != nil {
				return err
			}
		}
		now := time.Now()
		return q.CastIndexed(ctx, dbq.CastIndexedParams{Now: ptr(now.Unix()), NextAt: now.Add(indexEvery).Unix(), Host: c.Host})
	})
}

// Search finds repos and people on the Casts that are known here.
func (s *Service) Search(ctx context.Context, viewer, words string) (repos []dbq.SearchCastReposRow, people []dbq.SearchCastPeopleRow, err error) {
	if !s.settings.Get().Federated() {
		return nil, nil, nil
	}
	words = strings.ToLower(words)
	repos, err = s.db.Read().SearchCastRepos(ctx, dbq.SearchCastReposParams{Words: words, Viewer: viewer, ListedOnly: s.listedOnly(), Most: maxFound})
	if err != nil {
		return nil, nil, err
	}
	people, err = s.db.Read().SearchCastPeople(ctx, dbq.SearchCastPeopleParams{Words: words, ListedOnly: s.listedOnly(), Most: maxFound})
	return repos, people, err
}

// List is every Cast that is known here, for admins.
func (s *Service) List(ctx context.Context) ([]dbq.CastsRow, error) { return s.db.Read().Casts(ctx) }

// Set lists or blocks a Cast. Blocking one covers all names below it, too.
func (s *Service) Set(ctx context.Context, acc *account.Service, sess *account.Session, name, state string) error {
	host, err := s.Host(name)
	if err != nil {
		return err
	}
	if host == s.self.Host {
		return fail.Invalid("That is this Cast.")
	}
	row := dbq.SetCastParams{Host: host, State: state, AddedAt: time.Now().Unix()}
	action := "cast.block"
	switch state {
	case "listed":
		about, err := s.about(ctx, host)
		if err != nil {
			return err
		}
		row.Name, action = about.Name, "cast.list"
	case "blocked":
	default:
		return fail.ErrNotFound
	}
	err = acc.AdminTx(ctx, sess, action, host, nil, func(q *dbq.Queries) error {
		if err := q.SetCast(ctx, row); err != nil || state != "blocked" {
			return err
		}
		if err := q.ClearCastRepos(ctx, host); err != nil {
			return err
		}
		if err := q.ClearCastPeople(ctx, host); err != nil {
			return err
		}
		return q.ForgetBelow(ctx, host)
	})
	poke(s.wake)
	return err
}

// Forget takes a Cast off the list, or ends its block.
func (s *Service) Forget(ctx context.Context, acc *account.Service, sess *account.Session, host string) error {
	return acc.AdminTx(ctx, sess, "cast.forget", host, nil, func(q *dbq.Queries) error {
		if n, err := q.ForgetCast(ctx, host); err != nil || n == 0 {
			return cmp.Or(err, fail.ErrNotFound)
		}
		return nil
	})
}

func ptr[T any](v T) *T { return &v }
