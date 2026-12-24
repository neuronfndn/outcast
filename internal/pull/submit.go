package pull

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

func short(oid string) string { return oid[:min(len(oid), 10)] }

func describe(c gitobj.Commit) string {
	return fmt.Sprintf("%s “%s”", short(c.OID), cut(c.Subject(), 60))
}

func cut(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// layer is one commit of a series and the change it carries.
type layer struct {
	gitobj.Commit
	change string
}

func (l layer) base() string { return l.Parents()[0] }

// series reads target..tip as a stack, bottom first. Everything about it that
// would make matching a guess is refused.
func (s *Service) series(ctx context.Context, repoID, targetTip, tip string) ([]layer, error) {
	base, err := s.mergeBase(ctx, repoID, targetTip, tip)
	if err != nil {
		return nil, err
	}
	if base == "" {
		return nil, errUnrelated
	}
	list, more, err := s.commits(ctx, repoID, base, tip, MaxStack)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fail.Invalid("The branch has no changes that the target branch does not have already.")
	}
	if more {
		return nil, fail.Invalidf("A stack can have up to %d changes.", MaxStack)
	}
	var out []layer
	seen := map[string]gitobj.Commit{}
	below := base
	for _, c := range list {
		if p := c.Parents(); len(p) != 1 || p[0] != below {
			return nil, fail.Invalidf("A stack must be a straight line of commits, but %s is or follows a merge.", describe(c))
		}
		below = c.OID
		id, err := c.ChangeID()
		if err != nil {
			return nil, fail.Invalidf("Commit %s has %s. Edit its message so that it has one Change-Id line.", describe(c), err)
		}
		if id == "" {
			return nil, fail.Invalidf("Commit %s has no change ID. Install the commit-msg hook and amend the commit, or use Jujutsu.", describe(c))
		}
		if other, ok := seen[id]; ok {
			return nil, fail.Invalidf("Commits %s and %s have the same change ID. Give one of them a new one: remove the Change-Id line from its message and amend it.", describe(other), describe(c))
		}
		seen[id] = c
		out = append(out, layer{c, id})
	}
	return out, nil
}

const errUnrelated = fail.Invalid("The two branches have no history in common.")

// message splits a commit message into a title and a description.
func message(c gitobj.Commit) (title, body string) {
	title = cut(strings.Join(strings.Fields(c.Subject()), " "), maxTitle)
	if title == "" {
		title = "Untitled change " + short(c.OID)
	}
	var keep []string
	for line := range strings.SplitSeq(c.Body(), "\n") {
		if k, _, ok := strings.Cut(line, ":"); !ok || !strings.EqualFold(k, "Change-Id") {
			keep = append(keep, line)
		}
	}
	body = strings.TrimSpace(strings.Join(keep, "\n"))
	if len(body) > maxBody {
		body = strings.ToValidUTF8(body[:maxBody], "")
	}
	return title, body
}

// submit makes st match the series at the tip of its branch. Pull requests are
// matched by change ID and nothing else.
func (s *Service) submit(ctx context.Context, b *batch, st *Stack, target, source, targetTip, tip, push string) error {
	layers, err := s.series(ctx, b.repo.ID, targetTip, tip)
	if err != nil {
		return err
	}
	q := s.db.Read()
	for _, l := range layers {
		rows, err := q.PullsWithChange(ctx, dbq.PullsWithChangeParams{RepoID: b.repo.ID, ChangeID: l.change})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.State == Merged {
				return fail.Invalidf("Commit %s was already merged as #%d. Rebase your branch onto %s, or give the commit a new change ID.", describe(l.Commit), r.Number, target)
			}
			// Forks do not get in each other's way, or in ours.
			if r.StackID != st.ID && r.SourceRepo == st.From {
				return fail.Invalidf("Commit %s already belongs to #%d in another open stack.", describe(l.Commit), r.Number)
			}
		}
	}
	next, err := q.NextPullNumber(ctx, b.repo.ID)
	if err != nil {
		return err
	}
	arrange := Action{Type: "arrange", Target: target, Source: source, From: st.From}
	for _, l := range layers {
		p, err := s.submitLayer(ctx, b, st, l, target, source, push, &next)
		if err != nil {
			return err
		}
		arrange.Entries = append(arrange.Entries, Entry{ChangeID: l.change, Pull: p, Commit: l.OID})
	}
	for _, e := range st.Entries {
		if slices.ContainsFunc(arrange.Entries, func(n Entry) bool { return n.Pull == e.Pull }) {
			continue
		}
		p, err := s.byID(ctx, b.repo.ID, e.Pull)
		if err != nil {
			return err
		}
		if err := b.pull(p, Action{Type: "state", State: Closed, Reason: reasonDropped}); err != nil {
			return err
		}
		arrange.Dropped = append(arrange.Dropped, e.Pull)
	}
	if st.ID == "" || st.Target != target || !slices.Equal(st.Entries, arrange.Entries) {
		if err := b.stack(st, arrange); err != nil {
			return err
		}
	}
	b.problems[st.ID] = ""
	return nil
}

