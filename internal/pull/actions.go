package pull

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/repo"
)

// CleanTitle and CleanBody are also for push requests on Tangled.
func CleanTitle(s string) (string, error) {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "\uFFFD"), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if s == "" {
		return "", fail.Invalid("Give the push request a title.")
	}
	if utf8.RuneCountInString(s) > maxTitle {
		return "", fail.Invalidf("Titles can have up to %d characters.", maxTitle)
	}
	return s, nil
}

func CleanBody(s string, need bool) (string, error) {
	s = plain.Text(s)
	if len(s) > maxBody {
		return "", fail.Invalidf("Text can be up to %d KB.", maxBody>>10)
	}
	if need && s == "" {
		return "", fail.Invalid("Write something first.")
	}
	return s, nil
}

// tips looks up the branches of a pull request that is about to be opened.
func (s *Service) tips(ctx context.Context, repoID, from, source, target string) (sourceTip, targetTip string, err error) {
	branches, err := s.branches(ctx, repoID)
	if err != nil {
		return "", "", err
	}
	theirs := branches
	if from != "" {
		if theirs, err = s.sources(ctx, repoID, from); err != nil {
			return "", "", err
		}
	}
	sourceTip, targetTip = theirs[source], branches[target]
	switch {
	case sourceTip == "":
		return "", "", fail.Invalidf("There is no branch named %q.", cut(source, 100))
	case targetTip == "":
		return "", "", fail.Invalidf("There is no branch named %q.", cut(target, 100))
	case source == target && from == "":
		return "", "", fail.Invalid("Choose two different branches.")
	}
	return sourceTip, targetTip, nil
}

// following finds the open push request or stack that follows a branch.
func (s *Service) following(ctx context.Context, repoID, from, source string) ([]dbq.Pull, []dbq.Stack, error) {
	q := s.db.Read()
	pulls, err := q.OpenPullsFrom(ctx, dbq.OpenPullsFromParams{RepoID: repoID, SourceRepo: from, Source: source})
	if err != nil {
		return nil, nil, err
	}
	stacks, err := q.OpenStacksFrom(ctx, dbq.OpenStacksFromParams{RepoID: repoID, SourceRepo: from, Source: source})
	return pulls, stacks, err
}

// free fails if an open pull request or stack already follows a branch. One
// push must never mean two things.
func (s *Service) free(ctx context.Context, repoID, from, source string) error {
	pulls, stacks, err := s.following(ctx, repoID, from, source)
	if err != nil {
		return err
	}
	if len(pulls) > 0 {
		return fail.Invalidf("#%d is already open for the branch %s. Pushes to the branch update it.", pulls[0].Number, source)
	}
	if len(stacks) > 0 {
		return fail.Invalidf("A stack is already open for the branch %s. Pushes to the branch update it.", source)
	}
	return nil
}

// Open opens a pull request for a branch of r, or of the repo that fork names.
func (s *Service) Open(ctx context.Context, a repo.Actor, r *repo.Repo, fork, source, target, title, body string) (int64, error) {
	from, err := s.from(ctx, a, r, fork)
	if err != nil {
		return 0, err
	}
	title, err = CleanTitle(title)
	if err != nil {
		return 0, err
	}
	if body, err = CleanBody(body, false); err != nil {
		return 0, err
	}
	if ctx, err = s.ahead(ctx, a.UserID, r.Repo, from, source); err != nil {
		return 0, err
	}
	var number int64
	err = s.write(ctx, r.ID, a.UserID, func(ctx context.Context, b *batch) error {
		head, onto, err := s.tips(ctx, r.ID, from, source, target)
		if err != nil {
			return err
		}
		if err := s.free(ctx, r.ID, from, source); err != nil {
			return err
		}
		if err := s.bring(ctx, b, from, head); err != nil {
			return err
		}
		base, err := s.mergeBase(ctx, r.ID, onto, head)
		if err != nil {
			return err
		}
		if base == "" {
			return errUnrelated
		}
		if base == head {
			return fail.Invalidf("%s has no commits that %s does not have already.", source, target)
		}
		if number, err = s.db.Read().NextPullNumber(ctx, r.ID); err != nil {
			return err
		}
		err = b.pull(&Pull{}, Action{Type: "open", Number: number, Title: title, Body: body, Target: target, Source: source, From: from},
			Action{Type: "revision", Base: base, Head: head, Match: "branch"})
		if err != nil {
			return err
		}
		return b.commit(ctx)
	})
	return number, err
}

// OpenStack opens one pull request per commit and returns the bottom one.
func (s *Service) OpenStack(ctx context.Context, a repo.Actor, r *repo.Repo, fork, source, target string) (int64, error) {
	from, err := s.from(ctx, a, r, fork)
	if err != nil {
		return 0, err
	}
	if ctx, err = s.ahead(ctx, a.UserID, r.Repo, from, source); err != nil {
		return 0, err
	}
	var number int64
	err = s.write(ctx, r.ID, a.UserID, func(ctx context.Context, b *batch) error {
		head, onto, err := s.tips(ctx, r.ID, from, source, target)
		if err != nil {
			return err
		}
		if err := s.free(ctx, r.ID, from, source); err != nil {
			return err
		}
		if err := s.bring(ctx, b, from, head); err != nil {
			return err
		}
		st := &Stack{From: from}
		if err := s.submit(ctx, b, st, target, source, onto, head, ""); err != nil {
			return err
		}
		number = b.pulls[st.Entries[0].Pull].Number
		return b.commit(ctx)
	})
	return number, err
}

