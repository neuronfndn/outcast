package casts

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/advisory"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/wire"
)

// newer explains why something that every repo has now is missing.
func newer(err error, host string) error {
	if errors.Is(err, fail.ErrNotFound) {
		return fail.Invalidf("%s does not offer this yet. It may run an older Outcast.", host)
	}
	return err
}

// Blame tells who last changed the lines of the file that v shows.
func (s *Service) Blame(ctx context.Context, r *Repo, v *browse.View) ([]browse.Blamed, error) {
	f := v.File
	if v.Folder || f == nil || f.Kind != browse.File || f.Text == "" {
		return nil, fail.ErrNotFound
	}
	in, err := get[wire.Blame](ctx, s, r.host, r.path+"/blame/"+browse.Escape(v.Branch.Name+"/"+v.Path))
	if err != nil {
		return nil, newer(err, r.host)
	}
	lines := strings.SplitAfter(f.Text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var out []browse.Blamed
	next := 1
	for _, p := range in.Parts {
		// The file may have changed between the two answers.
		if p.Start != next || p.Lines < 1 || p.Lines > len(lines)-next+1 || !oidRE.MatchString(p.Commit) {
			return nil, silent(r.host)
		}
		h := browse.Blamed{Text: strings.Join(lines[next-1:next-1+p.Lines], "")}
		h.BlameHunk = repo.BlameHunk{OID: p.Commit, Start: p.Start, Lines: p.Lines, Author: clean.Line(p.Author, 200), Subject: clean.Line(p.Subject, 500), When: time.Unix(clean.Time(p.CreatedAt), 0)}
		out = append(out, h)
		next += p.Lines
	}
	if next != len(lines)+1 {
		return nil, silent(r.host)
	}
	return out, nil
}

// SearchCode looks for words in the files of a branch.
func (s *Service) SearchCode(ctx context.Context, r *Repo, branch, words string) (*browse.Found, error) {
	words, err := browse.Words(words)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(words) == 1 {
		return nil, fail.Invalid("Search for at least 2 characters.")
	}
	in, err := get[wire.Found](ctx, s, r.host, r.path+"/search?"+url.Values{"q": {words}, "branch": {branch}}.Encode())
	if err != nil {
		if branch == "" {
			err = newer(err, r.host)
		}
		return nil, err
	}
	f := &browse.Found{Words: words, More: in.More, Slow: in.Slow}
	if in.Branch == "" {
		return f, nil
	}
	if !clean.Branch(in.Branch) {
		return nil, silent(r.host)
	}
	f.Branch.Name = in.Branch
	for _, b := range first(in.Branches, 100) {
		if clean.Branch(b) {
			f.Branches = append(f.Branches, browse.Branch{Name: b})
		}
	}
	if len(f.Branches) == 0 {
		f.Branches = []browse.Branch{f.Branch}
	}
	for _, p := range first(in.Files, 200) {
		if clean.Path(p) {
			f.Files = append(f.Files, p)
		}
	}
	for _, h := range first(in.Code, 200) {
		x := browse.FileHits{Path: h.Path}
		for _, l := range first(h.Lines, 500) {
			if l.Line > 0 {
				x.Lines = append(x.Lines, repo.GrepHit{Path: h.Path, Line: l.Line, Text: text(l.Text)})
			}
		}
		if clean.Path(h.Path) && len(x.Lines) > 0 {
			f.Code = append(f.Code, x)
		}
	}
	return f, nil
}

func advisoryOf(in wire.Advisory) (dbq.Advisory, bool) {
	x := dbq.Advisory{ID: in.ID, Title: clean.Line(in.Title, 256), Details: text(in.Details), State: advisory.Published, Cve: clean.Line(in.CVE, 40), PublishedAt: atOr(in.PublishedAt), WithdrawnAt: atOr(in.WithdrawnAt)}
	if in.State == advisory.Withdrawn {
		x.State = in.State
	}
	switch in.Severity {
	case "low", "moderate", "high", "critical":
		x.Severity = in.Severity
	}
	if r, err := advisory.Rate(in.CVSS); in.CVSS != "" && err == nil {
		x.Cvss, x.Severity = r.Vector, r.Severity
	}
	if oidRE.MatchString(in.Introduced) {
		x.IntroducedCommit = in.Introduced
	}
	if oidRE.MatchString(in.Fixed) {
		x.FixedCommit = in.Fixed
	}
	var list []advisory.Product
	for _, p := range first(in.Products, 20) {
		list = append(list, advisory.Product{Ecosystem: clean.Line(p.Ecosystem, 40), Package: clean.Line(p.Package, 200), Affected: clean.Line(p.Affected, 200), Patched: clean.Line(p.Patched, 200)})
	}
	b, _ := json.Marshal(list)
	x.Products = string(b)
	return x, idRE.MatchString(in.ID) && x.Title != "" && x.PublishedAt != nil
}

// Advisories are those that the repo published.
func (s *Service) Advisories(ctx context.Context, r *Repo) (*advisory.List, error) {
	in, err := get[wire.Advisories](ctx, s, r.host, r.path+"/advisories")
	if err != nil {
		return nil, newer(err, r.host)
	}
	l := &advisory.List{}
	for _, a := range first(in.Advisories, 1000) {
		if x, ok := advisoryOf(a); ok {
			l.Published = append(l.Published, x)
		}
	}
	return l, nil
}

func (s *Service) Advisory(ctx context.Context, r *Repo, id string) (*advisory.View, error) {
	if !idRE.MatchString(id) {
		return nil, fail.ErrNotFound
	}
	in, err := get[wire.Advisory](ctx, s, r.host, path.Join(r.path, "advisories", id))
	if err != nil {
		return nil, err
	}
	x, ok := advisoryOf(*in)
	if !ok || x.ID != id {
		return nil, silent(r.host)
	}
	who := crowd{s, r.host, map[string]pull.Person{}}
	x.ReporterID = who.id(in.Reporter)
	return &advisory.View{Advisory: x, People: who.people}, nil
}