func (s *Service) submitLayer(ctx context.Context, b *batch, st *Stack, l layer, target, source, push string, next *int64) (string, error) {
	rev := Action{Type: "revision", Base: l.base(), Head: l.OID, Match: "change-id", Push: push}
	id, ok := st.Known[l.change]
	if !ok {
		title, body := message(l.Commit)
		p := &Pull{}
		err := b.pull(p, Action{Type: "open", Number: *next, Title: title, Body: body, Target: target, Source: source, From: st.From, ChangeID: l.change}, rev)
		*next++
		return p.ID, err
	}
	p, err := s.byID(ctx, b.repo.ID, id)
	if err != nil {
		return "", err
	}
	var acts []Action
	if p.State == Closed {
		acts = append(acts, Action{Type: "state", State: Open, Reason: "returned"})
	}
	if last := p.Last(); last.Head != l.OID || last.Base != l.base() {
		acts = append(acts, rev)
		// Follow a reworded commit, unless the title was edited here.
		old, err := s.commit(ctx, b.repo.ID, last.Head)
		if err != nil {
			return "", err
		}
		was, wasBody := message(old)
		now, nowBody := message(l.Commit)
		title, body := p.Title, p.Body
		if title == was {
			title = now
		}
		if body == wasBody {
			body = nowBody
		}
		if title != p.Title || body != p.Body {
			acts = append(acts, Action{Type: "edit", Title: title, Body: body, Target: p.Target})
		}
	}
	if len(acts) == 0 {
		return p.ID, nil
	}
	return p.ID, b.pull(p, acts...)
}

// revise adds a revision to an ordinary pull request.
func (s *Service) revise(ctx context.Context, b *batch, p *Pull, targetTip, head, push string) error {
	base, err := s.mergeBase(ctx, b.repo.ID, targetTip, head)
	if err != nil {
		return err
	}
	if base == "" {
		return errUnrelated
	}
	b.problems[p.ID] = ""
	if last := p.Last(); last.Head == head && last.Base == base {
		return nil
	}
	return b.pull(p, Action{Type: "revision", Base: base, Head: head, Match: "branch", Push: push})
}

// Consumer: applies pushes to open pull requests.

type follower struct{ s *Service }

func (s *Service) Follower() events.Consumer { return follower{s} }

func (follower) Name() string { return "pull-push" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	if e.Type != repo.EventPush {
		return nil
	}
	var push repo.PushEvent
	if err := json.Unmarshal(e.Payload, &push); err != nil {
		return err
	}
	for _, u := range push.Updates {
		source, ok := strings.CutPrefix(u.Ref, heads)
		if !ok {
			continue
		}
		if err := f.s.follow(ctx, e.RepoID, e.ActorID, source, push.PushID, u); err != nil {
			return err
		}
	}
	return nil
}

