// Package inbox tells people what happened: reviews, replies, mentions,
// releases and alerts, on one page and by email for those who want that.
package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/mail"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
)

// What things can be about.
const (
	Pull    = "pull"
	Release = "release"
	Alert   = "alert" // an advisory about something that a repo uses
)

// Why someone hears of something, the most urgent first.
const (
	Asked = iota + 1 // for a review
	Named
	Assigned
	Joined // they wrote it, or something in it
	Watching
)

const (
	shown    = 100
	keepRead = 90 * 24 * time.Hour
	keepAny  = 365 * 24 * time.Hour
)

type Service struct {
	db    *db.DB
	pulls *pull.Service
	mail  *mail.Mailer
	base  string // address of this Cast
}

func New(d *db.DB, pulls *pull.Service, m *mail.Mailer, base string) *Service {
	return &Service{db: d, pulls: pulls, mail: m, base: base}
}

// Item is something in an inbox.
type Item = dbq.InboxRow

// List returns the newest things, only unread ones unless everything is set.
func (s *Service) List(ctx context.Context, userID string, everything bool) ([]Item, error) {
	all := int64(0)
	if everything {
		all = 1
	}
	list, err := s.db.Read().Inbox(ctx, dbq.InboxParams{UserID: userID, Everything: all, Most: shown})
	for i := range list {
		if name, host, ok := pull.GuestOf(list[i].ActorID); ok {
			list[i].Actor = name + " on " + host
		}
	}
	return list, err
}

// MailFar tells someone by mail that something happened in a push request on
// another Cast, if they want such mails. The place is host/owner/name. Nothing
// that the other Cast wrote is in it.
func (s *Service) MailFar(ctx context.Context, userID, place string, number int64) {
	if !s.mail.Enabled() {
		return
	}
	to, err := s.db.Read().InboxAddress(ctx, userID)
	if err != nil {
		return // they want none, or it is in the inbox at least
	}
	s.mail.Send(mail.Message{To: to, Subject: fmt.Sprintf("%s: news in push request #%d", place, number), Body: fmt.Sprintf("Something happened in a push request that you take part in.\n%s/-/inbox\n\nTo stop these mails, go to %s/-/settings#email", s.base, s.base)})
}

func (s *Service) Unread(ctx context.Context, userID string) (int64, error) {
	return s.db.Read().CountUnread(ctx, userID)
}

// Seen marks something as read. Most visits have nothing to mark, so it looks
// before it takes the database from others.
func (s *Service) Seen(ctx context.Context, userID, repoID, kind, item string) error {
	x, err := s.db.Read().InboxItem(ctx, dbq.InboxItemParams{UserID: userID, RepoID: repoID, Kind: kind, Item: item})
	if errors.Is(err, sql.ErrNoRows) || err == nil && x.ReadAt != nil {
		return nil
	} else if err != nil {
		return err
	}
	now := time.Now().Unix()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.ReadInbox(ctx, dbq.ReadInboxParams{ReadAt: &now, UserID: userID, RepoID: repoID, Kind: kind, Item: item})
	})
}

// SeenAll marks everything as read that was there at a time, so that nothing
// is lost which came after the page was opened.
func (s *Service) SeenAll(ctx context.Context, userID string, until int64) error {
	now := time.Now().Unix()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.ReadAllInbox(ctx, dbq.ReadAllInboxParams{Now: &now, UserID: userID, Until: until})
	})
}

func (s *Service) Prune(ctx context.Context) error {
	now := time.Now()
	read := now.Add(-keepRead).Unix()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.PruneInbox(ctx, dbq.PruneInboxParams{ReadBefore: &read, Before: now.Add(-keepAny).Unix()})
	})
}

// Watches reports whether someone hears of everything in a repo.
func (s *Service) Watches(ctx context.Context, userID string, r *repo.Repo) (bool, error) {
	w, err := s.db.Read().Watch(ctx, dbq.WatchParams{UserID: userID, RepoID: r.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return r.Access >= repo.Own, nil
	}
	return w == 1, err
}

func (s *Service) SetWatch(ctx context.Context, userID string, r *repo.Repo, on bool) error {
	w := int64(0)
	if on {
		w = 1
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetWatch(ctx, dbq.SetWatchParams{UserID: userID, RepoID: r.ID, Watched: w})
	})
}

