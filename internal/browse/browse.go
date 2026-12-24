// Package browse shows the files, branches and commits of a repo.
//
// Names from visitors are only ever looked up in what Git listed, never given
// to Git. Callers check access first.
package browse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/markdown"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	maxTree    = 4 << 20
	MaxFile    = 1 << 20
	maxPreview = 512 << 10 // of Markdown
	maxTips    = 4 << 20   // of commit messages in the branch list
	timeout    = 30 * time.Second

	maxBlame      = 4 << 20
	maxBlameLines = 10_000
	blameTimeout  = 15 * time.Second // it can walk the whole history

	MaxRows     = 2000 // shown of one folder
	MaxBranches = 500  // shown
	PageSize    = 50   // commits
	maxPage     = 200
)

const errFolder = fail.Invalid("This folder is too large to show here. Clone the repo to look at it.")

type Service struct {
	store repo.Store
	cache *cache.Cache
}

func New(store repo.Store) *Service { return &Service{store: store, cache: cache.New(24 << 20)} }

type Branch struct{ Name, OID string }

const heads = "refs/heads/"

// branches are sorted by name, with the default one first. A new repo has none.
func (s *Service) branches(ctx context.Context, r *repo.Repo) ([]Branch, error) {
	refs, err := s.store.Refs(ctx, r.ID, heads)
	if err != nil {
		return nil, err
	}
	out := make([]Branch, len(refs))
	for i, ref := range refs {
		out[i] = Branch{strings.TrimPrefix(ref.Name, heads), ref.OID}
	}
	rank := func(b Branch) int {
		switch b.Name {
		case "main":
			return 0
		case "master":
			return 1
		}
		return 2
	}
	slices.SortFunc(out, func(a, b Branch) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// split finds the branch at the start of an address. Git never has both the
// branches "a" and "a/b", so at most one fits.
func split(list []Branch, rest string) (b Branch, file string, ok bool) {
	for _, b := range list {
		if rest == b.Name {
			return b, "", true
		}
		if f, ok := strings.CutPrefix(rest, b.Name+"/"); ok {
			return b, strings.Trim(f, "/"), true
		}
	}
	return Branch{}, "", false
}

type Kind int

const (
	File Kind = iota
	Folder
	Link
	Submodule
)

func kind(e gitobj.Entry) Kind {
	switch e.Mode {
	case "40000":
		return Folder
	case "120000":
		return Link
	case "160000":
		return Submodule
	}
	return File
}

// Row is a line of the file list.
type Row struct {
	Name, Path    string
	Kind          Kind
	Depth         int
	Open, Current bool
	Hidden        int // set on a row that stands for this many others
}

// Content is an opened file.
type Content struct {
	Path     string
	Kind     Kind
	Size     int
	Text     string
	HTML     string // of Markdown, safe to show
	Lines    int
	Binary   bool
	TooLarge bool
}

func (c *Content) Name() string { return path.Base(c.Path) }

type View struct {
	Branches []Branch // empty for a repo without commits
	Branch   Branch
	Tip      gitobj.Commit // the newest on Branch
	Path     string
	Folder   bool // Path is a folder
	Rows     []Row
	Entries  []Row    // of the folder at Path
	File     *Content // the file at Path, or the README of the folder
	Line     int      // to point at, or 0
}

// Open shows what is at rest: a branch name, and a path after it. An empty
// rest means the top of the default branch.
func (s *Service) Open(ctx context.Context, r *repo.Repo, rest string) (*View, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	v, err := s.open(ctx, r, rest)
	return v, busy(err)
}

// busy tells visitors to come back when Git did not finish in time.
func busy(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fail.ErrBusy
	}
	return err
}

func (s *Service) open(ctx context.Context, r *repo.Repo, rest string) (*View, error) {
	list, err := s.branches(ctx, r)
	if err != nil {
		return nil, err
	}
	v := &View{Branches: list}
	if rest != "" {
		var ok bool
		if v.Branch, v.Path, ok = split(list, rest); !ok {
			return nil, fail.ErrNotFound
		}
	} else if len(list) == 0 {
		return v, nil
	} else {
		v.Branch = list[0]
	}
	v.Tip, err = cache.Through(s.cache, r.ID+" tip "+v.Branch.OID, func() (gitobj.Commit, int, error) {
		c, err := s.commits(ctx, r.ID, []string{v.Branch.OID})
		if err != nil {
			return gitobj.Commit{}, 0, err
		}
		size := len(c[0].Message) + 200
		for _, h := range c[0].Headers {
			size += len(h.Key) + len(h.Value)
		}
		return c[0], size, nil
	})
	if err != nil {
		return nil, err
	}

	var parts []string
	if v.Path != "" {
		parts = strings.Split(v.Path, "/")
	}
	entries, err := s.tree(ctx, r.ID, v.Tip.Tree())
	if err != nil {
		return nil, err
	}
	v.Rows = rows(entries, "", 0)
	at := -1 // row of the folder we are in
	for i, name := range parts {
		dir := strings.Join(parts[:i], "/")
		n := slices.IndexFunc(entries, func(e gitobj.Entry) bool { return e.Name == name })
		if n < 0 {
			return nil, fail.ErrNotFound
		}
		e, last := entries[n], i == len(parts)-1
		here := slices.IndexFunc(v.Rows, func(w Row) bool { return w.Path == path.Join(dir, name) && w.Hidden == 0 })
		if here < 0 { // not among the rows shown: add it right below its folder
			here = at + 1
			v.Rows = slices.Insert(v.Rows, here, Row{Name: name, Path: path.Join(dir, name), Kind: kind(e), Depth: i})
		}
		v.Rows[here].Current = last
		if kind(e) != Folder {
			if !last {
				return nil, fail.ErrNotFound
			}
			v.File, err = s.file(ctx, r, v.Branch, v.Path, e)
			return v, err
		}
		if entries, err = s.tree(ctx, r.ID, e.OID); err != nil {
			return nil, err
		}
		v.Rows[here].Open, at = true, here
		v.Rows = slices.Insert(v.Rows, here+1, rows(entries, path.Join(dir, name), i+1)...)
	}
	v.Folder = true
	v.Entries = rows(entries, v.Path, 0)
	if e, ok := readme(entries); ok {
		v.File, err = s.file(ctx, r, v.Branch, path.Join(v.Path, e.Name), e)
	}
	return v, err
}

// rows lists folders first.
func rows(entries []gitobj.Entry, dir string, depth int) []Row {
	out := make([]Row, 0, min(len(entries), MaxRows)+1)
	for _, folders := range []bool{true, false} {
		for _, e := range entries {
			if (kind(e) == Folder) != folders {
				continue
			}
			if len(out) == MaxRows {
				return append(out, Row{Depth: depth, Hidden: len(entries) - MaxRows})
			}
			out = append(out, Row{Name: e.Name, Path: path.Join(dir, e.Name), Kind: kind(e), Depth: depth})
		}
	}
	return out
}

func readme(entries []gitobj.Entry) (best gitobj.Entry, ok bool) {
	rank := len(readmes)
	for _, e := range entries {
		if n := slices.Index(readmes, strings.ToLower(e.Name)); n >= 0 && n < rank && kind(e) == File {
			best, rank = e, n
		}
	}
	return best, rank < len(readmes)
}

var readmes = []string{"readme.md", "readme.markdown", "readme", "readme.txt"}

func (s *Service) tree(ctx context.Context, repoID, oid string) ([]gitobj.Entry, error) {
	return cache.Through(s.cache, repoID+" tree "+oid, func() ([]gitobj.Entry, int, error) {
		objs, err := s.store.ReadObjects(ctx, repoID, []string{oid}, maxTree)
		if errors.Is(err, repo.ErrTooLarge) {
			return nil, 0, errFolder
		} else if err != nil {
			return nil, 0, err
		}
		list, err := gitobj.ParseTree(objs[0].Data)
		return list, 4 * len(objs[0].Data), err
	})
}

func isMarkdown(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	return ext == ".md" || ext == ".markdown"
}

func (s *Service) file(ctx context.Context, r *repo.Repo, b Branch, p string, e gitobj.Entry) (*Content, error) {
	c := &Content{Path: p, Kind: kind(e)}
	if c.Kind == Submodule {
		c.Text = e.OID
		return c, nil
	}
	data, err := cache.Through(s.cache, r.ID+" blob "+e.OID, func() ([]byte, int, error) {
		objs, err := s.store.ReadObjects(ctx, r.ID, []string{e.OID}, MaxFile)
		if err != nil {
			return nil, 0, err
		}
		return objs[0].Data, len(objs[0].Data), nil
	})
	if errors.Is(err, repo.ErrTooLarge) {
		c.TooLarge = true
		return c, nil
	} else if err != nil {
		return nil, err
	}
	if c.read(data); c.Text != "" && c.Kind == File && isMarkdown(p) && len(data) <= maxPreview {
		at := markdown.Base{Root: TreeURL(r, b.Name, ""), Dir: path.Dir("/" + p)}
		c.HTML, _ = cache.Through(s.cache, fmt.Sprintf("%s html %s %q %q", r.ID, e.OID, at.Root, at.Dir), func() (string, int, error) {
			h := markdown.File(c.Text, at)
			return h, len(h), nil
		})
	}
	return c, nil
}

func (c *Content) read(data []byte) {
	c.Size = len(data)
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		c.Binary = true
		return
	}
	c.Text = string(data)
	c.Lines = strings.Count(strings.TrimSuffix(c.Text, "\n"), "\n") + 1
}

