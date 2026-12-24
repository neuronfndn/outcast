package casts

import (
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/wire"
)

// What comes from another Cast becomes the same types that pages of this one
// use, and those rely on more than JSON promises.

var (
	nameRE    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)
	oidRE     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	pictureRE = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
	idRE      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

const maxRows = 5000 // of anything that is a list

func first[T any](list []T, n int) []T { return list[:min(len(list), n)] }

// line makes one line of visible text, cut at n characters.
func line(s string, n int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsPrint(r) && r != '\u200d' {
			continue
		}
		if n--; n < 0 {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// person is a name on that Cast, or empty if the account is gone.
func person(name, host string) string {
	if account.CheckUsername(name) != nil {
		return ""
	}
	return name + "@" + host
}

func at(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.Unix() < 0 {
		return 0
	}
	return t.Unix()
}

func atOr(s *string) *int64 {
	if s == nil || at(*s) == 0 {
		return nil
	}
	n := at(*s)
	return &n
}

// webLink is empty unless s leads to a website.
func webLink(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || len(s) > 500 {
		return ""
	}
	return u.String()
}

func goodPath(p string) bool { return p != "." && len(p) <= 4096 && fs.ValidPath(p) }

// goodBranch is for names that end up in addresses.
func goodBranch(s string) bool { return goodPath(s) && line(s, 500) == s }

func rowOf(r wire.Repo) (dbq.Repo, bool) {
	out := dbq.Repo{Name: r.Name, Description: line(r.Description, 200), CreatedAt: at(r.CreatedAt), PushedAt: atOr(r.PushedAt)}
	return out, nameRE.MatchString(r.Name) && !strings.HasSuffix(strings.ToLower(r.Name), ".git") && !r.Private
}

// commit rebuilds one from its description, so that it has only what the pages
// need. ok is false if it cannot be shown.
func commit(c wire.Commit) (gitobj.Commit, bool) {
	if !oidRE.MatchString(c.ID) {
		return gitobj.Commit{}, false
	}
	var when time.Time
	if n := atOr(c.CreatedAt); n != nil {
		when = time.Unix(*n, 0)
	}
	by := gitobj.Ident(strings.NewReplacer("<", "", ">", "").Replace(line(c.Author, 100)), "", when)
	out := gitobj.Commit{OID: c.ID, Message: strings.ToValidUTF8(c.Message, "\uFFFD"), Headers: []gitobj.Header{{Key: "author", Value: by}, {Key: "committer", Value: by}}}
	for _, p := range first(c.Parents, 64) {
		if oidRE.MatchString(p) {
			out.Headers = append(out.Headers, gitobj.Header{Key: "parent", Value: p})
		}
	}
	return out, true
}

func commits(list []wire.Commit) []gitobj.Commit {
	var out []gitobj.Commit
	for _, c := range first(list, maxRows) {
		if g, ok := commit(c); ok {
			out = append(out, g)
		}
	}
	return out
}

// files reads the patches again instead of believing what is said about them.
func files(list []wire.File) []diff.File {
	var out []diff.File
	for _, f := range first(list, maxRows) {
		if p := diff.Parse([]byte(f.Patch)); len(p) == 1 && p[0].New != "" {
			out = append(out, p[0])
		}
	}
	return out
}

func checks(list []wire.Check) []pull.Check {
	var out []pull.Check
	for _, c := range first(list, 200) {
		if checkState(c.State) == "" && c.State != pull.CheckMissing {
			continue
		}
		out = append(out, pull.Check{Check: dbq.Check{Name: line(c.Name, 100), State: c.State, Summary: line(c.Summary, 200), Url: webLink(c.URL)}, By: line(c.By, 40), Required: c.Required})
	}
	return out
}

func checkState(s string) string {
	switch s {
	case pull.CheckRunning, pull.CheckPassed, pull.CheckFailed:
		return s
	}
	return ""
}

var kinds = map[string]browse.Kind{"file": browse.File, "folder": browse.Folder, "link": browse.Link, "submodule": browse.Submodule}

func rows(list []wire.Entry, current string) []browse.Row {
	var out []browse.Row
	for _, e := range first(list, maxRows) {
		depth := min(max(e.Depth, 0), 100)
		if e.More > 0 {
			out = append(out, browse.Row{Depth: depth, Hidden: e.More})
			continue
		}
		kind, ok := kinds[e.Kind]
		if !ok || !goodPath(e.Path) || e.Path != e.Name && !strings.HasSuffix(e.Path, "/"+e.Name) {
			continue
		}
		out = append(out, browse.Row{Name: e.Name, Path: e.Path, Kind: kind, Depth: depth, Open: e.Open, Current: e.Path == current})
	}
	return out
}
