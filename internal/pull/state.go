package pull

import (
	"slices"

	"github.com/neuronfndn/outcast/internal/markdown"
)

const (
	Open   = "open"
	Closed = "closed"
	Merged = "merged"

	Approve        = "approve"
	RequestChanges = "request-changes"

	MergeCommit = "merge"
	Squash      = "squash"
	Rebase      = "rebase"

	reasonDropped = "dropped"
)

// Pull is a pull request: what its changes add up to.
type Pull struct {
	ID, Tip    string
	Number     int64
	Author     string // user IDs, here and in items
	Keeper     string `json:"-"` // the author, or the person who owns that bot; only byNumber sets it
	Title      string
	Body       string
	Target     string
	Source     string
	From       string `json:",omitempty"` // repo of the source branch, if it is another one
	ChangeID   string
	State      string
	Reason     string // why it was closed
	MergedAs   string // resulting commit
	Revisions  []Revision
	Items      []Item
	Created    int64
	Updated    int64
	Assignees  []string `json:",omitempty"`
	Requested  []string `json:",omitempty"` // asked for a review and not done yet
	Mentions   []string `json:",omitempty"` // names in Body
	Landed     bool     `json:",omitempty"` // Body was written on another Cast
	Changes    int
	Bytes      int
	Unreadable bool // has changes from a newer version of Outcast
}

type Revision struct {
	ID         string // of the change that added it
	Base, Head string
	Match      string
	Push       string `json:",omitempty"`
	Actor      string
	At         int64
}

// Item is an entry on the timeline of a pull request.
type Item struct {
	ID       string
	Type     string // comment, review, revision, state, merge, edit, assign or request
	Actor    string
	At       int64
	Revision int       // number, from 1
	Body     string    `json:",omitempty"`
	ReplyTo  string    `json:",omitempty"`
	Location *Location `json:",omitempty"`
	Verdict  string    `json:",omitempty"`
	State    string    `json:",omitempty"`
	Reason   string    `json:",omitempty"`
	Method   string    `json:",omitempty"`
	Match    string    `json:",omitempty"`
	Mentions []string  `json:",omitempty"` // names in Body
	Added    []string  `json:",omitempty"` // users, by assign and request
	Removed  []string  `json:",omitempty"`
	Edited   bool      `json:",omitempty"`
	Deleted  bool      `json:",omitempty"`
	Landed   bool      `json:",omitempty"` // Body was written on another Cast, where names are those of others
	Hidden   bool      `json:"-"`          // by the staff of this Cast
}

func (p *Pull) Last() Revision { return p.Revisions[len(p.Revisions)-1] }

func (p *Pull) Item(id string) *Item {
	i := slices.IndexFunc(p.Items, func(it Item) bool { return it.ID == id })
	if i < 0 {
		return nil
	}
	return &p.Items[i]
}

// Written finds a comment, or a review with words. Both can be reported.
func (p *Pull) Written(id string) *Item {
	it := p.Item(id)
	if it == nil || it.Type != "comment" && it.Type != "review" || it.Body == "" {
		return nil
	}
	return it
}

func (p *Pull) revision(id string) int {
	return 1 + slices.IndexFunc(p.Revisions, func(r Revision) bool { return r.ID == id })
}

// pushed is the number of the newest revision that a person made. Those after
// it only moved the same change onto a merge below it.
func (p *Pull) pushed() int {
	n := len(p.Revisions)
	for n > 1 && p.Revisions[n-1].Match == "restack" {
		n--
	}
	return n
}

// pusher is who brought the current code.
func (p *Pull) pusher() string {
	n := p.pushed()
	for n > 1 && p.Revisions[n-1].Match == "target" {
		n--
	}
	if n == 0 {
		return ""
	}
	return p.Revisions[n-1].Actor
}

// Verdicts returns each reviewer's latest verdict that is about the current
// code. Older ones may no longer hold.
func (p *Pull) Verdicts() map[string]string {
	out := map[string]string{}
	since := p.pushed()
	for _, it := range p.Items {
		if it.Type == "review" && it.Revision >= since {
			out[it.Actor] = it.Verdict
		}
	}
	return out
}

