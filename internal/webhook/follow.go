package webhook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/wire"
)

// Message is what a webhook gets, in the shape that standardwebhooks.com asks
// for.
type Message struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Data      Data   `json:"data"`
}

type Data struct {
	Repo    wire.Repo     `json:"repo"`
	Actor   string        `json:"actor"` // who did it, or empty if they are gone
	Refs    []wire.Ref    `json:"refs,omitempty"`
	More    bool          `json:"more,omitempty"` // not all refs are listed, or texts are cut
	Pull    *wire.Pull    `json:"pull,omitempty"`
	Review  *wire.Review  `json:"review,omitempty"`
	Comment *wire.Comment `json:"comment,omitempty"`
	Release *wire.Release `json:"release,omitempty"`
	Check   *wire.Check   `json:"check,omitempty"`
}

// cut shortens long texts. The API has all of them.
func (d *Data) cut() {
	var texts []*string
	if d.Pull != nil {
		texts = append(texts, &d.Pull.Body)
	}
	if d.Review != nil {
		texts = append(texts, &d.Review.Body)
	}
	if d.Comment != nil {
		texts = append(texts, &d.Comment.Body)
	}
	if d.Release != nil {
		texts = append(texts, &d.Release.Notes)
	}
	for _, t := range texts {
		if len(*t) > maxText {
			*t, d.More = strings.ToValidUTF8((*t)[:maxText], ""), true
		}
	}
}

// types says what each piece of news about a push request is called.
var types = map[string]string{
	"opened": "pull.opened", "changed": "pull.edited", "pushed": "pull.pushed", "restacked": "pull.pushed",
	"merged": "pull.merged", "closed": "pull.closed", "reopened": "pull.reopened", "requested": "pull.review_requested", "assigned": "pull.assigned",
	"approved": "review.approved", "changes": "review.changes_requested", "commented": "comment.created",
}

// Follower writes down what to send. Reports of security problems never pass
// here: only the kinds of events named below do.
func (s *Service) Follower() events.Consumer { return follower{s} }

type follower struct{ s *Service }

func (follower) Name() string { return "webhooks" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	if !slices.Contains([]string{repo.EventPush, pull.EventChanged, release.EventPublished, pull.EventCheck}, e.Type) || !f.s.settings.Get().Webhooks {
		return nil
	}
	hooks, err := f.s.db.Read().Webhooks(ctx, e.RepoID)
	if err != nil {
		return err
	}
	hooks = slices.DeleteFunc(hooks, func(w dbq.Webhook) bool { return w.PausedAt != nil })
	if len(hooks) == 0 {
		return nil
	}
	list, err := f.s.messages(ctx, e)
	if errors.Is(err, fail.ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
		return nil // gone since
	} else if err != nil || len(list) == 0 {
		return err
	}
	now := time.Now().Unix()
	err = f.s.db.Tx(ctx, func(q *dbq.Queries) error {
		for part, m := range list {
			group, _, _ := strings.Cut(m.Type, ".")
			m.Data.cut()
			body, err := json.Marshal(m)
			if err != nil {
				return err
			}
			for _, w := range hooks {
				if !hook(w).Wants(group) {
					continue
				}
				if err := q.QueueDelivery(ctx, dbq.QueueDeliveryParams{
					ID: id.New(), WebhookID: w.ID, EventID: &e.ID, Part: int64(part), Type: m.Type, Body: string(body), CreatedAt: now, NextAt: &now, Most: maxPending,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		f.s.Wake()
	}
	return err
}

// messages tells an event in the words of programs.
func (s *Service) messages(ctx context.Context, e events.Event) ([]Message, error) {
	q := s.db.Read()
	r, err := q.RepoByID(ctx, e.RepoID)
	if err != nil {
		return nil, err
	}
	if r.State != "active" {
		return nil, nil
	}
	people, err := pull.People(ctx, q, []string{r.OwnerID, e.ActorID})
	if err != nil {
		return nil, err
	}
	site := s.site.Repo(r, people[r.OwnerID].Name)
	message := func(typ string) Message {
		return Message{Type: typ, Timestamp: wire.Time(time.Now().Unix()), Data: Data{Repo: site, Actor: people[e.ActorID].Full()}}
	}
	switch e.Type {
	case repo.EventPush:
		var push repo.PushEvent
		if err := json.Unmarshal(e.Payload, &push); err != nil {
			return nil, err
		}
		m := message("push")
		for _, u := range push.Updates {
			ref, ok := wire.NewRef(u)
			if !ok {
				continue
			}
			if len(m.Data.Refs) == maxRefs {
				m.Data.More = true
				break
			}
			m.Data.Refs = append(m.Data.Refs, ref)
		}
		if len(m.Data.Refs) == 0 {
			return nil, nil
		}
		return []Message{m}, nil
	case pull.EventCheck:
		c, err := s.pulls.CheckOf(ctx, r.ID, e.Payload)
		if err != nil || c == nil {
			return nil, err
		}
		m, x := message("check.changed"), wire.NewCheck(*c)
		m.Data.Check = &x
		return []Message{m}, nil
	case release.EventPublished:
		var p release.Published
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return nil, err
		}
		x, err := s.releases.ByID(ctx, &repo.Repo{Repo: r, Access: repo.Read}, p.ID)
		if err != nil {
			return nil, err
		}
		m, y := message("release.published"), s.site.Release(site.Path, x)
		m.Data.Release = &y
		return []Message{m}, nil
	}
	var c pull.Changed
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return nil, err
	}
	var out []Message
	briefs := map[int64]*pull.Brief{}
	for _, n := range c.News {
		typ := types[n.What]
		if typ == "" {
			continue
		}
		b := briefs[n.Number]
		if b == nil {
			if b, err = s.pulls.Brief(ctx, r.ID, n.Number); err != nil {
				return nil, err
			}
			briefs[n.Number] = b
		}
		name := func(id string) string { return b.People[id] }
		m, p := message(typ), s.site.Pull(site.Path, b.Pull, b.Fork, name)
		m.Data.Pull = &p
		if it := b.Item(n.Item); it != nil {
			switch it.Type {
			case "comment":
				x := s.site.Comment(site.Path, n.Number, it, name)
				m.Data.Comment = &x
			case "review":
				x := wire.NewReview(it, name)
				m.Data.Review = &x
			}
		}
		out = append(out, m)
	}
	return out, nil
}
