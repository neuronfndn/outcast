// Package home gathers what the front page shows: active repos,
// announcements, news about Outcast and what other people did lately.
package home

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/plain"
)

const (
	day        = 24 * time.Hour
	activeFor  = 90 * day // since the last push or change to a push request
	maxActive  = 7
	Activity   = 14 * day // how far back the timeline goes for what people did
	announced  = 60 * day // then only a pinned one stays
	maxEntries = 30
	maxPublic  = 12
	maxText    = 10 << 10
)

type Service struct {
	db       *db.DB
	accounts *account.Service
}

func New(d *db.DB, a *account.Service) *Service { return &Service{db: d, accounts: a} }

// Active returns the repos of a user, and of organizations they are in, where
// something happened lately.
func (s *Service) Active(ctx context.Context, userID string) ([]dbq.ActiveReposRow, error) {
	list, err := s.db.Read().ActiveRepos(ctx, dbq.ActiveReposParams{UserID: userID, Most: maxActive})
	since := time.Now().Add(-activeFor).Unix()
	return slices.DeleteFunc(list, func(r dbq.ActiveReposRow) bool { return r.ActiveAt < since }), err
}

// Public is what a visitor without an account may see of this Cast.
type Public struct {
	Repos []dbq.PublicReposRow
	Orgs  []dbq.PublicOrgsRow
}

func (s *Service) Public(ctx context.Context) (p Public, err error) {
	q := s.db.Read()
	if p.Repos, err = q.PublicRepos(ctx, maxPublic); err == nil {
		p.Orgs, err = q.PublicOrgs(ctx, maxPublic)
	}
	return p, err
}

// Entry is something on the timeline.
type Entry struct {
	Kind string // announcement, news, opened, merged, commits, repo, fork, release or advisory
	At   int64

	// Of announcements and news.
	ID     string
	Title  string // also of the push request or advisory, if it is one
	Body   string // Markdown
	Pinned bool
	Edited bool

	Actor, Avatar string
	Org           bool // the actor is an organization
	Bot           bool // the actor is a bot
	Repo          string
	Private       bool
	Number        int64  // of the push request, if it is one
	Tag           string // of the release, if it is one
	N             int    // how many
}

// Timeline returns what a user may want to know, newest first after what is
// pinned. elsewhere is what happened on other Casts.
func (s *Service) Timeline(ctx context.Context, userID string, elsewhere []Entry) ([]Entry, error) {
	now := time.Now()
	all, err := s.Announcements(ctx, now.Add(-announced).Unix())
	if err != nil {
		return nil, err
	}
	for _, n := range news {
		if n.At >= now.Add(-announced).Unix() {
			all = append(all, n)
		}
	}
	did, err := s.activity(ctx, userID, now.Add(-Activity).Unix())
	if err != nil {
		return nil, err
	}
	all = append(all, group(append(did, elsewhere...))...)
	slices.SortStableFunc(all, func(a, b Entry) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.At, a.At)
	})
	return all[:min(len(all), maxEntries)], nil
}

