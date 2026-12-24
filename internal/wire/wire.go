// Package wire holds the JSON that programs get, from the API and webhooks
// alike. Fields can be added, but not renamed or taken away.
package wire

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
)

// Time writes a moment the way every language can read it.
func Time(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

func timeOr(unix *int64) *string {
	if unix == nil {
		return nil
	}
	t := Time(*unix)
	return &t
}

// Site is the public address of this Cast, without a slash at the end.
type Site string

func (s Site) repo(path string) string { return string(s) + "/" + path }

type Repo struct {
	Path        string  `json:"path"` // owner/name
	Owner       string  `json:"owner"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Private     bool    `json:"private"`
	URL         string  `json:"url"`
	CreatedAt   string  `json:"created_at"`
	PushedAt    *string `json:"pushed_at"`
}

func (s Site) Repo(r dbq.Repo, owner string) Repo {
	path := owner + "/" + r.Name
	return Repo{Path: path, Owner: owner, Name: r.Name, Description: r.Description, Private: r.Private == 1, URL: s.repo(path), CreatedAt: Time(r.CreatedAt), PushedAt: timeOr(r.PushedAt)}
}

// Pull is a push request. Names of accounts that are gone are empty.
type Pull struct {
	Number      int64    `json:"number"`
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	State       string   `json:"state"` // open, merged or closed
	Author      string   `json:"author"`
	Target      string   `json:"target"`
	Source      string   `json:"source"`
	FromFork    bool     `json:"from_fork"`
	Fork        string   `json:"fork,omitempty"` // owner/name, if the reader can see it
	Base        string   `json:"base"`           // commits base..head are what it changes
	Head        string   `json:"head"`
	Revision    int      `json:"revision"`
	MergedAs    string   `json:"merged_as,omitempty"`
	Assignees   []string `json:"assignees"`
	Reviewers   []string `json:"review_requested"`
	URL         string   `json:"url"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	Unsupported bool     `json:"unsupported,omitempty"` // written by a newer Outcast
}

func (s Site) Pull(path string, p *pull.Pull, fork string, name func(id string) string) Pull {
	out := Pull{
		Number: p.Number, Title: p.Title, Body: p.Body, State: p.State, Author: name(p.Author), Target: p.Target, Source: p.Source,
		FromFork: p.From != "", Fork: fork, Revision: len(p.Revisions), MergedAs: p.MergedAs,
		Assignees: names(p.Assignees, name), Reviewers: names(p.Requested, name),
		URL: s.pull(path, p.Number), CreatedAt: Time(p.Created), UpdatedAt: Time(p.Updated), Unsupported: p.Unreadable,
	}
	if len(p.Revisions) > 0 {
		out.Base, out.Head = p.Last().Base, p.Last().Head
	}
	return out
}

func (s Site) pull(path string, n int64) string {
	return s.repo(path) + "/pulls/" + strconv.FormatInt(n, 10)
}

func names(ids []string, name func(string) string) []string {
	out := []string{} // never null
	for _, id := range ids {
		if n := name(id); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// Comment is one on a push request, on lines of its diff if Path is set.
type Comment struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	ReplyTo   string `json:"reply_to,omitempty"`
	Revision  int    `json:"revision"`
	Path      string `json:"path,omitempty"`
	Side      string `json:"side,omitempty"` // old or new
	Start     int    `json:"start,omitempty"`
	End       int    `json:"end,omitempty"`
	Edited    bool   `json:"edited"`
	Deleted   bool   `json:"deleted"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_at"`
}

func (s Site) Comment(path string, number int64, it *pull.Item, name func(string) string) Comment {
	c := Comment{ID: it.ID, Author: name(it.Actor), Body: it.Body, ReplyTo: it.ReplyTo, Revision: it.Revision, Edited: it.Edited, Deleted: it.Deleted, URL: s.pull(path, number) + "#c-" + it.ID, CreatedAt: Time(it.At)}
	if l := it.Location; l != nil {
		c.Path, c.Side, c.Start, c.End = l.Path, l.Side, l.Start, l.End
	}
	return c
}

type Review struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Verdict   string `json:"verdict"` // approve or request-changes
	Body      string `json:"body"`
	Revision  int    `json:"revision"`
	CreatedAt string `json:"created_at"`
}

func NewReview(it *pull.Item, name func(string) string) Review {
	return Review{ID: it.ID, Author: name(it.Actor), Verdict: it.Verdict, Body: it.Body, Revision: it.Revision, CreatedAt: Time(it.At)}
}

type Check struct {
	Commit    string  `json:"commit"`
	Name      string  `json:"name"`
	State     string  `json:"state"` // running, passed or failed; missing if it is required and nobody reported it
	Summary   string  `json:"summary"`
	URL       string  `json:"url"`
	By        string  `json:"by"`
	Required  bool    `json:"required"`
	CreatedAt *string `json:"created_at"`
	UpdatedAt *string `json:"updated_at"`
}

func NewCheck(c pull.Check) Check {
	out := Check{Commit: c.CommitOid, Name: c.Name, State: c.State, Summary: c.Summary, URL: c.Url, By: c.By, Required: c.Required}
	if c.State != pull.CheckMissing {
		out.CreatedAt, out.UpdatedAt = timeOr(&c.CreatedAt), timeOr(&c.UpdatedAt)
	}
	return out
}

func NewChecks(list []pull.Check) []Check {
	out := []Check{}
	for _, c := range list {
		out = append(out, NewCheck(c))
	}
	return out
}

type Release struct {
	ID          string        `json:"id"`
	Tag         string        `json:"tag"`
	Title       string        `json:"title"`
	Notes       string        `json:"notes"`
	Early       bool          `json:"early"`
	Draft       bool          `json:"draft"`
	Latest      bool          `json:"latest"`
	Commit      string        `json:"commit"`
	Author      string        `json:"author"`
	Files       []ReleaseFile `json:"files"`
	URL         string        `json:"url"`
	PublishedAt *string       `json:"published_at"`
}

type ReleaseFile struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

func (s Site) Release(path string, x *release.Release) Release {
	base := s.repo(path)
	out := Release{ID: x.ID, Tag: x.Tag, Title: x.Title, Notes: x.Notes, Early: x.Early == 1, Draft: x.Draft(), Latest: x.Latest, Commit: x.Commit, Author: x.Author, Files: []ReleaseFile{}, URL: base + "/releases/" + browse.Escape(x.Tag), PublishedAt: timeOr(x.PublishedAt)}
	for _, f := range x.Files {
		out.Files = append(out.Files, ReleaseFile{f.ID, f.Name, f.Size, f.Sha256, base + "/release/" + x.ID + "/files/" + f.ID + "/" + url.PathEscape(f.Name)})
	}
	return out
}

// File is what happened to a file.
type File struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path"`
	Status  string `json:"status"` // added, modified, deleted or renamed
	Binary  bool   `json:"binary"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Patch   string `json:"patch"`
}

func NewFiles(list []diff.File) []File {
	out := []File{}
	for _, f := range list {
		out = append(out, File{f.New, f.Old, f.Status, f.Binary, f.Added, f.Removed, f.Patch})
	}
	return out
}

// Ref is a branch or tag that moved. Before is empty for a new one, and After
// for one that was deleted.
type Ref struct {
	Ref    string `json:"ref"`
	Branch string `json:"branch,omitempty"`
	Tag    string `json:"tag,omitempty"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// NewRef is not ok for refs that are neither.
func NewRef(u repo.RefUpdate) (r Ref, ok bool) {
	r = Ref{Ref: u.Ref, Before: u.Old, After: u.New}
	if r.Before == repo.ZeroOID {
		r.Before = ""
	}
	if r.After == repo.ZeroOID {
		r.After = ""
	}
	if r.Branch, ok = strings.CutPrefix(u.Ref, "refs/heads/"); ok {
		return r, true
	}
	r.Branch = ""
	r.Tag, ok = strings.CutPrefix(u.Ref, "refs/tags/")
	return r, ok
}

// Cast is what a Cast says about itself to others.
type Cast struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Version string `json:"version"`
}

