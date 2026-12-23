package pull

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/repo"
)

// Approval is what the target branch asks for and what a pull request has.
type Approval struct {
	Number   int64
	Rule     int // what the branch asks for
	Need     int // the same, or fewer if too few people could give them
	Have     int
	Objected bool // someone who can write asked for changes
}

func (a Approval) OK() bool { return a.Need == 0 || a.Have >= a.Need && !a.Objected }

// Missing says what is still needed, to show to people.
func (a Approval) Missing() string {
	switch {
	case a.OK():
		return ""
	case a.Objected:
		return fmt.Sprintf("Someone requested changes to #%d.", a.Number)
	case a.Need-a.Have == 1:
		return fmt.Sprintf("#%d needs one more approval.", a.Number)
	}
	return fmt.Sprintf("#%d needs %d more approvals.", a.Number, a.Need-a.Have)
}

// approval counts approvals of the current code by active people who can write
// to the repo. Neither the author nor whoever pushed that code can approve it,
// and work of a bot counts as that of the person who owns it.
// A rule never asks for more approvals than there are others who could give
// them, or someone who works alone could not merge anything.
func (s *Service) approval(ctx context.Context, repoID string, rules []dbq.ReviewRule, p *Pull) (Approval, error) {
	a := Approval{Number: p.Number, Rule: repo.Approvals(rules, p.Target)}
	if a.Rule == 0 {
		return a, nil
	}
	all, err := s.db.Read().WritersOf(ctx, repoID) // up to 50, more than a rule can ask for
	if err != nil {
		return a, err
	}
	behind, err := s.behind(ctx, p.Author, p.pusher())
	if err != nil {
		return a, err
	}
	author, pusher := behind(p.Author), behind(p.pusher())
	others := 0
	for _, u := range all {
		// The only writer may merge what they pushed, whoever opened it.
		if u.ID != author && (len(all) > 1 || u.ID != pusher) {
			others++
		}
	}
	a.Need = min(a.Rule, others)
	verdicts := p.Verdicts()
	if a.Need == 0 || len(verdicts) == 0 {
		return a, nil
	}
	writers, err := s.db.Read().WritersAmong(ctx, dbq.WritersAmongParams{RepoID: repoID, Users: slices.Collect(maps.Keys(verdicts))})
	if err != nil {
		return a, err
	}
	for _, u := range writers {
		switch {
		case verdicts[u] == RequestChanges:
			a.Objected = true
		case u != author && u != pusher:
			a.Have++
		}
	}
	return a, nil
}
