package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

const (
	quietFor     = 10 * time.Second // let a burst of pushes finish first
	overdueAfter = 5 * time.Minute  // but do not wait for a busy repo forever
	fullEvery    = 7 * 24 * time.Hour
	retryAfter   = 10 * time.Minute
)

// RunMaintenance keeps repos cheap to serve, one at a time. What is due comes
// from the database, so nothing is lost in a restart.
func (m *Manager) RunMaintenance(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		for {
			more, err := m.maintainNext(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.log.Error("maintenance", "err", err)
			}
			if err != nil || !more {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) maintainNext(ctx context.Context) (bool, error) {
	start := time.Now()
	quiet, overdue := start.Add(-quietFor).Unix(), start.Add(-overdueAfter).Unix()
	r, err := m.db.Read().DueMaintenance(ctx, dbq.DueMaintenanceParams{Now: start.Unix(), QuietSince: &quiet, OverdueSince: &overdue})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	full := start.Sub(time.Unix(or(r.FullMaintainedAt, r.CreatedAt), 0)) > fullEvery
	err = m.store.Maintain(ctx, r.ID, full)
	var size int64
	if err == nil {
		size, err = m.store.Size(ctx, r.ID)
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, nil
		}
		if !errors.Is(err, fail.ErrBusy) {
			m.log.Error("maintain repo", "repo", r.ID, "err", err)
		}
		return true, m.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.DelayMaintenance(ctx, dbq.DelayMaintenanceParams{MaintainAfter: time.Now().Add(retryAfter).Unix(), ID: r.ID})
		})
	}
	at := start.Unix()
	p := dbq.FinishMaintenanceParams{SizeBytes: size, MaintainedAt: &at, ID: r.ID}
	if full {
		p.FullAt = &at
	}
	m.log.Info("maintained repo", "repo", r.ID, "full", full, "bytes", size, "ms", time.Since(start).Milliseconds())
	return true, m.db.Tx(ctx, func(q *dbq.Queries) error { return q.FinishMaintenance(ctx, p) })
}
