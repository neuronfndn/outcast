package pull

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

// People stack push requests in two ways: as a stack, or by opening one onto
// the branch of another. This keeps both going when what is below them merges.

// above lists the open push requests that build on the branch of p, and those
// that build on them, nearest first.
func (s *Service) above(ctx context.Context, repoID string, p *Pull) ([]StackRow, error) {
	var out []StackRow
	seen := map[string]bool{p.ID: true}
	for branches := []string{p.Source}; p.From == "" && len(branches) > 0; branches = branches[1:] {
		rows, err := s.db.Read().OpenPullsOnto(ctx, dbq.OpenPullsOntoParams{RepoID: repoID, Target: branches[0]})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if seen[r.ID] || len(out) >= MaxStack {
				continue
			}
			seen[r.ID] = true
			out = append(out, StackRow{Number: r.Number, Title: r.Title, State: r.State})
			if r.SourceRepo == "" {
				branches = append(branches, r.Source)
			}
		}
	}
	return out, nil
}

// mover moves push requests onto a branch that changed below them.
type mover struct {
	s        *Service
	b        *batch
	who      string
	rules    []dbq.ReviewRule
	branches map[string]string
	trees    map[string]string
	seen     map[string]bool
	moves    []repo.RefUpdate
}

func (s *Service) mover(ctx context.Context, b *batch, who string, branches, trees map[string]string) (*mover, error) {
	rules, err := s.repos.Rules(ctx, b.repo.ID)
	return &mover{s: s, b: b, who: who, rules: rules, branches: branches, trees: trees, seen: map[string]bool{}}, err
}

// carry moves everything that builds on a branch. old is where that branch
// was, tip where it is now, and target the branch to merge into from now on.
// What cannot be moved stays as it is, and says why.
func (m *mover) carry(ctx context.Context, branch, old, tip, target string) error {
	rows, err := m.s.db.Read().OpenPullsOnto(ctx, dbq.OpenPullsOntoParams{RepoID: m.b.repo.ID, Target: branch})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if m.seen[r.ID] || len(m.seen) >= MaxStack {
			continue
		}
		p, err := m.s.byID(ctx, m.b.repo.ID, r.ID)
		if err != nil {
			return err
		}
		if err := m.move(ctx, p, old, tip, target); err != nil {
			var inv fail.Invalid
			if !errors.As(err, &inv) {
				return err
			}
			m.b.problems[p.ID] = fmt.Sprintf("This could not be moved onto %s. %s", target, inv)
		}
	}
	return nil
}

// move puts what p has on top of old onto tip instead.
func (m *mover) move(ctx context.Context, p *Pull, old, tip, target string) error {
	m.seen[p.ID] = true
	s, b, head := m.s, m.b, p.Last().Head
	if p.Unreadable {
		return errNewer
	}
	if p.Source == target && p.From == "" {
		return fail.Invalid("It comes from that branch.")
	}
	if err := b.flush(ctx); err != nil { // Git must know the tip
		return err
	}
	base, err := s.mergeBase(ctx, b.repo.ID, old, head)
	if err != nil {
		return err
	}
	if base == "" {
		return errUnrelated
	}
	now, err := s.mergeBase(ctx, b.repo.ID, tip, head)
	if err != nil {
		return err
	}
	next := head
	if now != base { // else the target has all that is below it
		if next, err = m.rewrite(ctx, p, base, tip); err != nil {
			return err
		}
		now = tip
	}
	if next == tip {
		return fail.Invalidf("%s already has these changes, so you can close it.", target)
	}
	match := "restack"
	var acts []Action
	if target != p.Target {
		match = "target" // approvals were for the old one
		acts = append(acts, Action{Type: "edit", Title: p.Title, Body: p.Body, Target: target})
	}
	if last := p.Last(); match == "target" || last.Head != next || last.Base != now {
		acts = append(acts, Action{Type: "revision", Base: now, Head: next, Match: match})
	}
	b.problems[p.ID] = ""
	if len(acts) > 0 {
		if err := b.pull(p, acts...); err != nil {
			return err
		}
	}
	if next == head {
		return nil
	}
	m.moves = append(m.moves, repo.RefUpdate{Ref: heads + p.Source, Old: head, New: next})
	return m.carry(ctx, p.Source, head, next, p.Source)
}

// rewrite copies the commits base..head of p onto tip.
func (m *mover) rewrite(ctx context.Context, p *Pull, base, tip string) (string, error) {
	head := p.Last().Head
	switch {
	case p.From != "":
		return "", fail.Invalid("It comes from a fork, so rebase it there and push again.")
	case m.branches[p.Source] != head:
		return "", fail.Invalidf("The branch %s has moved on. Rebase it and push again.", p.Source)
	case repo.Approvals(m.rules, p.Source) > 0:
		return "", fail.Invalidf("%s only changes through push requests that were approved.", p.Source)
	}
	list, more, err := m.s.commits(ctx, m.b.repo.ID, base, head, MaxCommits)
	if err != nil {
		return "", err
	}
	if more {
		return "", fail.Invalidf("It has more than %d commits. Rebase it and push again.", MaxCommits)
	}
	g := &merger{s: m.s, b: m.b, who: m.who, tip: tip, trees: m.trees}
	for _, c := range list {
		if len(c.Parents()) != 1 {
			return "", fail.Invalid("It contains merges. Rebase it and push again.")
		}
		err := g.pick(ctx, c, false)
		if con, ok := err.(*conflict); ok {
			return "", fail.Invalidf("It conflicts in %s. Rebase it and push again.", listFiles(con.files))
		} else if err != nil {
			return "", err
		}
	}
	return g.tip, m.b.flush(ctx)
}

