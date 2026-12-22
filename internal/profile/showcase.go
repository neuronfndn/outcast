package profile

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/plain"
)

const (
	showcase  = 6  // cards
	bigCase   = 12 // cards of a verified organization
	maxTitle  = 80
	maxAbout  = 140
	maxChoice = 50 // push requests to choose from
)

// The kinds of cards. Outcast knows that the first two are true; the others
// are what people say, so they always show where they lead.
const (
	KindRepo = "repo"
	KindPull = "pull"
	KindCVE  = "cve"
	KindLink = "link"
)

func maxCards(u dbq.User) int {
	if u.Kind == "org" && u.VerifiedAt != nil {
		return bigCase
	}
	return showcase
}

// Card is one thing in a showcase. Repo or Pull is set for those kinds.
type Card struct {
	ID, Kind          string
	Title, About, URL string
	Repo              *dbq.Repo
	Pull              *dbq.MergedPullRow
}

// Gone is a card whose repo or push request its owner can no longer see.
func (c Card) Gone() bool {
	return c.Kind == KindRepo && c.Repo == nil || c.Kind == KindPull && c.Pull == nil
}

// cards lists what the viewer may see. The owner also gets cards that are
// gone, so that they can take them away.
func cards(ctx context.Context, q *dbq.Queries, p *Profile, viewer string) ([]Card, error) {
	rows, err := q.Showcase(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	var out []Card
	for _, r := range rows {
		c := Card{ID: r.ID, Kind: r.Kind, Title: r.Title, About: r.About, URL: r.Url}
		switch r.Kind {
		case KindRepo:
			if i := slices.IndexFunc(p.Repos, func(o dbq.Repo) bool { return o.ID == *r.RepoID }); i >= 0 {
				c.Repo = &p.Repos[i]
			}
		case KindPull:
			m, err := q.MergedPull(ctx, dbq.MergedPullParams{RepoID: *r.RepoID, ID: r.PullID, AuthorID: p.ID, Viewer: viewer})
			if err == nil {
				c.Pull = &m
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		if p.Mine || !c.Gone() {
			out = append(out, c)
		}
	}
	return out, nil
}

// Choices is what someone can still add to their showcase.
type Choices struct {
	Repos []dbq.Repo
	Pulls []dbq.MergedPullsRow
}

func (s *Service) Choices(ctx context.Context, p *Profile) (Choices, error) {
	var out Choices
	for _, r := range p.Repos {
		if !slices.ContainsFunc(p.Cards, func(c Card) bool { return c.Repo != nil && c.Repo.ID == r.ID }) {
			out.Repos = append(out.Repos, r)
		}
	}
	pulls, err := s.db.Read().MergedPulls(ctx, dbq.MergedPullsParams{AuthorID: p.ID, Viewer: p.ID, Most: maxChoice})
	for _, m := range pulls {
		if !slices.ContainsFunc(p.Cards, func(c Card) bool { return c.Pull != nil && c.Pull.RepoID == m.RepoID && c.Pull.ID == m.ID }) {
			out.Pulls = append(out.Pulls, m)
		}
	}
	return out, err
}

// NewCard is what a form sends. Repo and Pull are ids.
type NewCard struct{ Kind, Repo, Pull, Title, About, URL string }

var cveRE = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,19}$`)

func (s *Service) AddCard(ctx context.Context, userID string, n NewCard) error {
	add := dbq.AddShowcaseParams{ID: id.New(), UserID: userID, Kind: n.Kind}
	var err error
	switch n.Kind {
	case KindRepo:
		add.RepoID = &n.Repo
	case KindPull:
		add.RepoID, add.PullID = &n.Repo, n.Pull
	case KindCVE:
		add.Title = strings.ToUpper(strings.TrimSpace(n.Title))
		if !cveRE.MatchString(add.Title) {
			return fail.Invalid("A CVE looks like CVE-2026-12345.")
		}
		add.Url = "https://www.cve.org/CVERecord?id=" + add.Title
	case KindLink:
		if add.Title, err = plain.Line(n.Title, "A title", maxTitle); err != nil {
			return err
		}
		if add.Title == "" {
			return fail.Invalid("Give it a title.")
		}
		if add.Url, err = cleanLink(n.URL); err != nil {
			return err
		}
	default:
		return fail.Invalid("Choose what to add.")
	}
	if n.Kind == KindCVE || n.Kind == KindLink {
		if add.About, err = plain.Line(n.About, "A description", maxAbout); err != nil {
			return err
		}
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		switch n.Kind {
		case KindRepo:
			if r, err := q.RepoByID(ctx, n.Repo); errors.Is(err, sql.ErrNoRows) || err == nil && (r.OwnerID != userID || r.State != "active") {
				return fail.ErrNotFound
			} else if err != nil {
				return err
			}
		case KindPull:
			if _, err := q.MergedPull(ctx, dbq.MergedPullParams{RepoID: n.Repo, ID: n.Pull, AuthorID: userID, Viewer: userID}); errors.Is(err, sql.ErrNoRows) {
				return fail.ErrNotFound
			} else if err != nil {
				return err
			}
		}
		u, err := q.UserByID(ctx, userID)
		if err != nil {
			return err
		}
		rows, err := q.Showcase(ctx, userID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Kind == n.Kind && r.PullID == add.PullID && r.Url == add.Url && (r.RepoID == nil || *r.RepoID == n.Repo) {
				return fail.Invalid("That is in your showcase already.")
			}
			add.Position = max(add.Position, r.Position+1)
		}
		if most := maxCards(u); len(rows) >= most {
			return fail.Invalidf("A showcase holds up to %d things. Remove one first.", most)
		}
		return q.AddShowcase(ctx, add)
	})
}

func (s *Service) RemoveCard(ctx context.Context, userID, cardID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.RemoveShowcase(ctx, dbq.RemoveShowcaseParams{ID: cardID, UserID: userID})
		if err == nil && n == 0 {
			return fail.ErrNotFound
		}
		return err
	})
}

// MoveCard swaps a card with the one before it (by = -1) or after it (1).
func (s *Service) MoveCard(ctx context.Context, userID, cardID string, by int) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		rows, err := q.Showcase(ctx, userID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(r dbq.Showcase) bool { return r.ID == cardID })
		if i < 0 {
			return fail.ErrNotFound
		}
		if to := i + by; to >= 0 && to < len(rows) {
			rows[i], rows[to] = rows[to], rows[i]
		}
		for n, r := range rows {
			if err := q.MoveShowcase(ctx, dbq.MoveShowcaseParams{Position: int64(n), ID: r.ID, UserID: userID}); err != nil {
				return err
			}
		}
		return nil
	})
}
