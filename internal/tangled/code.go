package tangled

import (
	"cmp"
	"context"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
)

type who struct {
	Name string `json:"name"`
	When string `json:"when"`
}

// wireCommit is a commit as knots describe it. The branch list and the others
// have different names for its ID.
type wireCommit struct {
	Hash      string   `json:"hash"`
	OID       string   `json:"oid"`
	Name      string   `json:"name"` // of the branch
	Message   string   `json:"message"`
	Author    who      `json:"author"`
	Committer *who     `json:"committer"`
	Parents   []string `json:"parents"` // only the index tells
}

// commit has only what the pages need. ok is false if it cannot be shown.
func commit(c wireCommit) (gitobj.Commit, bool) {
	oid := cmp.Or(c.Hash, c.OID)
	if !oidRE.MatchString(oid) {
		return gitobj.Commit{}, false
	}
	by := func(w who) string {
		return gitobj.Ident(strings.NewReplacer("<", "", ">", "").Replace(clean.Line(w.Name, 100)), "", time.Unix(clean.Time(w.When), 0))
	}
	if c.Committer == nil {
		c.Committer = &c.Author
	}
	g := gitobj.Commit{OID: oid, Message: strings.ToValidUTF8(c.Message, "\uFFFD"), Headers: []gitobj.Header{{Key: "author", Value: by(c.Author)}, {Key: "committer", Value: by(*c.Committer)}}}
	for _, p := range first(c.Parents, 20) {
		if oidRE.MatchString(p) {
			g.Headers = append(g.Headers, gitobj.Header{Key: "parent", Value: p})
		}
	}
	return g, true
}

// knot asks the server of a repo. What belongs to a commit never changes, so
// fixed answers are used again for as long as there is room.
func knot[T any](ctx context.Context, s *Service, r *Repo, method string, q url.Values, fixed bool) (*T, error) {
	q.Set("repo", r.ID)
	age := int64(0)
	if !fixed {
		age = time.Now().Unix() / int64(fresh.Seconds())
	}
	return get[T](ctx, s, r.knot, "org.tangled.git."+method, q, age)
}

const maxBranches = 100 // that a knot lists at once

// Branches lists the default one first. total can be more than the list has.
func (s *Service) Branches(ctx context.Context, r *Repo) (tips []browse.Tip, total int, err error) {
	list, err := knot[struct {
		Branches []wireCommit `json:"branches"`
		Total    int          `json:"total"`
		Default  string       `json:"defaultBranch"`
	}](ctx, s, r, "listBranches", url.Values{"limit": {strconv.Itoa(maxBranches)}}, false)
	if err != nil {
		return nil, 0, err
	}
	main := r.main
	if clean.Branch(list.Default) {
		main = list.Default
	}
	for _, b := range first(list.Branches, maxBranches) {
		if c, ok := commit(b); ok && clean.Branch(b.Name) {
			tips = append(tips, browse.Tip{Branch: browse.Branch{Name: b.Name, OID: c.OID}, Commit: c, Default: b.Name == main})
		}
	}
	at := slices.IndexFunc(tips, func(t browse.Tip) bool { return t.Default })
	if at < 0 && len(tips) > 0 && main != "" { // it is not among the newest
		if t, err := s.branch(ctx, r, main); err == nil {
			t.Default = true
			tips, at = append(tips, *t), len(tips)
		} else if !missing(err) {
			return nil, 0, err
		}
	}
	if at > 0 {
		t := tips[at]
		copy(tips[1:at+1], tips[:at])
		tips[0] = t
	}
	return tips, max(list.Total, len(tips)), nil
}

func (s *Service) branch(ctx context.Context, r *Repo, name string) (*browse.Tip, error) {
	if !clean.Branch(name) {
		return nil, fail.ErrNotFound
	}
	b, err := knot[wireCommit](ctx, s, r, "getBranch", url.Values{"name": {name}}, false)
	if err != nil {
		return nil, err
	}
	c, ok := commit(*b)
	if !ok || b.Name != name {
		return nil, errSilent
	}
	return &browse.Tip{Branch: browse.Branch{Name: name, OID: c.OID}, Commit: c}, nil
}

const maxTries = 5 // for branches that are not in the list

