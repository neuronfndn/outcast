package admin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// Backup is a copy of the database. Repos are not part of it: they are plain
// folders that can be copied while the Cast runs.
type Backup struct {
	Name string
	Size int64
	At   time.Time
}

const stamp = "20060102-150405"

var backupRE = regexp.MustCompile(`^outcast-(\d{8}-\d{6})\.db$`)

// BackupDir is where backups are on the server.
func (s *Service) BackupDir() string { return s.dir }

// Backups lists them, newest first.
func (s *Service) Backups() ([]Backup, error) {
	files, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []Backup
	for _, f := range files {
		m := backupRE.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		at, err := time.Parse(stamp, m[1])
		info, ierr := f.Info()
		if err == nil && ierr == nil {
			out = append(out, Backup{f.Name(), info.Size(), at})
		}
	}
	slices.SortFunc(out, func(a, b Backup) int { return b.At.Compare(a.At) })
	return out, err
}

// BackupNow makes a backup for an admin.
func (s *Service) BackupNow(ctx context.Context, sess *account.Session) error {
	// First, because it checks who asks.
	if err := s.accounts.AdminTx(ctx, sess, "backup.create", "", nil, func(*dbq.Queries) error { return nil }); err != nil {
		return err
	}
	return s.backup(context.WithoutCancel(ctx))
}

// DailyBackup makes one if the newest is a day old.
func (s *Service) DailyBackup(ctx context.Context) error {
	if !s.settings.Get().BackupDaily {
		return nil
	}
	list, err := s.Backups()
	if err != nil || len(list) > 0 && time.Since(list[0].At) < 24*time.Hour {
		return err
	}
	return s.backup(ctx)
}

// BackupFailed reports whether the last try went wrong.
func (s *Service) BackupFailed() bool { return s.failed.Load() }

func (s *Service) backup(ctx context.Context) error {
	if !s.saving.TryLock() {
		return fail.Invalid("A backup is being made right now.")
	}
	defer s.saving.Unlock()
	err := s.makeBackup(ctx)
	s.failed.Store(err != nil)
	return err
}

func (s *Service) makeBackup(ctx context.Context) error {
	// A full disk would stop the whole Cast, so leave room.
	if free, need := s.space(); free < 2*need+64<<20 {
		return fail.Invalid("There is too little room on the disk for a backup.")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	name := "outcast-" + time.Now().UTC().Format(stamp) + ".db"
	path := filepath.Join(s.dir, name)
	part := path + ".part"
	if _, err := os.Stat(path); err == nil {
		return nil // made in this very second
	}
	err := s.db.Backup(ctx, part)
	if err == nil {
		err = errors.Join(os.Chmod(part, 0o600), flush(part))
	}
	if err == nil {
		err = os.Rename(part, path)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("backup: %w", err), remove(part))
	}
	s.log.Info("made a backup", "file", name)
	return s.trim()
}

// trim removes the oldest backups, and what a crash left behind.
func (s *Service) trim() error {
	list, err := s.Backups()
	if err != nil {
		return err
	}
	keep := int(s.settings.Get().BackupKeep)
	for i, b := range list {
		if i >= keep {
			err = errors.Join(err, remove(filepath.Join(s.dir, b.Name)))
		}
	}
	files, rerr := os.ReadDir(s.dir)
	for _, f := range files {
		if n, ok := strings.CutSuffix(f.Name(), ".part"); ok && backupRE.MatchString(n) {
			err = errors.Join(err, remove(filepath.Join(s.dir, f.Name())))
		}
	}
	return errors.Join(err, rerr)
}

func remove(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func flush(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
