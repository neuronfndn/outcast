package tangled

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/home"
)

// Tangled lists the newest things that happen there. This Cast reads all of
// them and picks what people here want to know, so it never has to say who
// that is.

const maxFeed = 10 // pages of 100 in one go, which is more than a day

type actor struct {
	DID    string `json:"did"`
	Handle string `json:"handle"`
	Avatar string `json:"avatarCid"`
}

func (a actor) name() string {
	if h := strings.ToLower(a.Handle); atproto.ValidHandle(h) {
		return h
	}
	return a.DID
}

func (a actor) picture() string {
	if atproto.ValidCID(a.Avatar) {
		return a.DID + "/" + a.Avatar
	}
	return ""
}

type feed struct {
	Feed []struct {
		At    string `json:"eventAt"`
		Event struct {
			Type  string `json:"$type"`
			Actor actor  `json:"actor"`
			Repo  struct {
				DID   string `json:"did"`
				Slug  string `json:"slug"`
				Owner actor  `json:"owner"`
			} `json:"repo"`
			Source *struct{} `json:"source"`
		} `json:"event"`
	} `json:"feed"`
	Cursor string `json:"cursor"`
}

// Refresh reads what happened since the last time.
func (s *Service) Refresh(ctx context.Context) error {
	if !s.On() {
		return nil
	}
	want := map[string]bool{}
	watched, err := s.db.Read().TangledWatched(ctx)
	if err != nil || len(watched) == 0 {
		return err
	}
	for _, did := range watched {
		want[did] = true
	}
	s.mu.Lock()
	seen := s.seen
	s.mu.Unlock()
	oldest := time.Now().Add(-home.Activity)
	if seen.Before(oldest) {
		seen = oldest
	}
	var out []dbq.AddTangledNewsParams
	newest, cursor := seen, ""
	for range maxFeed {
		q := url.Values{"limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		page, err := index[feed](ctx, s, "feed.getTimeline", q)
		if err != nil {
			s.log.Debug("read the news of Tangled", "err", err)
			return nil // next time
		}
		done := len(page.Feed) == 0
		for _, x := range first(page.Feed, 200) {
			at := time.Unix(clean.Time(x.At), 0)
			if at.After(time.Now().Add(time.Hour)) {
				continue // or it would stay on top
			}
			if at.Before(seen) {
				done = true
				continue
			}
			if at.After(newest) {
				newest = at
			}
			e := x.Event
			n := dbq.AddTangledNewsParams{RepoID: e.Repo.DID, Owner: e.Repo.Owner.name(), Name: e.Repo.Slug, At: at.Unix()}
			who := e.Repo.Owner
			switch strings.TrimPrefix(e.Type, "org.tangled.feed.getTimeline#") {
			case "repoEvent":
				if n.Kind = "repo"; e.Source != nil {
					n.Kind = "fork"
				}
			case "starEvent":
				n.Kind, who = Star, e.Actor
			default:
				continue
			}
			n.Actor, n.Handle, n.Avatar = who.DID, who.name(), who.picture()
			if want[who.DID] && s.people.ValidDID(e.Repo.DID) && s.people.ValidDID(e.Repo.Owner.DID) && nameRE.MatchString(n.Name) {
				out = append(out, n)
			}
		}
		if done || page.Cursor == "" || page.Cursor == cursor {
			break
		}
		cursor = page.Cursor
	}
	s.mu.Lock()
	if !s.seen.IsZero() || seen.Equal(oldest) {
		s.seen = newest
	}
	s.mu.Unlock()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.PruneTangledNews(ctx, oldest.Unix()); err != nil {
			return err
		}
		return addNews(ctx, q, out)
	})
}

func addNews(ctx context.Context, q *dbq.Queries, list []dbq.AddTangledNewsParams) error {
	for _, n := range list {
		if err := q.AddTangledNews(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

// recent adds the new repos of someone at once, when somebody starts to follow
// them. It is no problem if that fails.
func (s *Service) recent(ctx context.Context, who *atproto.Person) error {
	repos, err := s.reposOf(ctx, who.DID)
	if err != nil {
		return nil
	}
	var out []dbq.AddTangledNewsParams
	for _, r := range first(repos, 20) {
		if r.CreatedAt >= time.Now().Add(-home.Activity).Unix() && r.CreatedAt <= time.Now().Unix() {
			out = append(out, dbq.AddTangledNewsParams{Actor: who.DID, Kind: "repo", RepoID: r.ID, Handle: who.Name(), Owner: who.Name(), Name: r.Name, At: r.CreatedAt})
		}
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error { return addNews(ctx, q, out) })
}

// News is what happened there, for the home page of someone.
func (s *Service) News(ctx context.Context, userID string) ([]home.Entry, error) {
	if !s.On() {
		return nil, nil
	}
	list, err := s.db.Read().TangledNews(ctx, dbq.TangledNewsParams{Since: time.Now().Add(-home.Activity).Unix(), UserID: userID})
	var out []home.Entry
	for _, n := range list {
		out = append(out, home.Entry{Kind: n.Kind, At: n.At, Actor: n.Handle + At, Avatar: n.Avatar, Repo: n.Owner + At + "/" + n.Name, N: 1})
	}
	return out, err
}
