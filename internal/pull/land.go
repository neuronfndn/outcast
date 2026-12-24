package pull

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

// Push requests that come from another Cast are written again, change by
// change, because the users and the repo in them have other IDs here. Whoever
// made the pod can have put anything in there, so only what is understood and
// makes sense is kept.

// Origin is where push requests come from.
type Origin struct {
	Host      string
	Confirmed bool              // the pod is really from there
	Self      string            // who brings them, by their old ID
	User      string            // and by the one here
	People    map[string]string // names, by old ID
	Hidden    []string          // comments that were taken down there
}

// Strangers are the authors that have no account here. Their IDs hold all that
// is known of them and can never be those of users, so nothing they said gives
// anyone here a say, such as an approval.
const (
	sureStranger = "~"
	someStranger = "?"
)

func (o Origin) stranger(id string) string {
	// Who was a stranger there already is not from there, and only they said so.
	if p, ok := stranger(id); ok {
		if account.CheckUsername(p.Name) != nil || len(p.From) > 253 {
			return someStranger + "someone@" + o.Host
		}
		return someStranger + p.Name + "@" + p.From
	}
	name := o.People[id]
	if account.CheckUsername(name) != nil {
		return someStranger + "someone@" + o.Host // a real one there could have that name
	}
	mark := someStranger
	if o.Confirmed {
		mark = sureStranger
	}
	return mark + name + "@" + o.Host
}

func stranger(id string) (Person, bool) {
	if !strings.HasPrefix(id, sureStranger) && !strings.HasPrefix(id, someStranger) {
		return Person{}, false
	}
	name, host, ok := strings.Cut(id[1:], "@")
	return Person{Name: name, From: host, Sure: id[:1] == sureStranger}, ok
}

// PeopleIn returns the names of all users in the push requests of a repo, by
// their ID. Those whose account is gone are missing.
func (s *Service) PeopleIn(ctx context.Context, repoID string) (names map[string]string, pulls int, err error) {
	rows, err := s.db.Read().PullData(ctx, repoID)
	if err != nil {
		return nil, 0, err
	}
	ids := map[string]bool{}
	for _, row := range rows {
		p, err := loadPull(dbq.Pull{Data: row})
		if err != nil {
			return nil, 0, err
		}
		ids[p.Author] = true
		for _, it := range p.Items {
			ids[it.Actor] = true
		}
	}
	names = map[string]string{}
	people, err := s.people(ctx, ids)
	for id, p := range people {
		names[id] = p.Name
	}
	return names, len(rows), err
}

const (
	maxLandText = 64 << 20 // of the changes read at once
	noRepo      = "gone"   // stands for a fork that did not come along
)

// errOdd means that a push request makes no sense. It is then left out, so
// that the code still arrives.
var errOdd = errors.New("not a valid push request")

var (
	landOID    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	landChange = regexp.MustCompile(`^[A-Za-z0-9]{1,100}$`)
	landBranch = regexp.MustCompile(`^[^\x00-\x20\x7f:^~?*\[\\-][^\x00-\x20\x7f:^~?*\[\\]*$`)
)

// Land fills the push requests of a new repo from those of another Cast, which
// refs lead to. Their objects are in the repo already. It returns the new IDs
// by the old ones.
func (s *Service) Land(ctx context.Context, repoID string, o Origin, refs []repo.Ref) (map[string]string, error) {
	unlock, err := s.locks.take(ctx, repoID)
	if err != nil {
		return nil, busy(ctx, err)
	}
	defer unlock()
	have, err := s.store.Refs(ctx, repoID, refPrefix)
	if err != nil {
		return nil, err
	}
	var updates []repo.RefUpdate
	ids := map[string]string{}
	numbers := map[int64]bool{}
	land := func(kind string) error {
		for _, r := range refs {
			old, ok := strings.CutPrefix(r.Name, refPrefix+kind+"/")
			if !ok || !landOID.MatchString(old) {
				continue
			}
			tip, objs, number, err := s.rewrite(ctx, repoID, o, kind, old, r.OID, ids)
			if err == nil && kind == kindPull {
				if numbers[number] {
					err = errOdd
				}
				numbers[number] = true
			}
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, fail.ErrBusy) {
					return err
				}
				s.log.Info("push request left out", "repo", repoID, "ref", r.Name, "err", err)
				delete(ids, old)
				continue
			}
			if err := s.store.WriteObjects(ctx, repoID, objs); err != nil {
				return err
			}
			updates = append(updates, repo.RefUpdate{Ref: ref(kind, ids[old]), Old: repo.ZeroOID, New: tip})
		}
		return nil
	}
	// Stacks refer to push requests.
	for _, kind := range []string{kindPull, kindStack} {
		if err := land(kind); err != nil {
			return nil, err
		}
	}
	if len(have) == 0 && len(updates) > 0 { // else a crash came right after this step
		if err := s.store.UpdateRefs(ctx, repoID, updates); err != nil {
			return nil, err
		}
	}
	return ids, s.reindex(ctx, repoID, true)
}