// follow applies one pushed branch to the pull requests from it, here and in
// related repos. Events can repeat or arrive out of order, so a push counts as
// the next revision only if it started from the last one. Otherwise the pull
// request catches up with where the branch is now.
func (s *Service) follow(ctx context.Context, repoID, actor, source, pushID string, u repo.RefUpdate) error {
	q := s.db.Read()
	pulls, err := q.PullsToFollow(ctx, dbq.PullsToFollowParams{RepoID: repoID, Source: source})
	if err != nil {
		return err
	}
	stacks, err := q.StacksToFollow(ctx, dbq.StacksToFollowParams{RepoID: repoID, Source: source})
	if err != nil {
		return err
	}
	for _, row := range pulls {
		if err := s.followPull(ctx, row.RepoID, actor, row.ID, row.SourceRepo, source, pushID, u); err != nil {
			return err
		}
	}
	for _, row := range stacks {
		if err := s.followStack(ctx, row.RepoID, actor, row.ID, row.SourceRepo, source, pushID, u); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) followPull(ctx context.Context, repoID, actor, id, from, source, pushID string, u repo.RefUpdate) error {
	return s.followIn(ctx, repoID, actor, id, from, func(ctx context.Context, b *batch) error {
		p, err := s.byID(ctx, repoID, id)
		if err != nil || p.State != Open || p.Unreadable {
			return err
		}
		return s.catchUp(ctx, b, p.ID, p.From, source, p.Target, p.Last().Head, u, func(target, tip string) error {
			return s.revise(ctx, b, p, target, tip, pushID)
		})
	})
}

func (s *Service) followStack(ctx context.Context, repoID, actor, id, from, source, pushID string, u repo.RefUpdate) error {
	return s.followIn(ctx, repoID, actor, id, from, func(ctx context.Context, b *batch) error {
		st, err := s.stackByID(ctx, repoID, id)
		if err != nil || len(st.Entries) == 0 || st.Unreadable {
			return err
		}
		return s.catchUp(ctx, b, st.ID, st.From, source, st.Target, st.Head(), u, func(target, tip string) error {
			return s.submit(ctx, b, st, st.Target, source, target, tip, pushID)
		})
	})
}

// followIn runs fn as the only writer of the repo with a pull request, unless
// that repo is gone or closed to whoever pushed to the fork.
func (s *Service) followIn(ctx context.Context, repoID, actor, object, from string, fn func(ctx context.Context, b *batch) error) error {
	if from != "" {
		level, err := s.repos.Level(ctx, actor, repoID)
		if err != nil {
			return err
		}
		if level < repo.Read {
			fn = func(ctx context.Context, b *batch) error {
				b.problems[object] = "The last push to the fork came from someone who cannot see this repo, so it was not applied."
				return b.saveProblems(ctx)
			}
		}
	}
	err := s.write(ctx, repoID, actor, fn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *Service) catchUp(ctx context.Context, b *batch, id, from, source, target, last string, u repo.RefUpdate, apply func(targetTip, tip string) error) error {
	branches, err := s.branches(ctx, b.repo.ID)
	if err != nil {
		return err
	}
	theirs, where := branches, b.repo.ID
	if from != "" {
		where = from
		if theirs, err = s.sources(ctx, b.repo.ID, from); err != nil {
			return err
		}
	}
	fresh := func() *batch {
		return &batch{s: s, repo: b.repo, actor: b.actor, now: b.now, problems: map[string]string{}}
	}
	refuse := func(msg string) error {
		f := fresh()
		f.problems[id] = msg
		return f.saveProblems(ctx)
	}
	tip := theirs[source]
	if theirs != nil && u.Old == last && u.New != repo.ZeroOID {
		// Read it first: a push that never landed left no objects behind.
		if _, err := s.commit(ctx, where, u.New); err == nil {
			tip = u.New
		} else if !errors.Is(err, repo.ErrMissing) {
			return err
		}
	}
	switch {
	case tip == "":
		return refuse(fmt.Sprintf("The branch %s was deleted.", source))
	case branches[target] == "":
		return refuse(fmt.Sprintf("The target branch %s no longer exists.", target))
	case tip == last:
		b.problems[id] = ""
		return b.saveProblems(ctx)
	}
	if err = s.bring(ctx, b, from, tip); err == nil {
		err = apply(branches[target], tip)
	}
	if err == nil {
		err = b.commit(ctx)
	}
	var inv fail.Invalid
	if errors.As(err, &inv) && inv != errMoved {
		return refuse(fmt.Sprintf("The last push to %s could not be applied. %s", source, inv))
	}
	return err
}
