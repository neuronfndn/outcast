// Package profile shows people to each other: what they say about themselves,
// their repos and what they have been doing.
package profile

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/trust"
)

const (
	months      = 6 // in the activity chart
	MaxLinks    = 4
	maxLink     = 200
	maxShown    = 4 // repos on a profile without a showcase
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
	Mine   bool // the viewer looks at their own, or owns the organization
	Org    bool
	BotOf  string // the owner, if this is a bot
	Repos  []dbq.Repo
	Shared []dbq.ListReposForRow // of others, for the owner of the profile only
	Cards  []Card                // the showcase
	Months []Month               // oldest first, ending with this one
	Badge  badge.Badge
	// How many people here vouch for them, and who, unless the viewer is signed out.
	Vouches   int
	Vouchers  []dbq.VouchersRow
	CanVouch  bool // the viewer is someone else and signed in
	CanReport bool
	Vouched   bool // the viewer vouches for them
	CanFollow bool
	Followed  bool                  // by the viewer, who alone knows
	Guests    []dbq.GuestVouchesRow // people of other Casts who vouch for them

	// Distrusters are the viewer and people they vouch for who do not trust
	// this one. Nobody sees their own.
	Distrusters []dbq.DistrustsSeenByRow
	Distrust    badge.Distrust
	Distrusted  bool // by the viewer

	// Members of an organization, unless the viewer is signed out.
	Members []dbq.MembersRow
	// Orgs are the verified organizations someone shows being in.
	Orgs []dbq.PublicOrgsOfRow
	// Affiliations are the ones that confirm them. The first may stand by the name.
	Affiliations []badge.Affiliation
	At           badge.Affiliation

	// Cast is the host of another Cast if they are there, and CastURL their page
	// on it. Then the username is written like sam@cast.example.com.
	Cast, CastURL string
	There         int  // how many vouch for them on that Cast
	Refused       bool // that Cast did not want to hear of the vouch of the viewer

	// On Tangled, whether this Cast can write to the account of the viewer, and
	// what they say about the person there besides a vouch.
	Allowed, Denounced bool

	// Connected is an account on the AT Protocol that is proved to be theirs, and
	// has a name, or nil.
	Connected *atproto.Account

	Hidden bool // some work is in private repos, and its owner wants it counted
}

