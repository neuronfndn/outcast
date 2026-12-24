package casts

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/markdown"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/wire"
)

// Repo is one on another Cast.
type Repo struct {
	*repo.Repo
	URL       string // its page there
	HTTP, SSH string // addresses to clone it from
	host      string
	path      string // in the API
}

// Repo finds a repo by the name of its owner, such as sam@cast.example.com.
func (s *Service) Repo(ctx context.Context, owner, name string) (*Repo, error) {
	user, host, _ := Split(owner)
	host, err := s.open(ctx, host)
	if err != nil {
		return nil, err
	}
	if account.CheckUsername(user) != nil || !nameRE.MatchString(name) {
		return nil, fail.ErrNotFound
	}
	full, err := get[wire.FullRepo](ctx, s, host, "/repos/"+user+"/"+name)
	if err != nil {
		return nil, err
	}
	row, ok := rowOf(full.Repo)
	if !ok || full.Owner != user || !strings.EqualFold(row.Name, name) {
		return nil, fail.ErrNotFound
	}
	there := user + "/" + row.Name
	r := &Repo{Repo: &repo.Repo{Repo: row, Owner: owner, Access: repo.Read, Cast: host}, URL: s.base(host) + "/" + there, host: host, path: "/repos/" + there}
	r.ID = r.Path()
	r.HTTP = r.URL + ".git"
	if sshRE.MatchString(full.CloneSSH) && sshHost(full.CloneSSH) == hostname(host) && strings.HasSuffix(full.CloneSSH, there+".git") {
		r.SSH = full.CloneSSH
	}
	return r, nil
}

// People copy these addresses into a terminal.
var sshRE = regexp.MustCompile(`^(git@[a-z0-9.-]+:|ssh://git@[a-z0-9.-]+(:[0-9]{1,5})?/)[A-Za-z0-9._-]+/[A-Za-z0-9._-]+\.git$`)

func sshHost(s string) string {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "ssh://"), "git@")
	return s[:strings.IndexAny(s, ":/")]
}

func hostname(host string) string {
	name, _, _ := strings.Cut(host, ":")
	return name
}

// Files shows what is at rest, which is a branch and a path as in
// browse.Service.Open. The state is that of the checks of the newest commit.
func (s *Service) Files(ctx context.Context, r *Repo, rest string) (v *browse.View, state string, err error) {
	at := r.path + "/files"
	if rest != "" {
		if !clean.Path(rest) {
			return nil, "", fail.ErrNotFound
		}
		at += "/" + browse.Escape(rest)
	}
	f, err := get[wire.Files](ctx, s, r.host, at+"?around=1")
	if err != nil {
		return nil, "", err
	}
	if f.Branch == "" {
		return &browse.View{}, "", nil
	}
	a := f.Around
	if !clean.Branch(f.Branch) || !oidRE.MatchString(f.Commit) || f.Path != "" && !clean.Path(f.Path) || rest != "" && path.Join(f.Branch, f.Path) != rest || a == nil || a.Latest == nil {
		return nil, "", silent(r.host)
	}
	tip, ok := commit(*a.Latest)
	if !ok {
		return nil, "", silent(r.host)
	}
	v = &browse.View{Branch: browse.Branch{Name: f.Branch, OID: f.Commit}, Tip: tip, Path: f.Path, Folder: f.Kind == "folder", Rows: rows(a.Tree, f.Path)}
	for _, b := range first(a.Branches, 100) {
		if clean.Branch(b) {
			v.Branches = append(v.Branches, browse.Branch{Name: b})
		}
	}
	if len(v.Branches) == 0 {
		v.Branches = []browse.Branch{v.Branch}
	}
	if !v.Folder {
		kind, ok := kinds[f.Kind]
		if !ok || f.Path == "" {
			return nil, "", silent(r.host)
		}
		v.File = content(r, v, f.Path, kind, f.Content)
		return v, checkState(a.Checks), nil
	}
	if f.Entries != nil {
		v.Entries = rows(*f.Entries, "")
	}
	if a.Readme != nil && clean.Path(a.Readme.Path) {
		v.File = content(r, v, a.Readme.Path, browse.File, a.Readme.Content)
	}
	return v, checkState(a.Checks), nil
}

