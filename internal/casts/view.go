package casts

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/wire"
)

// A push request on another Cast becomes what a page about one here shows. It
// relies on much that JSON does not promise, so all of that is checked here.

// Actor is someone here as the other Casts know them.
func (s *Service) Actor(u dbq.User) repo.Actor { return pull.Guest(u.Username, s.self.Host) }

// fullName reads a name from a Cast, which is like sam for people there and
// amy@a.example for others. It is empty if there is nobody.
func (s *Service) fullName(name, host string) string {
	name, unsure := strings.CutPrefix(name, "?")
	user, at, far := strings.Cut(name, "@")
	if !far {
		at = host
	}
	if account.CheckUsername(user) != nil {
		return ""
	}
	if good, err := s.Host(at); err != nil || good != at {
		return ""
	}
	if unsure && far {
		user = "?" + user
	}
	return user + "@" + at
}

// crowd turns names into the IDs that push requests use, and remembers them.
type crowd struct {
	s      *Service
	host   string
	people map[string]pull.Person
}

func (c crowd) id(name string) string {
	full := c.s.fullName(name, c.host)
	if full == "" {
		return ""
	}
	bare, unsure := strings.CutPrefix(full, "?")
	user, at, _ := strings.Cut(bare, "@")
	id, p := pull.Guest(user, at).UserID, pull.Person{Name: user, From: at, Sure: !unsure}
	if unsure {
		id = full
	} else if at == c.s.self.Host {
		p.From = ""
	}
	c.people[id] = p
	return id
}

