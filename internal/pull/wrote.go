package pull

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

var (
	mergeSubject  = regexp.MustCompile(`^Merge push request #([0-9]{1,9}) from `)
	squashSubject = regexp.MustCompile(` \(#([0-9]{1,9})\)$`)
)

// Wrote finds the account of who made a commit. Git lets anyone put any name
// and address on one, so this goes by what the Cast saw itself: who pushed
// their own work, and who merged a push request. If that says nothing, the
// result is only the name in the commit, and known is false. It never goes by
// the address, which would tell whose it is.
func (s *Service) Wrote(ctx context.Context, r *repo.Repo, c gitobj.Commit) (p Person, known bool, err error) {
	id, err := s.wrote(ctx, r, c)
	if err != nil {
		return p, false, err
	}
	if id != "" {
		who, err := s.people(ctx, map[string]bool{id: true})
		if err != nil {
			return p, false, err
		}
		if p, ok := who[id]; ok && p.From == "" {
			return p, true, nil
		}
	}
	return Person{Name: c.AuthorName()}, false, nil
}

func (s *Service) wrote(ctx context.Context, r *repo.Repo, c gitobj.Commit) (string, error) {
	q := s.db.Read()
	merge := mergeSubject.FindStringSubmatch(c.Subject())
	m := merge
	if m == nil {
		m = squashSubject.FindStringSubmatch(c.Subject())
	}
	if m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		p, err := q.PullMergedAs(ctx, dbq.PullMergedAsParams{RepoID: r.ID, Number: n, Oid: c.OID})
		if err == nil && merge != nil {
			return p.MergedBy, nil
		} else if err == nil {
			return p.AuthorID, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	id, err := q.WroteCommit(ctx, dbq.WroteCommitParams{Key: c.Key(), RepoID: r.ID, ParentID: r.ParentID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
