package pull

import (
	"context"
	"errors"
	"maps"
	"slices"

	"database/sql"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

const ListSize = 50

type Listed struct {
	dbq.ListPullsRow
	AuthorName string
	Checks     string // state of all, or empty without any
}

// List returns open or closed pull requests, newest first.
func (s *Service) List(ctx context.Context, r *repo.Repo, open bool, before int64) ([]Listed, error) {
	n := int64(0)
	if open {
		n = 1
	}
	if before <= 0 {
		before = 1 << 60
	}
	rows, err := s.db.Read().ListPulls(ctx, dbq.ListPullsParams{RepoID: r.ID, Open: n, Before: before, N: ListSize})
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, row := range rows {
		ids[row.AuthorID] = true
	}
	names, err := s.people(ctx, ids)
	if err != nil {
		return nil, err
	}
	heads := make([]string, len(rows))
	for i, row := range rows {
		heads[i] = row.Head
	}
	states, err := s.CheckStates(ctx, r.ID, heads...)
	var out []Listed
	for _, row := range rows {
		out = append(out, Listed{row, names[row.AuthorID].Full(), states[row.Head]})
	}
	return out, err
}

// StackListed is an open stack in a list.
type StackListed struct {
	Target, Source string
	AuthorName     string
	Rows           []StackRow // bottom first
	UpdatedAt      int64
}

// Stacks lists the newest open stacks.
func (s *Service) Stacks(ctx context.Context, r *repo.Repo) ([]StackListed, error) {
	stacks, err := s.db.Read().OpenStacks(ctx, r.ID)
	if err != nil || len(stacks) == 0 {
		return nil, err
	}
	rows, err := s.db.Read().PullsInOpenStacks(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	pulls, ids := map[string]dbq.PullsInOpenStacksRow{}, map[string]bool{}
	for _, p := range rows {
		pulls[p.ID], ids[p.AuthorID] = p, true
	}
	names, err := s.people(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []StackListed
	for _, row := range stacks {
		st, err := loadStack(row)
		if err != nil {
			return nil, err
		}
		l := StackListed{Target: st.Target, Source: st.Source}
		for _, e := range st.Entries {
			if p, ok := pulls[e.Pull]; ok {
				l.Rows = append(l.Rows, StackRow{Number: p.Number, Title: p.Title, State: p.State})
				l.AuthorName, l.UpdatedAt = names[p.AuthorID].Full(), max(l.UpdatedAt, p.UpdatedAt)
			}
		}
		if len(l.Rows) > 0 {
			out = append(out, l)
		}
	}
	return out, nil
}

// Proposal is what a new pull request would contain.
type Proposal struct {
	Repos          []string // full names of those the reader can offer branches of
	From           string   // one of them
	Sources        []string // its branches
	Branches       []string
	Source, Target string
	Commits        []gitobj.Commit
	More           bool
	Title, Body    string
	Problem        string // why it cannot be opened
	StackProblem   string // why it cannot be opened as a stack
}

// Propose previews a pull request. Without a source it only lists branches,
// and without anywhere to take them from, not even those.
func (s *Service) Propose(ctx context.Context, a repo.Actor, r *repo.Repo, fork, source, target string) (*Proposal, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	pr := &Proposal{Source: source, Target: target}
	var err error
	if pr.Repos, err = s.repos.Relatives(ctx, a, r); err != nil {
		return nil, err
	}
	if r.Access >= repo.Write {
		pr.Repos = append([]string{r.Path()}, pr.Repos...)
	}
	if len(pr.Repos) == 0 {
		return pr, nil
	}
	if fork == "" {
		fork = pr.Repos[0]
	}
	from, err := s.from(ctx, a, r, fork)
	if err != nil {
		return nil, err
	}
	pr.From = r.Path()
	if from != "" {
		pr.From = fork
		ctx = repo.WithObjectsOf(ctx, from) // to compare without copying
	}
	branches, err := s.branches(ctx, r.ID)
	if err != nil {
		return nil, busy(ctx, err)
	}
	theirs, err := s.sources(ctx, r.ID, from)
	if err != nil {
		return nil, busy(ctx, err)
	}
	pr.Branches, pr.Sources = slices.Sorted(maps.Keys(branches)), slices.Sorted(maps.Keys(theirs))
	if target == "" {
		for _, b := range []string{"main", "master", "trunk"} {
			if branches[b] != "" {
				pr.Target = b
				break
			}
		}
	}
	if source == "" {
		return pr, nil
	}
	err = s.propose(ctx, r.ID, from, pr)
	var inv fail.Invalid
	if errors.As(err, &inv) {
		pr.Problem, err = inv.Error(), nil
	}
	return pr, busy(ctx, err)
}

func (s *Service) propose(ctx context.Context, repoID, from string, pr *Proposal) error {
	head, onto, err := s.tips(ctx, repoID, from, pr.Source, pr.Target)
	if err != nil {
		return err
	}
	if err := s.free(ctx, repoID, from, pr.Source); err != nil {
		return err
	}
	return s.describe(ctx, repoID, onto, head, pr)
}

func (s *Service) describe(ctx context.Context, repoID, onto, head string, pr *Proposal) error {
	base, err := s.mergeBase(ctx, repoID, onto, head)
	if err != nil {
		return err
	}
	if base == "" {
		return errUnrelated
	}
	if pr.Commits, pr.More, err = s.commits(ctx, repoID, base, head, MaxCommits); err != nil {
		return err
	}
	if len(pr.Commits) == 0 {
		return fail.Invalidf("%s has no commits that %s does not have already.", pr.Source, pr.Target)
	}
	pr.Title = cut(pr.Source, maxTitle)
	if len(pr.Commits) == 1 {
		pr.Title, pr.Body = message(pr.Commits[0])
	}
	_, err = s.series(ctx, repoID, onto, head)
	var inv fail.Invalid
	if errors.As(err, &inv) {
		pr.StackProblem, err = inv.Error(), nil
	}
	return err
}

// StackRow is one line of a stack overview, bottom first.
type StackRow struct {
	Number   int64
	Title    string
	State    string
	Verdicts map[string]string
}

// View is a pull request with everything its pages show.
type View struct {
	*Pull
	Stack     []StackRow // open entries, bottom first; empty without a stack
	Past      []StackRow // merged or dropped entries of the same stack
	InStack   bool
	People    map[string]Person
	Commits   []gitobj.Commit
	More      bool
	Places    map[string]Place // by comment, in the current revision
	Problem   string           // why the last push could not be applied
	Conflicts []string         // with the target branch
	Mergeable bool             // the check ran and found no conflicts
	CheckNote string           // why the check did not run
	Approval  Approval         // of this one
	Checks    []Check          // of the newest revision, and those it still needs
	Missing   []string         // approvals and checks that a merge still needs, here and below in the stack
	Known     map[string]bool  // names in the text that lead to a profile
	Branches  []string         // possible targets
	Above     []StackRow       // open push requests that build on the branch of this one
	Behind    bool             // the stack can move onto newer commits of its target
	Below     string           // the target branch was merged into this one, so this can move there
	Fork      string           // full name of the repo it comes from, if that is another one the reader can see
}

// Person is never empty, also for someone whose account is gone.
func (v *View) Person(id string) Person {
	if p, ok := v.People[id]; ok {
		return p
	}
	return Person{Name: "deleted user"}
}

// Get loads a pull request. checks also compares it with its target branch,
// which costs Git processes the first time.
func (s *Service) Get(ctx context.Context, a repo.Actor, r *repo.Repo, number int64) (*View, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	v, err := s.get(ctx, a, r, number)
	return v, busy(ctx, err)
}

func (s *Service) get(ctx context.Context, a repo.Actor, r *repo.Repo, number int64) (*View, error) {
	p, stackID, err := s.byNumber(ctx, r.ID, number)
	if err != nil {
		return nil, err
	}
	v := &View{Pull: p, InStack: stackID != "", Places: map[string]Place{}}
	if err := s.hide(ctx, r.ID, p); err != nil {
		return nil, err
	}
	names, err := s.repos.Names(ctx, a, p.From)
	if err != nil {
		return nil, err
	}
	v.Fork = forkName(names, p.From)
	ids := map[string]bool{p.Author: true}
	for _, it := range p.Items {
		ids[it.Actor] = true
		for _, u := range slices.Concat(it.Added, it.Removed) {
			ids[u] = true
		}
	}
	for _, u := range slices.Concat(p.Assignees, p.Requested) {
		ids[u] = true
	}
	if v.Known, err = s.known(ctx, a, p); err != nil {
		return nil, err
	}
	st, err := s.stackByID(ctx, r.ID, stackID)
	if err != nil {
		return nil, err
	}
	object := p.ID
	if st != nil {
		object = st.ID
		if err := s.overview(ctx, r.ID, st, v, ids); err != nil {
			return nil, err
		}
	}
	if v.People, err = s.people(ctx, ids); err != nil {
		return nil, err
	}
	if err := Warn(ctx, s.db.Read(), a.UserID, v.People); err != nil {
		return nil, err
	}
	if v.Problem, err = s.problem(ctx, r.ID, object); err != nil {
		return nil, err
	}
	if len(p.Revisions) == 0 { // written by a newer version
		return v, nil
	}
	last := p.Last()
	v.Commits, v.More, err = s.commits(ctx, r.ID, last.Base, last.Head, MaxCommits)
	if err != nil && !errors.Is(err, errTooLarge) {
		return nil, err
	}
	for _, it := range p.Items {
		if it.Location != nil && !it.Deleted {
			if v.Places[it.ID], err = s.place(ctx, r.ID, *it.Location, last); err != nil {
				return nil, err
			}
		}
	}
	if p.State == Open {
		if err := s.checkApprovals(ctx, r.ID, st, v); err != nil {
			return nil, err
		}
		return v, s.check(ctx, r.ID, st, v)
	}
	return v, nil
}

// hide leaves out the comments that the staff of this Cast took down.
func (s *Service) hide(ctx context.Context, repoID string, p *Pull) error {
	ids, err := s.db.Read().HiddenComments(ctx, repoID)
	for _, id := range ids {
		if it := p.Item(id); it != nil && !it.Deleted {
			// What a review decided still counts.
			it.Body, it.Mentions, it.Deleted, it.Hidden = "", nil, it.Type == "comment", true
		}
	}
	return err
}

// problem says why the last push to a pull request or stack was not applied.
func (s *Service) problem(ctx context.Context, repoID, object string) (string, error) {
	msg, err := s.db.Read().PullProblem(ctx, dbq.PullProblemParams{RepoID: repoID, ObjectID: object})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return msg, err
}

func (s *Service) overview(ctx context.Context, repoID string, st *Stack, v *View, ids map[string]bool) error {
	row := func(id string) (StackRow, error) {
		p := v.Pull
		if id != p.ID {
			var err error
			if p, err = s.byID(ctx, repoID, id); err != nil {
				return StackRow{}, err
			}
		}
		out := StackRow{Number: p.Number, Title: p.Title, State: p.State, Verdicts: p.Verdicts()}
		for u := range out.Verdicts {
			ids[u] = true
		}
		return out, nil
	}
	for _, e := range st.Entries {
		x, err := row(e.Pull)
		if err != nil {
			return err
		}
		v.Stack = append(v.Stack, x)
	}
	for _, id := range st.Known {
		if st.position(id) < 0 {
			x, err := row(id)
			if err != nil {
				return err
			}
			v.Past = append(v.Past, x)
		}
	}
	slices.SortFunc(v.Past, func(a, b StackRow) int { return int(a.Number - b.Number) })
	return nil
}

func (s *Service) checkApprovals(ctx context.Context, repoID string, st *Stack, v *View) error {
	rules, err := s.repos.Rules(ctx, repoID)
	if err != nil || v.Unreadable {
		return err
	}
	var missing []string
	if v.Checks, missing, err = s.checksOn(ctx, repoID, rules, v.Pull); err != nil || !repo.Guarded(rules, v.Target) {
		return err
	}
	below, err := s.upTo(ctx, repoID, st, v.Pull)
	if err != nil {
		return err
	}
	for _, p := range below {
		a, err := s.approval(ctx, repoID, rules, p)
		if err != nil {
			return err
		}
		if !a.OK() {
			v.Missing = append(v.Missing, a.Missing())
		}
		if p == v.Pull {
			v.Approval = a
			v.Missing = append(v.Missing, missing...)
			continue
		}
		if _, missing, err := s.checksOn(ctx, repoID, rules, p); err != nil {
			return err
		} else {
			v.Missing = append(v.Missing, missing...)
		}
	}
	return nil
}

// check looks for conflicts with the target branch. In a stack it covers
// everything below too, because that is what a merge would bring in.
func (s *Service) check(ctx context.Context, repoID string, st *Stack, v *View) error {
	branches, err := s.branches(ctx, repoID)
	if err != nil {
		return err
	}
	for b := range branches {
		if b != v.Source || v.From != "" {
			v.Branches = append(v.Branches, b)
		}
	}
	slices.Sort(v.Branches)
	if st == nil {
		below, err := s.merged(ctx, repoID, v.Pull, branches)
		if err != nil {
			return err
		}
		if below != nil {
			v.Below = below.Target
		}
		if v.Above, err = s.above(ctx, repoID, v.Pull); err != nil {
			return err
		}
	}
	target := branches[v.Target]
	if target == "" {
		v.CheckNote = "The target branch no longer exists."
		return nil
	}
	head := v.Last().Head
	known := head
	base := ""
	if st != nil && len(st.Entries) > 0 {
		known = st.Head()
		bottom, err := s.commit(ctx, repoID, st.Entries[0].Commit)
		if err != nil {
			return err
		}
		base = bottom.Parents()[0]
		v.Behind = base != target && st.From == "" && branches[st.Source] == known
	} else if base, err = s.mergeBase(ctx, repoID, target, head); err != nil {
		return err
	}
	if tip := branches[v.Source]; v.From == "" && tip != "" && tip != known && v.Problem == "" {
		v.CheckNote = "A push to this branch is still being processed. Reload the page in a moment."
		return nil
	}
	switch base {
	case "":
		v.CheckNote = errUnrelated.Error()
		return nil
	case head:
		v.CheckNote = "The target branch already contains these changes."
		return nil
	}
	m, err := s.mergeTree(ctx, repoID, base, target, head)
	v.Conflicts, v.Mergeable = m.conflicts, err == nil && len(m.conflicts) == 0
	return err
}

// Changes is a diff to show: of one revision, or between two.
type Changes struct {
	*View
	Revision int // the one shown
	From     int // the older one of an interdiff, or 0
	Files    []diff.File
	Markers  []string // files where the interdiff contains conflict markers
	Rebased  bool     // Files can also have changes of the target branch; only from Tangled
	TooLarge bool
	Threads  []Thread
}

// Thread is a line comment with its replies.
type Thread struct {
	Item    *Item
	Place   Place
	Replies []*Item
	Inline  bool // Files shows its lines
}

func (s *Service) Changes(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, rev, from int) (*Changes, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	c, err := s.changes(ctx, a, r, number, rev, from)
	return c, busy(ctx, err)
}

func (s *Service) changes(ctx context.Context, a repo.Actor, r *repo.Repo, number int64, rev, from int) (*Changes, error) {
	v, err := s.get(ctx, a, r, number)
	if err != nil {
		return nil, err
	}
	n := len(v.Revisions)
	if rev == 0 {
		rev = n
	}
	if rev < 1 || rev > n || from < 0 || from >= rev {
		return nil, fail.ErrNotFound
	}
	c := &Changes{View: v, Revision: rev, From: from}
	to := v.Revisions[rev-1]
	if from > 0 {
		c.Files, c.Markers, err = s.interdiff(ctx, r.ID, v.Revisions[from-1], to)
	} else {
		c.Files, err = s.diff(ctx, r.ID, to.Base, to.Head, contextSize)
	}
	if errors.Is(err, errTooLarge) {
		c.TooLarge, err = true, nil
	}
	if err != nil {
		return nil, err
	}
	byID := map[string]int{}
	for i := range v.Items {
		it := &v.Items[i]
		if it.Type != "comment" {
			continue
		}
		if at, ok := byID[it.ReplyTo]; ok && it.ReplyTo != "" {
			c.Threads[at].Replies = append(c.Threads[at].Replies, it)
			continue
		}
		if it.Location == nil {
			continue
		}
		t := Thread{Item: it}
		if t.Place, err = s.place(ctx, r.ID, *it.Location, to); err != nil {
			return nil, err
		}
		if !t.Place.Outdated && !(from > 0 && t.Place.Old) { // the old side of an interdiff is not the base
			t.Inline = Shown(c.Files, &LineRef{Path: t.Place.Path, Old: t.Place.Old, Start: t.Place.Start, End: t.Place.End})
		}
		byID[it.ID] = len(c.Threads)
		c.Threads = append(c.Threads, t)
	}
	return c, nil
}