// merged finds the push request that took the target branch of p elsewhere, if
// nothing came to that branch since.
func (s *Service) merged(ctx context.Context, repoID string, p *Pull, branches map[string]string) (*Pull, error) {
	main, _, err := s.repos.DefaultBranch(ctx, repoID)
	if err != nil || p.Target == main {
		return nil, err
	}
	id, err := s.db.Read().LastMergedFrom(ctx, dbq.LastMergedFromParams{RepoID: repoID, Source: p.Target})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	below, err := s.byID(ctx, repoID, id)
	if err != nil || len(below.Revisions) == 0 {
		return nil, err
	}
	if tip := branches[p.Target]; tip != "" && tip != below.Last().Head || branches[below.Target] == "" || below.Target == p.Source && p.From == "" {
		return nil, nil
	}
	return below, nil
}

// Restack moves a stack onto the newest commit of its target branch, or a push
// request away from a branch that was merged. head is the commit the user saw.
func (s *Service) Restack(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, head string) error {
	if a.Anonymous() || a.ReadOnly || r.Access < repo.Write {
		return fail.ErrForbidden
	}
	return s.write(ctx, r.ID, a.UserID, func(ctx context.Context, b *batch) error {
		p, stackID, err := s.byNumber(ctx, r.ID, number)
		if err != nil {
			return err
		}
		if p.State != Open {
			return fail.Invalidf("This push request is %s.", p.State)
		}
		if p.Last().Head != head {
			return errMoved
		}
		branches, err := s.branches(ctx, r.ID)
		if err != nil {
			return err
		}
		who := s.identity(a, b)
		if stackID != "" {
			return s.restackAll(ctx, b, stackID, who, branches)
		}
		below, err := s.merged(ctx, r.ID, p, branches)
		if err != nil {
			return err
		}
		if below == nil {
			return fail.Invalidf("%s is still where this belongs.", p.Target)
		}
		m, err := s.mover(ctx, b, who, branches, map[string]string{})
		if err != nil {
			return err
		}
		if err := m.move(ctx, p, below.Last().Head, branches[below.Target], below.Target); err != nil {
			return err
		}
		return b.commit(ctx, m.moves...)
	})
}

func (s *Service) restackAll(ctx context.Context, b *batch, stackID, who string, branches map[string]string) error {
	st, err := s.stackByID(ctx, b.repo.ID, stackID)
	if err != nil {
		return err
	}
	target := branches[st.Target]
	switch {
	case st.Unreadable || len(st.Entries) == 0:
		return errNewer
	case st.From != "":
		return fail.Invalid("This stack comes from a fork, so rebase it there and push again.")
	case target == "":
		return fail.Invalidf("The target branch %s no longer exists.", st.Target)
	case branches[st.Source] != st.Head():
		return fail.Invalidf("The branch %s has moved on. Reload the page to see what was pushed.", st.Source)
	}
	var pulls []*Pull
	var commits []gitobj.Commit
	for _, e := range st.Entries {
		p, err := s.byID(ctx, b.repo.ID, e.Pull)
		if err != nil {
			return err
		}
		c, err := s.commit(ctx, b.repo.ID, e.Commit)
		if err != nil {
			return err
		}
		pulls, commits = append(pulls, p), append(commits, c)
	}
	old := st.Head()
	m := &merger{s: s, b: b, who: who, tip: target, trees: map[string]string{}}
	next := Action{Type: "arrange", Target: st.Target, Source: st.Source, Entries: append([]Entry(nil), st.Entries...)}
	moved, err := s.restack(ctx, m, pulls, commits)
	if con, ok := err.(*restackConflict); ok {
		return fail.Invalidf("#%d “%s” conflicts with %s in %s. Rebase the stack and push it again.", con.pull.Number, cut(con.pull.Title, 60), st.Target, listFiles(con.files))
	} else if err != nil {
		return err
	}
	if m.tip == old {
		return nil
	}
	if err := s.revised(b, pulls, moved, next.Entries); err != nil {
		return err
	}
	b.problems[st.ID] = ""
	if err := b.stack(st, next); err != nil {
		return err
	}
	return b.commit(ctx, repo.RefUpdate{Ref: heads + st.Source, Old: old, New: m.tip})
}

// revised notes where the commits of a stack went.
func (s *Service) revised(b *batch, pulls []*Pull, moved []gitobj.Commit, entries []Entry) error {
	for i, c := range moved {
		if pulls[i].Last().Head == c.OID {
			continue
		}
		if err := b.pull(pulls[i], Action{Type: "revision", Base: c.Parents()[0], Head: c.OID, Match: "restack"}); err != nil {
			return err
		}
		entries[i].Commit = c.OID
	}
	return nil
}
