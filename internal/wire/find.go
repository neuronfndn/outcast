package wire

import (
	"strings"

	"github.com/neuronfndn/outcast/internal/advisory"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

// Blame tells who last changed the lines of a file, from top to bottom.
type Blame struct {
	Parts []BlamePart `json:"parts"`
}

type BlamePart struct {
	Commit    string `json:"commit"`
	Start     int    `json:"start"`
	Lines     int    `json:"lines"`
	Author    string `json:"author"`
	Subject   string `json:"subject"`
	CreatedAt string `json:"created_at"`
}

func valid(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func NewBlame(list []browse.Blamed) Blame {
	out := Blame{Parts: []BlamePart{}}
	for _, h := range list {
		out.Parts = append(out.Parts, BlamePart{h.OID, h.Start, h.Lines, valid(h.Author), valid(h.Subject), Time(h.When.Unix())})
	}
	return out
}

// Found is what a search in one branch finds. Names that are not UTF-8 are
// left out, because no address leads to them.
type Found struct {
	Branch   string     `json:"branch"`
	Branches []string   `json:"branches"`
	Files    []string   `json:"files"`
	Code     []FileHits `json:"code"`
	More     bool       `json:"more"`
	Slow     bool       `json:"too_slow"`
}

type FileHits struct {
	Path  string `json:"path"`
	Lines []Hit  `json:"lines"`
}

type Hit struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

func NewFound(f *browse.Found) Found {
	out := Found{Branch: f.Branch.Name, Branches: []string{}, Files: []string{}, Code: []FileHits{}, More: f.More, Slow: f.Slow}
	for _, b := range f.Branches[:min(len(f.Branches), 100)] {
		out.Branches = append(out.Branches, b.Name)
	}
	for _, p := range f.Files {
		if p == valid(p) {
			out.Files = append(out.Files, p)
		}
	}
	for _, h := range f.Code {
		if h.Path != valid(h.Path) {
			continue
		}
		x := FileHits{Path: h.Path}
		for _, l := range h.Lines {
			x.Lines = append(x.Lines, Hit{l.Line, valid(l.Text)})
		}
		out.Code = append(out.Code, x)
	}
	return out
}

// Advisory is a published one.
type Advisory struct {
	ID          string             `json:"id"`
	Title       string             `json:"title"`
	Details     string             `json:"details,omitempty"` // not in lists
	State       string             `json:"state"`
	Severity    string             `json:"severity"`
	CVSS        string             `json:"cvss"`
	CVE         string             `json:"cve"`
	Products    []advisory.Product `json:"products"`
	Reporter    string             `json:"reporter,omitempty"` // if they want to be named
	Introduced  string             `json:"introduced"`
	Fixed       string             `json:"fixed"`
	PublishedAt *string            `json:"published_at"`
	WithdrawnAt *string            `json:"withdrawn_at"`
}

type Advisories struct {
	Advisories []Advisory `json:"advisories"`
}

func NewAdvisory(x dbq.Advisory) Advisory {
	out := Advisory{ID: x.ID, Title: x.Title, State: x.State, Severity: x.Severity, CVSS: x.Cvss, CVE: x.Cve, Products: advisory.Products(x), Introduced: x.IntroducedCommit, Fixed: x.FixedCommit, PublishedAt: timeOr(x.PublishedAt), WithdrawnAt: timeOr(x.WithdrawnAt)}
	if out.Products == nil {
		out.Products = []advisory.Product{}
	}
	return out
}
