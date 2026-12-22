package pull

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	maxPatch    = 2 << 20
	maxMessages = 4 << 20
	contextSize = 3
)

const errTooLarge = fail.Invalid("This is too large to show here. Fetch the branch and look at it with Git.")

const heads = "refs/heads/"

// branches maps branch names to commits. Names from users are only ever looked
// up here, never given to Git.
func (s *Service) branches(ctx context.Context, repoID string) (map[string]string, error) {
	refs, err := s.store.Refs(ctx, repoID, heads)
	out := make(map[string]string, len(refs))
	for _, r := range refs {
		out[strings.TrimPrefix(r.Name, heads)] = r.OID
	}
	return out, err
}

// commits returns base..head, oldest first, and whether there are more.
func (s *Service) commits(ctx context.Context, repoID, base, head string, max int) ([]gitobj.Commit, bool, error) {
	type result struct {
		list []gitobj.Commit
		more bool
	}
	r, err := cache.Through(s.cache, fmt.Sprint(repoID, " log ", base, head, max), func() (r result, size int, err error) {
		oids, err := s.store.RevList(ctx, repoID, repo.RevQuery{From: base, To: head, Max: max + 1})
		if err != nil {
			return r, 0, err
		}
		if len(oids) > max {
			oids, r.more = oids[:max], true
		}
		slices.Reverse(oids)
		objs, err := s.store.ReadObjects(ctx, repoID, oids, maxMessages)
		if errors.Is(err, repo.ErrTooLarge) {
			return r, 0, errTooLarge
		} else if err != nil {
			return r, 0, err
		}
		for _, o := range objs {
			c, err := gitobj.ParseCommit(o)
			if err != nil {
				return r, 0, err
			}
			r.list = append(r.list, c)
			size += 2 * len(o.Data)
		}
		return r, size, nil
	})
	return r.list, r.more, err
}

func (s *Service) commit(ctx context.Context, repoID, oid string) (gitobj.Commit, error) {
	objs, err := s.store.ReadObjects(ctx, repoID, []string{oid}, maxMessages)
	if err != nil {
		return gitobj.Commit{}, err
	}
	return gitobj.ParseCommit(objs[0])
}

func (s *Service) mergeBase(ctx context.Context, repoID, a, b string) (string, error) {
	if a == b {
		return a, nil
	}
	return cache.Through(s.cache, fmt.Sprint(repoID, " base ", a, b), func() (string, int, error) {
		oid, err := s.store.MergeBase(ctx, repoID, a, b)
		return oid, len(oid), err
	})
}

func (s *Service) diff(ctx context.Context, repoID, from, to string, lines int) ([]diff.File, error) {
	if from == to {
		return nil, nil
	}
	return cache.Through(s.cache, fmt.Sprint(repoID, " diff ", from, to, lines), func() ([]diff.File, int, error) {
		p, err := s.store.Diff(ctx, repoID, from, to, repo.DiffOptions{Context: lines, Max: maxPatch})
		if errors.Is(err, repo.ErrTooLarge) {
			return nil, 0, errTooLarge
		} else if err != nil {
			return nil, 0, err
		}
		return diff.Parse(p), 2 * len(p), nil
	})
}

type merged struct {
	tree      string
	conflicts []string
}

func (s *Service) mergeTree(ctx context.Context, repoID, base, ours, theirs string) (merged, error) {
	return cache.Through(s.cache, fmt.Sprint(repoID, " merge ", base, ours, theirs), func() (merged, int, error) {
		tree, conflicts, err := s.store.MergeTree(ctx, repoID, base, ours, theirs)
		return merged{tree, conflicts}, len(strings.Join(conflicts, "")) + 100, err
	})
}

// interdiff shows what the author changed between two revisions. If the base
// moved too, the old revision is first carried over to the new base, so that
// changes from elsewhere do not show up. The files it returns as conflicts
// could not be carried over cleanly and contain conflict markers.
func (s *Service) interdiff(ctx context.Context, repoID string, a, b Revision) ([]diff.File, []string, error) {
	if a.Base == b.Base {
		f, err := s.diff(ctx, repoID, a.Head, b.Head, contextSize)
		return f, nil, err
	}
	type result struct {
		files     []diff.File
		conflicts []string
	}
	r, err := cache.Through(s.cache, fmt.Sprint(repoID, " interdiff ", a.Base, a.Head, b.Base, b.Head), func() (result, int, error) {
		m, err := s.mergeTree(ctx, repoID, a.Base, b.Base, a.Head)
		if err != nil {
			return result{}, 0, err
		}
		p, err := s.store.Diff(ctx, repoID, m.tree, b.Head, repo.DiffOptions{Context: contextSize, Max: maxPatch})
		if errors.Is(err, repo.ErrTooLarge) {
			err = errTooLarge
		}
		return result{diff.Parse(p), m.conflicts}, 2*len(p) + 100, err
	})
	return r.files, r.conflicts, err
}

// Place is where a line comment belongs in some revision.
type Place struct {
	Path       string
	Old        bool // on the old side
	Start, End int
	Outdated   bool // the lines changed since; only Path is still meaningful
}

// place follows a comment's lines to another revision.
func (s *Service) place(ctx context.Context, repoID string, loc Location, rev Revision) (Place, error) {
	at := Place{Path: loc.Path, Old: loc.Side == "old", Start: loc.Start, End: loc.End}
	to := rev.Head
	if at.Old {
		to = rev.Base
	}
	files, err := s.diff(ctx, repoID, loc.Commit, to, 0)
	if errors.Is(err, errTooLarge) {
		at.Outdated = true
		return at, nil
	} else if err != nil {
		return at, err
	}
	path, from, end, ok := diff.Follow(files, loc.Path, loc.Start, loc.End)
	if !ok {
		at.Outdated = true
		return at, nil
	}
	at.Path, at.Start, at.End = path, from, end
	return at, nil
}
