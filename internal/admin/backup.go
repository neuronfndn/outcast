package admin

import (
	"context"
	"encoding/json"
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
	"github.com/neuronfndn/outcast/internal/repo/local"
	"github.com/neuronfndn/outcast/internal/sshd"
)

// Backup is a folder with a copy of the database, all repos and the SSH host
// key, which is everything a Cast needs.
type Backup struct {
	Name   string `json:"-"`
	At     time.Time
	Size   int64 // on a disk of its own
	Repos  int
	Failed int // repos that could not be read
}

// Names inside a backup. They are the same in the data directory.
const (
	DBFile   = "outcast.db"
	KeyFile  = sshd.KeyFile
	ReposDir = "repos"
	infoFile = "backup.json" // written last
)

const stamp = "20060102-150405"

var backupRE = regexp.MustCompile(`^outcast-\d{8}-\d{6}$`)

var errSaving = fail.Invalid("A backup is being made right now.")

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
		if !backupRE.MatchString(f.Name()) {
			continue
		}
		if b, err := ReadBackup(filepath.Join(s.dir, f.Name())); err == nil {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b Backup) int { return b.At.Compare(a.At) })
	return out, err
}

// ReadBackup describes the backup in dir.
func ReadBackup(dir string) (Backup, error) {
	b := Backup{Name: filepath.Base(dir)}
	raw, err := os.ReadFile(filepath.Join(dir, infoFile))
	if err != nil {
		return b, err
	}
	return b, json.Unmarshal(raw, &b)
}

// BackupNow has RunBackups make one, because many repos take a while.
func (s *Service) BackupNow(ctx context.Context, sess *account.Session) error {
	// First, because it checks who asks.
	if err := s.accounts.AdminTx(ctx, sess, "backup.create", "", nil, func(*dbq.Queries) error { return nil }); err != nil {
		return err
	}
	if err := s.room(); err != nil {
		return err
	}
	if s.saving.Load() {
		return errSaving
	}
	select {
	case s.asked <- struct{}{}:
	default: // already asked for
	}
	return nil
}

// BackingUp reports whether one is being made.
func (s *Service) BackingUp() bool { return s.saving.Load() || len(s.asked) > 0 }

// RunBackups makes one a day, and when an admin asks, until ctx ends.
func (s *Service) RunBackups(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	now := false
	for {
		if due, err := s.due(); err != nil || now || due {
			if err == nil {
				err = s.backup(ctx)
			}
			if ctx.Err() != nil {
				return
			}
			s.failed.Store(err != nil)
			if err != nil {
				s.log.Error("backup", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.asked:
			now = true
		case <-t.C:
			now = false
		}
	}
}

// due reports whether the newest backup is a day old.
func (s *Service) due() (bool, error) {
	if !s.settings.Get().BackupDaily {
		return false, nil
	}
	list, err := s.Backups()
	return len(list) == 0 || time.Since(list[0].At) >= 24*time.Hour, err
}

// BackupFailed reports whether the last try went wrong.
func (s *Service) BackupFailed() bool { return s.failed.Load() }

// A full disk would stop the whole Cast, so leave room.
func (s *Service) room() error {
	if free, need := s.space(); free < 2*need+64<<20 {
		return fail.Invalid("There is too little room on the disk for a backup.")
	}
	return nil
}

func (s *Service) backup(ctx context.Context) error {
	s.saving.Store(true)
	defer s.saving.Store(false)
	if err := s.room(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	old, err := s.Backups()
	if err != nil {
		return err
	}
	prev := ""
	if len(old) > 0 {
		prev = filepath.Join(s.dir, old[0].Name, ReposDir)
	}
	at := time.Now().UTC().Truncate(time.Second)
	name := "outcast-" + at.Format(stamp)
	path := filepath.Join(s.dir, name)
	if _, err := os.Stat(path); err == nil {
		return nil // made in this very second
	}
	part := path + ".part"
	b, err := s.fill(ctx, part, prev, at)
	if err == nil {
		err = os.Rename(part, path)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("backup: %w", err), os.RemoveAll(part))
	}
	s.log.Info("made a backup", "name", name, "repos", b.Repos, "failed", b.Failed, "ms", time.Since(at).Milliseconds())
	if err := s.trim(); err != nil {
		return err
	}
	if b.Failed > 0 {
		return fmt.Errorf("%d repos could not be read and are missing from backup %s", b.Failed, name)
	}
	return nil
}

func (s *Service) fill(ctx context.Context, dir, prev string, at time.Time) (Backup, error) {
	b := Backup{At: at}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return b, err
	}
	// The database first: a repo that is ahead of it is caught up with after a
	// restore, but a database that knows commits which are not there is broken.
	file := filepath.Join(dir, DBFile)
	if err := s.db.Backup(ctx, file); err != nil {
		return b, err
	}
	if err := errors.Join(os.Chmod(file, 0o600), flush(file)); err != nil {
		return b, err
	}
	st, err := os.Stat(file)
	if err != nil {
		return b, err
	}
	key, err := os.ReadFile(s.hostKey)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, KeyFile), key, 0o600)
	}
	if err != nil {
		return b, err
	}
	saved, err := s.repos(ctx, filepath.Join(dir, ReposDir), prev)
	if err != nil {
		return b, err
	}
	b.Repos, b.Failed, b.Size = saved.Repos, saved.Failed, saved.Bytes+st.Size()
	raw, err := json.Marshal(b)
	if err != nil {
		return b, err
	}
	info := filepath.Join(dir, infoFile)
	return b, errors.Join(os.WriteFile(info, raw, 0o600), flush(info))
}

// trim removes the oldest backups, and what a crash left behind. The newest one
// that has every repo always stays.
func (s *Service) trim() error {
	list, err := s.Backups()
	if err != nil {
		return err
	}
	keep := int(s.settings.Get().BackupKeep)
	whole := slices.IndexFunc(list, func(b Backup) bool { return b.Failed == 0 })
	for i, b := range list {
		if i >= keep && i != whole {
			err = errors.Join(err, s.drop(b.Name))
		}
	}
	files, rerr := os.ReadDir(s.dir)
	for _, f := range files {
		if n, ok := strings.CutSuffix(f.Name(), ".part"); ok && backupRE.MatchString(n) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(s.dir, f.Name())))
		}
	}
	return errors.Join(err, rerr)
}

// drop renames first, so that half a backup never looks like a whole one.
func (s *Service) drop(name string) error {
	path := filepath.Join(s.dir, name)
	if err := os.Rename(path, path+".part"); err != nil {
		return err
	}
	return os.RemoveAll(path + ".part")
}

func flush(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Repos copies all repos to dst; see local.Store.
type Repos func(ctx context.Context, dst, prev string) (local.Saved, error)
