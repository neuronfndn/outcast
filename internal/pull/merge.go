package pull

import (
	"context"
	"fmt"
	"strings"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

// merger builds commits on top of a branch without a working tree.
type merger struct {
	s     *Service
	b     *batch
	who   string            // committer line
	tip   string            // where the branch will be
	trees map[string]string // commit to tree
}

// conflict says that a change does not apply. Its files are safe to show.
type conflict struct{ files []string }

func (c *conflict) Error() string { return "conflicts in " + listFiles(c.files) }

func listFiles(files []string) string {
	if len(files) > 10 {
		return strings.Join(files[:10], ", ") + fmt.Sprintf(" and %d more files", len(files)-10)
	}
	return strings.Join(files, ", ")
}

func (m *merger) tree(ctx context.Context, oid string) (string, error) {
	if t, ok := m.trees[oid]; ok {
		return t, nil
	}
	c, err := m.s.commit(ctx, m.b.repo.ID, oid)
	if err == nil {
		m.trees[oid] = c.Tree()
	}
	return c.Tree(), err
}

func (m *merger) push(c gitobj.Commit) {
	o := c.Object()
	m.b.add(o)
	m.tip = o.OID
	m.trees[o.OID] = c.Tree()
}

// apply returns the tree of base..head on top of the tip.
func (m *merger) apply(ctx context.Context, base, head string) (string, error) {
	if base == m.tip {
		return m.tree(ctx, head)
	}
	if err := m.b.flush(ctx); err != nil { // Git must know the tip
		return "", err
	}
	r, err := m.s.mergeTree(ctx, m.b.repo.ID, base, m.tip, head)
	if err != nil {
		return "", err
	}
	if len(r.conflicts) > 0 {
		return "", &conflict{r.conflicts}
	}
	return r.tree, nil
}

// pick copies a commit with one parent onto the tip. If it is there already,
// nothing changes. A commit whose change is already in the tip is skipped,
// unless keep is set or it was empty from the start.
func (m *merger) pick(ctx context.Context, c gitobj.Commit, keep bool) error {
	parent := c.Parents()[0]
	if parent == m.tip {
		m.tip = c.OID
		m.trees[c.OID] = c.Tree()
		return nil
	}
	tree, err := m.apply(ctx, parent, c.OID)
	if err != nil {
		return err
	}
	have, err := m.tree(ctx, m.tip)
	if err != nil {
		return err
	}
	if tree == have && !keep {
		was, err := m.tree(ctx, parent)
		if err != nil || was != c.Tree() {
			return err
		}
	}
	m.push(c.Rewrite(m.tip, tree, m.who))
	return nil
}

func (m *merger) join(ctx context.Context, base, head string, p *Pull) error {
	tree, err := m.apply(ctx, base, head)
	if err != nil {
		return err
	}
	m.push(gitobj.Commit{
		Headers: []gitobj.Header{{Key: "tree", Value: tree}, {Key: "parent", Value: m.tip}, {Key: "parent", Value: head}, {Key: "author", Value: m.who}, {Key: "committer", Value: m.who}},
		Message: fmt.Sprintf("Merge push request #%d from %s\n\n%s\n", p.Number, p.Source, p.Title),
	})
	return nil
}

func (m *merger) squash(ctx context.Context, base string, list []gitobj.Commit, p *Pull) error {
	if len(list) == 1 && len(list[0].Parents()) == 1 {
		return m.pick(ctx, list[0], false)
	}
	tree, err := m.apply(ctx, base, p.Last().Head)
	if err != nil {
		return err
	}
	if have, err := m.tree(ctx, m.tip); err != nil || have == tree {
		return err
	}
	msg := fmt.Sprintf("%s (#%d)\n", p.Title, p.Number)
	if p.Body != "" {
		msg += "\n" + p.Body + "\n"
	}
	m.push(gitobj.Commit{
		Headers: []gitobj.Header{{Key: "tree", Value: tree}, {Key: "parent", Value: m.tip}, {Key: "author", Value: list[0].Get("author")}, {Key: "committer", Value: m.who}},
		Message: msg,
	})
	return nil
}

func (s *Service) identity(a repo.Actor, b *batch) string {
	return gitobj.Ident(a.Username, a.Username+"@users.noreply."+s.host, b.now)
}

// Merge merges a pull request, or a stack from the bottom up to it. head is
// the commit the user saw; anything newer is refused. above also moves the push
// requests that build on the branch of this one onto its target.
func (s *Service) Merge(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, method, head string, above bool) error {
	if r.Access < repo.Write {
		return fail.ErrForbidden
	}
	if method != MergeCommit && method != Squash && method != Rebase {
		return fail.Invalid("Choose how to merge.")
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
			return fail.Invalid("There is a newer revision. Look at it before you merge.")
		}
		branches, err := s.branches(ctx, r.ID)
		if err != nil {
			return err
		}
		target := branches[p.Target]
		if target == "" {
			return fail.Invalidf("The target branch %s no longer exists.", p.Target)
		}
		st, err := s.stackByID(ctx, r.ID, stackID)
		if err != nil {
			return err
		}
		known := head
		if st != nil {
			known = st.Head()
		}
		source := ""
		if p.From == "" {
			source = branches[p.Source]
		} else {
			b.credit = &repo.Credit{UserID: p.Author, Commit: head}
		}
		if source != "" && source != known {
			return fail.Invalidf("The branch %s has moved on. Reload the page to see what was pushed.", p.Source)
		}
		if err := s.reviewed(ctx, r.ID, st, p); err != nil {
			return err
		}
		b.reviewed = heads + p.Target
		m := &merger{s: s, b: b, who: s.identity(a, b), tip: target, trees: map[string]string{}}
		if st != nil {
			return s.mergeStack(ctx, m, st, p, method, target, source)
		}
		if p.From != "" {
			above = false // others build on a branch with that name here
		}
		return s.mergeOne(ctx, m, p, method, target, branches, above)
	})
}

