package tangled

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/pull"
)

// Pull requests on Tangled become what a page about a push request here shows.
// They are records of the repo, which its knot writes: a ticket, patches for it
// that are called rounds and are revisions here, and comments. Issues are
// tickets without a patch, and share the numbers.

// Host stands for Tangled where others have the name of a Cast. It has no dot,
// so no Cast can have it.
const Host = "tangled"

const (
	ticketKind  = "org.tangled.track.ticket"
	commentKind = "org.tangled.feed.comment"

	maxRounds   = 200
	maxComments = 500 // shown of one push request
	maxPeople   = 60  // whose names are looked up for a page
	maxCommits  = 100
	namesIn     = 6 * time.Second // time to look up names; those left are DIDs
)

var (
	keyRE    = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)
	cursorRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
)

type words struct {
	Text string `json:"text"`
}

func text(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func (r *Repo) ticket(number int64) string {
	return "at://" + r.ID + "/" + ticketKind + "/" + strconv.FormatInt(number, 10)
}

func numberOf(key string) int64 {
	n, err := strconv.ParseInt(key, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != key {
		return 0
	}
	return n
}

func stateOf(s string) string {
	switch s {
	case "completed":
		return pull.Merged
	case "closed":
		return pull.Closed
	}
	return pull.Open
}

// age is for answers about push requests. It changes when someone here changes
// one of the repo, so that they see it at once.
func (s *Service) age(r *Repo) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Unix()/int64(fresh.Seconds()) + s.turns[r.ID]<<40
}

func (s *Service) changed(r *Repo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.turns) > 1000 {
		clear(s.turns)
	}
	s.turns[r.ID] = max(s.turns[r.ID], time.Now().Unix()&0xffff) + 1
}

func about[T any](ctx context.Context, s *Service, r *Repo, method string, q url.Values, _ *T) (*T, error) {
	return get[T](ctx, s, Index, "org.tangled."+method, q, s.age(r))
}

// crowd are the people of a page, by DID.
type crowd struct {
	s      *Service
	people map[string]pull.Person
}

func (c crowd) id(did string) string {
	if !c.s.people.ValidDID(did) {
		return ""
	}
	if _, ok := c.people[did]; !ok {
		c.people[did] = pull.Person{Name: did, From: Host, Sure: true}
	}
	return did
}

func (c crowd) ids(list []string) []string {
	var out []string
	for _, did := range first(list, 100) {
		if did = c.id(did); did != "" {
			out = append(out, did)
		}
	}
	return out
}

// names looks up what people are called.
func (c crowd) names(ctx context.Context) {
	var dids []string
	for did, p := range c.people {
		if p.Name == did {
			dids = append(dids, did)
		}
	}
	slices.Sort(dids)
	found := c.s.names(ctx, first(dids, maxPeople))
	for did, name := range found {
		p := c.people[did]
		p.Name = name
		c.people[did] = p
	}
}

func (s *Service) names(ctx context.Context, dids []string) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, namesIn)
	defer cancel()
	var mu sync.Mutex
	out := map[string]string{}
	each(len(dids), 10, func(i int) error {
		name := s.nameOf(ctx, dids[i])
		mu.Lock()
		defer mu.Unlock()
		out[dids[i]] = name
		return nil
	})
	return out
}

