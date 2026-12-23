package local

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/repo"
)

func TestFiles(t *testing.T) {
	s, ctx := open(t), t.Context()
	rid, fid := id.New(), id.New()
	if err := s.Create(ctx, rid); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SaveFile(ctx, rid, fid, strings.NewReader("12345"), 4); !errors.Is(err, repo.ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
	if n, sum, err := s.SaveFile(ctx, rid, fid, strings.NewReader("1234"), 4); n != 4 || err != nil || !strings.HasPrefix(sum, "03ac6742") {
		t.Errorf("%d %s %v", n, sum, err)
	}
	for _, bad := range []string{"", "..", "../HEAD", "../../x"} {
		if _, err := s.OpenFile(ctx, rid, bad); err == nil {
			t.Errorf("opened %q", bad)
		}
		if _, _, err := s.SaveFile(ctx, rid, bad, strings.NewReader("x"), 4); err == nil {
			t.Errorf("saved %q", bad)
		}
	}
	dir, _ := s.path(rid)
	if left, _ := filepath.Glob(filepath.Join(dir, "trash-*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}

	// Files are in backups, and come back from them.
	first, second := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	for _, b := range [][2]string{{first, ""}, {second, first}} {
		if _, err := s.Backup(ctx, b[0], b[1]); err != nil {
			t.Fatal(err)
		}
	}
	back := filepath.Join(t.TempDir(), "repos")
	if _, err := Restore(ctx, second, back); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(back, rid[:2], rid+".git", filesDir, fid)); string(b) != "1234" {
		t.Errorf("restored %q %v", b, err)
	}

	f, err := s.OpenFile(ctx, rid, fid)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); string(b) != "1234" {
		t.Errorf("read %q", b)
	}
	f.Close()
	if err := errors.Join(s.DeleteFile(ctx, rid, fid), s.DeleteFile(ctx, rid, fid)); err != nil {
		t.Error(err)
	}
	if _, err := s.OpenFile(ctx, rid, fid); !errors.Is(err, fail.ErrNotFound) {
		t.Errorf("after deleting: %v", err)
	}
	if err := s.Archive(ctx, rid, strings.Repeat("a", 40), "zip --output=x", "f", io.Discard); err == nil {
		t.Error("took a bad format")
	}
}
