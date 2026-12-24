package ui

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/markdown"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

// PullPage is what every page about one pull request needs.
type PullPage struct {
	Repo  *repo.Repo
	Actor repo.Actor
	Hook  string // address of the commit-msg hook

	There   string // address of the repo, if it is on another Cast
	Unsent  string // why the newest commits are not on Tangled yet
	CanTake bool   // the viewer could allow this Cast to take part on Tangled
	Older   string // what leads to older ones in a list from Tangled

	Default string       // branch that push requests in a list go to without saying so
	Filter  *pull.Filter // of a list; only for repos of this Cast
	Counts  pull.Counts
	Viewed  map[string]string // marks of files ticked off, or nil if the viewer cannot

	NoMute         bool // there is nothing to mute
	Muted          bool // the viewer hears nothing more of it
	Ask            bool // the viewer may ask people for something
	Assign, Review []dbq.PeopleWithAccessRow
}

func (p PullPage) url(n int64, rest string) templ.SafeURL {
	return repoURL(p.Repo, "/pulls/"+num(n)+rest)
}

func (p PullPage) signedIn() bool { return !p.Actor.Anonymous() }
func (p PullPage) write() bool    { return p.Repo.Access >= repo.Write }

// canReport is false on other Casts, whose staff answers for what is there.
func (p PullPage) canReport() bool { return p.signedIn() && p.There == "" }

func md(s string) templ.Component { return templ.Raw(markdown.HTML(s)) }

// talk renders what someone wrote. Names in a text from another Cast lead
// nowhere, because here they can be those of others.
func talk(v *pull.View, s string, landed bool) templ.Component {
	known := v.Known
	if landed {
		known = nil
	}
	return templ.Raw(markdown.Talk(s, known))
}

// names lists people in words.
func names(v *pull.View, ids []string) string {
	var out []string
	for _, id := range ids {
		out = append(out, v.Person(id).String())
	}
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " and " + out[n-1]
	}
	return strings.Join(out, "")
}

func assignText(v *pull.View, it *pull.Item) string {
	return both(it, func(ids []string) string {
		if len(ids) == 1 && ids[0] == it.Actor {
			return "took this on"
		}
		return "assigned " + names(v, ids)
	}, func(ids []string) string { return "unassigned " + names(v, ids) })
}

func requestText(v *pull.View, it *pull.Item) string {
	return both(it, func(ids []string) string { return "asked " + names(v, ids) + " for a review" },
		func(ids []string) string { return "no longer asks " + names(v, ids) + " for a review" })
}

func ownersText(v *pull.View, it *pull.Item) string {
	if len(it.Added) == 1 {
		return names(v, it.Added) + " owns some of this code and was asked for a review"
	}
	return names(v, it.Added) + " own some of this code and were asked for a review"
}

