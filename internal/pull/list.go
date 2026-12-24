package pull

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/repo"
)

const ListSize = 50

// Where the review of an open pull request stands.
const (
	ReviewWaiting  = "waiting"
	ReviewApproved = "approved" // by as many as its branch asks for
	ReviewChanges  = "changes"  // someone asked for some
)

// ReviewState cleans what another Cast says.
func ReviewState(s string) string {
	if s == ReviewWaiting || s == ReviewApproved || s == ReviewChanges {
		return s
	}
	return ""
}

type Listed struct {
	dbq.ListPullsRow
	AuthorName string
	Avatar     string
	Checks     string // state of all, or empty without any
	Review     string // one of the above, or empty if closed or not known
	Asked      bool   // it waits for a review of the viewer
	StackPlace int    // from 1, the bottom, or 0
	StackSize  int
}

// Which open pull requests to list.
const (
	ShowAll      = ""
	ShowAsked    = "review"
	ShowMine     = "mine"
	ShowApproved = "approved"
)

type Filter struct {
	Viewer string // user ID, or empty
	Open   bool
	Before int64 // number, or 0 for the newest
	Show   string
	Words  string // in the title
}

// List returns open or closed pull requests, newest first.
func (s *Service) List(ctx context.Context, r *repo.Repo, f Filter) ([]Listed, error) {
	q := dbq.ListPullsParams{RepoID: r.ID, Before: f.Before, Words: strings.TrimSpace(f.Words), N: ListSize}
	if f.Before <= 0 {
		q.Before = 1 << 60
	}
	var reviews map[int64]string
	var asked []int64
	var err error
	if f.Open {
		q.Open = 1
		if reviews, err = s.reviews(ctx, r.ID); err != nil {
			return nil, err
		}
		if f.Viewer != "" {
			if asked, err = s.db.Read().PullsAskedOf(ctx, dbq.PullsAskedOfParams{RepoID: r.ID, UserID: f.Viewer}); err != nil {
				return nil, err
			}
		}
	}
	only := func(numbers []int64) {
		data, _ := json.Marshal(append([]int64{}, numbers...))
		q.Only = string(data)
	}
	switch f.Show {
	case ShowMine:
		if q.Author = f.Viewer; f.Viewer == "" {
			return nil, nil
		}
	case ShowAsked:
		only(asked)
	case ShowApproved:
		var ok []int64
		for n, state := range reviews {
			if state == ReviewApproved {
				ok = append(ok, n)
			}
		}
		only(ok)
	}
	rows, err := s.db.Read().ListPulls(ctx, q)
	if err != nil {
		return nil, err
	}
	ids, heads := map[string]bool{}, make([]string, len(rows))
	for i, row := range rows {
		ids[row.AuthorID], heads[i] = true, row.Head
	}
	names, err := s.people(ctx, ids)
	if err != nil {
		return nil, err
	}
	states, err := s.CheckStates(ctx, r.ID, heads...)
	if err != nil {
		return nil, err
	}
	stacks := map[string]*Stack{}
	var out []Listed
	for _, row := range rows {
		by := names[row.AuthorID]
		l := Listed{ListPullsRow: row, AuthorName: by.Full(), Avatar: by.Avatar, Checks: states[row.Head]}
		if f.Open {
			if l.Review = reviews[row.Number]; l.Review == "" {
				l.Review = ReviewWaiting
			}
			l.Asked = slices.Contains(asked, row.Number)
		}
		if id := row.StackID; id != "" {
			if stacks[id] == nil {
				if stacks[id], err = s.stackByID(ctx, r.ID, id); err != nil {
					return nil, err
				}
			}
			entries := stacks[id].Entries
			if i := slices.IndexFunc(entries, func(e Entry) bool { return e.Pull == row.ID }); i >= 0 {
				l.StackPlace, l.StackSize = i+1, len(entries)
			}
		}
		out = append(out, l)
	}
	return out, nil
}

// Counts are the numbers of open pull requests beside the filters.
type Counts struct{ Open, Asked, Mine int64 }

func (s *Service) Counts(ctx context.Context, r *repo.Repo, viewer string) (Counts, error) {
	row, err := s.db.Read().CountPulls(ctx, dbq.CountPullsParams{Viewer: viewer, RepoID: r.ID})
	if err != nil || viewer == "" {
		return Counts{Open: row.Open}, err
	}
	asked, err := s.db.Read().PullsAskedOf(ctx, dbq.PullsAskedOfParams{RepoID: r.ID, UserID: viewer})
	return Counts{Open: row.Open, Asked: int64(len(asked)), Mine: row.Mine}, err
}

// reviews tells where each open pull request that has a verdict stands, by the
// same rules as merging.
func (s *Service) reviews(ctx context.Context, repoID string) (map[int64]string, error) {
	rows, err := s.db.Read().OpenVerdicts(ctx, repoID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	rules, err := s.repos.Rules(ctx, repoID)
	if err != nil {
		return nil, err
	}
	out := map[int64]string{}
	for _, row := range rows {
		if row.Verdict == RequestChanges {
			out[row.Number] = ReviewChanges
		}
	}
	for _, row := range rows {
		if row.Verdict != Approve || out[row.Number] != "" {
			continue
		}
		if row.N < int64(repo.Approvals(rules, row.Target)) {
			// The rule can ask for less when few people can write.
			p, err := s.byID(ctx, repoID, row.ID)
			if err != nil {
				return nil, err
			}
			if a, err := s.approval(ctx, repoID, rules, p); err != nil {
				return nil, err
			} else if !a.OK() {
				continue
			}
		}
		out[row.Number] = ReviewApproved
	}
	return out, nil
}

// saveVerdicts indexes the reviews of the current code of an open pull request.
func saveVerdicts(ctx context.Context, q *dbq.Queries, repoID string, p *Pull) error {
	if err := q.ClearVerdicts(ctx, dbq.ClearVerdictsParams{RepoID: repoID, PullID: p.ID}); err != nil || p.State != Open {
		return err
	}
	verdicts := p.Verdicts()
	if len(verdicts) == 0 {
		return nil
	}
	behind, err := behind(ctx, q, p.Author, p.pusher())
	if err != nil {
		return err
	}
	for user, v := range verdicts {
		if v == Approve && (user == behind(p.Author) || user == behind(p.pusher())) || v != Approve && v != RequestChanges {
			continue
		}
		if err := q.AddVerdict(ctx, dbq.AddVerdictParams{RepoID: repoID, PullID: p.ID, UserID: user, Verdict: v}); err != nil {
			return err
		}
	}
	return nil
}

// comments counts what people wrote, without the first text.
func (p *Pull) comments() int64 {
	n := int64(0)
	for _, it := range p.Items {
		if (it.Type == "comment" || it.Type == "review" && it.Body != "") && !it.Deleted {
			n++
		}
	}
	return n
}