// Pulls lists push requests, newest first. older leads to the next ones.
func (s *Service) Pulls(ctx context.Context, r *Repo, open bool, cursor string) (list []pull.Listed, older string, err error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	q := url.Values{"subject": {r.ID}, "limit": {strconv.Itoa(pull.ListSize)}}
	if open {
		q.Set("status", "open")
	}
	if cursor != "" {
		if !cursorRE.MatchString(cursor) {
			return nil, "", fail.ErrNotFound
		}
		q.Set("cursor", cursor)
	}
	page, err := about(ctx, s, r, "repo.listPulls", q, (*struct {
		Items []struct {
			URI    string `json:"uri"`
			Author string `json:"author"`
			State  string `json:"state"`
			Value  struct {
				Title     words  `json:"title"`
				Target    string `json:"targetBranch"`
				CreatedAt string `json:"createdAt"`
			} `json:"value"`
		} `json:"items"`
		Cursor string `json:"cursor"`
	})(nil))
	if missing(err) {
		return nil, "", nil
	} else if err != nil {
		return nil, "", err
	}
	var dids []string
	for _, p := range first(page.Items, pull.ListSize) {
		key, ok := strings.CutPrefix(p.URI, "at://"+r.ID+"/"+ticketKind+"/")
		state, n := stateOf(p.State), numberOf(key)
		if !ok || n == 0 || (state == pull.Open) != open || !s.people.ValidDID(p.Author) {
			continue
		}
		list = append(list, pull.Listed{ListPullsRow: dbq.ListPullsRow{Number: n, Title: title(p.Value.Title), State: state, Target: clean.Line(p.Value.Target, 200), UpdatedAt: clean.Time(p.Value.CreatedAt)}, AuthorName: p.Author})
		if !slices.Contains(dids, p.Author) {
			dids = append(dids, p.Author)
		}
	}
	names := s.names(ctx, dids)
	for i := range list {
		list[i].AuthorName = names[list[i].AuthorName] + At
	}
	if len(page.Items) == pull.ListSize && page.Cursor != cursor && cursorRE.MatchString(page.Cursor) {
		older = page.Cursor
	}
	return list, older, nil
}

func title(w words) string {
	if s := clean.Line(w.Text, 256); s != "" {
		return s
	}
	return "(no title)"
}

type round struct {
	pull.Revision
	repo, branch string // where its commits come from
}

type wireComment struct {
	URI       string `json:"uri"`
	CID       string `json:"cid"`
	Editor    string `json:"editor"`
	Body      words  `json:"body"`
	CreatedAt string `json:"createdAt"`
}

type wireEvent struct {
	Type      string          `json:"$type"`
	Actor     string          `json:"actor"`
	CreatedAt string          `json:"createdAt"`
	State     string          `json:"state"`
	Added     json.RawMessage `json:"added"`
	Removed   json.RawMessage `json:"removed"`
}

// people reads a list of DIDs, or of one, or of what has one.
func people(raw json.RawMessage) []string {
	if list, ok := decode[[]json.RawMessage](raw); ok {
		var out []string
		for _, v := range first(list, 100) {
			out = append(out, people(v)...)
		}
		return out
	}
	if did, ok := decode[string](raw); ok {
		return []string{did}
	}
	v, _ := decode[struct {
		DID string `json:"did"`
	}](raw)
	return []string{v.DID}
}

func (s *Service) rounds(ctx context.Context, r *Repo, number int64) ([]round, error) {
	list, err := about(ctx, s, r, "temp.review.listPatches", url.Values{"ticket": {r.ticket(number)}, "order": {"asc"}, "limit": {"100"}}, (*struct {
		Items []struct {
			Value struct {
				Base struct {
					OID string `json:"oid"`
				} `json:"base"`
				Head struct {
					OID string `json:"oid"`
				} `json:"head"`
				Source struct {
					Repo   string `json:"repo"`
					Branch string `json:"branch"`
				} `json:"source"`
				CreatedAt string `json:"createdAt"`
				Editor    string `json:"x-tngl-editor"`
			} `json:"value"`
		} `json:"items"`
	})(nil))
	if err != nil {
		return nil, err
	}
	var out []round
	for _, p := range first(list.Items, maxRounds) {
		v := p.Value
		if !oidRE.MatchString(v.Base.OID) || !oidRE.MatchString(v.Head.OID) {
			return nil, errSilent
		}
		x := round{Revision: pull.Revision{Base: v.Base.OID, Head: v.Head.OID, Actor: v.Editor, At: clean.Time(v.CreatedAt)}, repo: r.ID, branch: clean.Line(v.Source.Branch, 200)}
		if s.people.ValidDID(v.Source.Repo) {
			x.repo = v.Source.Repo
		}
		out = append(out, x)
	}
	if len(out) == 0 { // it is an issue
		return nil, fail.ErrNotFound
	}
	return out, nil
}