const maxPreview = 512 << 10 // of Markdown

func content(r *Repo, v *browse.View, p string, kind browse.Kind, in wire.Content) *browse.Content {
	c := &browse.Content{Path: p, Kind: kind, Binary: in.Binary, TooLarge: in.TooLarge}
	if in.Size != nil {
		c.Size = max(*in.Size, 0)
	}
	if in.Text == nil || c.Binary || c.TooLarge {
		return c
	}
	c.Text = strings.ToValidUTF8(*in.Text, "\uFFFD")
	c.Size = len(c.Text)
	c.Lines = strings.Count(strings.TrimSuffix(c.Text, "\n"), "\n") + 1
	ext := strings.ToLower(path.Ext(p))
	if kind == browse.File && (ext == ".md" || ext == ".markdown") && len(c.Text) <= maxPreview {
		c.HTML = markdown.File(c.Text, markdown.Base{Root: browse.TreeURL(r.Repo, v.Branch.Name, ""), Dir: path.Dir("/" + p)})
	}
	return c
}

func (s *Service) Branches(ctx context.Context, r *Repo) (tips []browse.Tip, protected map[string]bool, more bool, err error) {
	list, err := get[wire.Branches](ctx, s, r.host, r.path+"/branches")
	if err != nil {
		return nil, nil, false, err
	}
	protected = map[string]bool{}
	for _, b := range first(list.Branches, browse.MaxBranches) {
		if !clean.Branch(b.Name) || !oidRE.MatchString(b.Commit) {
			continue
		}
		t := browse.Tip{Branch: browse.Branch{Name: b.Name, OID: b.Commit}, Default: b.Default}
		if b.Latest != nil {
			t.Commit, _ = commit(*b.Latest)
		}
		tips = append(tips, t)
		protected[b.Name] = b.Protected
	}
	return tips, protected, list.More, nil
}

// Log lists the commits of a branch. Pages start at 1.
func (s *Service) Log(ctx context.Context, r *Repo, branch string, page int) (*browse.Log, error) {
	if !clean.Branch(branch) {
		return nil, fail.ErrNotFound
	}
	page = max(page, 1)
	list, err := get[wire.Commits](ctx, s, r.host, r.path+"/commits?"+url.Values{"branch": {branch}, "page": {strconv.Itoa(page)}}.Encode())
	if err != nil {
		return nil, err
	}
	tips, _, _, err := s.Branches(ctx, r)
	if err != nil {
		return nil, err
	}
	l := &browse.Log{Branch: browse.Branch{Name: branch}, Commits: commits(list.Commits), Page: page, More: list.More}
	for _, t := range tips {
		l.Branches = append(l.Branches, t.Branch)
	}
	return l, nil
}

func (s *Service) Commit(ctx context.Context, r *Repo, oid string) (*browse.Change, []pull.Check, error) {
	if !oidRE.MatchString(oid) {
		return nil, nil, fail.ErrNotFound
	}
	c, err := get[wire.FullCommit](ctx, s, r.host, r.path+"/commits/"+oid)
	if err != nil {
		return nil, nil, err
	}
	g, ok := commit(c.Commit)
	if !ok || g.OID != oid {
		return nil, nil, silent(r.host)
	}
	x := &browse.Change{Commit: g, Files: files(c.Files), TooLarge: c.TooLarge}
	for _, h := range g.Headers {
		if h.Key == "parent" {
			x.Parents = append(x.Parents, h.Value)
		}
	}
	for _, f := range x.Files {
		x.Added, x.Removed = x.Added+f.Added, x.Removed+f.Removed
	}
	list, err := get[wire.Checks](ctx, s, r.host, r.path+"/commits/"+oid+"/checks")
	if err != nil {
		return nil, nil, err
	}
	return x, checks(list.Checks), nil
}

