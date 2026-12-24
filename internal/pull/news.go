package pull

import (
	"context"
	"slices"

	"github.com/neuronfndn/outcast/internal/db/dbq"
)

// News is something that people may want to hear of.
type News struct {
	Number int64    `json:"number"`
	What   string   `json:"what"`
	Item   string   `json:"item,omitempty"`  // of the timeline
	To     []string `json:"to,omitempty"`    // users it is meant for
	Names  []string `json:"names,omitempty"` // names in what was written
}

// Quiet is news for programs, which nobody needs to read.
func (n News) Quiet() bool { return n.What == "restacked" || n.What == "changed" }

// newsOf reads what actions meant for a pull request, which had this many
// items and names before.
func newsOf(p *Pull, items int, names []string, opened bool) []News {
	var out []News
	if opened {
		out = append(out, News{Number: p.Number, What: "opened", Names: p.Mentions})
	} else if more := without(p.Mentions, names); len(more) > 0 {
		out = append(out, News{Number: p.Number, What: "edited", Names: more})
	}
	for _, it := range p.Items[min(items, len(p.Items)):] {
		n := News{Number: p.Number, Item: it.ID, Names: it.Mentions}
		switch it.Type {
		case "comment":
			n.What = "commented"
		case "review":
			n.What = "commented"
			if it.Verdict == Approve {
				n.What = "approved"
			} else if it.Verdict == RequestChanges {
				n.What = "changes"
			}
		case "request", "assign":
			if n.To = it.Added; len(n.To) == 0 {
				continue
			}
			n.What = it.Type + "ed"
		case "revision":
			n.What = "pushed"
			if it.Match != "branch" && it.Match != "change-id" {
				n.What = "restacked" // the server moved it
			}
		case "merge":
			n.What = "merged"
		case "state":
			n.What = "closed"
			if it.State == Open {
				n.What = "reopened"
			}
		case "edit":
			n.What = "changed"
		default:
			continue
		}
		out = append(out, n)
	}
	return out
}

// Crowd is who takes part in a pull request.
type Crowd struct {
	Author    string
	Reviewers []string
	Others    []string // who wrote in it, reviewed it or takes care of it

	Title, State string // of the push request
}

func (s *Service) Crowd(ctx context.Context, repoID string, number int64) (c Crowd, err error) {
	row, err := s.db.Read().PullByNumber(ctx, dbq.PullByNumberParams{RepoID: repoID, Number: number})
	if err != nil {
		return c, err
	}
	p, err := loadPull(row)
	if err != nil {
		return c, err
	}
	c.Author, c.Others, c.Title, c.State = p.Author, slices.Clone(p.Assignees), p.Title, p.State
	for _, it := range p.Items {
		switch {
		case it.Landed: // on another Cast
		case it.Type == "review":
			c.Reviewers = append(c.Reviewers, it.Actor)
			c.Others = append(c.Others, it.Actor)
		case it.Type == "comment" && !it.Deleted:
			c.Others = append(c.Others, it.Actor)
		}
	}
	slices.Sort(c.Others)
	c.Others = slices.Compact(c.Others)
	return c, nil
}

// Named returns the IDs of the people with these names.
func (s *Service) Named(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := s.db.Read().NamedUsers(ctx, names[:min(len(names), maxMentions)])
	var ids []string
	for _, r := range rows {
		if r.Kind == "person" {
			ids = append(ids, r.ID)
		}
	}
	return ids, err
}