func both(it *pull.Item, added, removed func([]string) string) string {
	switch {
	case len(it.Removed) == 0:
		return added(it.Added)
	case len(it.Added) == 0:
		return removed(it.Removed)
	}
	return added(it.Added) + " and " + removed(it.Removed)
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func reviewers(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }

func verdict(v string) string {
	if v == pull.Approve {
		return "approved"
	}
	return "requested changes"
}

// aboveText names push requests, but not more than a few.
func aboveText(list []pull.StackRow) string {
	var names []string
	for _, s := range list {
		names = append(names, fmt.Sprintf("#%d", s.Number))
	}
	if len(names) > 4 {
		return strings.Join(names[:3], ", ") + fmt.Sprintf(" and %d more", len(names)-3)
	}
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

func matched(how string) string {
	switch how {
	case "restack":
		return "moved with what is below it"
	case "target":
		return "the target branch changed"
	}
	return "pushed"
}

func stateText(it pull.Item) string {
	switch {
	case it.State == pull.Closed && it.Reason == "dropped":
		return "closed this: the change is no longer in the stack (dropped, or squashed into another)"
	case it.State == pull.Closed:
		return "closed this"
	case it.State == pull.Merged: // on Tangled, which does not tell as what
		return "merged this"
	case it.Reason == "returned":
		return "reopened this: the change is back in the stack"
	}
	return "reopened this"
}

func lines(from, to int) string {
	if from == to {
		return fmt.Sprintf("line %d", from)
	}
	return fmt.Sprintf("lines %d to %d", from, to)
}

func placeText(p pull.Place) string {
	s := p.Path + ", " + lines(p.Start, p.End)
	if p.Old {
		s += " (old)"
	}
	return s
}

func locationText(l *pull.Location) string {
	return placeText(pull.Place{Path: l.Path, Old: l.Side == "old", Start: l.Start, End: l.End})
}

func sideName(old bool) string {
	if old {
		return "old"
	}
	return "new"
}

func fileTitle(f diff.File) string {
	if f.Status == "renamed" {
		return f.Old + " → " + f.New
	}
	return f.New
}

// patchText keeps every line of a patch on one line in HTML and JavaScript,
// which both see line breaks where Git does not.
var patchText = strings.NewReplacer("\r\n", "\n", "\r", "␍", "\u2028", "␤", "\u2029", "␤", "\x00", "␀").Replace

// inlineThreads are the ones to show in a file; the rest go in a list.
func inlineThreads(c *pull.Changes, f diff.File) []pull.Thread {
	var out []pull.Thread
	for _, t := range c.Threads {
		if t.Inline && (t.Place.Old && f.Old == t.Place.Path || !t.Place.Old && f.New == t.Place.Path) {
			out = append(out, t)
		}
	}
	return out
}

func otherThreads(c *pull.Changes) []pull.Thread {
	var out []pull.Thread
	for _, t := range c.Threads {
		if !t.Inline {
			out = append(out, t)
		}
	}
	return out
}

func filesQuery(rev, from int) string {
	if from > 0 {
		return fmt.Sprintf("/files?rev=%d&from=%d", rev, from)
	}
	return fmt.Sprintf("/files?rev=%d", rev)
}

// sourceName is the branch that a push request comes from, in full.
func sourceName(v *pull.View) string {
	if v.Fork != "" {
		return shortName(v.Fork) + ":" + v.Source
	}
	return v.Source
}

// listURL leads to a list with the same filter, but for what is changed.
func (p PullPage) listURL(open bool, change func(url.Values)) templ.SafeURL {
	q := url.Values{}
	if f := p.Filter; f != nil {
		if f.Words != "" {
			q.Set("q", f.Words)
		}
		if f.Show != "" && (open || f.Show == pull.ShowMine) {
			q.Set("show", f.Show)
		}
	}
	if !open {
		q.Set("state", "closed")
	}
	if change != nil {
		change(q)
	}
	if len(q) == 0 {
		return repoURL(p.Repo, "/pulls")
	}
	return repoURL(p.Repo, "/pulls?"+q.Encode())
}

func (p PullPage) showURL(open bool, show string) templ.SafeURL {
	return p.listURL(open, func(q url.Values) {
		q.Del("show")
		if show != "" {
			q.Set("show", show)
		}
	})
}

type pullFilter struct {
	Show, Label string
	Count       int64
}

func (p PullPage) filters(open bool) []pullFilter {
	out := []pullFilter{{pull.ShowAll, "All", 0}}
	if open && p.signedIn() {
		out = append(out, pullFilter{pull.ShowAsked, "Needs my review", p.Counts.Asked})
	}
	if p.signedIn() {
		mine := pullFilter{pull.ShowMine, "Mine", 0}
		if open {
			mine.Count = p.Counts.Mine
		}
		out = append(out, mine)
	}
	if open {
		out = append(out, pullFilter{pull.ShowApproved, "Approved", 0})
	}
	return out
}

func (p PullPage) filtered() bool {
	return p.Filter != nil && (p.Filter.Show != "" || p.Filter.Words != "")
}

// reviewFact is where a push request in a list stands: class, icon and words.
func reviewFact(p pull.Listed) (class, icon, words string) {
	switch {
	case p.State == pull.Merged:
		return "is-merged", "merge", "Merged"
	case p.State != pull.Open:
		return "is-bad", "close", "Closed"
	case p.Asked:
		return "is-yours", "eye", "Your review"
	case p.Review == pull.ReviewChanges:
		return "is-warn", "pencil", "Changes requested"
	case p.Review == pull.ReviewApproved:
		return "is-good", "check", "Approved"
	case p.Review == pull.ReviewWaiting:
		return "", "clock", "Waiting for review"
	}
	return "", "", ""
}

// anyListed keeps a column free only where some row fills it.
func anyListed(list []pull.Listed, has func(pull.Listed) bool) bool {
	return slices.ContainsFunc(list, has)
}

func isViewed(pg PullPage, f diff.File) bool {
	return pg.Viewed != nil && pg.Viewed[f.New] == pull.Mark(f)
}

func viewedCount(pg PullPage, files []diff.File) int {
	n := 0
	for _, f := range files {
		if isViewed(pg, f) {
			n++
		}
	}
	return n
}

// patchParts takes the lines before the first hunk apart. The script needs
// them, and people do not.
func patchParts(patch string) (head, body string) {
	if i := strings.Index(patch, "\n@@"); i >= 0 {
		return patch[:i+1], patch[i+1:]
	}
	return "", patch
}

// elsewhereLabel names the comments that have no line on the page.
func elsewhereLabel(list []pull.Thread) string {
	for _, t := range list {
		if !t.Place.Outdated {
			return plural(len(list), "other comment")
		}
	}
	return strconv.Itoa(len(list)) + " outdated"
}

func stateIcon(state string) string {
	switch state {
	case pull.Merged:
		return "merge"
	case pull.Closed:
		return "close"
	}
	return "push"
}

func verdictIcon(v string) string {
	if v == pull.Approve {
		return "check"
	}
	return "pencil"
}

func verdictClass(v string) string {
	if v == pull.Approve {
		return "is-good"
	}
	return "is-bad"
}

func matchedNote(how string) string {
	if s := matched(how); s != "pushed" {
		return " (" + s + ")"
	}
	return ""
}

func approvalState(a pull.Approval) string {
	switch {
	case a.OK():
		return "ok"
	case a.Objected:
		return "bad"
	}
	return "wait"
}

func totals(files []diff.File) (added, removed int) {
	for _, f := range files {
		added, removed = added+f.Added, removed+f.Removed
	}
	return added, removed
}

func wants(state string) string {
	if state == pull.Open {
		return "wants"
	}
	return "asked"
}
