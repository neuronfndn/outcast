package app

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/update"
)

// space is the free room on the disk and the size of the database.
func (a *App) space() (free, need uint64) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(a.cfg.DataDir, &fs); err == nil {
		free = uint64(fs.Bavail) * uint64(fs.Bsize)
	}
	if st, err := os.Stat(filepath.Join(a.cfg.DataDir, "cast.db")); err == nil {
		need = uint64(st.Size())
	}
	return free, need
}

func (a *App) health(ctx context.Context) ui.Health {
	up := a.admin.Updates()
	h := ui.Health{Git: a.git.String(), Version: up.Version}
	if up.Latest != nil {
		h.Newer = up.Latest.Version
	}
	if up.Last != nil && up.Last.State == update.Failed {
		h.Problems = append(h.Problems, "The last update did not work. See Updates.")
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(a.cfg.DataDir, &fs); err == nil {
		h.DiskFree, h.DiskTotal = uint64(fs.Bavail)*uint64(fs.Bsize), uint64(fs.Blocks)*uint64(fs.Bsize)
		if h.DiskFree < h.DiskTotal/20 {
			h.Problems = append(h.Problems, "Less than 5% of the disk is free.")
		}
	} else {
		h.Problems = append(h.Problems, "Disk use could not be read.")
	}
	for _, f := range []string{"cast.db", "cast.db-wal"} {
		if st, err := os.Stat(filepath.Join(a.cfg.DataDir, f)); err == nil {
			h.Database += st.Size()
		}
	}
	if a.admin.BackupFailed() {
		h.Problems = append(h.Problems, "The last backup did not work. The server log says why.")
	}
	if list, err := a.admin.Backups(); err == nil && len(list) > 0 {
		h.LastBackup = list[0].At.Unix()
	}
	g := a.store.GitStats()
	h.GitHeavy, h.GitLight, h.GitWaiting = g.Heavy, g.Light, g.Waiting
	if n, err := a.db.Read().CountDeliveries(ctx); err == nil {
		h.Jobs, h.DeadJobs = n.Total-n.Dead, n.Dead
		if n.Dead > 0 {
			h.Problems = append(h.Problems, "Some background jobs kept failing and were given up. See Jobs.")
		}
	}
	if n, err := a.db.Read().CountDueMaintenance(ctx); err == nil {
		h.Maintenance = n
	}
	return h
}