func (s *Service) activity(ctx context.Context, user string, since int64) ([]Entry, error) {
	q := s.db.Read()
	var out []Entry
	opened, err := q.OpenedLately(ctx, dbq.OpenedLatelyParams{UserID: user, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range opened {
		out = append(out, Entry{Kind: "opened", Bot: r.Kind == "bot", At: r.At, Actor: r.Actor, Avatar: r.Avatar, Repo: r.Owner + "/" + r.Repo, Private: r.Private == 1, Number: r.Number, Title: r.Title, N: 1})
	}
	merged, err := q.MergedLately(ctx, dbq.MergedLatelyParams{UserID: user, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range merged {
		out = append(out, Entry{Kind: "merged", Bot: r.Kind == "bot", At: r.At, Actor: r.Actor, Avatar: r.Avatar, Repo: r.Owner + "/" + r.Repo, Private: r.Private == 1, Number: r.Number, Title: r.Title, N: 1})
	}
	commits, err := q.CommitsLately(ctx, dbq.CommitsLatelyParams{UserID: user, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range commits {
		out = append(out, Entry{Kind: "commits", Bot: r.Kind == "bot", At: r.At, Actor: r.Actor, Avatar: r.Avatar, Repo: r.Owner + "/" + r.Repo, Private: r.Private == 1, N: int(r.N)})
	}
	repos, err := q.ReposLately(ctx, dbq.ReposLatelyParams{UserID: user, Since: since})
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		kind := "repo"
		if r.ParentID != "" {
			kind = "fork"
		}
		out = append(out, Entry{Kind: kind, At: r.At, Actor: r.Actor, Avatar: r.Avatar, Org: r.Kind == "org", Repo: r.Owner + "/" + r.Repo, Private: r.Private == 1, N: 1})
	}
	advisories, err := q.AdvisoriesLately(ctx, dbq.AdvisoriesLatelyParams{UserID: user, Since: &since})
	if err != nil {
		return nil, err
	}
	for _, r := range advisories {
		out = append(out, Entry{Kind: "advisory", ID: r.ID, At: r.At, Actor: r.Owner, Avatar: r.Avatar, Org: r.Kind == "org", Repo: r.Owner + "/" + r.Repo, Private: r.Private == 1, Title: r.Title, N: 1})
	}
	releases, err := q.ReleasesLately(ctx, dbq.ReleasesLatelyParams{UserID: user, Since: &since})
	if err != nil {
		return nil, err
	}
	for _, r := range releases {
		out = append(out, Entry{Kind: "release", Bot: r.Kind == "bot", At: r.At, Actor: r.Actor, Avatar: r.Avatar, Repo: r.Owner + "/" + r.Repo, Private: r.Private == 1, Tag: r.Tag, Title: r.Title, N: 1})
	}
	return out, nil
}

// group joins what one person did in one repo on one day. New repos have
// nothing to join.
func group(list []Entry) []Entry {
	type key struct {
		kind, actor, repo string
		day               int64
	}
	at := map[key]int{}
	var out []Entry
	for _, e := range list {
		k := key{e.Kind, e.Actor, e.Repo, e.At / int64(day/time.Second)}
		i, ok := at[k]
		if !ok || e.Kind == "advisory" || e.Kind == "release" {
			at[k] = len(out)
			out = append(out, e)
			continue
		}
		out[i].N += e.N
		out[i].At = max(out[i].At, e.At)
	}
	return out
}

// Announcements returns those made since then and the pinned one, which is first.
func (s *Service) Announcements(ctx context.Context, since int64) ([]Entry, error) {
	rows, err := s.db.Read().Announcements(ctx, since)
	var out []Entry
	for _, r := range rows {
		n := r.Announcement
		out = append(out, Entry{Kind: "announcement", ID: n.ID, At: n.CreatedAt, Body: n.Body, Pinned: n.Pinned == 1, Edited: n.EditedAt != nil, Actor: r.Author})
	}
	return out, err
}

// Announce tells something to everyone with an account.
func (s *Service) Announce(ctx context.Context, sess *account.Session, body string, pin bool) error {
	body, err := cleanText(body)
	if err != nil {
		return err
	}
	n := dbq.AddAnnouncementParams{ID: id.New(), AuthorID: sess.User.ID, Body: body, CreatedAt: time.Now().Unix()}
	return s.accounts.AdminTx(ctx, sess, "announcement.add", n.ID, nil, func(q *dbq.Queries) error {
		if err := q.AddAnnouncement(ctx, n); err != nil || !pin {
			return err
		}
		return setPin(ctx, q, n.ID)
	})
}

func (s *Service) EditAnnouncement(ctx context.Context, sess *account.Session, which, body string) error {
	body, err := cleanText(body)
	if err != nil {
		return err
	}
	return s.accounts.AdminTx(ctx, sess, "announcement.edit", which, nil, func(q *dbq.Queries) error {
		now := time.Now().Unix()
		return found(q.EditAnnouncement(ctx, dbq.EditAnnouncementParams{Body: body, EditedAt: &now, ID: which}))
	})
}

func (s *Service) DeleteAnnouncement(ctx context.Context, sess *account.Session, which string) error {
	return s.accounts.AdminTx(ctx, sess, "announcement.delete", which, nil, func(q *dbq.Queries) error {
		return found(q.DeleteAnnouncement(ctx, which))
	})
}

// Pin keeps an announcement on top, instead of any other. With an empty ID,
// none stays there.
func (s *Service) Pin(ctx context.Context, sess *account.Session, which string) error {
	action := "announcement.pin"
	if which == "" {
		action = "announcement.unpin"
	}
	return s.accounts.AdminTx(ctx, sess, action, which, nil, func(q *dbq.Queries) error { return setPin(ctx, q, which) })
}

func setPin(ctx context.Context, q *dbq.Queries, which string) error {
	if err := q.UnpinAnnouncements(ctx); err != nil || which == "" {
		return err
	}
	return found(q.PinAnnouncement(ctx, which))
}

func found(n int64, err error) error {
	if err == nil && n == 0 {
		return fail.ErrNotFound
	}
	return err
}

func cleanText(s string) (string, error) {
	s = plain.Text(s)
	if s == "" {
		return "", fail.Invalid("Write something first.")
	}
	if len(s) > maxText {
		return "", fail.Invalidf("An announcement can be up to %d KB.", maxText>>10)
	}
	return s, nil
}
