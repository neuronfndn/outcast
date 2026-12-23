package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/neuronfndn/outcast/internal/admin"
	"github.com/neuronfndn/outcast/internal/config"
)

// The database as it was before an update, in the data directory. A new
// version may change it in ways that the old one cannot read.
const snapshotFile = "before-update.db"

// Snapshot saves the database of a Cast that is stopped, puts it back, or
// drops what was saved.
func Snapshot(ctx context.Context, cfg *config.Config, do string) error {
	at := func(name string) string { return filepath.Join(cfg.DataDir, name) }
	if do == "drop" {
		if err := os.Remove(at(snapshotFile)); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	l, err := lock(cfg)
	if err != nil {
		return fmt.Errorf("stop the Cast first: %w", err)
	}
	defer l.Close()
	switch do {
	case "save":
		part := at(snapshotFile + ".part")
		if err := os.RemoveAll(part); err != nil {
			return err
		}
		defer os.RemoveAll(part)
		d, err := openDB(ctx, cfg)
		if err != nil {
			return err
		}
		if err := errors.Join(d.Backup(ctx, part), d.Close()); err != nil {
			return err
		}
		if err := errors.Join(os.Chmod(part, 0o600), syncPath(part)); err != nil {
			return err
		}
		return errors.Join(os.Rename(part, at(snapshotFile)), syncPath(cfg.DataDir))
	case "back":
		if _, err := os.Stat(at(snapshotFile)); err != nil {
			return err
		}
		// These belong to the database that goes away, and would spoil the other one.
		for _, f := range []string{"-wal", "-shm"} {
			if err := os.Remove(at(admin.DBFile + f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return errors.Join(os.Rename(at(snapshotFile), at(admin.DBFile)), syncPath(cfg.DataDir))
	}
	return fmt.Errorf("unknown wish %q", do)
}

func syncPath(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