func state(s string) string {
	switch s {
	case pull.Merged, pull.Closed:
		return s
	}
	return pull.Open
}

func (s *Service) Pulls(ctx context.Context, r *Repo, open bool, before int) ([]pull.Listed, error) {
	q := url.Values{"state": {"open"}}
	if !open {
		q.Set("state", "closed")
	}
	if before > 0 {
		q.Set("before", strconv.Itoa(before))
	}
	list, err := get[wire.Pulls](ctx, s, r.host, r.path+"/pulls?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var out []pull.Listed
	for _, p := range first(list.Pulls, pull.ListSize) {
		if p.Number > 0 {
			out = append(out, pull.Listed{ListPullsRow: dbq.ListPullsRow{Number: p.Number, Title: clean.Line(p.Title, 256), State: state(p.State), Target: clean.Line(p.Target, 200), Source: clean.Line(p.Source, 200), UpdatedAt: clean.Time(p.UpdatedAt)}, AuthorName: person(p.Author, r.host), Checks: checkState(p.Checks)})
		}
	}
	return out, nil
}

// Pull is a push request with everything around it, oldest first.
type Pull struct {
	Number                     int64
	Title, Body, State, Author string
	Source, Target, Fork       string
	Created                    int64
	Commits                    []gitobj.Commit
	Checks                     []pull.Check
	Said                       []Said
}

// Said is a comment or a review.
type Said struct {
	By, Body, Verdict string
	Place             string // file and lines, for a comment on them
	At                int64
	Deleted           bool
	Replies           []Said
}

func (s *Service) Pull(ctx context.Context, r *Repo, number int64) (*Pull, error) {
	p, err := get[wire.FullPull](ctx, s, r.host, r.path+"/pulls/"+strconv.FormatInt(number, 10))
	if err != nil {
		return nil, err
	}
	if p.Number != number {
		return nil, silent(r.host)
	}
	out := &Pull{
		Number: number, Title: clean.Line(p.Title, 256), Body: p.Body, State: state(p.State), Author: person(p.Author, r.host), Created: clean.Time(p.CreatedAt),
		Source: clean.Line(p.Source, 200), Target: clean.Line(p.Target, 200), Commits: commits(p.Commits), Checks: checks(p.Checks),
	}
	if owner, name, ok := strings.Cut(p.Fork, "/"); ok && person(owner, r.host) != "" && nameRE.MatchString(name) {
		out.Fork = person(owner, r.host) + "/" + name
	}
	where := map[string]int{}
	for _, c := range first(p.Comments, maxRows) {
		x := Said{By: person(c.Author, r.host), Body: c.Body, At: clean.Time(c.CreatedAt), Deleted: c.Deleted}
		if i, ok := where[c.ReplyTo]; ok && c.ReplyTo != "" {
			out.Said[i].Replies = append(out.Said[i].Replies, x)
			continue
		}
		if c.Path != "" {
			x.Place = clean.Line(c.Path, 200)
			if c.Start > 0 {
				x.Place += " line " + strconv.Itoa(c.Start)
			}
		}
		where[c.ID] = len(out.Said)
		out.Said = append(out.Said, x)
	}
	for _, v := range first(p.Reviews, maxRows) {
		if v.Verdict == pull.Approve || v.Verdict == pull.RequestChanges {
			out.Said = append(out.Said, Said{By: person(v.Author, r.host), Body: v.Body, Verdict: v.Verdict, At: clean.Time(v.CreatedAt)})
		}
	}
	sortSaid(out.Said)
	return out, nil
}

// PullFiles is what a push request changes now.
func (s *Service) PullFiles(ctx context.Context, r *Repo, number int64) (list []diff.File, tooLarge bool, err error) {
	f, err := get[struct {
		Files    []wire.File `json:"files"`
		TooLarge bool        `json:"too_large"`
	}](ctx, s, r.host, r.path+"/pulls/"+strconv.FormatInt(number, 10)+"/files")
	if err != nil {
		return nil, false, err
	}
	return files(f.Files), f.TooLarge, nil
}

// Release is a release on another Cast. Its files are loaded from there.
type Release struct {
	Tag, Title, Notes, Author, Commit string
	Early, Latest                     bool
	Published                         int64
	URL                               string
	Files                             []ReleaseFile
}

type ReleaseFile struct {
	Name, SHA256, URL string
	Size              int64
}

func (s *Service) Releases(ctx context.Context, r *Repo) ([]Release, error) {
	list, err := get[struct {
		Releases []wire.Release `json:"releases"`
	}](ctx, s, r.host, r.path+"/releases")
	if err != nil {
		return nil, err
	}
	var out []Release
	for _, x := range first(list.Releases, 500) {
		if x.Draft || !clean.Branch(x.Tag) {
			continue
		}
		rel := Release{Tag: x.Tag, Title: clean.Line(x.Title, 200), Notes: x.Notes, Author: person(x.Author, r.host), Early: x.Early, Latest: x.Latest, URL: r.URL + "/releases/" + browse.Escape(x.Tag)}
		if oidRE.MatchString(x.Commit) {
			rel.Commit = x.Commit
		}
		if n := atOr(x.PublishedAt); n != nil {
			rel.Published = *n
		}
		for _, f := range first(x.Files, 200) {
			if idRE.MatchString(x.ID) && idRE.MatchString(f.ID) && clean.Line(f.Name, 255) == f.Name && f.Name != "" {
				rel.Files = append(rel.Files, ReleaseFile{Name: f.Name, SHA256: clean.Line(f.SHA256, 64), Size: max(f.Size, 0), URL: r.URL + "/release/" + x.ID + "/files/" + f.ID + "/" + url.PathEscape(f.Name)})
			}
		}
		out = append(out, rel)
	}
	return out, nil
}

// Profile shows someone, as sam@cast.example.com. What people there think of
// them is only a number, because a Cast can make up as many people as it likes.
func (s *Service) Profile(ctx context.Context, viewer, owner string) (*profile.Profile, error) {
	user, host, _ := Split(owner)
	host, err := s.open(ctx, host)
	if err != nil {
		return nil, err
	}
	if account.CheckUsername(user) != nil {
		return nil, fail.ErrNotFound
	}
	u, err := get[wire.User](ctx, s, host, "/users/"+user)
	if err != nil {
		return nil, err
	}
	if u.Username != user {
		return nil, fail.ErrNotFound
	}
	p := &profile.Profile{Cast: host, CastURL: s.base(host) + "/" + user, Org: u.Kind == "org", There: max(u.Vouches, 0)}
	p.User = dbq.User{Username: owner, Kind: kindOf(u.Kind), Bio: clean.Line(u.Bio, 200), Location: clean.Line(u.Location, 60), CreatedAt: clean.Time(u.CreatedAt)}
	if p.Pronouns = clean.Line(u.Pronouns, 30); badge.LooksLike(p.Pronouns) {
		p.Pronouns = ""
	}
	if p.Kind == "bot" {
		p.Badge, p.BotOf = badge.Bot, person(u.RunBy, host)
	}
	if hash, ok := strings.CutPrefix(u.Avatar, s.base(host)+"/-/avatars/"); ok && pictureRE.MatchString(hash) {
		p.Avatar = host + "/" + hash
	}
	var links []string
	for _, l := range first(u.Links, profile.MaxLinks) {
		if l = clean.WebLink(l); l != "" {
			links = append(links, l)
		}
	}
	p.Links = strings.Join(links, "\n")
	for _, r := range first(u.Repos, maxRows) {
		if row, ok := rowOf(r); ok {
			p.Repos = append(p.Repos, row)
		}
	}
	return p, s.standing(ctx, viewer, user, p)
}

func kindOf(s string) string {
	if s == "org" || s == "bot" {
		return s
	}
	return "person"
}
