package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
)

// Saved is what a backup of the repos holds.
type Saved struct {
	Repos  int
	Failed int   // repos that could not be read, see the log
	Bytes  int64 // on a disk of its own; links make it cheaper on this one
}

// Backup writes a copy of every repo to dst while they stay in use. prev is an
// older backup or empty.
//
// Git never changes a file of its object store after writing it, so files are
// linked where possible: from the repo itself on the same disk, else from prev.
func (s *Store) Backup(ctx context.Context, dst, prev string) (Saved, error) {
	var out Saved
	dirs, err := filepath.Glob(filepath.Join(s.root, "??", "*.git"))
	if err != nil {
		return out, err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return out, err
	}
	for _, dir := range dirs {
		rid := strings.TrimSuffix(filepath.Base(dir), ".git")
		if !id.Valid(rid) {
			continue
		}
		rel := filepath.Join(rid[:2], rid+".git")
		old := ""
		if prev != "" {
			old = filepath.Join(prev, rel)
		}
		n, err := s.backupRepo(ctx, rid, dir, filepath.Join(dst, rel), old)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			rerr := os.RemoveAll(filepath.Join(dst, rel))
			if _, gone := os.Stat(dir); errors.Is(gone, fs.ErrNotExist) && rerr == nil {
				continue // deleted meanwhile
			}
			s.log.Error("back up repo", "repo", rid, "err", errors.Join(err, rerr))
			out.Failed++
			continue
		}
		out.Repos++
		out.Bytes += n
	}
	return out, nil
}

func (s *Store) backupRepo(ctx context.Context, rid, dir, dst, prev string) (int64, error) {
	// Maintenance replaces packs, which would pull them away from under us.
	s.upkeep.Lock()
	defer s.upkeep.Unlock()
	// Refs come first: objects only get more, so all that these need is there.
	refs, err := s.Refs(ctx, rid, "refs/")
	for try := 0; errors.Is(err, fail.ErrBusy) && try < 20; try++ {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(3 * time.Second):
		}
		refs, err = s.Refs(ctx, rid, "refs/")
	}
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Join(dst, "refs"), 0o700); err != nil {
		return 0, err
	}
	var packed strings.Builder
	packed.WriteString("# pack-refs with: \n")
	for _, r := range refs {
		packed.WriteString(r.OID + " " + r.Name + "\n")
	}
	if err := WriteSynced(filepath.Join(dst, "packed-refs"), strings.NewReader(packed.String())); err != nil {
		return 0, err
	}
	for _, f := range []string{"HEAD", "config"} {
		if err := copyFile(filepath.Join(dir, f), filepath.Join(dst, f)); err != nil {
			return 0, err
		}
	}
	old := ""
	if prev != "" {
		old = filepath.Join(prev, "objects")
	}
	n, err := linkTree(ctx, filepath.Join(dir, "objects"), filepath.Join(dst, "objects"), old)
	if err != nil {
		return n, err
	}
	if prev != "" {
		old = filepath.Join(prev, filesDir)
	}
	m, err := linkFiles(ctx, dir, dst, old)
	return n + m, err
}

// linkFiles copies the files of releases, which most repos do not have.
func linkFiles(ctx context.Context, src, dst, prev string) (int64, error) {
	if _, err := os.Stat(filepath.Join(src, filesDir)); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return linkTree(ctx, filepath.Join(src, filesDir), filepath.Join(dst, filesDir), prev)
}

// linkTree copies an object store without what is still being written.
func linkTree(ctx context.Context, src, dst, prev string) (n int64, err error) {
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p != src {
				return nil // the quarantine of a push that just ended
			}
			return err
		}
		name := d.Name()
		if d.IsDir() && strings.HasPrefix(name, "tmp_objdir-") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		if !d.Type().IsRegular() || strings.HasPrefix(name, "tmp_") || strings.HasPrefix(name, ".tmp-") || strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".keep") {
			return nil
		}
		old := ""
		if prev != "" {
			old = filepath.Join(prev, rel)
		}
		size, err := linkFile(p, to, old)
		n += size
		return err
	})
	return n, err
}

func linkFile(src, dst, prev string) (int64, error) {
	st, err := os.Stat(src)
	if err != nil {
		return 0, err
	}
	if os.Link(src, dst) == nil {
		return st.Size(), nil
	}
	if prev != "" {
		if o, err := os.Stat(prev); err == nil && o.Size() == st.Size() && o.ModTime().Equal(st.ModTime()) && os.Link(prev, dst) == nil {
			return st.Size(), nil
		}
	}
	if err := copyFile(src, dst); err != nil {
		return 0, err
	}
	return st.Size(), os.Chtimes(dst, st.ModTime(), st.ModTime())
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return WriteSynced(dst, in)
}

// WriteSynced makes a file that must not exist yet, and waits for the disk.
func WriteSynced(dst string, r io.Reader) error {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Sync(), f.Close())
}

// Restore copies the repos of a backup to dst, which must not exist.
func Restore(ctx context.Context, backup, dst string) (int, error) {
	dirs, err := filepath.Glob(filepath.Join(backup, "??", "*.git"))
	if err != nil {
		return 0, err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return 0, err
	}
	for _, dir := range dirs {
		rel, err := filepath.Rel(backup, dir)
		if err != nil {
			return 0, err
		}
		to := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Join(to, "refs"), 0o700); err != nil {
			return 0, err
		}
		for _, f := range []string{"HEAD", "config", "packed-refs"} {
			if err := copyFile(filepath.Join(dir, f), filepath.Join(to, f)); err != nil {
				return 0, fmt.Errorf("repo %s: %w", rel, err)
			}
		}
		if _, err := linkTree(ctx, filepath.Join(dir, "objects"), filepath.Join(to, "objects"), ""); err != nil {
			return 0, fmt.Errorf("repo %s: %w", rel, err)
		}
		if _, err := linkFiles(ctx, dir, to, ""); err != nil {
			return 0, fmt.Errorf("repo %s: %w", rel, err)
		}
	}
	return len(dirs), nil
}