func (c crowd) ids(names []string) []string {
	var out []string
	for _, n := range first(names, 200) {
		if id := c.id(n); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func (c crowd) rows(list []wire.StackRow) []pull.StackRow {
	var out []pull.StackRow
	for _, r := range first(list, 200) {
		if r.Number < 1 {
			continue
		}
		x := pull.StackRow{Number: r.Number, Title: clean.Line(r.Title, 256), State: state(r.State), Verdicts: map[string]string{}}
		for name, v := range r.Verdicts {
			if id := c.id(name); id != "" && verdict(v) && len(x.Verdicts) < 200 {
				x.Verdicts[id] = v
			}
		}
		out = append(out, x)
	}
	return out
}

func verdict(s string) bool { return s == pull.Approve || s == pull.RequestChanges }

func place(p wire.Place) (pull.Place, bool) {
	out := pull.Place{Path: p.Path, Old: p.Side == "old", Start: p.Start, End: p.End, Outdated: p.Outdated}
	return out, clean.Path(p.Path) && p.Start > 0 && p.End >= p.Start
}

func words(list []string, n int) []string {
	var out []string
	for _, s := range first(list, 200) {
		if s = clean.Line(s, n); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func text(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func (s *Service) pull(ctx context.Context, r *Repo, number int64) (*wire.FullPull, error) {
	p, err := get[wire.FullPull](ctx, s, r.host, r.path+"/pulls/"+strconv.FormatInt(number, 10)+"?view=1")
	if err != nil {
		return nil, err
	}
	if p.Number != number || !oidRE.MatchString(p.Head) || !oidRE.MatchString(p.Base) {
		return nil, silent(r.host)
	}
	if p.View == nil { // an older Cast
		p.View = &wire.PullView{Revisions: []wire.Revision{{Base: p.Base, Head: p.Head, Author: p.Author, CreatedAt: p.UpdatedAt}}}
		for _, c := range p.Comments {
			e := wire.Event{ID: c.ID, Type: "comment", Author: c.Author, CreatedAt: c.CreatedAt, Revision: 1, Body: c.Body, ReplyTo: c.ReplyTo, Edited: c.Edited, Deleted: c.Deleted}
			if c.Path != "" {
				e.On = &wire.Place{Path: c.Path, Side: c.Side, Start: c.Start, End: c.End}
			}
			p.View.Timeline = append(p.View.Timeline, e)
		}
		for _, v := range p.Reviews {
			p.View.Timeline = append(p.View.Timeline, wire.Event{ID: v.ID, Type: "review", Author: v.Author, CreatedAt: v.CreatedAt, Revision: 1, Body: v.Body, Verdict: v.Verdict})
		}
		slices.SortStableFunc(p.View.Timeline, func(a, b wire.Event) int { return int(clean.Time(a.CreatedAt) - clean.Time(b.CreatedAt)) })
	}
	return p, nil
}

func (s *Service) Pull(ctx context.Context, r *Repo, number int64) (*pull.View, error) {
	p, err := s.pull(ctx, r, number)
	if err != nil {
		return nil, err
	}
	in, who := p.View, crowd{s, r.host, map[string]pull.Person{}}
	out := &pull.View{
		Pull: &pull.Pull{
			ID: strconv.FormatInt(number, 10), Number: number, Author: who.id(p.Author), Keeper: who.id(in.Keeper), Title: clean.Line(p.Title, 256), Body: text(p.Body),
			Target: clean.Line(p.Target, 200), Source: clean.Line(p.Source, 200), State: state(p.State), Created: clean.Time(p.CreatedAt), Updated: clean.Time(p.UpdatedAt),
			Assignees: who.ids(p.Assignees), Requested: who.ids(p.Reviewers), Unreadable: p.Unsupported,
		},
		Stack: who.rows(in.Rows), Past: who.rows(in.Past), InStack: in.InStack, People: who.people, Commits: commits(p.Commits), More: in.More,
		Places: map[string]pull.Place{}, Problem: clean.Line(in.Problem, 500), Conflicts: words(p.Conflicts, 500), Mergeable: p.Mergeable, CheckNote: clean.Line(in.Note, 500),
		Approval: pull.Approval{Number: number, Rule: max(in.Approval.Rule, 0), Need: max(in.Approval.Need, 0), Have: max(in.Approval.Have, 0), Objected: in.Approval.Objected},
		Checks:   checks(p.Checks), Missing: words(p.Missing, 500), Behind: in.Behind, Below: clean.Line(in.Below, 200),
	}
	for _, b := range first(in.Branches, browse.MaxBranches) {
		if clean.Branch(b) {
			out.Branches = append(out.Branches, b)
		}
	}
	if p.FromFork {
		out.From = "fork"
	}
	if owner, name, ok := strings.Cut(p.Fork, "/"); ok && nameRE.MatchString(name) {
		if full := s.fullName(owner, r.host); full != "" && full[0] != '?' {
			out.Fork = s.local(full) + "/" + name
		}
	}
	for _, v := range first(in.Revisions, maxRows) {
		if !oidRE.MatchString(v.Base) || !oidRE.MatchString(v.Head) {
			return nil, silent(r.host)
		}
		out.Revisions = append(out.Revisions, pull.Revision{Base: v.Base, Head: v.Head, Match: clean.Line(v.Match, 20), Actor: who.id(v.Author), At: clean.Time(v.CreatedAt)})
	}
	if len(out.Revisions) == 0 {
		return nil, silent(r.host)
	}
	if oidRE.MatchString(p.MergedAs) {
		out.MergedAs = p.MergedAs
	}
	for id, pl := range in.Places {
		if at, ok := place(pl); ok && idRE.MatchString(id) {
			out.Places[id] = at
		}
	}
	top := map[string]bool{}
	for _, e := range first(in.Timeline, maxRows) {
		it, ok := item(e, who, len(out.Revisions))
		if !ok || it.Type == "merge" && out.MergedAs == "" {
			continue
		}
		if it.ReplyTo != "" && !top[it.ReplyTo] {
			it.ReplyTo = "" // rather than hiding it
		}
		if it.Location != nil {
			if _, ok := out.Places[it.ID]; !ok {
				out.Places[it.ID] = pull.Place{Path: it.Location.Path, Old: it.Location.Side == "old", Start: it.Location.Start, End: it.Location.End, Outdated: true}
			}
		}
		if it.Type == "comment" && it.ReplyTo == "" {
			top[it.ID] = true
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func item(e wire.Event, who crowd, revisions int) (pull.Item, bool) {
	it := pull.Item{ID: e.ID, Type: e.Type, Actor: who.id(e.Author), At: clean.Time(e.CreatedAt), Revision: min(max(e.Revision, 1), revisions), Edited: e.Edited}
	if !idRE.MatchString(e.ID) {
		return it, false
	}
	switch e.Type {
	case "comment":
		it.Body, it.ReplyTo, it.Deleted, it.Hidden = text(e.Body), e.ReplyTo, e.Deleted, e.Hidden
		if e.On != nil {
			if p, ok := place(*e.On); ok {
				it.Location = &pull.Location{Path: p.Path, Side: map[bool]string{true: "old", false: "new"}[p.Old], Start: p.Start, End: p.End}
			}
		}
	case "review":
		it.Body, it.Verdict, it.Hidden = text(e.Body), e.Verdict, e.Hidden
		return it, verdict(e.Verdict)
	case "revision":
		it.Match = clean.Line(e.Match, 20)
	case "state":
		it.State, it.Reason = state(e.State), clean.Line(e.Reason, 20)
	case "merge":
		it.Method = clean.Line(e.Method, 20)
	case "assign", "request":
		it.Added, it.Removed, it.Reason = who.ids(e.Added), who.ids(e.Removed), clean.Line(e.Reason, 20)
		return it, len(it.Added)+len(it.Removed) > 0
	case "edit":
	default:
		return it, false
	}
	return it, true
}

// PullFiles is what a revision changes, or what changed since an older one.
func (s *Service) PullFiles(ctx context.Context, r *Repo, number int64, rev, from int) (*pull.Changes, error) {
	v, err := s.Pull(ctx, r, number)
	if err != nil {
		return nil, err
	}
	if rev == 0 {
		rev = len(v.Revisions)
	}
	if rev < 1 || rev > len(v.Revisions) || from < 0 || from >= rev {
		return nil, fail.ErrNotFound
	}
	q := url.Values{"view": {"1"}}
	if rev < len(v.Revisions) || from > 0 {
		q.Set("revision", strconv.Itoa(rev))
	}
	if from > 0 {
		q.Set("from", strconv.Itoa(from))
	}
	f, err := get[wire.PullFiles](ctx, s, r.host, r.path+"/pulls/"+strconv.FormatInt(number, 10)+"/files?"+q.Encode())
	if err != nil {
		return nil, err
	}
	out := &pull.Changes{View: v, Revision: rev, From: from, Files: files(f.Files), Markers: words(f.Markers, 500), TooLarge: f.TooLarge}
	for _, t := range first(f.Threads, maxRows) {
		it, at := v.Item(t.Comment), pull.Place{}
		ok := it != nil && it.Location != nil && it.ReplyTo == ""
		if ok {
			at, ok = place(t.Place)
		}
		if !ok {
			continue
		}
		x := pull.Thread{Item: it, Place: at, Inline: t.Inline}
		for i := range v.Items {
			if v.Items[i].ReplyTo == it.ID {
				x.Replies = append(x.Replies, &v.Items[i])
			}
		}
		out.Threads = append(out.Threads, x)
	}
	return out, nil
}

// PullCommit is a commit of a push request, which may be on no branch there.
func (s *Service) PullCommit(ctx context.Context, r *Repo, number int64, oid string) (*pull.View, *browse.Change, error) {
	if !oidRE.MatchString(oid) {
		return nil, nil, fail.ErrNotFound
	}
	v, err := s.Pull(ctx, r, number)
	if err != nil {
		return nil, nil, err
	}
	c, err := get[wire.FullCommit](ctx, s, r.host, r.path+"/pulls/"+strconv.FormatInt(number, 10)+"/commits/"+oid)
	if err != nil {
		return nil, nil, err
	}
	x, err := change(r, c, oid)
	return v, x, err
}

// Stacks are the open ones, newest first.
func (s *Service) Stacks(ctx context.Context, r *Repo) ([]pull.StackListed, error) {
	list, err := get[wire.Stacks](ctx, s, r.host, r.path+"/stacks")
	if err != nil {
		return nil, newer(err, r.host)
	}
	who := crowd{s, r.host, map[string]pull.Person{}}
	var out []pull.StackListed
	for _, st := range first(list.Stacks, 200) {
		if rows := who.rows(st.Pulls); len(rows) > 0 {
			out = append(out, pull.StackListed{Target: clean.Line(st.Target, 200), Source: clean.Line(st.Source, 200), AuthorName: s.local(s.fullName(st.Author, r.host)), Rows: rows, UpdatedAt: clean.Time(st.UpdatedAt)})
		}
	}
	return out, nil
}