// Directory is a page of what is public on a Cast.
type Directory struct {
	Repos  []Repo  `json:"repos"`
	People []Owner `json:"people"` // whose repos these are
	More   bool    `json:"more"`
}

type Owner struct {
	Username string `json:"username"`
	Kind     string `json:"kind"` // person, org or bot
	Bio      string `json:"bio"`
}

// User is a profile.
type User struct {
	Owner
	RunBy     string   `json:"run_by,omitempty"` // of a bot
	Pronouns  string   `json:"pronouns"`
	Location  string   `json:"location"`
	Links     []string `json:"links"`
	Avatar    string   `json:"avatar"` // address of the picture, or empty
	Vouches   int      `json:"vouches"`
	URL       string   `json:"url"`
	CreatedAt string   `json:"created_at"`
	Repos     []Repo   `json:"repos"`
}

// News is what people did in public lately. Only for other Casts, which ask for
// it on behalf of their people.
type News struct {
	Entries []NewsEntry `json:"entries"`
}

type NewsEntry struct {
	Kind      string `json:"kind"` // opened, merged, commits, repo, fork or release
	Actor     Owner  `json:"actor"`
	Avatar    string `json:"avatar"`
	Repo      string `json:"repo"`
	Number    int64  `json:"number,omitempty"`
	Title     string `json:"title,omitempty"`
	Tag       string `json:"tag,omitempty"`
	Count     int    `json:"count"`
	CreatedAt string `json:"created_at"`
}