func (s *Service) comments(ctx context.Context, r *Repo, number int64) ([]wireComment, error) {
	var out []wireComment
	cursor := ""
	for len(out) < maxComments {
		q := url.Values{"subject": {r.ticket(number)}, "order": {"asc"}, "limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		page, err := about(ctx, s, r, "feed.listComments", q, (*struct {
			Items  []wireComment `json:"items"`
			Cursor string        `json:"cursor"`
		})(nil))
		if missing(err) {
			break
		} else if err != nil {
			return nil, err
		}
		out = append(out, first(page.Items, 100)...)
		if len(page.Items) < 100 || page.Cursor == "" || page.Cursor == cursor {
			break
		}
		cursor = page.Cursor
	}
	return out, nil
}

// lineRE is how a comment on Tangled says that it is about some lines: it
// starts with a link to them. Versions start at 0 there.
var lineRE = regexp.MustCompile("^\\[`[^`\\n]+`\\]\\(<https://tangled\\.org/[^/\\s<>]+/[^/\\s<>]+/pulls/([0-9]{1,18})/([0-9]{1,4})#file-([^<>\\n]+):([LR])([0-9]{1,7})(?:-([LR]?)([0-9]{1,7}))?>\\)\\s*")

// onLines takes such a link off. What it returns is nil for other comments,
// also for those about several places.
func onLines(body string, number int64, rounds int) (at *pull.Location, revision int, link, rest string) {
	m := lineRE.FindStringSubmatch(body)
	if m == nil || numberOf(m[1]) != number || m[6] != "" && m[6] != m[4] {
		return nil, 0, "", body
	}
	rest = body[len(m[0]):]
	version, _ := strconv.Atoi(m[2])
	start, _ := strconv.Atoi(m[5])
	end := start
	if m[7] != "" {
		end, _ = strconv.Atoi(m[7])
	}
	if version >= rounds || start < 1 || end < start || !clean.Path(m[3]) || strings.TrimSpace(rest) == "" || lineRE.MatchString(rest) {
		return nil, 0, "", body
	}
	return &pull.Location{Path: m[3], Side: map[string]string{"L": "old", "R": "new"}[m[4]], Start: start, End: end}, version + 1, m[0], rest
}

// linesLink is what onLines reads.
func linesLink(r *Repo, number int64, at *pull.LineRef) string {
	lines, side := strconv.Itoa(at.Start), "R"
	if at.End != at.Start {
		lines += "-" + strconv.Itoa(at.End)
	}
	if at.Old {
		side = "L"
	}
	return fmt.Sprintf("[`%s:%s`](<%s/pulls/%d/%d#file-%s:%s%s>) ", at.Path, lines, r.URL, number, at.Revision-1, at.Path, side, lines)
}

func (s *Service) Pull(ctx context.Context, r *Repo, number int64) (*pull.View, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	v, _, err := s.pull(ctx, r, number)
	return v, err
}

