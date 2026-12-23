package pull

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

// Why a pull request is on someone's home page, the most urgent first.
const (
	ReviewRequested = iota + 1
	Assigned
	Mentioned
	Opened
)

const (
	maxPeople   = 20  // assigned to one pull request, or asked to review it
	maxMentions = 100 // people named in one pull request who hear of it
)

// savePeople indexes whom an open pull request waits for or names. Whether
// they may see it is checked when they look.
func savePeople(ctx context.Context, q *dbq.Queries, repoID string, p *Pull) error {
	if err := q.ClearPullPeople(ctx, dbq.ClearPullPeopleParams{RepoID: repoID, PullID: p.ID}); err != nil || p.State != Open {
		return err
	}
	add := func(user string, reason int64) error {
		return q.AddPullPerson(ctx, dbq.AddPullPersonParams{RepoID: repoID, PullID: p.ID, UserID: user, Reason: reason})
	}
	for _, u := range p.Requested {
		if err := add(u, ReviewRequested); err != nil {
			return err
		}
	}
	for _, u := range p.Assignees {
		if err := add(u, Assigned); err != nil {
			return err
		}
	}
	by := p.mentions()
	users, err := named(ctx, q, by)
	if err != nil {
		return err
	}
	for _, u := range users {
		others := slices.ContainsFunc(by[u.Username], func(actor string) bool { return actor != u.ID })
		if u.Kind == "person" && others {
			if err := add(u.ID, Mentioned); err != nil {
				return err
			}
		}
	}
	return nil
}

// mentions returns the names in the text, each with the users who wrote it.
func (p *Pull) mentions() map[string][]string {
	by := map[string][]string{}
	add := func(names []string, actor string) {
		for _, n := range names {
			if by[n] != nil || len(by) < maxMentions {
				by[n] = append(by[n], actor)
			}
		}
	}
	add(p.Mentions, p.Author)
	for _, it := range p.Items {
		add(it.Mentions, it.Actor)
	}
	return by
}

func named(ctx context.Context, q *dbq.Queries, by map[string][]string) ([]dbq.NamedUsersRow, error) {
	if len(by) == 0 {
		return nil, nil
	}
	var names []string
	for n := range by {
		names = append(names, n)
	}
	return q.NamedUsers(ctx, names)
}

// known tells which names to link. Visitors without an account get none,
// because who has one is not for everyone to know.
func (s *Service) known(ctx context.Context, a repo.Actor, p *Pull) (map[string]bool, error) {
	if a.Anonymous() {
		return nil, nil
	}
	users, err := named(ctx, s.db.Read(), p.mentions())
	out := map[string]bool{}
	for _, u := range users {
		out[u.Username] = true
	}
	return out, err
}

// CanAsk reports whether a may assign people and ask for reviews. It shows who
// has access to the repo, so it takes more than being the author.
func CanAsk(a repo.Actor, r *repo.Repo, p *Pull) bool {
	return !a.Anonymous() && r.Access >= repo.Write && p.State == Open && !p.Unreadable
}

// Candidates are the people who can be assigned to p and who can review it.
func (s *Service) Candidates(ctx context.Context, r *repo.Repo, p *Pull) (assign, review []dbq.PeopleWithAccessRow, err error) {
	q := s.db.Read()
	if assign, err = q.PeopleWithAccess(ctx, dbq.PeopleWithAccessParams{RepoID: r.ID, Level: int64(repo.Write)}); err != nil {
		return nil, nil, err
	}
	if review, err = q.PeopleWithAccess(ctx, dbq.PeopleWithAccessParams{RepoID: r.ID, Level: int64(repo.Read)}); err != nil {
		return nil, nil, err
	}
	review = slices.DeleteFunc(review, func(u dbq.PeopleWithAccessRow) bool { return u.ID == p.Keeper })
	return assign, review, nil
}

// Assign makes the named people the ones who take care of a pull request.
func (s *Service) Assign(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, names []string) error {
	return s.ask(ctx, a, r, number, "assign", names)
}

// Request asks the named people for a review, and nobody else any more.
func (s *Service) Request(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, names []string) error {
	return s.ask(ctx, a, r, number, "request", names)
}