// Foreign is a file of a repo that is not on this Cast. data is nil if it is
// too large.
func Foreign(r *repo.Repo, branch, p string, k Kind, data []byte) *Content {
	c := &Content{Path: p, Kind: k, TooLarge: data == nil}
	if data == nil {
		return c
	}
	if c.read(data); c.Text != "" && k == File && isMarkdown(p) && len(data) <= maxPreview {
		c.HTML = markdown.File(c.Text, markdown.Base{Root: TreeURL(r, branch, ""), Dir: path.Dir("/" + p)})
	}
	return c
}

// Readme finds the file to show below a folder among its names, or returns -1.
func Readme(names []string) int {
	at, rank := -1, len(readmes)
	for i, name := range names {
		if n := slices.Index(readmes, strings.ToLower(name)); n >= 0 && n < rank {
			at, rank = i, n
		}
	}
	return at
}

// TreeURL is the escaped address of a file or folder.
func TreeURL(r *repo.Repo, branch, file string) string {
	return "/" + r.Path() + "/tree/" + Escape(path.Join(branch, file))
}

// Escape makes a branch name or path safe in an address, but keeps slashes.
func Escape(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (s *Service) commits(ctx context.Context, repoID string, oids []string) ([]gitobj.Commit, error) {
	objs, err := s.store.ReadObjects(ctx, repoID, oids, maxTips)
	if err != nil {
		return nil, err
	}
	out := make([]gitobj.Commit, len(objs))
	for i, o := range objs {
		if out[i], err = gitobj.ParseCommit(o); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Tip is a branch with its newest commit.
type Tip struct {
	Branch
	Commit  gitobj.Commit
	Default bool
}

// Branches lists the default branch and then the most recently changed. total
// can be more than the list has.
func (s *Service) Branches(ctx context.Context, r *repo.Repo) (tips []Tip, total int, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	list, err := s.branches(ctx, r)
	if err != nil {
		return nil, 0, busy(err)
	}
	total = len(list)
	list = list[:min(total, MaxBranches)]
	oids := make([]string, len(list))
	for i, b := range list {
		oids[i] = b.OID
	}
	commits, err := s.commits(ctx, r.ID, oids)
	if errors.Is(err, repo.ErrTooLarge) { // huge messages: names alone will do
		commits, err = make([]gitobj.Commit, len(list)), nil
	} else if err != nil {
		return nil, 0, busy(err)
	}
	for i, b := range list {
		tips = append(tips, Tip{b, commits[i], i == 0})
	}
	if len(tips) > 0 {
		slices.SortStableFunc(tips[1:], func(a, b Tip) int { return b.Commit.When().Compare(a.Commit.When()) })
	}
	return tips, total, nil
}

type Log struct {
	Branches []Branch
	Branch   Branch
	Commits  []gitobj.Commit
	Page     int
	More     bool
}

// Log lists the commits of a branch, newest first. Pages start at 1.
func (s *Service) Log(ctx context.Context, r *repo.Repo, branch string, page int) (*Log, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	list, err := s.branches(ctx, r)
	if err != nil {
		return nil, busy(err)
	}
	b, rest, ok := split(list, branch)
	page = max(page, 1)
	if !ok || rest != "" || page > maxPage {
		return nil, fail.ErrNotFound
	}
	l := &Log{Branches: list, Branch: b, Page: page}
	l.Commits, err = cache.Through(s.cache, fmt.Sprint(r.ID, " log ", b.OID, " ", page), func() ([]gitobj.Commit, int, error) {
		oids, err := s.store.RevList(ctx, r.ID, repo.RevQuery{To: b.OID, ByDate: true, Skip: (page - 1) * PageSize, Max: PageSize + 1})
		if err != nil || len(oids) == 0 {
			return nil, 0, err
		}
		c, err := s.commits(ctx, r.ID, oids)
		size := 0
		for _, x := range c {
			size += len(x.Message) + 1000
		}
		return c, size, err
	})
	if errors.Is(err, repo.ErrTooLarge) {
		return nil, fail.Invalid("These commit messages are too large to show here.")
	} else if err != nil {
		return nil, busy(err)
	}
	if len(l.Commits) > PageSize {
		l.Commits, l.More = l.Commits[:PageSize], true
	}
	return l, nil
}

// Blamed is a run of lines from one commit.
type Blamed struct {
	repo.BlameHunk
	Text string
}

// Blame tells who last changed the lines of the file that v shows.
func (s *Service) Blame(ctx context.Context, r *repo.Repo, v *View) ([]Blamed, error) {
	f := v.File
	if v.Folder || f == nil || f.Kind != File || f.Text == "" {
		return nil, fail.ErrNotFound
	}
	if f.Lines > maxBlameLines {
		return nil, fail.Invalid("This file is too long to blame here. Clone the repo and run git blame.")
	}
	return cache.Through(s.cache, fmt.Sprintf("%s blame %s %q", r.ID, v.Branch.OID, v.Path), func() ([]Blamed, int, error) {
		ctx, cancel := context.WithTimeout(ctx, blameTimeout)
		defer cancel()
		hunks, err := s.store.Blame(ctx, r.ID, v.Branch.OID, v.Path, maxBlame)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, repo.ErrTooLarge) {
			return nil, 0, fail.Invalid("The history of this file is too long to blame here. Clone the repo and run git blame.")
		} else if err != nil {
			return nil, 0, err
		}
		lines := strings.SplitAfter(f.Text, "\n")
		out, size := make([]Blamed, 0, len(hunks)), len(f.Text)
		for _, h := range hunks {
			if h.Start < 1 || h.Lines < 1 || h.Start-1+h.Lines > len(lines) {
				return nil, 0, errors.New("blame does not match the file")
			}
			out = append(out, Blamed{h, strings.Join(lines[h.Start-1:h.Start-1+h.Lines], "")})
			size += 200 + len(h.Subject) + len(h.Author)
		}
		return out, size, nil
	})
}
