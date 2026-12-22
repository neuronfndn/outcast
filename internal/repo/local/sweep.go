package local

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/id"
)

const (
	quarantine = "tmp_objdir-incoming-"
	// Longer than any Git process may run.
	staleQuarantine = 25 * time.Hour
	// Git holds ref locks for moments, never this long.
	staleLock = time.Hour
)

// dropQuarantine removes what killed pushes to dir left behind. Git does not
// clean up its quarantine directory when it is stopped by a signal. Nothing
// happens while another push to the same repo runs: the last one cleans up.
func (s *Store) dropQuarantine(dir string) {
	var trash []string
	s.mu.Lock()
	for _, p := range s.pushes {
		if p.dir == dir {
			s.mu.Unlock()
			return
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, "objects", quarantine+"*"))
	for _, q := range left {
		// Renaming is quick, so new pushes wait only briefly for the lock.
		t := filepath.Join(dir, "trash-"+id.New())
		if err := os.Rename(q, t); err == nil {
			trash = append(trash, t)
		}
	}
	s.mu.Unlock()
	for _, t := range trash {
		if err := os.RemoveAll(t); err != nil {
			s.log.Error("remove aborted push", "err", err)
		}
	}
}

// Sweep removes leftovers of crashes in all repos: ref locks, which would
// block pushes for good, aborted uploads and half-deleted repos.
func (s *Store) Sweep(ctx context.Context) error {
	repos, err := filepath.Glob(filepath.Join(s.root, "??", "*.git*"))
	if err != nil {
		return err
	}
	var errs []error
	drop := func(path string) {
		s.log.Warn("removing leftover of a crash", "path", path)
		errs = append(errs, os.RemoveAll(path))
	}
	old := func(path string, age time.Duration) bool {
		st, err := os.Lstat(path)
		return err == nil && time.Since(st.ModTime()) > age
	}
	for _, dir := range repos {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if strings.HasSuffix(dir, ".deleted") {
			if old(dir, staleLock) {
				drop(dir)
			}
			continue
		}
		for _, pat := range []string{"objects/" + quarantine + "*", "trash-*"} {
			m, _ := filepath.Glob(filepath.Join(dir, pat))
			for _, p := range m {
				if old(p, staleQuarantine) {
					drop(p)
				}
			}
		}
		locks, _ := filepath.Glob(filepath.Join(dir, "*.lock"))
		err := filepath.WalkDir(filepath.Join(dir, "refs"), func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".lock") {
				locks = append(locks, p)
			}
			return err
		})
		errs = append(errs, err)
		for _, p := range locks {
			if old(p, staleLock) {
				drop(p)
			}
		}
	}
	return errors.Join(errs...)
}
