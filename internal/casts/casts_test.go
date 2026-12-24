package casts

import (
	"log/slog"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/wire"
)

func service(networks ...netip.Prefix) *Service {
	self, _ := url.Parse("https://a.example")
	return New(nil, nil, slog.New(slog.DiscardHandler), self, networks, nil, nil, &pull.Service{})
}

func TestHost(t *testing.T) {
	open, near := service(), service(netip.MustParsePrefix("10.0.0.0/8"))
	for in, want := range map[string]string{
		"b.example": "b.example", " B.Example:443 ": "b.example", "a.example": "a.example", "x-1.b.example": "x-1.b.example", "xn--bcher-kva.example": "xn--bcher-kva.example",
		"": "", "b": "", "localhost": "", "127.0.0.1": "", "10.1.2.3": "", "2130706433": "", "0x7f.1": "", "[::1]": "", "b.example:80": "", "b.example/x": "", "b.example?x": "", "b.example#x": "",
		"u@b.example": "", "b..example": "", "-b.example": "", "b_c.example": "", "b.example\n": "b.example", "b.ex\nample": "", "bücher.example": "", "%62.example": "", strings.Repeat("a.", 130) + "example": "",
	} {
		if got, _ := open.Host(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"10.1.2.3:8080": "10.1.2.3:8080", "10.1.2.3": "10.1.2.3", "11.1.2.3": "", "127.0.0.1": "", "localhost": "", "10.1.2.3/x": "", "x@10.1.2.3": "", "b.example": "b.example"} {
		if got, _ := near.Host(in); got != want {
			t.Errorf("near: %q is %q, want %q", in, got, want)
		}
	}
	if near.base("10.1.2.3") != "http://10.1.2.3" || near.base("b.example") != "https://b.example" || open.base("10.1.2.3") != "https://10.1.2.3" {
		t.Error("wrong scheme")
	}
}

func TestClean(t *testing.T) {
	if got := clean.Line("a\x00b\u202e c\n\td\xff", 100); got != "ab c d" {
		t.Errorf("%q", got)
	}
	if got := clean.Line("héllo", 2); got != "hé…" {
		t.Errorf("%q", got)
	}
	for _, s := range []string{"javascript:alert(1)", "//x.example", "data:text/html,x", "https://", "ftp://x.example", "https://x.example/" + strings.Repeat("a", 500)} {
		if clean.WebLink(s) != "" {
			t.Errorf("%q is a link", s)
		}
	}
	for _, s := range []string{"ssh://git@b.example/sam/kelp.git -oProxyCommand=x", "ssh://-oProxyCommand=x/sam/kelp.git", "git@b.example:sam/kelp.git;x", "git@b.example:$(x)/kelp.git"} {
		if sshRE.MatchString(s) {
			t.Errorf("%q can be copied", s)
		}
	}
	oid := strings.Repeat("a", 40)
	c, ok := commit(wire.Commit{ID: oid, Author: "Eve <x> 1 +0000\nparent y", Parents: []string{"x", oid}})
	if !ok || c.AuthorName() != "Eve x 1 +0000 parent y" || len(c.Headers) != 3 {
		t.Errorf("%q", c.Headers)
	}
	for _, e := range []wire.Entry{{Name: "..", Path: "..", Kind: "file"}, {Name: "x", Path: "/x", Kind: "file"}, {Name: "x", Path: "y", Kind: "file"}, {Name: "x", Path: "x", Kind: "?"}, {Kind: "file"}} {
		if len(rows([]wire.Entry{e}, "")) > 0 {
			t.Errorf("%+v is shown", e)
		}
	}
	s := &Service{}
	good := wire.NewsEntry{Kind: "opened", Actor: wire.Owner{Username: "sam"}, Repo: "sam/kelp", Number: 1, Title: "Tides", CreatedAt: wire.Time(time.Now().Unix())}
	if _, ok := s.newsRow("b.example", good); !ok {
		t.Error("news is left out")
	}
	for what, change := range map[string]func(*wire.NewsEntry){
		"kind": func(e *wire.NewsEntry) { e.Kind = "announcement" }, "actor": func(e *wire.NewsEntry) { e.Actor.Username = "sam@c.example" },
		"owner": func(e *wire.NewsEntry) { e.Repo = "../kelp" }, "repo": func(e *wire.NewsEntry) { e.Repo = "sam/kelp/../x" }, "no repo": func(e *wire.NewsEntry) { e.Repo = "" },
		"number": func(e *wire.NewsEntry) { e.Number = -1 }, "future": func(e *wire.NewsEntry) { e.CreatedAt = "2999-01-01T00:00:00Z" }, "time": func(e *wire.NewsEntry) { e.CreatedAt = "never" },
		"tag": func(e *wire.NewsEntry) { e.Kind, e.Tag = "release", "../../x" },
	} {
		e := good
		change(&e)
		if n, ok := s.newsRow("b.example", e); ok {
			t.Errorf("%s: %+v is shown", what, n)
		}
	}
	bad := good
	bad.Avatar, bad.Title = "https://tracker.example/x.png", "a\u202eb"
	if n, _ := s.newsRow("b.example", bad); n.Avatar != "" || n.Title != "ab" {
		t.Errorf("%+v", n)
	}
	if !clean.Path(filepath.ToSlash("a/b")) || clean.Path("a/../b") || clean.Branch("a\u202eb") {
		t.Error("paths")
	}
}