func (s *Service) rewrite(ctx context.Context, repoID string, o Origin, kind, id, tip string, ids map[string]string) (string, []gitobj.Object, int64, error) {
	history, err := s.readHistory(ctx, repoID, tip, maxLandText)
	if err != nil {
		return "", nil, 0, err
	}
	if history[0].oid != id {
		return "", nil, 0, errOdd
	}
	if err := s.landCommits(ctx, repoID, history); err != nil {
		return "", nil, 0, err
	}
	var (
		objs  []gitobj.Object
		bytes int
		now   = time.Now()
		moved = map[string]string{} // changes, by their old ID
		out   = change{}
		p     Pull
	)
	for i, c := range history {
		if c.kind != kind || c.unreadable {
			return "", nil, 0, errOdd
		}
		n := change{prev: out.oid, kind: kind, repo: repoID, actor: o.stranger(c.actor), from: o.Host, at: c.at}
		if n.at.After(now) || n.at.Unix() < 0 {
			n.at = now
		}
		verdict := false
		for j, a := range c.actions {
			// The first change opens it and brings the first revision, and
			// nothing else does the former.
			if kind == kindPull && (a.Type == "open") != (i == 0 && j == 0) || i == 0 && j == 1 && a.Type != "revision" {
				return "", nil, 0, errOdd
			}
			b, ok := landAction(a, moved, ids)
			if !ok {
				if i == 0 || a.Type == "revision" {
					return "", nil, 0, errOdd
				}
				continue
			}
			if a.Type == "comment" && slices.Contains(o.Hidden, c.oid) || a.Type == "comment.edit" && slices.Contains(o.Hidden, a.Comment) {
				b.Body = "*This was taken down.*"
			} else if a.Type == "review" && slices.Contains(o.Hidden, c.oid) {
				b.Body = ""
			}
			if b.Type == "revision" {
				n.keep = append(n.keep, b.Head, b.Base)
			}
			verdict = verdict || b.Type == "review"
			n.actions = append(n.actions, b)
		}
		if i == 0 && kind == kindPull && len(n.actions) < 2 {
			return "", nil, 0, errOdd
		}
		if len(n.actions) == 0 {
			continue
		}
		// They answer for what they wrote, but no review from elsewhere counts.
		if c.actor == o.Self && !verdict {
			n.actor = o.User
		}
		made, err := n.encode()
		if err != nil {
			return "", nil, 0, err
		}
		if bytes += n.size; bytes > maxBytes {
			return "", nil, 0, errOdd
		}
		objs, out, moved[c.oid] = append(objs, made...), n, n.oid
		if kind == kindPull {
			p.apply(n)
		}
	}
	if len(objs) == 0 || p.Unreadable {
		return "", nil, 0, errOdd
	}
	ids[id] = moved[id]
	return out.oid, objs, p.Number, nil
}

