package ui

import (
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/tangled"
)

// Tab is a section of a repo.
type Tab string

const (
	TabCode     Tab = "code"
	TabBranches Tab = "branches"
	TabPulls    Tab = "pulls"
	TabStacks   Tab = "stacks"
	TabSecurity Tab = "security"
	TabSettings Tab = "settings"
)

// RepoNav is what the frame around every page of a repo needs.
type RepoNav struct {
	Repo  *repo.Repo
	Tab   Tab
	Clone CloneURLs
	Home  string // address of a repo on another Cast, there
	// Parent is the full name of the repo this is a fork of, if the reader can
	// see it.
	Parent     string
	Bookmarked bool // by the reader, who alone sees it, or starred on Tangled
	// CanStar tells whether this Cast can write to the account of the reader,
	// for repos on Tangled. Otherwise they are asked and come back to At.
	CanStar bool
	At      string
	// Distrust is of the owner, by people the reader trusts.
	Distrust badge.Distrust
	// Reports is how many security reports are open, for people who can write.
	Reports int64
	// Fill makes the page as tall as the window, with parts that scroll.
	Fill bool
	// Branch is the one that is shown, if any.
	Branch string
}

// onTangled tells whether a repo is there, and not on this or another Cast.
func onTangled(r *repo.Repo) bool { return r.Cast == tangled.Label }

// askAccess leads to where someone lets this Cast write to their account, and
// then back to a page.
func askAccess(back string) templ.SafeURL {
	return templ.SafeURL("/-/connect?" + url.Values{"write": {"1"}, "back": {back}}.Encode())
}

// AskToTake leads to the same, for push requests.
func AskToTake(back string) string {
	return "/-/connect?" + url.Values{"write": {"1"}, "take": {"1"}, "back": {back}}.Encode()
}

func fileURL(r *repo.Repo, branch, file string) templ.SafeURL {
	return templ.SafeURL(browse.TreeURL(r, branch, file))
}

func commitsURL(r *repo.Repo, branch string, page int) templ.SafeURL {
	u := "/" + r.Path() + "/commits/" + browse.Escape(branch)
	if page > 1 {
		u += "?page=" + strconv.Itoa(page)
	}
	return templ.SafeURL(u)
}

// rowURL closes the folder that is being shown when it is chosen again.
func rowURL(r *repo.Repo, v *browse.View, w browse.Row) templ.SafeURL {
	if w.Open && w.Current {
		if up := path.Dir(w.Path); up != "." {
			return fileURL(r, v.Branch.Name, up)
		}
		return fileURL(r, v.Branch.Name, "")
	}
	return fileURL(r, v.Branch.Name, w.Path)
}

func rowClass(w browse.Row) string {
	s := "row depth-" + strconv.Itoa(min(w.Depth, 12))
	if w.Open {
		s += " is-open"
	}
	return s
}

func rowIcon(w browse.Row) string {
	switch w.Kind {
	case browse.Folder, browse.Submodule:
		return "folder"
	case browse.Link:
		return "link"
	}
	switch strings.ToLower(path.Ext(w.Name)) {
	case ".md", ".markdown", ".txt":
		return "book"
	}
	if strings.HasPrefix(strings.ToUpper(w.Name), "LICEN") {
		return "book"
	}
	return "file"
}

func text(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func viewURL(r *repo.Repo, v *browse.View, f *browse.Content, view string) templ.SafeURL {
	u := fileURL(r, v.Branch.Name, f.Path)
	if view != "" {
		u += templ.SafeURL("?view=" + view)
	}
	return u
}

func blameLine(h browse.Blamed) string {
	if d := day(h.When); d != "" {
		return h.Author + ", " + d
	}
	return h.Author
}

func numbersFrom(start, n int) string {
	var b strings.Builder
	for i := start; i < start+n; i++ {
		b.WriteString(strconv.Itoa(i))
		b.WriteByte('\n')
	}
	return b.String()
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2 Jan 2006")
}

func commitURL(r *repo.Repo, oid string) templ.SafeURL { return repoURL(r, "/commit/"+oid) }

// Latest is the newest commit on a branch. By is an account if it is Known, or
// else only the name in the commit, which can be anything.
type Latest struct {
	Commit gitobj.Commit
	By     pull.Person
	Known  bool
	Checks string // state of all, or empty
}

// Day is a run of commits from the same day.
type Day struct {
	Day     string
	Commits []gitobj.Commit
}

func byDay(list []gitobj.Commit) []Day {
	var out []Day
	for _, c := range list {
		d := day(c.When())
		if d == "" {
			d = "No date"
		}
		if len(out) == 0 || out[len(out)-1].Day != d {
			out = append(out, Day{Day: d})
		}
		last := &out[len(out)-1]
		last.Commits = append(last.Commits, c)
	}
	return out
}

// BranchRow is a branch with what goes on around it.
type BranchRow struct {
	browse.Tip
	Rule string // what changes to it need, in words, if it is protected
	Pull int64  // number of an open push request from it, or 0
}

func BranchRows(tips []browse.Tip, rules []dbq.ReviewRule, open []pull.Listed) []BranchRow {
	need, from := map[string]string{}, map[string]int64{}
	for _, r := range rules {
		need[r.Branch] = ruleText(r)
	}
	for _, p := range open {
		if p.SourceRepo == "" {
			from[p.Source] = p.Number // the oldest one, which is the bottom of a stack
		}
	}
	out := make([]BranchRow, len(tips))
	for i, t := range tips {
		out[i] = BranchRow{t, need[t.Name], from[t.Name]}
	}
	return out
}

func firstBranches(list []browse.Branch) []browse.Branch { return list[:min(len(list), 100)] }

func query(kv ...string) string {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v.Encode()
}