// apply adds a change. This one function builds state both when something new
// happens and when the index is rebuilt, so the two cannot disagree.
func (p *Pull) apply(c change) {
	if p.ID == "" {
		p.ID, p.Author, p.Created = c.oid, c.actor, c.at.Unix()
	}
	p.Tip = c.oid
	p.Changes++
	p.Bytes += c.size
	p.Updated = c.at.Unix()
	if c.unreadable || c.kind != kindPull {
		p.Unreadable = true
	}
	if p.Unreadable {
		return
	}
	mentions := markdown.Mentions
	if c.from != "" { // the same name can be someone else here
		mentions = func(string) []string { return nil }
	}
	for _, a := range c.actions {
		it := Item{ID: c.oid, Type: a.Type, Actor: c.actor, At: c.at.Unix(), Revision: len(p.Revisions)}
		switch a.Type {
		case "open":
			p.Number, p.Title, p.Body, p.Target, p.Source, p.From, p.ChangeID, p.State = a.Number, a.Title, a.Body, a.Target, a.Source, a.From, a.ChangeID, Open
			p.Mentions, p.Landed = mentions(a.Body), c.from != ""
			continue
		case "revision":
			p.Revisions = append(p.Revisions, Revision{c.oid, a.Base, a.Head, a.Match, a.Push, c.actor, c.at.Unix()})
			it.Revision, it.Match = len(p.Revisions), a.Match
			if len(p.Revisions) == 1 {
				continue
			}
		case "edit":
			p.Title, p.Body, p.Target, p.Mentions, p.Landed = a.Title, a.Body, a.Target, mentions(a.Body), c.from != ""
		case "comment":
			it.Body, it.ReplyTo, it.Location, it.Revision = a.Body, a.ReplyTo, a.Location, p.revision(a.Revision)
			it.Mentions, it.Landed = mentions(a.Body), c.from != ""
		case "review":
			it.Body, it.Verdict, it.Revision = a.Body, a.Verdict, p.revision(a.Revision)
			it.Mentions, it.Landed = mentions(a.Body), c.from != ""
			p.Requested = without(p.Requested, []string{c.actor})
		case "assign", "request":
			list := &p.Assignees
			if a.Type == "request" {
				list = &p.Requested
			}
			it.Reason = a.Reason
			it.Added, it.Removed = without(a.Users, *list), without(*list, a.Users)
			*list = slices.Clone(a.Users)
		case "comment.edit":
			if t := p.Item(a.Comment); t != nil {
				t.Body, t.Edited, t.Mentions, t.Landed = a.Body, true, mentions(a.Body), c.from != ""
			}
			continue
		case "comment.delete":
			if t := p.Item(a.Comment); t != nil {
				t.Body, t.Deleted, t.Mentions = "", true, nil
			}
			continue
		case "state":
			p.State, p.Reason = a.State, a.Reason
			it.State, it.Reason = a.State, a.Reason
		case "merge":
			p.State, p.MergedAs, p.Reason = Merged, a.Commit, ""
			it.Method, it.Revision = a.Method, p.revision(a.Revision)
		default:
			p.Unreadable = true
			return
		}
		p.Items = append(p.Items, it)
	}
}

// without returns what is in list but not in drop.
func without(list, drop []string) []string {
	var out []string
	for _, x := range list {
		if !slices.Contains(drop, x) {
			out = append(out, x)
		}
	}
	return out
}

// Stack is a series of dependent pull requests, bottom first.
type Stack struct {
	ID, Tip    string
	Target     string
	Source     string
	From       string `json:",omitempty"`
	Entries    []Entry
	Known      map[string]string // every change ID it ever had, to its pull
	Changes    int
	Unreadable bool
}

func (st *Stack) apply(c change) {
	if st.ID == "" {
		st.ID, st.Known = c.oid, map[string]string{}
	}
	st.Tip = c.oid
	st.Changes++
	if c.unreadable || c.kind != kindStack {
		st.Unreadable = true
	}
	if st.Unreadable {
		return
	}
	for _, a := range c.actions {
		if a.Type != "arrange" {
			st.Unreadable = true
			return
		}
		st.Target, st.Source, st.From, st.Entries = a.Target, a.Source, a.From, a.Entries
		for _, e := range a.Entries {
			st.Known[e.ChangeID] = e.Pull
		}
	}
}

func (st *Stack) position(pullID string) int {
	return slices.IndexFunc(st.Entries, func(e Entry) bool { return e.Pull == pullID })
}

// Head is the newest commit of the stack, where its branch should be.
func (st *Stack) Head() string {
	if len(st.Entries) == 0 {
		return ""
	}
	return st.Entries[len(st.Entries)-1].Commit
}
