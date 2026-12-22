package app

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/neuronfndn/outcast/internal/httpd/ui"
)

func (a *App) health(ctx context.Context) ui.Health {
	h := ui.Health{Git: a.git.String()}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(a.cfg.DataDir, &fs); err == nil {
		h.DiskFree, h.DiskTotal = uint64(fs.Bavail)*uint64(fs.Bsize), uint64(fs.Blocks)*uint64(fs.Bsize)
		if h.DiskFree < h.DiskTotal/20 {
			h.Problems = append(h.Problems, "Less than 5% of the disk is free.")
		}
	} else {
		h.Problems = append(h.Problems, "Disk use could not be read.")
	}
	for _, f := range []string{"outcast.db", "outcast.db-wal"} {
		if st, err := os.Stat(filepath.Join(a.cfg.DataDir, f)); err == nil {
			h.Database += st.Size()
		}
	}
	g := a.store.GitStats()
	h.GitHeavy, h.GitLight, h.GitWaiting = g.Heavy, g.Light, g.Waiting
	if n, err := a.db.Read().CountDeliveries(ctx); err == nil {
		h.Jobs, h.DeadJobs = n.Total-n.Dead, n.Dead
		if n.Dead > 0 {
			h.Problems = append(h.Problems, "Some background jobs kept failing and were given up. See the server log.")
		}
	}
	if n, err := a.db.Read().CountDueMaintenance(ctx); err == nil {
		h.Maintenance = n
	}
	return h
}
