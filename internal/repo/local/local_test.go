package local

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/repo"
)

func open(t *testing.T) *Store {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	lim := func() gitproc.Limits {
		return gitproc.Limits{Procs: 4, PerRepo: 4, Queue: 10, Wait: time.Minute, Run: time.Minute}
	}
	s, err := Open(t.TempDir(), git, "/nonexistent", nil, lim, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRejectsBadIDs(t *testing.T) {
	s := open(t)
	for _, bad := range []string{"", "..", "../../../../../../../../etc", "a/b", "-x", id.New() + "/", id.New()[:25] + "/"} {
		if err := s.Create(t.Context(), bad); err == nil {
			t.Errorf("Create(%q) worked", bad)
		}
		if err := s.Delete(t.Context(), bad); err == nil {
			t.Errorf("Delete(%q) worked", bad)
		}
	}
}

func TestUpdateRefs(t *testing.T) {
	s, rid := open(t), id.New()
	if err := s.Create(t.Context(), rid); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(t.Context(), rid); err != nil {
		t.Errorf("second Create: %v", err)
	}
	dir, _ := s.path(rid)
	commit := func(msg string) string {
		c := exec.Command("git", "-C", dir, "-c", "user.name=x", "-c", "user.email=x@x", "commit-tree", "-m", msg, "4b825dc642cb6eb9a060e54bf8d69288fbee4904")
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out[:40])
	}
	exec.Command("git", "-C", dir, "mktree").Run()
	a, b := commit("a"), commit("b")
	up := func(u ...repo.RefUpdate) error { return s.UpdateRefs(t.Context(), rid, u) }
	if err := up(repo.RefUpdate{Ref: "refs/heads/x", Old: repo.ZeroOID, New: a}); err != nil {
		t.Fatal(err)
	}
	// A stale old value fails and takes the whole batch with it.
	if err := up(repo.RefUpdate{Ref: "refs/heads/y", Old: repo.ZeroOID, New: a}, repo.RefUpdate{Ref: "refs/heads/x", Old: b, New: b}); err == nil {
		t.Error("stale update worked")
	}
	for _, bad := range []repo.RefUpdate{{Ref: "HEAD", Old: a, New: b}, {Ref: "refs/heads/z\x00", Old: a, New: b}, {Ref: "refs/heads/z", Old: "--stdin", New: b}, {Ref: "refs/heads/../x", Old: repo.ZeroOID, New: b}} {
		if err := up(bad); err == nil {
			t.Errorf("%+v worked", bad)
		}
	}
	refs, err := s.Refs(t.Context(), rid, "refs/heads/")
	if err != nil || len(refs) != 1 || refs[0] != (repo.Ref{Name: "refs/heads/x", OID: a}) {
		t.Errorf("refs %v %v", refs, err)
	}
	for _, full := range []bool{false, true, false} {
		if err := s.Maintain(t.Context(), rid, full); err != nil {
			t.Errorf("maintain: %v", err)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "objects/pack/multi-pack-index-*.bitmap")); len(m) != 1 {
		t.Errorf("no multi-pack bitmap: %v", m)
	}
}

func TestSweep(t *testing.T) {
	s, rid := open(t), id.New()
	if err := s.Create(t.Context(), rid); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.path(rid)
	mk := func(rel string, age time.Duration) string {
		p := filepath.Join(dir, rel)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		os.Chtimes(p, at, at)
		return p
	}
	gone := []string{mk("refs/heads/a.lock", 2*time.Hour), mk("packed-refs.lock", 2*time.Hour), mk("objects/tmp_objdir-incoming-old", 30*time.Hour)}
	kept := []string{mk("refs/heads/b.lock", time.Minute), mk("objects/tmp_objdir-incoming-new", time.Hour)}
	if err := s.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, p := range gone {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s still there", p)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed", p)
		}
	}
}
