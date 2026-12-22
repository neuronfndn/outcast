// Package profile shows people to each other: what they say about themselves,
// their repos and what they have been doing.
package profile

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	months      = 6 // in the activity chart
	MaxLinks    = 4
	maxLink     = 200
	maxShown    = 4 // repos on a profile without pins
	maxPronouns = 30
	maxBio      = 200
	maxLocation = 60
)

type Service struct {
	db       *db.DB
	store    repo.Store
	decoding chan struct{} // pictures take memory, so one at a time
}

func New(d *db.DB, store repo.Store) *Service {
	return &Service{db: d, store: store, decoding: make(chan struct{}, 1)}
}

type Profile struct {
	dbq.User
	Mine   bool // the viewer looks at their own
	Repos  []dbq.Repo
	Months []Month // oldest first, ending with this one
	Hidden bool    // some work is in private repos, and its owner wants it counted
}

// Month counts what someone did in it.
type Month struct {
	Start                 time.Time
	Commits, Pulls, Repos int64
	Hidden                int64 // in repos the viewer may not see, of any kind
}

// Find returns a profile with only what the viewer may see. Someone signed out
// learns that a user exists only if that user has a public repo.
func (s *Service) Find(ctx context.Context, viewer repo.Actor, name string) (*Profile, error) {
	q := s.db.Read()
	u, err := q.UserByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) || err == nil && u.State != "active" {
		return nil, fail.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	p := &Profile{User: u, Mine: !viewer.Anonymous() && viewer.UserID == u.ID}
	if p.Repos, err = q.ProfileRepos(ctx, dbq.ProfileReposParams{OwnerID: u.ID, Viewer: viewer.UserID}); err != nil {
		return nil, err
	}
	if viewer.Anonymous() && len(p.Repos) == 0 {
		return nil, fail.ErrNotFound
	}
	p.Months = lastMonths(time.Now())
	since := p.Months[0].Start.Unix()
	commits, err := q.CommitsByMonth(ctx, dbq.CommitsByMonthParams{UserID: u.ID, Since: since, Viewer: viewer.UserID})
	if err != nil {
		return nil, err
	}
	for _, c := range commits {
		if m := p.month(c.Month); m != nil {
			m.Commits = c.N
		}
	}
	pulls, err := q.PullsByMonth(ctx, dbq.PullsByMonthParams{UserID: u.ID, Since: since, Viewer: viewer.UserID})
	if err != nil {
		return nil, err
	}
	for _, c := range pulls {
		if m := p.month(c.Month); m != nil {
			m.Pulls = c.N
		}
	}
	for _, r := range p.Repos {
		if m := p.month(monthOf(time.Unix(r.CreatedAt, 0))); m != nil {
			m.Repos++
		}
	}
	if u.ShowPrivate == 1 && !p.Mine {
		hidden, err := q.HiddenByMonth(ctx, dbq.HiddenByMonthParams{UserID: u.ID, Since: since, Viewer: viewer.UserID})
		if err != nil {
			return nil, err
		}
		for _, h := range hidden {
			if m := p.month(h.Month); m != nil {
				m.Hidden, p.Hidden = h.N, true
			}
		}
	}
	return p, nil
}

func lastMonths(now time.Time) []Month {
	now = now.UTC()
	out := make([]Month, months)
	for i := range out {
		out[i].Start = time.Date(now.Year(), now.Month()-time.Month(months-1-i), 1, 0, 0, 0, 0, time.UTC)
	}
	return out
}

// monthOf writes a month as a number, such as 202612, like the queries do.
func monthOf(t time.Time) int64 {
	t = t.UTC()
	return int64(t.Year()*100 + int(t.Month()))
}

func (p *Profile) month(n int64) *Month {
	i := slices.IndexFunc(p.Months, func(m Month) bool { return monthOf(m.Start) == n })
	if i < 0 {
		return nil
	}
	return &p.Months[i]
}

// Pinned lists pinned repos in the order they were pinned.
func (p *Profile) Pinned() []dbq.Repo {
	var out []dbq.Repo
	for _, r := range p.Repos {
		if r.PinnedAt != nil {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b dbq.Repo) int { return int(*a.PinnedAt - *b.PinnedAt) })
	return out
}

// Recent lists a few repos for a profile without pins, public ones first.
func (p *Profile) Recent() []dbq.Repo {
	list := slices.Clone(p.Repos)
	slices.SortStableFunc(list, func(a, b dbq.Repo) int { return int(a.Private - b.Private) })
	return list[:min(len(list), maxShown)]
}

type Details struct {
	Pronouns, Bio, Location string
	Links                   []string
	ShowPrivate             bool // count work in private repos for everyone
}

func (s *Service) Update(ctx context.Context, userID string, d Details) error {
	var err error
	for _, f := range []struct {
		text *string
		what string
		max  int
	}{{&d.Pronouns, "Pronouns", maxPronouns}, {&d.Bio, "A bio", maxBio}, {&d.Location, "A location", maxLocation}} {
		if *f.text, err = plain.Line(*f.text, f.what, f.max); err != nil {
			return err
		}
	}
	links, err := cleanLinks(d.Links)
	if err != nil {
		return err
	}
	var private int64
	if d.ShowPrivate {
		private = 1
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetProfile(ctx, dbq.SetProfileParams{Pronouns: d.Pronouns, Bio: d.Bio, Location: d.Location, Links: links, ShowPrivate: private, ID: userID})
	})
}
