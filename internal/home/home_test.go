package home

import (
	"strings"
	"testing"
	"time"
)

func TestGreeting(t *testing.T) {
	noon := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC) // a Friday
	for _, bad := range []string{"", "x", "99999", "-721", "1e3", "<b>"} {
		if g := Greeting("amy", bad, 0, noon); g != "Hello, amy" {
			t.Errorf("offset %q: %s", bad, g)
		}
	}
	if Greeting("amy", "0", 1, noon) != Greeting("amy", "0", 1, noon.Add(time.Hour)) {
		t.Error("the greeting changes within an afternoon")
	}
	seen := map[string]bool{}
	for h := range 24 * 60 {
		for _, waiting := range []int{0, 3} {
			g := Greeting("amy", "60", waiting, noon.Add(time.Duration(h)*time.Hour))
			if !strings.Contains(g, "amy") || strings.Contains(g, "NAME") {
				t.Fatalf("greeting %q", g)
			}
			if waiting > 0 && (strings.Contains(g, "othing") || strings.Contains(g, "All clear")) {
				t.Fatalf("%q with work waiting", g)
			}
			seen[g] = true
		}
	}
	if len(seen) < 20 {
		t.Errorf("only %d greetings", len(seen))
	}
	// The visitor's clock counts, not the server's.
	for _, x := range [][2]string{{"0", "ternoon"}, {"-480", "night"}} {
		g := Greeting("amy", x[0], 1, noon)
		if x[0] == "-480" && strings.Contains(g, "ternoon") {
			t.Errorf("%q at four in the morning", g)
		}
	}
}

func TestNews(t *testing.T) {
	if len(news) == 0 {
		t.Fatal("no notes")
	}
	for i, n := range news {
		if i > 0 && n.At > news[i-1].At {
			t.Error("the notes are not newest first")
		}
	}
	for _, bad := range [][2]string{{"x.md", "# a\nb"}, {"2026-99-01.md", "# a\nb"}, {"2026-01-01.md", "a\nb"}, {"2026-01-01.md", "# a"}} {
		if _, err := parseNote(bad[0], bad[1]); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestGroup(t *testing.T) {
	got := group([]Entry{
		{Kind: "merged", Actor: "bob", Repo: "reef/tide", At: 100, N: 1},
		{Kind: "merged", Actor: "bob", Repo: "reef/tide", At: 300, N: 1},
		{Kind: "merged", Actor: "bob", Repo: "reef/tide", At: 90000, N: 1},
		{Kind: "opened", Actor: "bob", Repo: "reef/tide", At: 100, N: 1},
		{Kind: "merged", Actor: "amy", Repo: "reef/tide", At: 100, N: 1},
	})
	if len(got) != 4 || got[0].N != 2 || got[0].At != 300 {
		t.Errorf("%+v", got)
	}
}
