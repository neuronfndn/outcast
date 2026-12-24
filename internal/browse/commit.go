package browse

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	maxPatch  = 2 << 20
	maxCommit = 1 << 20 // of one message
)

var oidRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Change is a commit with what it did to its first parent.
type Change struct {
	gitobj.Commit
	Parents        []string
	Files          []diff.File
	Added, Removed int
	TooLarge       bool
}

// Count adds up the lines of all files.
func (x *Change) Count() {
	x.Added, x.Removed = 0, 0
	for _, f := range x.Files {
		x.Added, x.Removed = x.Added+f.Added, x.Removed+f.Removed
	}
}

// Commit shows a commit that a branch or tag leads to. Any other is missing,
// even if the repo still has it: its author may have taken it back.
func (s *Service) Commit(ctx context.Context, r *repo.Repo, oid string) (*Change, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := s.visible(ctx, r, oid)
	if err != nil {
		return nil, err
	}
	return s.change(ctx, r.ID, c)
}

// Visible is fail.ErrNotFound for commits that Commit would not show.
func (s *Service) Visible(ctx context.Context, r *repo.Repo, oid string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := s.visible(ctx, r, oid)
	return err
}

func (s *Service) visible(ctx context.Context, r *repo.Repo, oid string) (gitobj.Commit, error) {
	if !oidRE.MatchString(oid) {
		return gitobj.Commit{}, fail.ErrNotFound
	}
	c, err := s.commit(ctx, r.ID, oid)
	if err != nil {
		return c, err
	}
	ok, err := s.published(ctx, r.ID, oid)
	if err == nil && !ok {
		err = fail.ErrNotFound
	}
	return c, busy(err)
}

// Change shows a commit that the caller knows the reader may see.
func (s *Service) Change(ctx context.Context, r *repo.Repo, c gitobj.Commit) (*Change, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.change(ctx, r.ID, c)
}

func (s *Service) commit(ctx context.Context, repoID, oid string) (gitobj.Commit, error) {
	objs, err := s.store.ReadObjects(ctx, repoID, []string{oid}, maxCommit)
	if errors.Is(err, repo.ErrMissing) {
		return gitobj.Commit{}, fail.ErrNotFound
	} else if errors.Is(err, repo.ErrTooLarge) {
		return gitobj.Commit{}, fail.Invalid("This commit is too large to show here.")
	} else if err != nil {
		return gitobj.Commit{}, busy(err)
	}
	if objs[0].Type != "commit" {
		return gitobj.Commit{}, fail.ErrNotFound
	}
	return gitobj.ParseCommit(objs[0])
}

// published can walk a long history, so the answer is kept until a ref moves.
func (s *Service) published(ctx context.Context, repoID, oid string) (bool, error) {
	sum := sha256.New()
	for _, prefix := range []string{heads, "refs/tags/"} {
		refs, err := s.store.Refs(ctx, repoID, prefix)
		if err != nil {
			return false, err
		}
		for _, ref := range refs {
			if ref.OID == oid {
				return true, nil
			}
			fmt.Fprintln(sum, ref.OID)
		}
	}
	return cache.Through(s.cache, fmt.Sprintf("%s published %s %x", repoID, oid, sum.Sum(nil)), func() (bool, int, error) {
		ok, err := s.store.Published(ctx, repoID, oid)
		return ok, 1, err
	})
}

func (s *Service) change(ctx context.Context, repoID string, c gitobj.Commit) (*Change, error) {
	return cache.Through(s.cache, repoID+" change "+c.OID, func() (*Change, int, error) {
		x := &Change{Commit: c}
		for _, h := range c.Headers {
			if h.Key == "parent" {
				x.Parents = append(x.Parents, h.Value)
			}
		}
		from := repo.EmptyTree
		if len(x.Parents) > 0 {
			from = x.Parents[0]
		}
		patch, err := s.store.Diff(ctx, repoID, from, c.OID, repo.DiffOptions{Context: 3, Max: maxPatch})
		if errors.Is(err, repo.ErrTooLarge) {
			x.TooLarge = true
			return x, len(c.Message) + 1000, nil
		} else if err != nil {
			return nil, 0, busy(err)
		}
		x.Files = diff.Parse(patch)
		for _, f := range x.Files {
			x.Added, x.Removed = x.Added+f.Added, x.Removed+f.Removed
		}
		return x, 2*len(patch) + len(c.Message) + 1000, nil
	})
}