// landCommits checks that all commits in the text of changes are there and
// are commits. Git only checked those that it knows of. What a merge made can
// be gone, when someone rewrote the branch later.
func (s *Service) landCommits(ctx context.Context, repoID string, history []change) error {
	seen := map[string]bool{}
	var oids []string
	add := func(list ...string) {
		for _, oid := range list {
			if oid != "" && !seen[oid] {
				seen[oid] = true
				oids = append(oids, oid)
			}
		}
	}
	for _, c := range history {
		for _, a := range c.actions {
			add(a.Base, a.Head)
			if a.Location != nil {
				add(a.Location.Commit)
			}
			for _, e := range a.Entries {
				add(e.Commit)
			}
		}
	}
	for _, oid := range oids {
		if !landOID.MatchString(oid) {
			return errOdd
		}
	}
	for part := range slices.Chunk(oids, 500) {
		objs, err := s.store.ReadObjects(ctx, repoID, part, maxLandText)
		if err != nil {
			return err
		}
		for _, x := range objs {
			if x.Type != "commit" {
				return fmt.Errorf("%w: %s is a %s", errOdd, x.OID, x.Type)
			}
		}
	}
	return nil
}

// landAction copies what is known of an action. It reports false for one that
// is not worth keeping or makes no sense. Commits were checked before.
func landAction(a Action, moved, ids map[string]string) (Action, bool) {
	b := Action{Type: a.Type}
	text := func() bool { b.Body = a.Body; return len(a.Body) <= maxBody && utf8.ValidString(a.Body) }
	title := func() bool {
		b.Title = strings.Join(strings.Fields(a.Title), " ")
		return b.Title != "" && utf8.ValidString(b.Title) && utf8.RuneCountInString(b.Title) <= maxTitle
	}
	place := func() bool {
		b.Target, b.Source, b.From = a.Target, a.Source, a.From
		if a.From != "" {
			b.From = noRepo
		}
		return landable(a.Target) && landable(a.Source)
	}
	switch a.Type {
	case "open":
		b.Number, b.ChangeID = a.Number, a.ChangeID
		return b, a.Number > 0 && a.Number < math.MaxInt32 && (a.ChangeID == "" || landChange.MatchString(a.ChangeID)) && title() && text() && place()
	case "revision":
		b.Base, b.Head, b.Match = a.Base, a.Head, a.Match
		return b, a.Base != "" && a.Head != "" && slices.Contains([]string{"", "branch", "change-id", "restack", "target"}, a.Match)
	case "edit":
		b.Target = a.Target
		return b, title() && text() && landable(a.Target)
	case "comment":
		b.Revision, b.ReplyTo = moved[a.Revision], moved[a.ReplyTo]
		if l := a.Location; l != nil {
			if l.Commit == "" || l.Side != "old" && l.Side != "new" || l.Start < 1 || l.End < l.Start || l.End > math.MaxInt32 || len(l.Path) > 4096 || !utf8.ValidString(l.Path) {
				return b, false
			}
			b.Location = l
		}
		return b, b.Revision != "" && text()
	case "comment.edit", "comment.delete":
		b.Comment = moved[a.Comment]
		return b, b.Comment != "" && text()
	case "review":
		b.Revision, b.Verdict = moved[a.Revision], a.Verdict
		return b, b.Revision != "" && (a.Verdict == Approve || a.Verdict == RequestChanges) && text()
	case "state":
		b.State = a.State
		if a.Reason == reasonDropped {
			b.Reason = a.Reason
		}
		return b, a.State == Open || a.State == Closed
	case "merge":
		b.Commit, b.Method, b.Revision = a.Commit, a.Method, moved[a.Revision]
		return b, landOID.MatchString(a.Commit) && slices.Contains([]string{MergeCommit, Squash, Rebase}, a.Method)
	case "arrange":
		if len(a.Entries) > MaxStack || !place() {
			return b, false
		}
		for _, e := range a.Entries {
			id := ids[e.Pull]
			if id == "" || !landChange.MatchString(e.ChangeID) || e.Commit == "" {
				return b, false
			}
			b.Entries = append(b.Entries, Entry{ChangeID: e.ChangeID, Pull: id, Commit: e.Commit})
		}
		return b, true
	}
	return b, false // assign and request name people who are not here
}

func landable(branch string) bool {
	return len(branch) <= 250 && landBranch.MatchString(branch) && utf8.ValidString(branch) && !strings.Contains(branch, "..") && !strings.Contains(branch, "@{") &&
		!strings.HasSuffix(branch, "/") && !strings.HasSuffix(branch, ".lock")
}