// on runs fn on one pull request as its only writer.
func (s *Service) on(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, fn func(ctx context.Context, b *batch, p *Pull, stackID string) error) error {
	if a.Anonymous() || a.ReadOnly || r.Access < repo.Read {
		return fail.ErrForbidden
	}
	return s.write(ctx, r.ID, a.UserID, func(ctx context.Context, b *batch) error {
		p, stackID, err := s.byNumber(ctx, r.ID, number)
		if err != nil {
			return err
		}
		if err := fn(ctx, b, p, stackID); err != nil {
			return err
		}
		return b.commit(ctx)
	})
}

// CanEdit reports whether a may change the title or state of p.
func CanEdit(a repo.Actor, r *repo.Repo, p *Pull) bool {
	return !a.Anonymous() && (r.Access >= repo.Write || p.Keeper == a.UserID)
}

func (s *Service) Edit(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, title, body, target string) error {
	title, err := CleanTitle(title)
	if err != nil {
		return err
	}
	if body, err = CleanBody(body, false); err != nil {
		return err
	}
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, stackID string) error {
		if !CanEdit(a, r, p) {
			return fail.ErrForbidden
		}
		if target == "" {
			target = p.Target
		}
		if title == p.Title && body == p.Body && target == p.Target {
			return nil
		}
		acts := []Action{{Type: "edit", Title: title, Body: body, Target: target}}
		if target != p.Target {
			if stackID != "" {
				return fail.Invalid("The target branch of a stack cannot be changed.")
			}
			if p.State != Open {
				return fail.Invalid("Only open push requests can change their target branch.")
			}
			branches, err := s.branches(ctx, r.ID)
			if err != nil {
				return err
			}
			tip := branches[target]
			if tip == "" || target == p.Source && p.From == "" {
				return fail.Invalidf("%q cannot be the target branch.", cut(target, 100))
			}
			last := p.Last()
			base, err := s.mergeBase(ctx, r.ID, tip, last.Head)
			if err != nil {
				return err
			}
			if base == "" {
				return errUnrelated
			}
			// Always a new revision: approvals were for the old target.
			acts = append(acts, Action{Type: "revision", Base: base, Head: last.Head, Match: "target"})
			b.problems[p.ID] = ""
		}
		return b.pull(p, acts...)
	})
}

// LineRef is where a user wants to comment on the diff of a revision.
type LineRef struct {
	Revision   int
	Path       string
	Old        bool
	Start, End int
}

// Comment adds a comment, on lines if at is set, or a reply to another.
func (s *Service) Comment(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, body, replyTo string, at *LineRef) error {
	body, err := CleanBody(body, true)
	if err != nil {
		return err
	}
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, _ string) error {
		act := Action{Type: "comment", Revision: p.Last().ID, Body: body}
		switch {
		case replyTo != "":
			t := p.Item(replyTo)
			if t == nil || t.Type != "comment" {
				return fail.ErrNotFound
			}
			act.ReplyTo = t.ID
			if t.ReplyTo != "" {
				act.ReplyTo = t.ReplyTo // threads are one level deep
			}
			act.Revision = p.Revisions[max(t.Revision, 1)-1].ID
		case at != nil:
			if at.Revision < 1 || at.Revision > len(p.Revisions) {
				return fail.ErrNotFound
			}
			rev := p.Revisions[at.Revision-1]
			files, err := s.diff(ctx, r.ID, rev.Base, rev.Head, contextSize)
			if err != nil {
				return err
			}
			loc := &Location{Commit: rev.Head, Path: at.Path, Side: "new", Start: at.Start, End: at.End}
			if at.Old {
				loc.Commit, loc.Side = rev.Base, "old"
			}
			if !Shown(files, at) {
				return fail.Invalid("You can only comment on lines that the diff shows.")
			}
			act.Revision, act.Location = rev.ID, loc
		}
		return b.pull(p, act)
	})
}

// Shown tells whether a diff has some lines.
func Shown(files []diff.File, at *LineRef) bool {
	i := slices.IndexFunc(files, func(f diff.File) bool {
		return at.Old && f.Status != "added" && f.Old == at.Path || !at.Old && f.Status != "deleted" && f.New == at.Path
	})
	if i < 0 || at.Start < 1 || at.End < at.Start || at.End-at.Start > maxPatch {
		return false
	}
	for l := at.Start; l <= at.End; l++ {
		if !files[i].Shows(at.Old, l) {
			return false
		}
	}
	return true
}