func (s *Service) Muted(ctx context.Context, userID, repoID, kind, item string) (bool, error) {
	return s.db.Read().IsMuted(ctx, dbq.IsMutedParams{UserID: userID, RepoID: repoID, Kind: kind, Item: item})
}

// SetMuted stops everything about one thing from arriving, or lets it again.
func (s *Service) SetMuted(ctx context.Context, userID, repoID, kind, item string, on bool) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if !on {
			return q.Unmute(ctx, dbq.UnmuteParams{UserID: userID, RepoID: repoID, Kind: kind, Item: item})
		}
		return q.Mute(ctx, dbq.MuteParams{UserID: userID, RepoID: repoID, Kind: kind, Item: item})
	})
}

func (s *Service) WantsMail(ctx context.Context, userID string) (bool, error) {
	return s.db.Read().WantsInboxMail(ctx, userID)
}

func (s *Service) SetMail(ctx context.Context, userID string, on bool) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if on {
			return q.WantInboxMail(ctx, userID)
		}
		return q.NoInboxMail(ctx, userID)
	})
}

// Follower fills inboxes from what happens.
func (s *Service) Follower() events.Consumer { return follower{s} }

type follower struct{ s *Service }

func (follower) Name() string { return "inbox" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	d := &delivery{s: f.s, e: e, mails: map[string][]string{}}
	var err error
	switch e.Type {
	case pull.EventChanged:
		var c pull.Changed
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return err
		}
		for _, n := range c.News {
			if n.Quiet() {
				continue
			}
			if err = d.pull(ctx, n); err != nil {
				return err
			}
		}
	case release.EventPublished:
		var p release.Published
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return err
		}
		err = d.put(ctx, Release, p.ID, "released", nil)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	return d.send(ctx)
}

// Alert tells the people who look after a repo about something it uses.
func (s *Service) Alert(ctx context.Context, eventID int64, repoID, advisoryID string, people []string) error {
	d := &delivery{s: s, e: events.Event{ID: eventID, RepoID: repoID}, mails: map[string][]string{}, quiet: true}
	why := map[string]int64{}
	for _, p := range people {
		why[p] = Joined
	}
	if err := d.put(ctx, Alert, advisoryID, "alert", why); err != nil {
		return err
	}
	return d.send(ctx)
}

// delivery is what one event brings.
type delivery struct {
	s     *Service
	e     events.Event
	quiet bool // people who watch do not hear of it
	mails map[string][]string
}

func (d *delivery) pull(ctx context.Context, n pull.News) error {
	c, err := d.s.pulls.Crowd(ctx, d.e.RepoID, n.Number)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	why := map[string]int64{}
	add := func(reason int64, ids ...string) {
		for _, u := range ids {
			if old, ok := why[u]; !ok || reason < old {
				why[u] = reason
			}
		}
	}
	switch n.What {
	case "requested":
		add(Asked, n.To...)
	case "assigned":
		add(Assigned, n.To...)
	case "edited": // only those named there
	case "pushed": // only those who have to look again
		add(Joined, c.Reviewers...)
	default:
		add(Joined, c.Author)
		add(Joined, c.Others...)
	}
	named, err := d.s.pulls.Named(ctx, n.Names)
	if err != nil {
		return err
	}
	add(Named, named...)
	return d.put(ctx, Pull, strconv.FormatInt(n.Number, 10), n.What, why)
}

// noisy are the things that people who watch a repo do not hear of.
var noisy = []string{"requested", "assigned", "edited", "pushed"}

