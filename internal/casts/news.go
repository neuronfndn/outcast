package casts

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/home"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/wire"
)

// Casts ask each other for news instead of sending them, so none has to keep
// lists of who listens, and nobody learns who follows whom.

const (
	newsEvery  = 15 * time.Minute
	newsLater  = time.Hour // from a Cast that did not answer
	MaxAbout   = 50        // people and repos in one request
	maxNews    = 1000      // of one Cast
	maxFollows = 500       // of one person, on other Casts
)

func encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// each runs do for all of them, a few at a time, and returns the first error.
func each[T any](list []T, atOnce int, do func(T) error) error {
	var wg sync.WaitGroup
	places, errs := make(chan struct{}, atOnce), make(chan error, len(list))
	for _, x := range list {
		places <- struct{}{}
		wg.Go(func() {
			defer func() { <-places }()
			errs <- do(x)
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) newsDue(ctx context.Context) error {
	for {
		hosts, err := s.db.Read().HostsWithNews(ctx, dbq.HostsWithNewsParams{Now: time.Now().Unix(), Most: 50})
		if err != nil || len(hosts) == 0 {
			return err
		}
		if err := each(hosts, atOnce, func(h string) error { return s.askNews(ctx, h) }); err != nil {
			return err
		}
	}
}

func (s *Service) askNews(ctx context.Context, host string) error {
	next := newsEvery
	list, err := s.loadNews(ctx, host)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, fail.ErrBusy) {
		next = time.Minute
	} else if err != nil {
		next = newsLater
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.SetNewsAt(ctx, dbq.SetNewsAtParams{Host: host, NewsAt: time.Now().Add(next).Unix()}); err != nil || next != newsEvery {
			return err // the old ones stay for now
		}
		if err := q.ClearCastNews(ctx, host); err != nil {
			return err
		}
		for _, n := range list {
			if err := q.AddCastNews(ctx, n); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) loadNews(ctx context.Context, host string) ([]dbq.AddCastNewsParams, error) {
	if err := s.allow(ctx, host); err != nil {
		return nil, err
	}
	want, err := s.db.Read().NewsWanted(ctx, host)
	if err != nil {
		return nil, err
	}
	var out []dbq.AddCastNewsParams
	seen := map[dbq.AddCastNewsParams]bool{}
	for some := range slices.Chunk(want, MaxAbout) {
		q := url.Values{}
		for _, w := range some {
			about := w.Owner
			if w.Name != "" {
				about += "/" + w.Name
			}
			q.Add("about", about)
		}
		news, err := get[wire.News](ctx, s, host, "/news?"+q.Encode())
		if err != nil {
			return nil, err
		}
		for _, e := range first(news.Entries, maxNews) {
			n, ok := s.newsRow(host, e)
			if ok && !seen[n] && len(out) < maxNews {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out, nil
}

var newsKinds = []string{"opened", "merged", "commits", "repo", "fork", "release"}

func (s *Service) newsRow(host string, e wire.NewsEntry) (dbq.AddCastNewsParams, bool) {
	n := dbq.AddCastNewsParams{
		Host: host, Kind: e.Kind, Actor: e.Actor.Username, Avatar: s.picture(host, e.Avatar), Type: kindOf(e.Actor.Kind), Repo: e.Repo,
		Number: max(e.Number, 0), Title: clean.Line(e.Title, 256), Tag: e.Tag, N: int64(min(max(e.Count, 1), 1_000_000)), At: clean.Time(e.CreatedAt),
	}
	owner, name, _ := strings.Cut(e.Repo, "/")
	ok := slices.Contains(newsKinds, e.Kind) && account.CheckUsername(e.Actor.Username) == nil && account.CheckUsername(owner) == nil && nameRE.MatchString(name) &&
		n.At > 0 && n.At <= time.Now().Add(time.Hour).Unix() // or it would stay on top
	switch e.Kind {
	case "opened", "merged":
		ok = ok && n.Number > 0
	case "release":
		ok = ok && clean.Branch(e.Tag)
	default:
		n.Title = ""
	}
	if e.Kind != "release" {
		n.Tag = ""
	}
	return n, ok
}

// picture is where this Cast shows a profile picture from another, if it can.
func (s *Service) picture(host, address string) string {
	if hash, ok := strings.CutPrefix(address, s.base(host)+"/-/avatars/"); ok && pictureRE.MatchString(hash) {
		return host + "/" + hash
	}
	return ""
}

// News is what happened elsewhere, for the home page of someone.
func (s *Service) News(ctx context.Context, userID string) ([]home.Entry, error) {
	if !s.settings.Get().Federated() {
		return nil, nil
	}
	rows, err := s.db.Read().CastNews(ctx, dbq.CastNewsParams{Since: time.Now().Add(-home.Activity).Unix(), UserID: userID, ListedOnly: s.listedOnly()})
	var out []home.Entry
	for _, r := range rows {
		owner, name, _ := strings.Cut(r.Repo, "/")
		out = append(out, home.Entry{Kind: r.Kind, At: r.At, Actor: r.Actor + "@" + r.Host, Avatar: r.Avatar, Org: r.Type == "org", Bot: r.Type == "bot", Repo: owner + "@" + r.Host + "/" + name, Number: r.Number, Title: r.Title, Tag: r.Tag, N: int(r.N)})
	}
	return out, err
}

func askSoon(ctx context.Context, q *dbq.Queries, host string) error {
	return q.SetNewsAt(ctx, dbq.SetNewsAtParams{Host: host})
}

// SetFollow puts what someone does, or what happens in a repo if it has a
// name, on the home page of a user. Stopping works even when that Cast is gone.
func (s *Service) SetFollow(ctx context.Context, userID, owner, name string, on bool) error {
	user, host, _ := Split(owner)
	if !on {
		return s.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.RemoveCastFollow(ctx, dbq.RemoveCastFollowParams{UserID: userID, Host: host, Owner: user, Name: name})
		})
	}
	if name == "" {
		p, err := s.Profile(ctx, userID, owner)
		if err != nil {
			return err
		}
		if p.Kind == "bot" {
			return fail.Invalid("You can follow people and organizations, but not bots.")
		}
	} else {
		r, err := s.Repo(ctx, owner, name)
		if err != nil {
			return err
		}
		name = r.Name
	}
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		if n, err := q.CountCastFollows(ctx, userID); err != nil {
			return err
		} else if n >= maxFollows {
			return fail.Invalidf("You can follow up to %d people and repos on other Casts.", maxFollows)
		}
		if err := q.AddCastFollow(ctx, dbq.AddCastFollowParams{UserID: userID, Host: host, Owner: user, Name: name, CreatedAt: time.Now().Unix()}); err != nil {
			return err
		}
		return askSoon(ctx, q, host)
	})
	poke(s.wakeNews)
	return err
}

func (s *Service) Follows(ctx context.Context, userID string) ([]dbq.CastFollow, error) {
	return s.db.Read().CastFollows(ctx, userID)
}

func (s *Service) Followed(ctx context.Context, userID, owner, name string) (bool, error) {
	user, host, _ := Split(owner)
	return s.db.Read().IsCastFollowed(ctx, dbq.IsCastFollowedParams{UserID: userID, Host: host, Owner: user, Name: name})
}

// standing adds what people here think of someone there.
func (s *Service) standing(ctx context.Context, viewer, user string, p *profile.Profile) error {
	q := s.db.Read()
	list, err := q.CastVouchers(ctx, dbq.CastVouchersParams{Host: p.Cast, Username: user})
	if err != nil {
		return err
	}
	for _, v := range list {
		p.Vouchers = append(p.Vouchers, dbq.VouchersRow(v))
		if v.ID == viewer {
			p.Vouched = true
		}
	}
	p.Vouches, p.CanVouch, p.CanFollow = len(list), p.Kind != "bot", p.Kind != "bot"
	if p.Vouched {
		mine, err := q.CastVouch(ctx, dbq.CastVouchParams{UserID: viewer, Host: p.Cast, Username: user})
		if err != nil {
			return err
		}
		p.Refused = mine.Refused == 1
	}
	p.Followed, err = s.Followed(ctx, viewer, p.Username, "")
	return err
}

// Tell gathers what this Cast tells others about people and repos, given as
// names like sam and sam/kelp. What is not public looks like nothing.
func (s *Service) Tell(ctx context.Context, site wire.Site, about []string) (*wire.News, error) {
	q := s.db.Read()
	var names, repos []string
	for _, a := range first(about, MaxAbout) {
		owner, name, isRepo := strings.Cut(a, "/")
		if !isRepo {
			names = append(names, a)
			continue
		}
		id, err := q.NewsRepo(ctx, dbq.NewsRepoParams{Username: owner, Name: name})
		if err == nil {
			repos = append(repos, id)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	people, err := q.NewsPeople(ctx, names)
	if err != nil {
		return nil, err
	}
	since := time.Now().Add(-home.Activity).Unix()
	out := &wire.News{Entries: []wire.NewsEntry{}}
	add := func(e wire.NewsEntry, actor, kind, avatar string, when int64) {
		e.Actor, e.CreatedAt = wire.Owner{Username: actor, Kind: kind}, wire.Time(when)
		if avatar != "" {
			e.Avatar = string(site) + "/-/avatars/" + avatar
		}
		e.Count = max(e.Count, 1)
		out.Entries = append(out.Entries, e)
	}
	opened, err := q.NewsOpened(ctx, dbq.NewsOpenedParams{People: people, Repos: repos, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range opened {
		add(wire.NewsEntry{Kind: "opened", Repo: r.Owner + "/" + r.Repo, Number: r.Number, Title: r.Title}, r.Actor, r.Kind, r.Avatar, r.At)
	}
	merged, err := q.NewsMerged(ctx, dbq.NewsMergedParams{People: people, Repos: repos, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range merged {
		add(wire.NewsEntry{Kind: "merged", Repo: r.Owner + "/" + r.Repo, Number: r.Number, Title: r.Title}, r.Actor, r.Kind, r.Avatar, r.At)
	}
	commits, err := q.NewsCommits(ctx, dbq.NewsCommitsParams{People: people, Repos: repos, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range commits {
		add(wire.NewsEntry{Kind: "commits", Repo: r.Owner + "/" + r.Repo, Count: int(r.N)}, r.Actor, r.Kind, r.Avatar, r.At)
	}
	fresh, err := q.NewsRepos(ctx, dbq.NewsReposParams{People: people, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range fresh {
		kind := "repo"
		if r.ParentID != "" {
			kind = "fork"
		}
		add(wire.NewsEntry{Kind: kind, Repo: r.Actor + "/" + r.Repo}, r.Actor, r.Kind, r.Avatar, r.At)
	}
	releases, err := q.NewsReleases(ctx, dbq.NewsReleasesParams{People: people, Repos: repos, Since: &since})
	if err != nil {
		return nil, err
	}
	for _, r := range releases {
		add(wire.NewsEntry{Kind: "release", Repo: r.Owner + "/" + r.Repo, Tag: r.Tag, Title: r.Title}, r.Actor, r.Kind, r.Avatar, r.At)
	}
	return out, nil
}

func (s *Service) prune(ctx context.Context) error {
	now := time.Now()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.PruneCastNews(ctx, now.Add(-home.Activity).Unix()); err != nil {
			return err
		}
		if err := q.PruneGuestVouches(ctx, now.Add(-24*time.Hour).Unix()); err != nil {
			return err
		}
		if err := q.PruneCastThreads(ctx, now.Add(-oldThread).Unix()); err != nil {
			return err
		}
		return q.PrunePeers(ctx)
	})
}