func (s *Service) pull(ctx context.Context, r *Repo, number int64) (*pull.View, []round, error) {
	if number < 1 {
		return nil, nil, fail.ErrNotFound
	}
	t, err := about(ctx, s, r, "track.getTicketView", url.Values{"uri": {r.ticket(number)}}, (*struct {
		URI    string `json:"uri"`
		Author struct {
			DID    string `json:"did"`
			Avatar string `json:"avatarCid"`
		} `json:"author"`
		Title     words           `json:"title"`
		Body      words           `json:"body"`
		State     string          `json:"state"`
		Target    string          `json:"targetBranch"`
		CreatedAt string          `json:"createdAt"`
		Assignees json.RawMessage `json:"assignees"`
	})(nil))
	if err != nil {
		return nil, nil, err
	}
	who := crowd{s, map[string]pull.Person{}}
	if t.URI != r.ticket(number) || who.id(t.Author.DID) == "" || !clean.Branch(t.Target) && t.Target != "" {
		return nil, nil, errSilent
	}
	if atproto.ValidCID(t.Author.Avatar) {
		p := who.people[t.Author.DID]
		p.Avatar = t.Author.DID + "/" + t.Author.Avatar
		who.people[t.Author.DID] = p
	}
	var rounds []round
	var said []wireComment
	var events []wireEvent
	err = each(3, 3, func(i int) (err error) {
		switch i {
		case 0:
			rounds, err = s.rounds(ctx, r, number)
		case 1:
			said, err = s.comments(ctx, r, number)
		case 2:
			list, err := about(ctx, s, r, "temp.track.listTicketEvents", url.Values{"ticket": {r.ticket(number)}}, (*struct {
				Events []wireEvent `json:"events"`
			})(nil))
			if missing(err) {
				return nil
			} else if err != nil {
				return err
			}
			events = first(list.Events, maxComments)
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	last := rounds[len(rounds)-1]
	p := &pull.Pull{
		ID: strconv.FormatInt(number, 10), Number: number, Author: t.Author.DID, Keeper: t.Author.DID, Title: title(t.Title), Body: text(t.Body.Text), Landed: true,
		Target: t.Target, Source: last.branch, State: stateOf(t.State), Created: clean.Time(t.CreatedAt), Updated: last.At, Assignees: who.ids(people(t.Assignees)),
	}
	v := &pull.View{Pull: p, People: who.people, Places: map[string]pull.Place{}}
	for i, x := range rounds {
		x.Actor = who.id(x.Actor)
		p.Revisions = append(p.Revisions, x.Revision)
		if i > 0 {
			p.Items = append(p.Items, pull.Item{ID: "round" + strconv.Itoa(i), Type: "revision", Actor: x.Actor, At: x.At, Revision: i + 1})
		}
	}
	at := func(when int64) int { // the revision that was the newest then
		n := 1
		for i, x := range rounds {
			if x.At <= when {
				n = i + 1
			}
		}
		return n
	}
	for _, c := range said {
		key, ok := strings.CutPrefix(c.URI, "at://"+r.ID+"/"+commentKind+"/")
		if !ok || !keyRE.MatchString(key) || who.id(c.Editor) == "" {
			continue
		}
		it := pull.Item{ID: key, Type: "comment", Actor: c.Editor, At: clean.Time(c.CreatedAt), Landed: true}
		it.Location, it.Revision, _, it.Body = onLines(text(c.Body.Text), number, len(rounds))
		if it.Location == nil {
			it.Revision = at(it.At)
		}
		p.Items = append(p.Items, it)
	}
	for i, e := range events {
		it := pull.Item{ID: "event" + strconv.Itoa(i), Actor: who.id(e.Actor), At: clean.Time(e.CreatedAt)}
		it.Revision = at(it.At)
		switch _, kind, _ := strings.Cut(e.Type, "#"); kind {
		case "eventStateChanged":
			it.Type, it.State = "state", stateOf(e.State)
		case "eventAssigned":
			it.Type, it.Added, it.Removed = "assign", who.ids(people(e.Added)), who.ids(people(e.Removed))
			if len(it.Added)+len(it.Removed) == 0 {
				continue
			}
		case "eventTitleChanged":
			it.Type = "edit"
		default:
			continue
		}
		p.Items = append(p.Items, it)
	}
	slices.SortStableFunc(p.Items, func(a, b pull.Item) int { return int(a.At - b.At) })
	err = each(5, 5, func(i int) (err error) {
		switch i {
		case 0:
			who.names(ctx)
		case 1:
			v.Commits, v.More, err = s.between(ctx, last)
			if missing(err) { // its source is gone
				err = nil
			}
		case 2:
			if last.repo != r.ID {
				p.From, v.Fork = "fork", s.fullName(ctx, last.repo)
			}
		case 3:
			if p.State == pull.Open {
				s.conflicts(ctx, r, last, v)
			}
		case 4:
			return s.places(ctx, r, rounds, len(rounds), p.Items, v.Places)
		}
		return err
	})
	return v, rounds, err
}

// places finds out where the lines of comments are in a revision.
func (s *Service) places(ctx context.Context, r *Repo, rounds []round, revision int, items []pull.Item, out map[string]pull.Place) error {
	const most = 12 // files to compare
	type file struct {
		path     string
		old      bool
		revision int
	}
	seen := map[file][]diff.File{}
	to := rounds[revision-1]
	for _, it := range items {
		if it.Location == nil {
			continue
		}
		l := it.Location
		at := pull.Place{Path: l.Path, Old: l.Side == "old", Start: l.Start, End: l.End}
		was := rounds[it.Revision-1]
		if it.Revision == revision || at.Old && was.Base == to.Base || !at.Old && was.Head == to.Head {
			out[it.ID] = at
			continue
		}
		f := file{l.Path, at.Old, it.Revision}
		files, ok := seen[f]
		if !ok && len(seen) < most {
			from, commit, till, now := was.repo, was.Head, to.repo, to.Head
			if at.Old {
				from, commit, till, now = r.ID, was.Base, r.ID, to.Base
			}
			a, err := s.wide(ctx, from, commit, side{Path: l.Path})
			b, err2 := s.wide(ctx, till, now, side{Path: l.Path})
			if err == nil && err2 == nil {
				files, ok = []diff.File{diff.Make(a, b)}, true
				if string(a.Data) == string(b.Data) {
					files = []diff.File{}
				}
			}
			seen[f] = files
		}
		path, start, end := "", 0, 0
		if ok && files != nil {
			path, start, end, ok = diff.Follow(files, at.Path, at.Start, at.End)
		} else {
			ok = false
		}
		if at.Outdated = !ok; ok {
			at.Path, at.Start, at.End = path, start, end
		}
		out[it.ID] = at
	}
	return ctx.Err()
}

// fullName of a repo is like sam.example.com@tangled/kelp. It is empty if it
// cannot be found out.
func (s *Service) fullName(ctx context.Context, did string) string {
	list, err := index[manifests](ctx, s, "repo.getReposByRepoDids", url.Values{"dids": {did}})
	if err != nil {
		return ""
	}
	for _, m := range first(list.Items, 10) {
		if row, ok := s.row(m); ok && row.ID == did && s.people.ValidDID(m.Value.Declaration.Owner) {
			return s.nameOf(ctx, m.Value.Declaration.Owner) + At + "/" + row.Name
		}
	}
	return ""
}

// between lists the commits of a round, newest first. The knot of the target
// does not have those of a fork, but the index has both.
func (s *Service) between(ctx context.Context, x round) (list []gitobj.Commit, more bool, err error) {
	page, err := get[struct {
		Commits []wireCommit `json:"commits"`
	}](ctx, s, Index, "org.tangled.temp.git.listCommits", url.Values{"repos": {x.repo}, "ranges": {x.Base + ".." + x.Head}, "limit": {strconv.Itoa(maxCommits)}}, 0)
	if err != nil {
		return nil, false, err
	}
	for _, c := range first(page.Commits, maxCommits) {
		if g, ok := commit(c); ok {
			list = append(list, g)
		}
	}
	return list, len(page.Commits) >= maxCommits, nil
}

// conflicts asks whether a push request can be merged. Pages do without it.
func (s *Service) conflicts(ctx context.Context, r *Repo, x round, v *pull.View) {
	const note = "Tangled cannot tell right now whether this has conflicts"
	v.CheckNote = note
	tip, err := s.branch(ctx, r, v.Target)
	if missing(err) {
		v.CheckNote = "The branch " + v.Target + " is gone"
		return
	} else if err != nil {
		return
	}
	q := url.Values{"repos": {r.ID}, "target": {tip.OID}, "source": {x.Head}}
	if x.repo != r.ID {
		q.Add("repos", x.repo)
	}
	found, err := get[struct {
		Conflicted *bool `json:"isConflicted"`
		Conflicts  []struct {
			Name string `json:"filename"`
		} `json:"conflicts"`
	}](ctx, s, Index, "org.tangled.temp.git.mergeCheck", q, 0)
	if err != nil || found.Conflicted == nil {
		return
	}
	v.CheckNote = ""
	if !*found.Conflicted {
		v.Mergeable = true
		return
	}
	for _, c := range first(found.Conflicts, 200) {
		if name := clean.Line(c.Name, 500); name != "" && !slices.Contains(v.Conflicts, name) {
			v.Conflicts = append(v.Conflicts, name)
		}
	}
	if len(v.Conflicts) == 0 {
		v.CheckNote = "This conflicts with " + v.Target
	}
}

// wide is a version of a file that the index has, also of forks.
func (s *Service) wide(ctx context.Context, did, oid string, e side) (diff.Side, error) {
	return s.sideFrom(ctx, Index+"/xrpc/org.tangled.temp.git.getBlob", did, oid, e)
}

// apart compares two commits, that can be in two repos.
func (s *Service) apart(ctx context.Context, fromRepo, from, toRepo, to string, only map[string]bool) (files []diff.File, large bool, err error) {
	q := url.Values{"repos": {fromRepo}, "base": {from}, "head": {to}}
	if toRepo != fromRepo {
		q.Add("repos", toRepo)
	}
	d, err := get[wireDiff](ctx, s, Index, "org.tangled.temp.git.getDiff", q, 0)
	if err == errLarge {
		return nil, true, nil
	} else if err != nil {
		return nil, false, err
	}
	list := d.Diffs
	if only != nil {
		list = slices.DeleteFunc(slices.Clone(list), func(p pair) bool { return !only[p.Old.Path] && !only[p.New.Path] })
	}
	return makeDiff(list, func(p pair) (a, b diff.Side, err error) {
		if a, err = s.wide(ctx, fromRepo, from, p.Old); err == nil {
			b, err = s.wide(ctx, toRepo, to, p.New)
		}
		return a, b, err
	})
}

// PullFiles is what a revision changes, or what changed since an older one.
func (s *Service) PullFiles(ctx context.Context, r *Repo, number int64, rev, from int) (*pull.Changes, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	v, rounds, err := s.pull(ctx, r, number)
	if err != nil {
		return nil, err
	}
	if rev == 0 {
		rev = len(rounds)
	}
	if rev < 1 || rev > len(rounds) || from < 0 || from >= rev {
		return nil, fail.ErrNotFound
	}
	c, to := &pull.Changes{View: v, Revision: rev, From: from}, rounds[rev-1]
	if from == 0 {
		c.Files, c.TooLarge, err = s.apart(ctx, r.ID, to.Base, to.repo, to.Head, nil)
	} else {
		was := rounds[from-1]
		var only map[string]bool
		if was.Base != to.Base {
			c.Rebased = true
			only, err = s.touched(ctx, was, to)
		}
		if err == nil {
			c.Files, c.TooLarge, err = s.apart(ctx, was.repo, was.Head, to.repo, to.Head, only)
		}
	}
	if missing(err) {
		return nil, fail.Invalid("Tangled does not have these commits any more.")
	} else if err != nil {
		return nil, err
	}
	places := map[string]pull.Place{}
	if err := s.places(ctx, r, rounds, rev, v.Items, places); err != nil {
		return nil, err
	}
	for i := range v.Items {
		it := &v.Items[i]
		if it.Location == nil {
			continue
		}
		t := pull.Thread{Item: it, Place: places[it.ID]}
		if !t.Place.Outdated && !(from > 0 && t.Place.Old) {
			t.Inline = pull.Shown(c.Files, &pull.LineRef{Path: t.Place.Path, Old: t.Place.Old, Start: t.Place.Start, End: t.Place.End})
		}
		c.Threads = append(c.Threads, t)
	}
	return c, nil
}

// touched are the files that the author changed between two rounds.
func (s *Service) touched(ctx context.Context, was, to round) (map[string]bool, error) {
	q := url.Values{"repos": {was.repo}, "oldBase": {was.Base}, "oldHead": {was.Head}, "newBase": {to.Base}, "newHead": {to.Head}}
	if to.repo != was.repo {
		q.Add("repos", to.repo)
	}
	d, err := get[wireDiff](ctx, s, Index, "org.tangled.temp.git.getInterdiff", q, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range d.Diffs {
		for _, e := range []side{p.Old, p.New} {
			if e.Path != "" {
				out[e.Path] = true
			}
		}
	}
	return out, nil
}

// PullCommit is a commit of the newest revision.
func (s *Service) PullCommit(ctx context.Context, r *Repo, number int64, oid string) (*pull.View, *browse.Change, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	v, rounds, err := s.pull(ctx, r, number)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(v.Commits, func(c gitobj.Commit) bool { return c.OID == oid })
	if i < 0 {
		return nil, nil, fail.ErrNotFound
	}
	x := &browse.Change{Commit: v.Commits[i]}
	for _, h := range x.Headers {
		if h.Key == "parent" {
			x.Parents = append(x.Parents, h.Value)
		}
	}
	if len(x.Parents) == 0 {
		x.TooLarge = true
		return v, x, nil
	}
	from := rounds[len(rounds)-1].repo
	if x.Files, x.TooLarge, err = s.apart(ctx, from, x.Parents[0], from, oid, nil); missing(err) {
		x.TooLarge, err = true, nil
	}
	x.Count()
	return v, x, err
}

const maxBlame = 5000 // lines

type blamedCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	When    string `json:"authoredAt"`
	Author  struct {
		Name string `json:"name"`
	} `json:"author"`
}

// Blame tells who last changed the lines of the file that v shows.
func (s *Service) Blame(ctx context.Context, r *Repo, v *browse.View) ([]browse.Blamed, error) {
	f := v.File
	if v.Folder || f == nil || f.Kind != browse.File || f.Text == "" {
		return nil, fail.ErrNotFound
	}
	if f.Lines > maxBlame {
		return nil, fail.Invalid("This file is too long to blame here. Open it on Tangled.")
	}
	b, err := knot[struct {
		Commits []blamedCommit `json:"commits"`
		Runs    []struct {
			Start  int    `json:"start"`
			Count  int    `json:"count"`
			Commit string `json:"commit"`
		} `json:"runs"`
	}](ctx, s, r, "getBlame", url.Values{"ref": {v.Branch.OID}, "path": {v.Path}}, true)
	if err != nil {
		return nil, err
	}
	commits := map[string]blamedCommit{}
	for _, c := range b.Commits {
		if oidRE.MatchString(c.SHA) {
			commits[c.SHA] = c
		}
	}
	lines, next := strings.SplitAfter(f.Text, "\n"), 1
	var out []browse.Blamed
	for _, h := range b.Runs {
		c, ok := commits[h.Commit]
		if !ok || h.Start != next || h.Count < 1 || h.Count > len(lines)-next+1 {
			return nil, errSilent
		}
		x := browse.Blamed{Text: strings.Join(lines[next-1:next-1+h.Count], "")}
		x.OID, x.Start, x.Lines, x.Author, x.Subject, x.When = c.SHA, h.Start, h.Count, clean.Line(c.Author.Name, 100), clean.Line(c.Subject, 200), time.Unix(clean.Time(c.When), 0)
		out, next = append(out, x), next+h.Count
	}
	return out, nil
}