// at finds the branch that rest starts with, and the path after it. The tip is
// nil for a repo without commits.
func (s *Service) at(ctx context.Context, r *Repo, rest string) (tip *browse.Tip, file string, all []browse.Branch, err error) {
	tips, total, err := s.Branches(ctx, r)
	if err != nil {
		return nil, "", nil, err
	}
	for i, t := range tips {
		all = append(all, t.Branch)
		if rest == t.Name || strings.HasPrefix(rest, t.Name+"/") {
			tip = &tips[i]
		}
	}
	switch {
	case rest == "" && len(tips) == 0:
		return nil, "", nil, nil
	case rest == "":
		return &tips[0], "", all, nil
	case !clean.Path(rest):
		return nil, "", nil, fail.ErrNotFound
	case tip != nil:
		return tip, strings.Trim(rest[len(tip.Name):], "/"), all, nil
	case total <= len(tips):
		return nil, "", nil, fail.ErrNotFound
	}
	parts := strings.Split(rest, "/")
	for n := 1; n <= min(len(parts), maxTries); n++ {
		tip, err := s.branch(ctx, r, strings.Join(parts[:n], "/"))
		if err == nil {
			return tip, strings.Join(parts[n:], "/"), append(all, tip.Branch), nil
		} else if !missing(err) {
			return nil, "", nil, err
		}
	}
	return nil, "", nil, fail.ErrNotFound
}

type entry struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}

func (e entry) kind() browse.Kind {
	switch strings.TrimLeft(e.Mode, "0") {
	case "40000":
		return browse.Folder
	case "120000":
		return browse.Link
	case "160000":
		return browse.Submodule
	}
	return browse.File
}

func (s *Service) tree(ctx context.Context, r *Repo, oid, dir string) ([]entry, error) {
	t, err := knot[struct {
		Entries []entry `json:"entries"`
	}](ctx, s, r, "getTree", url.Values{"ref": {oid}, "path": {dir}}, true)
	if err != nil {
		return nil, err
	}
	var out []entry
	for _, e := range t.Entries {
		if clean.Path(e.Name) && !strings.Contains(e.Name, "/") {
			out = append(out, e)
		}
	}
	return out, nil
}

// rows lists folders first.
func rows(list []entry, dir string, depth int) []browse.Row {
	var out []browse.Row
	for _, folders := range []bool{true, false} {
		for _, e := range list {
			if (e.kind() == browse.Folder) != folders {
				continue
			}
			if len(out) == browse.MaxRows {
				return append(out, browse.Row{Depth: depth, Hidden: len(list) - browse.MaxRows})
			}
			out = append(out, browse.Row{Name: e.Name, Path: path.Join(dir, e.Name), Kind: e.kind(), Depth: depth})
		}
	}
	return out
}

const maxDepth = 40 // of folders