// reviewed fails unless p, and what a stack has below it, has the approvals
// and checks that the target branch needs.
func (s *Service) reviewed(ctx context.Context, repoID string, st *Stack, p *Pull) error {
	rules, err := s.repos.Rules(ctx, repoID)
	if err != nil || !repo.Guarded(rules, p.Target) {
		return err
	}
	below, err := s.upTo(ctx, repoID, st, p)
	if err != nil {
		return err
	}
	for _, p := range below {
		a, err := s.approval(ctx, repoID, rules, p)
		if err != nil {
			return err
		}
		if !a.OK() {
			return fail.Invalidf("%s %s takes changes only once enough people who can write have approved them.", a.Missing(), p.Target)
		}
		_, missing, err := s.checksOn(ctx, repoID, rules, p)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return fail.Invalid(missing[0])
		}
	}
	return nil
}

// upTo lists what merging p would merge, bottom first.
func (s *Service) upTo(ctx context.Context, repoID string, st *Stack, p *Pull) ([]*Pull, error) {
	if st == nil {
		return []*Pull{p}, nil
	}
	var out []*Pull
	for _, e := range st.Entries {
		if e.Pull == p.ID {
			return append(out, p), nil
		}
		x, err := s.byID(ctx, repoID, e.Pull)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return nil, errNewer
}

func (s *Service) mergeOne(ctx context.Context, m *merger, p *Pull, method, target string, branches map[string]string, above bool) error {
	head := p.Last().Head
	base, err := s.mergeBase(ctx, m.b.repo.ID, target, head)
	if err != nil {
		return err
	}
	if base == "" {
		return errUnrelated
	}
	if base == head {
		return errNothing
	}
	if method == MergeCommit {
		err = m.join(ctx, base, head, p)
	} else {
		list, more, lerr := s.commits(ctx, m.b.repo.ID, base, head, MaxCommits)
		switch {
		case lerr != nil:
			return lerr
		case more && method == Rebase:
			return fail.Invalidf("Only up to %d commits can be rebased here. Squash them, or use a merge commit.", MaxCommits)
		case method == Squash:
			err = m.squash(ctx, base, list, p)
		default:
			for _, c := range list {
				if len(c.Parents()) != 1 {
					return fail.Invalid("This branch contains merges, so it cannot be rebased. Squash it, or use a merge commit.")
				}
				if err = m.pick(ctx, c, false); err != nil {
					break
				}
			}
		}
	}
	if c, ok := err.(*conflict); ok {
		return fail.Invalidf("This conflicts with %s in %s. Rebase the branch and push it again.", p.Target, listFiles(c.files))
	} else if err != nil {
		return err
	}
	if m.tip == target {
		return errNothing
	}
	if err := m.b.pull(p, Action{Type: "merge", Revision: p.Last().ID, Method: method, Commit: m.tip}); err != nil {
		return err
	}
	moves := []repo.RefUpdate{{Ref: heads + p.Target, Old: target, New: m.tip}}
	if above {
		up, err := s.mover(ctx, m.b, m.who, branches, m.trees)
		if err != nil {
			return err
		}
		up.seen[p.ID] = true
		if err := up.carry(ctx, p.Source, head, m.tip, p.Target); err != nil {
			return err
		}
		moves = append(moves, up.moves...)
	}
	return m.b.commit(ctx, moves...)
}

const errNothing = fail.Invalid("The target branch already contains these changes. Close this push request instead.")

// mergeStack merges from the bottom up to p, all or nothing, and then moves
// the changes above onto the result.
func (s *Service) mergeStack(ctx context.Context, m *merger, st *Stack, upTo *Pull, method, target, source string) error {
	b := m.b
	top := st.position(upTo.ID)
	if st.Unreadable || top < 0 {
		return errNewer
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
		m.trees[c.OID] = c.Tree()
		pulls, commits = append(pulls, p), append(commits, c)
	}
	next := Action{Type: "arrange", Target: st.Target, Source: st.Source, From: st.From}
	for i, p := range pulls[:top+1] {
		c := commits[i]
		var err error
		if method == MergeCommit {
			err = m.join(ctx, c.Parents()[0], c.OID, p)
		} else {
			err = m.pick(ctx, c, false)
		}
		if con, ok := err.(*conflict); ok {
			return fail.Invalidf("#%d “%s” conflicts with %s in %s. Rebase the stack and push it again.", p.Number, cut(p.Title, 60), st.Target, listFiles(con.files))
		} else if err != nil {
			return err
		}
		if err := b.pull(p, Action{Type: "merge", Revision: p.Last().ID, Method: method, Commit: m.tip}); err != nil {
			return err
		}
		next.Merged = append(next.Merged, p.ID)
	}
	result := m.tip
	b.problems[st.ID] = ""
	next.Entries = append(next.Entries, st.Entries[top+1:]...)
	var moves []repo.RefUpdate
	if result != target {
		moves = append(moves, repo.RefUpdate{Ref: heads + st.Target, Old: target, New: result})
	}
	// After a merge commit the rest still sits on commits the target has. In a
	// fork it also stays, because that branch is not ours to move.
	if st.From == "" && method != MergeCommit && len(next.Entries) > 0 {
		moved, err := s.restack(ctx, m, pulls[top+1:], commits[top+1:])
		if con, ok := err.(*restackConflict); ok {
			b.problems[st.ID] = fmt.Sprintf("The changes above could not be moved onto %s: #%d “%s” conflicts in %s. Rebase them yourself and push again.", st.Target, con.pull.Number, cut(con.pull.Title, 60), listFiles(con.files))
		} else if err != nil {
			return err
		} else {
			if err := s.revised(b, pulls[top+1:], moved, next.Entries); err != nil {
				return err
			}
			if source != "" && source != m.tip {
				moves = append(moves, repo.RefUpdate{Ref: heads + st.Source, Old: source, New: m.tip})
			}
		}
	}
	if err := b.stack(st, next); err != nil {
		return err
	}
	return b.commit(ctx, moves...)
}

type restackConflict struct {
	conflict
	pull *Pull
}

// restack copies commits onto the tip, all or nothing.
func (s *Service) restack(ctx context.Context, m *merger, pulls []*Pull, commits []gitobj.Commit) ([]gitobj.Commit, error) {
	var out []gitobj.Commit
	for i, c := range commits {
		onto := m.tip
		err := m.pick(ctx, c, true)
		if con, ok := err.(*conflict); ok {
			return nil, &restackConflict{*con, pulls[i]}
		} else if err != nil {
			return nil, err
		}
		if m.tip == c.OID {
			out = append(out, c)
			continue
		}
		out = append(out, gitobj.Commit{OID: m.tip, Headers: []gitobj.Header{{Key: "parent", Value: onto}}})
	}
	return out, nil
}