func (s *Service) ask(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, typ string, names []string) error {
	if len(names) > maxPeople {
		return fail.Invalidf("Choose up to %d people.", maxPeople)
	}
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, _ string) error {
		if r.Access < repo.Write {
			return fail.ErrForbidden
		}
		if p.State != Open {
			return fail.Invalidf("This push request is %s.", p.State)
		}
		from, review, err := s.Candidates(ctx, r, p)
		if err != nil {
			return err
		}
		have := p.Assignees
		if typ == "request" {
			from, have = review, p.Requested
		}
		var users []string
		for _, n := range names {
			i := slices.IndexFunc(from, func(u dbq.PeopleWithAccessRow) bool { return u.Username == n })
			if i < 0 {
				return fail.Invalid("Choose people from the list.")
			}
			if !slices.Contains(users, from[i].ID) {
				users = append(users, from[i].ID)
			}
		}
		if len(without(users, have)) == 0 && len(without(have, users)) == 0 {
			return nil
		}
		return b.pull(p, Action{Type: typ, Users: users})
	})
}

// Card is an open pull request on someone's home page.
type Card struct {
	Repo, Title string // the full name of the repo
	Private     bool
	Number      int64
	Why         int
	Standing    Standing
}

type Standing int

const (
	Unknown Standing = iota // or nothing worth saying
	Ready                   // to merge
	Conflicts
	ChangesRequested
	Stuck // the last push could not be applied
)

// Cards returns what waits for a user, the most urgent first. checks also
// looks at how each one stands, for as long as that takes little time.
func (s *Service) Cards(ctx context.Context, a repo.Actor, most int, checks bool) ([]Card, error) {
	rows, err := s.db.Read().PullsFor(ctx, dbq.PullsForParams{UserID: a.UserID, Most: int64(most)})
	if err != nil {
		return nil, err
	}
	quick, cancel := context.WithTimeout(ctx, cardsTimeout)
	defer cancel()
	var out []Card
	for _, r := range rows {
		c := Card{Repo: r.Owner + "/" + r.Repo, Title: r.Title, Private: r.Private == 1, Number: r.Number, Why: int(r.Why)}
		if checks {
			c.Standing, err = s.standing(quick, r)
			if err != nil && quick.Err() == nil {
				s.log.Warn("check of a push request for the home page", "repo", r.RepoID, "number", r.Number, "err", err)
			}
		}
		out = append(out, c)
	}
	return out, ctx.Err()
}

const cardsTimeout = 1500 * time.Millisecond

func (s *Service) standing(ctx context.Context, r dbq.PullsForRow) (Standing, error) {
	p, err := loadPull(dbq.Pull{Data: r.Data})
	if err != nil || p.Unreadable || len(p.Revisions) == 0 {
		return Unknown, err
	}
	st, err := s.stackByID(ctx, r.RepoID, r.StackID)
	if err != nil {
		return Unknown, err
	}
	object, tip := p.ID, p.Tip
	if st != nil {
		object, tip = st.ID, p.Tip+st.Tip
	}
	if problem, err := s.problem(ctx, r.RepoID, object); err != nil || problem != "" {
		return Stuck, err
	}
	v := &View{Pull: p}
	if err := s.checkApprovals(ctx, r.RepoID, st, v); err != nil {
		return Unknown, err
	}
	// Every change of a branch counts as a push, so this answer holds until the
	// next one. Times are in seconds, so wait until that second is over.
	var pushed int64
	if r.PushedAt != nil {
		pushed = *r.PushedAt
	}
	check := func() (Standing, int, error) {
		err := s.check(ctx, r.RepoID, st, v)
		switch {
		case len(v.Conflicts) > 0:
			return Conflicts, 8, nil
		case v.Mergeable:
			return Ready, 8, nil
		case ctx.Err() != nil:
			return Unknown, 8, nil // too slow; do not try on every visit
		}
		return Unknown, 8, err
	}
	var merge Standing
	if time.Now().Unix() <= pushed+1 {
		merge, _, err = check()
	} else {
		merge, err = cache.Through(s.cache, fmt.Sprint(r.RepoID, " standing ", pushed, tip), check)
	}
	if err != nil {
		return Unknown, err
	}
	for _, verdict := range p.Verdicts() {
		if verdict == RequestChanges {
			if merge == Conflicts {
				return Conflicts, nil
			}
			return ChangesRequested, nil
		}
	}
	if merge == Ready && (len(v.Missing) > 0 || len(p.Requested) > 0) {
		return Unknown, nil
	}
	return merge, nil
}
