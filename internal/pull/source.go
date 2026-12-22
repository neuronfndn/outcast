package pull

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

// A push request can come from a branch of another repo of the same family, so
// that people without write access can contribute. "From" is the ID of that
// repo, or empty for the repo itself. Its commits are copied before anything
// refers to them, so a push request outlives the fork it came from.

// from checks that a may offer the branches of a repo, given by its full name.
func (s *Service) from(ctx context.Context, a repo.Actor, r *repo.Repo, name string) (string, error) {
	if a.Anonymous() || a.ReadOnly {
		return "", fail.ErrForbidden
	}
	if name == "" || strings.EqualFold(name, r.Path()) {
		if r.Access < repo.Write {
			return "", fail.ErrForbidden
		}
		return "", nil
	}
	owner, short, _ := strings.Cut(name, "/")
	src, err := s.repos.Find(ctx, a, owner, short, repo.Write)
	if err != nil {
		return "", err
	}
	if !repo.Related(src, r) {
		return "", fail.Invalidf("%s is not a fork of %s.", src.Path(), r.Path())
	}
	return src.ID, nil
}

// sources lists the branches a push request can come from. A repo that is gone
// has none.
func (s *Service) sources(ctx context.Context, repoID, from string) (map[string]string, error) {
	if from == "" {
		return s.branches(ctx, repoID)
	}
	r, err := s.db.Read().RepoByID(ctx, from)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.State != "active" {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return s.branches(ctx, from)
}

// bring makes sure that the repo of b has a commit from the source repo.
func (s *Service) bring(ctx context.Context, b *batch, from, commit string) error {
	if from == "" {
		return nil
	}
	if _, err := s.commit(ctx, b.repo.ID, commit); !errors.Is(err, repo.ErrMissing) {
		return err
	}
	return s.repos.Bring(ctx, b.actor, from, b.repo, commit)
}