func (d *delivery) put(ctx context.Context, kind, item, what string, why map[string]int64) error {
	q := d.s.db.Read()
	people := map[string]int64{}
	add := func(id string, reason int64) {
		if old, ok := people[id]; id != d.e.ActorID && (!ok || reason < old) {
			people[id] = reason
		}
	}
	var ids []string
	for id := range why {
		ids = append(ids, id)
	}
	if !d.quiet && !slices.Contains(noisy, what) {
		watchers, err := q.Watchers(ctx, d.e.RepoID)
		if err != nil {
			return err
		}
		for _, w := range watchers {
			if _, ok := why[w]; !ok {
				ids = append(ids, w)
			}
		}
	}
	for part := range slices.Chunk(ids, 500) {
		rows, err := q.Reachable(ctx, dbq.ReachableParams{RepoID: d.e.RepoID, Ids: part})
		if err != nil {
			return err
		}
		for _, r := range rows {
			reason, ok := why[r.Via]
			if !ok {
				reason = Watching
			}
			add(r.ID, reason)
		}
	}
	muted, err := q.MutedBy(ctx, dbq.MutedByParams{RepoID: d.e.RepoID, Kind: kind, Item: item})
	if err != nil {
		return err
	}
	for _, m := range muted {
		delete(people, m)
	}
	if len(people) == 0 {
		return nil
	}
	var fresh []string
	err = d.s.db.Tx(ctx, func(q *dbq.Queries) error {
		fresh = nil
		for id, reason := range people {
			old, err := q.InboxItem(ctx, dbq.InboxItemParams{UserID: id, RepoID: d.e.RepoID, Kind: kind, Item: item})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && old.EventID > d.e.ID {
				continue
			}
			unread := err == nil && old.ReadAt == nil
			// One mail until they have looked, unless it is them who are asked.
			if again := err == nil && old.EventID == d.e.ID; !again && (!unread || reason < old.Why) {
				fresh = append(fresh, id)
			}
			if unread {
				reason = min(reason, old.Why)
			}
			if err := q.PutInbox(ctx, dbq.PutInboxParams{UserID: id, RepoID: d.e.RepoID, Kind: kind, Item: item, Why: reason, What: what, ActorID: d.e.ActorID, EventID: d.e.ID, At: time.Now().Unix()}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range fresh {
		d.mails[id] = append(d.mails[id], kind+" "+item)
	}
	return nil
}

// send mails what is new, one message for each person. It only says what
// happened and where. What others wrote stays on the Cast, so that nobody can
// use it to send mail to strangers.
func (d *delivery) send(ctx context.Context) error {
	if !d.s.mail.Enabled() {
		return nil
	}
	for id, keys := range d.mails {
		to, err := d.s.db.Read().InboxAddress(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return err
		}
		items, err := d.s.List(ctx, id, false)
		if err != nil {
			return err
		}
		subject, body := "", ""
		for _, it := range items {
			if it.RepoID != d.e.RepoID || !slices.Contains(keys, it.Kind+" "+it.Item) {
				continue
			}
			if subject == "" {
				subject = it.Owner + "/" + it.Repo + ": " + Sentence(it)
			}
			body += fmt.Sprintf("%s\n%s%s\n\n", Sentence(it), d.s.base, URL(it))
		}
		if subject != "" {
			d.s.mail.Send(mail.Message{To: to, Subject: subject, Body: body + "To stop these mails, go to " + d.s.base + "/-/settings#email"})
		}
	}
	return nil
}

// Sentence says what happened.
func Sentence(it Item) string {
	who := it.Actor
	if who == "" {
		who = "Someone"
	}
	title := it.Title
	if it.Kind == Pull {
		title += " (#" + it.Item + ")"
	}
	switch it.What {
	case "requested":
		return who + " asked for your review of " + title
	case "assigned":
		return who + " assigned you to " + title
	case "opened":
		return who + " opened " + title
	case "approved":
		return who + " approved " + title
	case "changes":
		return who + " asked for changes in " + title
	case "closed", "reopened", "merged":
		return who + " " + it.What + " " + title
	case "pushed":
		return who + " pushed to " + title
	case "released":
		return who + " released " + title
	case "alert":
		return "Uses something with a security problem: " + title
	}
	if it.Why == Named {
		return who + " mentioned you in " + title
	}
	return who + " commented on " + title
}

// URL is where it happened.
func URL(it Item) string {
	base := "/" + it.Owner + "/" + it.Repo
	switch it.Kind {
	case Pull:
		return base + "/pulls/" + it.Item
	case Release:
		return base + "/release/" + it.Item
	}
	return base + "/security"
}