// FullRepo is a repo with what a reader needs to use it.
type FullRepo struct {
	Repo
	DefaultBranch string `json:"default_branch"`
	Access        string `json:"access"`
	Guests        bool   `json:"guests"` // people of other Casts can take part
	CloneHTTP     string `json:"clone_http"`
	CloneSSH      string `json:"clone_ssh"`
}

type Branch struct {
	Name      string  `json:"name"`
	Commit    string  `json:"commit"`
	Default   bool    `json:"default"`
	Protected bool    `json:"protected"`
	Latest    *Commit `json:"latest,omitempty"`
}

type Branches struct {
	Branches []Branch `json:"branches"`
	More     bool     `json:"more"`
}

type Commit struct {
	ID        string   `json:"id"`
	Message   string   `json:"message"`
	Author    string   `json:"author"` // as written in the commit, which anyone can fake
	CreatedAt *string  `json:"created_at"`
	Parents   []string `json:"parents"`
	URL       string   `json:"url"`
}

type Commits struct {
	Commits []Commit `json:"commits"`
	More    bool     `json:"more"`
}

// FullCommit is a commit with what it changed.
type FullCommit struct {
	Commit
	Files    []File `json:"files"`
	TooLarge bool   `json:"too_large"`
}

type Checks struct {
	Checks []Check `json:"checks"`
}

// Entry is a line in a list of files. In a tree, Depth is how many folders it
// is in, Open means that what is inside follows, and More is how many further
// ones were left out.
type Entry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Kind  string `json:"kind"` // file, folder, link or submodule
	Depth int    `json:"depth,omitempty"`
	Open  bool   `json:"open,omitempty"`
	More  int    `json:"more,omitempty"`
}

// Content is a file. A link has its target as the text, and a submodule its commit.
type Content struct {
	Size     *int    `json:"size,omitempty"`
	Text     *string `json:"text,omitempty"`
	Binary   bool    `json:"binary,omitempty"`
	TooLarge bool    `json:"too_large,omitempty"`
}

// Files is what is at a path.
type Files struct {
	Branch  string   `json:"branch"`
	Commit  string   `json:"commit"`
	Path    string   `json:"path"`
	Kind    string   `json:"kind"`
	Entries *[]Entry `json:"entries,omitempty"` // of a folder
	Content
	Around *Around `json:"around,omitempty"`
}

// Around is what a page shows beside a file or folder.
type Around struct {
	Branches []string `json:"branches"` // the first 100, the default one first
	Tree     []Entry  `json:"tree"`     // the top folder, with those open that lead to the path
	Latest   *Commit  `json:"latest"`
	Checks   string   `json:"checks"` // running, passed, failed or empty
	Readme   *Readme  `json:"readme"`
}

type Readme struct {
	Path string `json:"path"`
	Content
}

// ListedPull is a push request in a list.
type ListedPull struct {
	Number     int64  `json:"number"`
	Title      string `json:"title"`
	State      string `json:"state"`
	Author     string `json:"author"`
	Target     string `json:"target"`
	Source     string `json:"source"`
	Head       string `json:"head"`
	Checks     string `json:"checks"` // running, passed, failed or empty
	Review     string `json:"review"` // waiting, approved or changes while it is open
	Comments   int64  `json:"comments"`
	StackPlace int    `json:"stack_place"` // from 1, the bottom, or 0 without a stack
	StackSize  int    `json:"stack_size"`
	URL        string `json:"url"`
	UpdatedAt  string `json:"updated_at"`
}

type Pulls struct {
	Pulls []ListedPull `json:"pulls"`
	More  bool         `json:"more"`
}

// FullPull is a push request with all that was said and done.
type FullPull struct {
	Pull
	Mergeable bool      `json:"mergeable"`
	Conflicts []string  `json:"conflicts"`
	Missing   []string  `json:"missing"` // what a merge still needs, in words
	Stack     []int64   `json:"stack"`   // numbers, bottom first
	Commits   []Commit  `json:"commits"`
	Checks    []Check   `json:"checks"`
	Reviews   []Review  `json:"reviews"`
	Comments  []Comment `json:"comments"`
	View      *PullView `json:"view,omitempty"` // only for those who ask for it
}
