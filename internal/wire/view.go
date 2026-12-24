package wire

import (
	"github.com/neuronfndn/outcast/internal/pull"
)

// PullView is what a page about a push request needs beyond what programs do,
// so that other Casts can show the same page. People in it are names like sam,
// or amy@a.example for those from elsewhere, with a ? in front if that Cast
// never confirmed it.
type PullView struct {
	Keeper    string           `json:"keeper"` // who may edit it besides those with write access
	Revisions []Revision       `json:"revisions"`
	Timeline  []Event          `json:"timeline"`
	Places    map[string]Place `json:"places"` // of comments on lines, now
	Branches  []string         `json:"branches"`
	Rows      []StackRow       `json:"rows"`
	Past      []StackRow       `json:"past"`
	InStack   bool             `json:"in_stack"`
	More      bool             `json:"more_commits"`
	Behind    bool             `json:"behind"`
	Below     string           `json:"below"`
	Note      string           `json:"note"`
	Problem   string           `json:"problem"`
	Approval  Approval         `json:"approval"`
}

type Revision struct {
	Base      string `json:"base"`
	Head      string `json:"head"`
	Match     string `json:"match"`
	Author    string `json:"author"`
	CreatedAt string `json:"created_at"`
}

// Event is something on the timeline. Type says which fields are used.
type Event struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Author    string   `json:"author"`
	CreatedAt string   `json:"created_at"`
	Revision  int      `json:"revision,omitempty"`
	Body      string   `json:"body,omitempty"`
	ReplyTo   string   `json:"reply_to,omitempty"`
	On        *Place   `json:"on,omitempty"` // where a comment was written
	Verdict   string   `json:"verdict,omitempty"`
	State     string   `json:"state,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Method    string   `json:"method,omitempty"`
	Match     string   `json:"match,omitempty"`
	Added     []string `json:"added,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	Edited    bool     `json:"edited,omitempty"`
	Deleted   bool     `json:"deleted,omitempty"`
	Hidden    bool     `json:"hidden,omitempty"`
}

type Place struct {
	Path     string `json:"path"`
	Side     string `json:"side"` // old or new
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Outdated bool   `json:"outdated,omitempty"`
}

type StackRow struct {
	Number   int64             `json:"number"`
	Title    string            `json:"title"`
	State    string            `json:"state"`
	Verdicts map[string]string `json:"verdicts"`
}

type Approval struct {
	Rule     int  `json:"rule"`
	Need     int  `json:"need"`
	Have     int  `json:"have"`
	Objected bool `json:"objected"`
}

type Stacks struct {
	Stacks []Stack `json:"stacks"`
}

type Stack struct {
	Source    string     `json:"source"`
	Target    string     `json:"target"`
	Author    string     `json:"author"`
	UpdatedAt string     `json:"updated_at"`
	Pulls     []StackRow `json:"pulls"` // bottom first
}

func NewStacks(list []pull.StackListed) Stacks {
	out := Stacks{Stacks: []Stack{}}
	for _, s := range list {
		out.Stacks = append(out.Stacks, Stack{s.Source, s.Target, s.AuthorName, Time(s.UpdatedAt), newRows(s.Rows, nil)})
	}
	return out
}

// PullFiles is the diff of a revision, or between two.
type PullFiles struct {
	Revision int      `json:"revision"`
	From     int      `json:"from,omitempty"`
	Files    []File   `json:"files"`
	Markers  []string `json:"markers,omitempty"`
	TooLarge bool     `json:"too_large"`
	Threads  []Thread `json:"threads,omitempty"`
}

// Thread says where in the diff a comment is.
type Thread struct {
	Comment string `json:"comment"`
	Place   Place  `json:"place"`
	Inline  bool   `json:"inline"`
}

func side(old bool) string {
	if old {
		return "old"
	}
	return "new"
}

func newPlace(p pull.Place) Place {
	return Place{Path: p.Path, Side: side(p.Old), Start: p.Start, End: p.End, Outdated: p.Outdated}
}

func newRows(list []pull.StackRow, name func(string) string) []StackRow {
	out := []StackRow{}
	for _, r := range list {
		x := StackRow{Number: r.Number, Title: r.Title, State: r.State, Verdicts: map[string]string{}}
		for id, v := range r.Verdicts {
			if n := name(id); n != "" {
				x.Verdicts[n] = v
			}
		}
		out = append(out, x)
	}
	return out
}

func NewPullView(v *pull.View) *PullView {
	name := func(id string) string { return v.People[id].Full() }
	out := &PullView{
		Keeper: name(v.Keeper), Revisions: []Revision{}, Timeline: []Event{}, Places: map[string]Place{},
		Branches: append([]string{}, v.Branches...), Rows: newRows(v.Stack, name), Past: newRows(v.Past, name), InStack: v.InStack,
		More: v.More, Behind: v.Behind, Below: v.Below, Note: v.CheckNote, Problem: v.Problem,
		Approval: Approval{v.Approval.Rule, v.Approval.Need, v.Approval.Have, v.Approval.Objected},
	}
	for _, r := range v.Revisions {
		out.Revisions = append(out.Revisions, Revision{r.Base, r.Head, r.Match, name(r.Actor), Time(r.At)})
	}
	for id, p := range v.Places {
		out.Places[id] = newPlace(p)
	}
	for _, it := range v.Items {
		e := Event{
			ID: it.ID, Type: it.Type, Author: name(it.Actor), CreatedAt: Time(it.At), Revision: it.Revision, Body: it.Body, ReplyTo: it.ReplyTo,
			Verdict: it.Verdict, State: it.State, Reason: it.Reason, Method: it.Method, Match: it.Match, Added: names(it.Added, name), Removed: names(it.Removed, name),
			Edited: it.Edited, Deleted: it.Deleted, Hidden: it.Hidden,
		}
		if l := it.Location; l != nil {
			e.On = &Place{Path: l.Path, Side: l.Side, Start: l.Start, End: l.End}
		}
		out.Timeline = append(out.Timeline, e)
	}
	return out
}

func NewPullFiles(c *pull.Changes) PullFiles {
	out := PullFiles{Revision: c.Revision, From: c.From, Files: NewFiles(c.Files), Markers: c.Markers, TooLarge: c.TooLarge}
	for _, t := range c.Threads {
		out.Threads = append(out.Threads, Thread{Comment: t.Item.ID, Place: newPlace(t.Place), Inline: t.Inline})
	}
	return out
}
