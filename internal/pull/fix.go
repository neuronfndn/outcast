package pull

import (
	"context"
	"errors"
	"fmt"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

// A private fix lives in a private fork, because everyone who can read a repo
// can read all its branches. These two make it feel like a branch.

const maxFixShown = 30

// Fix is what the default branch of a private fork has on top of the repo.
type Fix struct {
	Branch  string // in the fork
	Target  string // in the repo
	Head    string
	Commits []gitobj.Commit // oldest first
	More    bool
	Reviews bool // Target needs approvals, so the fix has to be a push request
}

// Fix compares a private fork, which the reader must be able to see, with its
// repo.
func (s *Service) Fix(ctx context.Context, repoID, fork string) (*Fix, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	f, onto, err := s.fixTips(ctx, repoID, fork)
	if err != nil || f.Head == "" || onto == "" {
		return f, busy(ctx, err)
	}
	rules, err := s.repos.Rules(ctx, repoID)
	if err != nil {
		return nil, busy(ctx, err)
	}
	f.Reviews = repo.Approvals(rules, f.Target) > 0
	ctx = repo.WithObjectsOf(ctx, fork)
	base, err := s.mergeBase(ctx, repoID, onto, f.Head)
	if err != nil || base == "" || base == f.Head {
		return f, busy(ctx, err)
	}
	if f.Commits, f.More, err = s.commits(ctx, repoID, base, f.Head, maxFixShown); err != nil && !errors.Is(err, errTooLarge) {
		return nil, busy(ctx, err)
	}
	return f, nil
}

func (s *Service) fixTips(ctx context.Context, repoID, fork string) (*Fix, string, error) {
	f := &Fix{}
	var onto string
	var err error
	if f.Branch, f.Head, err = s.repos.DefaultBranch(ctx, fork); err != nil {
		return nil, "", err
	}
	f.Target, onto, err = s.repos.DefaultBranch(ctx, repoID)
	return f, onto, err
}

// MergeFix brings a private fix into the default branch, where everyone who
// can read the repo sees it. head is the commit the user saw. It returns the
// newest commit of the branch.
func (s *Service) MergeFix(ctx context.Context, a repo.Actor, r *repo.Repo, fork, head string) (string, error) {
	if a.Anonymous() || a.ReadOnly || r.Access < repo.Write {
		return "", fail.ErrForbidden
	}
	if level, err := s.repos.Level(ctx, a.UserID, fork); err != nil {
		return "", err
	} else if level < repo.Read {
		return "", fail.ErrNotFound
	}
	result := ""
	err := s.write(ctx, r.ID, a.UserID, func(ctx context.Context, b *batch) error {
		f, onto, err := s.fixTips(ctx, r.ID, fork)
		if err != nil {
			return err
		}
		if f.Head == "" || onto == "" {
			return fail.Invalid("There is nothing to merge yet.")
		}
		if f.Head != head {
			return fail.Invalid("Someone pushed to the fix in the meantime. Look at it before you merge.")
		}
		if err := s.bring(ctx, b, fork, head); err != nil {
			return err
		}
		base, err := s.mergeBase(ctx, r.ID, onto, head)
		if err != nil {
			return err
		}
		switch base {
		case "":
			return errUnrelated
		case head:
			return fail.Invalidf("%s already has everything that is in the fix.", f.Target)
		}
		result = head
		if base != onto {
			m := &merger{s: s, b: b, who: s.identity(a, b), tip: onto, trees: map[string]string{}}
			tree, err := m.apply(ctx, base, head)
			if c, ok := err.(*conflict); ok {
				return fail.Invalidf("The fix conflicts with %s in %s. Merge %s into the fix and push it again.", f.Target, listFiles(c.files), f.Target)
			} else if err != nil {
				return err
			}
			m.push(gitobj.Commit{
				Headers: []gitobj.Header{{Key: "tree", Value: tree}, {Key: "parent", Value: onto}, {Key: "parent", Value: head}, {Key: "author", Value: m.who}, {Key: "committer", Value: m.who}},
				Message: fmt.Sprintf("Merge a security fix into %s\n", f.Target),
			})
			if err := b.flush(ctx); err != nil {
				return err
			}
			result = m.tip
		}
		err = s.repos.MoveRefs(ctx, a.UserID, r.ID, repo.Move{Branches: []repo.RefUpdate{{Ref: heads + f.Target, Old: onto, New: result}}})
		if errors.Is(err, repo.ErrStale) {
			return errMoved
		}
		return err
	})
	s.wake()
	return result, err
}