// Files shows what is at rest, which is a branch and a path as in
// browse.Service.Open.
func (s *Service) Files(ctx context.Context, r *Repo, rest string) (*browse.View, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	tip, file, all, err := s.at(ctx, r, rest)
	if err != nil {
		return nil, err
	} else if tip == nil {
		return &browse.View{}, nil
	}
	v := &browse.View{Branches: all, Branch: tip.Branch, Tip: tip.Commit, Path: file}
	var parts []string
	if file != "" {
		parts = strings.Split(file, "/")
	}
	if len(parts) > maxDepth {
		return nil, fail.ErrNotFound
	}
	// All folders on the way are asked for at once. The last part may be a file.
	levels := make([][]entry, len(parts)+1)
	err = each(len(levels), 4, func(i int) (err error) {
		levels[i], err = s.tree(ctx, r, tip.OID, strings.Join(parts[:i], "/"))
		if i > 0 && i == len(parts) && missing(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	v.Rows = rows(levels[0], "", 0)
	at, dir := -1, "" // the row of the folder we are in
	for i, name := range parts {
		n := slices.IndexFunc(levels[i], func(e entry) bool { return e.Name == name })
		if n < 0 {
			return nil, fail.ErrNotFound
		}
		e, last, full := levels[i][n], i == len(parts)-1, path.Join(dir, name)
		here := slices.IndexFunc(v.Rows, func(w browse.Row) bool { return w.Path == full && w.Hidden == 0 })
		if here < 0 { // not among the rows shown: add it right below its folder
			here = at + 1
			v.Rows = slices.Insert(v.Rows, here, browse.Row{Name: name, Path: full, Kind: e.kind(), Depth: i})
		}
		v.Rows[here].Current = last
		if e.kind() != browse.Folder {
			if !last {
				return nil, fail.ErrNotFound
			}
			v.File, err = s.file(ctx, r, tip.Branch, full, e)
			return v, err
		}
		v.Rows[here].Open, at, dir = true, here, full
		v.Rows = slices.Insert(v.Rows, here+1, rows(levels[i+1], full, i+1)...)
	}
	v.Folder = true
	list := levels[len(parts)]
	v.Entries = rows(list, file, 0)
	var names []string
	for _, e := range list {
		if e.kind() == browse.File {
			names = append(names, e.Name)
		}
	}
	if n := browse.Readme(names); n >= 0 {
		e := list[slices.IndexFunc(list, func(e entry) bool { return e.Name == names[n] })]
		v.File, err = s.file(ctx, r, tip.Branch, path.Join(file, e.Name), e)
	}
	return v, err
}

func (s *Service) file(ctx context.Context, r *Repo, b browse.Branch, p string, e entry) (*browse.Content, error) {
	if e.kind() == browse.Submodule {
		c := &browse.Content{Path: p, Kind: browse.Submodule}
		full, err := knot[entry](ctx, s, r, "getEntry", url.Values{"ref": {b.OID}, "path": {p}}, true)
		if err == nil && oidRE.MatchString(full.OID) {
			c.Text = full.OID
		}
		return c, err
	}
	var data []byte
	if e.Size <= browse.MaxFile {
		var err error
		if data, err = s.blob(ctx, r, b.OID, p, browse.MaxFile); err == errLarge {
			data = nil
		} else if err != nil {
			return nil, err
		}
	}
	return browse.Foreign(r.Repo, b.Name, p, e.kind(), data), nil
}

// blob is never nil without an error.
func (s *Service) blob(ctx context.Context, r *Repo, oid, p string, most int64) ([]byte, error) {
	return s.blobFrom(ctx, r.knot+"/xrpc/org.tangled.git.getBlob", r.ID, oid, p, most)
}

func (s *Service) blobFrom(ctx context.Context, at, did, oid, p string, most int64) ([]byte, error) {
	at += "?" + url.Values{"repo": {did}, "ref": {oid}, "path": {p}}.Encode()
	return cache.Through(s.cache, at, func() ([]byte, int, error) {
		b, err := s.fetch(ctx, at, most)
		return b, len(b), err
	})
}

// MaxPage is the last page of commits that can be opened here.
const MaxPage = 40

// Log lists the commits of a branch. Pages start at 1.
func (s *Service) Log(ctx context.Context, r *Repo, name string, page int) (*browse.Log, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	if page = max(page, 1); page > MaxPage || name == "" {
		return nil, fail.ErrNotFound
	}
	tip, file, all, err := s.at(ctx, r, name)
	if err != nil {
		return nil, err
	} else if tip == nil || file != "" {
		return nil, fail.ErrNotFound
	}
	l := &browse.Log{Branches: all, Branch: tip.Branch, Page: page}
	// Two pages fit in an answer, and each answer says where the next starts.
	cursor := ""
	for n := 0; ; n++ {
		q := url.Values{"ref": {tip.OID}, "limit": {strconv.Itoa(2 * browse.PageSize)}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		list, err := knot[struct {
			Commits []wireCommit `json:"commits"`
			Cursor  string       `json:"cursor"`
		}](ctx, s, r, "listCommits", q, true)
		if err != nil {
			return nil, err
		}
		more := list.Cursor != "" && list.Cursor != cursor && len(list.Commits) >= 2*browse.PageSize
		if n < (page-1)/2 {
			if !more {
				return l, nil
			}
			cursor = list.Cursor
			continue
		}
		some := first(list.Commits, 2*browse.PageSize)
		if page%2 == 0 {
			some = some[min(len(some), browse.PageSize):]
		} else {
			more = more || len(some) > browse.PageSize
			some = first(some, browse.PageSize)
		}
		for _, c := range some {
			if g, ok := commit(c); ok {
				l.Commits = append(l.Commits, g)
			}
		}
		l.More = more
		return l, nil
	}
}

const (
	maxChanged = 60      // files of a commit
	maxSide    = 1 << 19 // of one of them, before or after
	maxSides   = 6 << 20 // of all of them
)

type side struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Binary bool   `json:"isBinary"`
	Module bool   `json:"isSubmodule"`
	OID    string `json:"oid"`
}

// Commit shows a commit and what it changes. Knots only say which lines differ,
// so the diff is made here from both versions of the files.
func (s *Service) Commit(ctx context.Context, r *Repo, oid string) (*browse.Change, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	if !oidRE.MatchString(oid) {
		return nil, fail.ErrNotFound
	}
	list, err := knot[struct {
		Commits []wireCommit `json:"commits"`
	}](ctx, s, r, "listCommits", url.Values{"ref": {oid}, "limit": {"1"}}, true)
	if err != nil {
		return nil, err
	}
	if len(list.Commits) == 0 {
		return nil, fail.ErrNotFound
	}
	g, ok := commit(list.Commits[0])
	if !ok || g.OID != oid {
		return nil, errSilent
	}
	x := &browse.Change{Commit: g}
	before := oid + "~1"
	d, err := knot[wireDiff](ctx, s, r, "getDiff", url.Values{"base": {before}, "head": {oid}}, true)
	if missing(err) || err == errLarge { // the first commit has nothing to compare it to
		x.TooLarge = true
		return x, nil
	} else if err != nil {
		return nil, err
	}
	x.Files, x.TooLarge, err = makeDiff(d.Diffs, func(p pair) (a, b diff.Side, err error) {
		if a, err = s.side(ctx, r, before, p.Old); err == nil {
			b, err = s.side(ctx, r, oid, p.New)
		}
		return a, b, err
	})
	x.Count()
	return x, err
}

// pair is a file before and after, as an answer tells it.
type pair struct {
	Old side `json:"lhsSrc"`
	New side `json:"rhsSrc"`
}

type wireDiff struct {
	Diffs []pair `json:"diffs"`
}

// makeDiff gets both versions of each file and compares them, unless that is
// too much.
func makeDiff(list []pair, load func(pair) (a, b diff.Side, err error)) (files []diff.File, large bool, err error) {
	all := int64(0)
	for _, f := range list {
		for _, e := range []side{f.Old, f.New} {
			if !e.Binary {
				all += max(e.Size, 0)
			}
			if e.Path != "" && !clean.Branch(e.Path) || !e.Binary && e.Size > maxSide {
				large = true
			}
		}
	}
	if large || len(list) > maxChanged || all > maxSides {
		return nil, true, nil
	}
	files = make([]diff.File, len(list))
	err = each(len(list), 3, func(i int) error {
		a, b, err := load(list[i])
		if err == nil {
			files[i] = diff.Make(a, b)
		}
		return err
	})
	if err == errLarge {
		return nil, true, nil
	} else if err != nil {
		return nil, false, err
	}
	return slices.DeleteFunc(files, func(f diff.File) bool { return f.New == "" }), false, nil
}

func (s *Service) side(ctx context.Context, r *Repo, ref string, e side) (diff.Side, error) {
	return s.sideFrom(ctx, r.knot+"/xrpc/org.tangled.git.getBlob", r.ID, ref, e)
}

func (s *Service) sideFrom(ctx context.Context, at, did, ref string, e side) (diff.Side, error) {
	switch {
	case e.Path == "" || e.OID != "" && strings.Trim(e.OID, "0") == "": // it is new, or gone
		return diff.Side{}, nil
	case e.Binary:
		return diff.Side{Path: e.Path, Data: append([]byte{0}, e.OID...)}, nil
	case e.Module:
		return diff.Side{Path: e.Path, Data: []byte("Subproject commit " + clean.Line(e.OID, 64) + "\n")}, nil
	}
	data, err := s.blobFrom(ctx, at, did, ref, e.Path, maxSide)
	return diff.Side{Path: e.Path, Data: data}, err
}