// MaxCards is how many things fit in the showcase.
func (p *Profile) MaxCards() int { return maxCards(p.User) }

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
	p := &Profile{User: u, Mine: !viewer.Anonymous() && viewer.UserID == u.ID, Org: u.Kind == "org"}
	if p.Repos, err = q.ProfileRepos(ctx, dbq.ProfileReposParams{OwnerID: u.ID, Viewer: viewer.UserID}); err != nil {
		return nil, err
	}
	if u.Kind == "bot" {
		b, mine, err := account.FindBot(ctx, q, viewer.UserID, u.Username)
		if err != nil {
			return nil, err // also when the owner is suspended
		}
		p.BotOf, p.Mine = b.Owner.Username, mine && !viewer.Anonymous()
	}
	if viewer.Anonymous() && len(p.Repos) == 0 {
		return nil, fail.ErrNotFound
	}
	vouchers, err := q.Vouchers(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	p.Vouches, p.Badge = len(vouchers), badge.Of(u.Kind, u.VerifiedAt, int64(len(vouchers)))
	if !viewer.Anonymous() { // who has an account is not for everyone to know
		p.Vouchers, p.CanVouch, p.Vouched = vouchers, !p.Mine && p.BotOf == "", slices.ContainsFunc(vouchers, func(v dbq.VouchersRow) bool { return v.ID == viewer.UserID })
		seen, err := q.DistrustsSeenBy(ctx, viewer.UserID)
		if err != nil {
			return nil, err
		}
		for _, d := range seen {
			if d.UserID != u.ID {
				continue
			}
			p.Distrusters = append(p.Distrusters, d)
			p.Distrusted = p.Distrusted || d.Mine == 1
		}
		p.Distrust = trust.Names(p.Distrusters)
	}
	p.CanReport = !viewer.Anonymous() && !p.Mine
	if p.CanFollow = p.CanReport && p.BotOf == ""; p.CanFollow {
		if p.Followed, err = q.IsFollowed(ctx, dbq.IsFollowedParams{UserID: u.ID, ByID: viewer.UserID}); err != nil {
			return nil, err
		}
	}
	member := false
	if p.Org && !viewer.Anonymous() {
		all, err := q.Members(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range all {
			if m.AcceptedAt == nil {
				continue // they have not agreed to be shown here
			}
			p.Members = append(p.Members, m)
			if m.ID == viewer.UserID {
				member, p.Mine = true, repo.Access(m.Role) == repo.Own
			}
		}
	}
	p.CanVouch = p.CanVouch && !member
	if p.Cards, err = cards(ctx, q, p, viewer.UserID); err != nil {
		return nil, err
	}
	if p.Org {
		return p, nil
	}
	if p.Orgs, err = q.PublicOrgsOf(ctx, u.ID); err != nil {
		return nil, err
	}
	if p.Connected, err = atproto.Of(ctx, q, u.ID); err != nil {
		return nil, err
	} else if p.Connected != nil && p.Connected.Handle == "" {
		p.Connected = nil
	}
	at, err := q.PublicAffiliationsOf(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, a := range at {
		p.Affiliations = append(p.Affiliations, badge.Affiliation{Org: a.Username, Avatar: a.Avatar, Title: a.Title})
		if a.ByName == 1 {
			p.At = p.Affiliations[len(p.Affiliations)-1]
		}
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

// Recent lists a few repos for a profile without a showcase, public ones first.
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
	if badge.LooksLike(d.Pronouns) {
		return fail.Invalid("Pronouns stand beside your name, so they cannot have a checkmark.")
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

// SetVouch says that by knows and trusts someone, or takes it back.
func (s *Service) SetVouch(ctx context.Context, by, name string, on bool) error {
	return s.judge(ctx, by, name, on, "vouch for", func(q *dbq.Queries, id string) error {
		if !on {
			return q.Unvouch(ctx, dbq.UnvouchParams{UserID: id, ByID: by})
		}
		if err := q.Undistrust(ctx, dbq.UndistrustParams{UserID: id, ByID: by}); err != nil {
			return err
		}
		return q.Vouch(ctx, dbq.VouchParams{UserID: id, ByID: by, CreatedAt: time.Now().Unix()})
	})
}

// Themes are how pages can look, besides the default. themes.css defines them.
var Themes = []string{"flat", "mono"}

func (s *Service) SetTheme(ctx context.Context, userID, theme string) error {
	if theme != "" && !slices.Contains(Themes, theme) {
		return fail.Invalid("There is no such theme.")
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetTheme(ctx, dbq.SetThemeParams{Theme: theme, ID: userID})
	})
}

// SetFollow puts what someone does on the home page of by, or stops that.
func (s *Service) SetFollow(ctx context.Context, by, name string, on bool) error {
	return s.judge(ctx, by, name, false, "follow", func(q *dbq.Queries, id string) error {
		if !on {
			return q.Unfollow(ctx, dbq.UnfollowParams{UserID: id, ByID: by})
		}
		return q.Follow(ctx, dbq.FollowParams{UserID: id, ByID: by, CreatedAt: time.Now().Unix()})
	})
}

func (s *Service) Following(ctx context.Context, userID string) ([]dbq.FollowingRow, error) {
	return s.db.Read().Following(ctx, userID)
}

// Warning tells who does not trust someone, as far as the viewer may know.
func (s *Service) Warning(ctx context.Context, viewer repo.Actor, userID string) (badge.Distrust, error) {
	seen, err := trust.Warnings(ctx, s.db.Read(), viewer.UserID)
	return seen[userID], err
}

// SetDistrust is the opposite of SetVouch. Nobody can have both.
func (s *Service) SetDistrust(ctx context.Context, by, name string, on bool) error {
	return s.judge(ctx, by, name, on, "distrust", func(q *dbq.Queries, id string) error {
		if !on {
			return q.Undistrust(ctx, dbq.UndistrustParams{UserID: id, ByID: by})
		}
		if err := q.Unvouch(ctx, dbq.UnvouchParams{UserID: id, ByID: by}); err != nil {
			return err
		}
		return q.Distrust(ctx, dbq.DistrustParams{UserID: id, ByID: by, CreatedAt: time.Now().Unix()})
	})
}

// judge finds whom it is about and checks that by may have an opinion on them.
func (s *Service) judge(ctx context.Context, by, name string, on bool, verb string, save func(q *dbq.Queries, id string) error) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		u, err := q.UserByName(ctx, name)
		if errors.Is(err, sql.ErrNoRows) || err == nil && u.State != "active" {
			return fail.ErrNotFound
		} else if err != nil {
			return err
		}
		if u.ID == by {
			return fail.Invalid("You cannot " + verb + " yourself.")
		}
		if on && u.Kind == "bot" {
			return fail.Invalid("You can " + verb + " people and organizations, but not bots.")
		}
		if on && u.Kind == "org" {
			if m, err := q.MemberOf(ctx, dbq.MemberOfParams{OrgID: u.ID, UserID: by}); err == nil && m.AcceptedAt != nil {
				return fail.Invalid("You cannot " + verb + " an organization you are in.")
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		return save(q, u.ID)
	})
}

// Search finds people, organizations and bots by name, the best fit first.
func (s *Service) Search(ctx context.Context, words string) ([]dbq.SearchPeopleRow, error) {
	return s.db.Read().SearchPeople(ctx, dbq.SearchPeopleParams{Words: strings.ToLower(words), Most: 50})
}