// EditComment replaces the text of a comment. Only its author can.
func (s *Service) EditComment(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, id, body string) error {
	body, err := CleanBody(body, true)
	if err != nil {
		return err
	}
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, _ string) error {
		t := p.Item(id)
		if t == nil || t.Type != "comment" || t.Deleted {
			return fail.ErrNotFound
		}
		if t.Actor != a.UserID {
			return fail.ErrForbidden
		}
		return b.pull(p, Action{Type: "comment.edit", Comment: id, Body: body})
	})
}

// DeleteComment hides a comment. Its author and the repo owner can.
func (s *Service) DeleteComment(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, id string) error {
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, _ string) error {
		t := p.Item(id)
		if t == nil || t.Type != "comment" || t.Deleted {
			return fail.ErrNotFound
		}
		if t.Actor != a.UserID && r.Access < repo.Own {
			return fail.ErrForbidden
		}
		return b.pull(p, Action{Type: "comment.delete", Comment: id})
	})
}

// Review approves a revision or requests changes to it. head is the commit
// the reviewer saw.
func (s *Service) Review(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, verdict, body, head string) error {
	if verdict != Approve && verdict != RequestChanges {
		return fail.Invalid("Choose to approve or to request changes.")
	}
	if a.Anonymous() {
		return fail.ErrForbidden
	}
	if _, _, guest := GuestOf(a.UserID); !guest { // other Casts do not send any of bots
		if u, err := s.db.Read().UserByID(ctx, a.UserID); err != nil {
			return err
		} else if u.Kind == "bot" {
			return fail.Invalid("Bots cannot review. They can comment.")
		}
	}
	body, err := CleanBody(body, false)
	if err != nil {
		return err
	}
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, _ string) error {
		if p.State != Open {
			return fail.Invalidf("This push request is %s.", p.State)
		}
		if p.Keeper == a.UserID {
			return fail.Invalid("You cannot review your own push request.")
		}
		if p.Last().Head != head {
			return fail.Invalid("There is a newer revision. Look at it before you review.")
		}
		return b.pull(p, Action{Type: "review", Revision: p.Last().ID, Verdict: verdict, Body: body})
	})
}

// Close closes a pull request, or a whole stack: the changes in it build on
// each other, so one alone leaves by dropping its commit.
func (s *Service) Close(ctx context.Context, a repo.Actor, r *repo.Repo, number int64) error {
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, stackID string) error {
		if !CanEdit(a, r, p) {
			return fail.ErrForbidden
		}
		if p.State != Open {
			return fail.Invalidf("This push request is %s.", p.State)
		}
		closed := Action{Type: "state", State: Closed}
		if stackID == "" {
			b.problems[p.ID] = ""
			return b.pull(p, closed)
		}
		st, err := s.stackByID(ctx, r.ID, stackID)
		if err != nil {
			return err
		}
		next := Action{Type: "arrange", Target: st.Target, Source: st.Source, From: st.From}
		for _, e := range st.Entries {
			p, err := s.byID(ctx, r.ID, e.Pull)
			if err != nil {
				return err
			}
			if !CanEdit(a, r, p) {
				return fail.ErrForbidden
			}
			if err := b.pull(p, closed); err != nil {
				return err
			}
			next.Dropped = append(next.Dropped, p.ID)
		}
		b.problems[st.ID] = ""
		return b.stack(st, next)
	})
}

// Reopen opens a closed pull request again and catches up with its branch. A
// stack opens again as a whole.
func (s *Service) Reopen(ctx context.Context, a repo.Actor, r *repo.Repo, number int64) error {
	was, _, err := s.byNumber(ctx, r.ID, number)
	if err != nil {
		return err
	}
	_, _, _, far := farRepo(was.From)
	if far && CanEdit(a, r, was) && was.State == Closed {
		if ctx, err = s.ahead(ctx, a.UserID, r.Repo, was.From, was.Source); err != nil {
			return err
		}
	}
	return s.on(ctx, a, r, number, func(ctx context.Context, b *batch, p *Pull, stackID string) error {
		if !CanEdit(a, r, p) {
			return fail.ErrForbidden
		}
		if p.State != Closed {
			return fail.Invalidf("This push request is %s.", p.State)
		}
		st, err := s.stackByID(ctx, r.ID, stackID)
		if err != nil {
			return err
		}
		if st != nil && len(st.Entries) > 0 {
			return fail.Invalid("This change was dropped from its stack. It reopens when a commit with its change ID is pushed again.")
		}
		if err := s.free(ctx, r.ID, p.From, p.Source); err != nil {
			return err
		}
		if p.From != "" && !far {
			// This takes whatever the branch has now, so they must be able to see it.
			if level, err := s.repos.Level(ctx, a.UserID, p.From); err != nil {
				return err
			} else if level < repo.Read {
				return fail.Invalid("The fork that this came from is gone, or you cannot see it.")
			}
		}
		head, onto, err := s.tips(ctx, r.ID, p.From, p.Source, p.Target)
		if err != nil {
			return err
		}
		if err := s.bring(ctx, b, p.From, head); err != nil {
			return err
		}
		if st != nil {
			return s.submit(ctx, b, st, st.Target, st.Source, onto, head, "")
		}
		if err := b.pull(p, Action{Type: "state", State: Open}); err != nil {
			return err
		}
		return s.revise(ctx, b, p, onto, head, "")
	})
}
