package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/neuronfndn/outcast/internal/admin"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/repo/local"
)

// lock keeps a second server, or a restore, away from the data directory. The
// system lets go of it when the process ends, however it ends.
func lock(cfg *config.Config) (*os.File, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(cfg.DataDir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another Outcast server is using this data directory")
		}
		return nil, fmt.Errorf("lock the data directory: %w", err)
	}
	return f, nil
}

// Restored tells what Restore did.
type Restored struct {
	Backup admin.Backup
	Repos  int
	Aside  string // where the data from before is, or empty
}

// Restore puts a backup in the place of what the Cast has now, which it keeps
// in a folder next to it.
func Restore(ctx context.Context, cfg *config.Config, from string) (r Restored, err error) {
	if r.Backup, err = admin.ReadBackup(from); err != nil {
		return r, fmt.Errorf("%s is not a backup: %w", from, err)
	}
	l, err := lock(cfg)
	if err != nil {
		return r, fmt.Errorf("stop the Cast first: %w", err)
	}
	defer l.Close()

	// Copy everything before touching anything.
	at := func(name string) string { return filepath.Join(cfg.DataDir, name) }
	part := at("restore.part")
	if err := os.RemoveAll(part); err != nil {
		return r, err
	}
	defer os.RemoveAll(part)
	if err := os.Mkdir(part, 0o700); err != nil {
		return r, err
	}
	for _, f := range []string{admin.DBFile, admin.KeyFile} {
		b, err := os.Open(filepath.Join(from, f))
		if err != nil {
			return r, err
		}
		err = local.WriteSynced(filepath.Join(part, f), b)
		b.Close()
		if err != nil {
			return r, err
		}
	}
	// Opening it also proves that this version can read it.
	d, err := db.Open(ctx, filepath.Join(part, admin.DBFile))
	if err != nil {
		return r, err
	}
	if err := d.Close(); err != nil {
		return r, err
	}
	if r.Repos, err = local.Restore(ctx, filepath.Join(from, admin.ReposDir), filepath.Join(part, admin.ReposDir)); err != nil {
		return r, err
	}
	if r.Repos != r.Backup.Repos {
		return r, fmt.Errorf("the backup should have %d repos but has %d", r.Backup.Repos, r.Repos)
	}

	aside := at("before-restore-" + time.Now().UTC().Format("20060102-150405"))
	if err := os.Mkdir(aside, 0o700); err != nil {
		return r, err
	}
	for _, f := range []string{admin.DBFile, admin.DBFile + "-wal", admin.DBFile + "-shm", admin.KeyFile, admin.ReposDir} {
		err := os.Rename(at(f), filepath.Join(aside, f))
		if err == nil {
			r.Aside = aside
		} else if !errors.Is(err, fs.ErrNotExist) {
			return r, fmt.Errorf("%w; what was moved so far is in %s", err, aside)
		}
	}
	for _, f := range []string{admin.DBFile, admin.KeyFile, admin.ReposDir} {
		if err := os.Rename(filepath.Join(part, f), at(f)); err != nil {
			return r, fmt.Errorf("%w; the data from before is in %s", err, aside)
		}
	}
	if r.Aside == "" {
		return r, os.Remove(aside)
	}
	return r, nil
}
