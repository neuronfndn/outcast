package pull

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/repo"
)

// CODEOWNERS works like on GitHub: it says who looks after which files, and
// they are asked for a review when a push request changes one. It is read from
// the target branch, so nobody can rewrite it in the push request itself.

const (
	maxOwnersFile   = 64 << 10
	maxOwnerRules   = 500
	maxOwnerPattern = 200
	maxOwnedFiles   = 1000 // looked at in one push request
	ownersTimeout   = 10 * time.Second
)

// ownersFiles are the places it can be in; the first one counts.
var ownersFiles = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

type ownerRule struct {
	match  *regexp.Regexp
	owners []string // names of users
}

func parseOwners(text string) []ownerRule {
	var out []ownerRule
	for line := range strings.Lines(text) {
		f := ownerFields(line)
		if len(f) == 0 || len(f[0]) > maxOwnerPattern || strings.HasPrefix(f[0], "!") {
			continue
		}
		r := ownerRule{match: ownerPattern(f[0])}
		for _, o := range f[1:] {
			// Teams and email addresses mean nothing here.
			if name, ok := strings.CutPrefix(o, "@"); ok && name != "" && !strings.Contains(name, "/") {
				r.owners = append(r.owners, strings.ToLower(name))
			}
		}
		if out = append(out, r); len(out) == maxOwnerRules {
			break
		}
	}
	return out
}

// ownerFields splits a line at spaces. A backslash keeps what follows it, and
// a # starts a comment.
func ownerFields(line string) []string {
	var out []string
	var b strings.Builder
	end := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	escaped := false
	for _, c := range strings.TrimSpace(line) {
		switch {
		case escaped:
			b.WriteRune(c)
			escaped = false
		case c == '\\':
			escaped = true
		case c == '#' && b.Len() == 0:
			return out
		case c == ' ' || c == '\t':
			end()
		default:
			b.WriteRune(c)
		}
	}
	end()
	return out
}

// ownerPattern follows the rules of .gitignore. Go's expressions take linear
// time, so no pattern can be slow.
func ownerPattern(p string) *regexp.Regexp {
	p, folder := strings.CutSuffix(p, "/")
	rooted := strings.Contains(p, "/")
	p = strings.TrimPrefix(p, "/")
	var b strings.Builder
	b.WriteString("^")
	if !rooted {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(p); {
		switch rest := p[i:]; {
		case strings.HasPrefix(rest, "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case strings.HasPrefix(rest, "**"):
			b.WriteString(".*")
			i += 2
		case rest[0] == '*':
			b.WriteString("[^/]*")
			i++
		case rest[0] == '?':
			b.WriteString("[^/]")
			i++
		default:
			n := strings.IndexAny(rest, "*?")
			if n < 0 {
				n = len(rest)
			}
			b.WriteString(regexp.QuoteMeta(rest[:n]))
			i += n
		}
	}
	switch {
	case folder:
		b.WriteString("/.*")
	case rooted && strings.HasSuffix(p, "/*"): // docs/* is only what is right in docs
	default:
		b.WriteString("(?:/.*)?")
	}
	re, err := regexp.Compile("(?s)" + b.String() + "$")
	if err != nil { // text that is not UTF-8
		return regexp.MustCompile(`$^x`)
	}
	return re
}

// ownersOf returns whom the last matching rule names for each file.
func ownersOf(ctx context.Context, rules []ownerRule, files []string) []string {
	var out []string
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		for _, r := range slices.Backward(rules) {
			if r.match.MatchString(f) {
				for _, o := range r.owners {
					if !slices.Contains(out, o) {
						out = append(out, o)
					}
				}
				break
			}
		}
	}
	return out
}

// askOwners asks the owners of what a pull request changes for a review, once
// each. Whoever was asked before, or has reviewed it, is not asked again.
func (s *Service) askOwners(ctx context.Context, b *batch, p *Pull, branches map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, ownersTimeout)
	defer cancel()
	tip := branches[p.Target]
	if tip == "" {
		return nil
	}
	found, err := s.store.ReadFiles(ctx, b.repo.ID, tip, ownersFiles, len(ownersFiles)*(maxOwnersFile+200))
	if err != nil {
		return err
	}
	var rules []ownerRule
	for _, f := range ownersFiles {
		if text, ok := found[f]; ok {
			rules = parseOwners(string(text[:min(len(text), maxOwnersFile)]))
			break
		}
	}
	if len(rules) == 0 {
		return nil
	}
	last := p.Last()
	out, err := s.store.Diff(ctx, b.repo.ID, last.Base, last.Head, repo.DiffOptions{Max: maxPatch, Stat: true})
	if err != nil {
		return err
	}
	names := ownersOf(ctx, rules, changed(out))
	if len(names) == 0 {
		return ctx.Err()
	}
	asked := map[string]bool{p.Author: true}
	for _, u := range p.Requested {
		asked[u] = true
	}
	for _, it := range p.Items {
		if it.Type == "review" {
			asked[it.Actor] = true
		} else if it.Type == "request" {
			for _, u := range it.Added {
				asked[u] = true
			}
		}
	}
	behind, err := s.behind(ctx, p.Author)
	if err != nil {
		return err
	}
	asked[behind(p.Author)] = true
	_, review, err := s.Candidates(ctx, &repo.Repo{Repo: b.repo}, p)
	if err != nil {
		return err
	}
	users := slices.Clone(p.Requested)
	for _, u := range review {
		if slices.Contains(names, strings.ToLower(u.Username)) && !asked[u.ID] && len(users) < maxPeople {
			users = append(users, u.ID)
		}
	}
	if len(users) == len(p.Requested) {
		return nil
	}
	return b.pull(p, Action{Type: "request", Users: users, Reason: ReasonOwners})
}

// ReasonOwners marks a request that nobody made by hand.
const ReasonOwners = "owners"

// changed reads paths from the output of git diff-tree --name-status -z. A
// file that moved counts with both of its names.
func changed(out []byte) []string {
	var files []string
	f := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(f) && len(files) < maxOwnedFiles; i += 2 {
		files = append(files, f[i+1])
		if (strings.HasPrefix(f[i], "R") || strings.HasPrefix(f[i], "C")) && i+2 < len(f) {
			files = append(files, f[i+2])
			i++
		}
	}
	return files
}
