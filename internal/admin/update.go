package admin

import (
	"context"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/update"
)

const (
	checkEvery = 24 * time.Hour
	checkAgain = time.Hour // after a check that failed
	// A bad release can be withdrawn before Casts install it by themselves.
	ripe = 24 * time.Hour
	// The helper should start at once, and end long before this.
	stuck = 2 * time.Hour
)

const errNoHelper = fail.Invalid("This Cast cannot install updates by itself yet. The page about updates shows how to change that.")

// Updates is what the page about updates shows.
type Updates struct {
	Version string
	Works   bool // for this kind of installation
	Helper  bool // that installs updates is there
	Latest  *update.Release
	Checked time.Time // zero if not yet
	Failed  bool      // the last check
	Busy    bool
	Last    *update.Status
}

func (s *Service) Updates() Updates {
	s.upMu.Lock()
	u := Updates{Version: s.source.Version, Works: s.source.Works(), Latest: s.latest, Checked: s.checked, Failed: s.checkFailed}
	s.upMu.Unlock()
	if !u.Works {
		return u
	}
	u.Helper = s.source.HasHelper()
	last, err := s.source.Status()
	if err != nil {
		s.log.Warn("read what the update helper did", "err", err)
	}
	u.Last = last
	u.Busy = s.source.Asked() || last != nil && last.State == update.Working && time.Since(last.At) < stuck
	return u
}

// RunUpdates looks for new versions once a day, and installs them at night if
// admins want that, until ctx ends.
func (s *Service) RunUpdates(ctx context.Context) {
	if !s.source.Works() {
		return
	}
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		v := s.settings.Get()
		s.upMu.Lock()
		wait := checkEvery
		if s.checkFailed {
			wait = checkAgain
		}
		due := v.UpdateCheck && time.Since(s.checked) >= wait
		if !v.UpdateCheck {
			s.latest = nil
		}
		s.upMu.Unlock()
		if due {
			if err := s.check(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("look for a new version", "err", err)
			}
		}
		if u := s.Updates(); v.UpdateCheck && v.AutoUpdate && installNow(u, time.Now()) {
			s.log.Info("asking for an update", "version", u.Latest.Version)
			if err := s.source.Ask(); err != nil {
				s.log.Error("ask for an update", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// installNow reports whether to install an update without being asked: at
// night, a day after the release, and never again if it did not work.
func installNow(u Updates, now time.Time) bool {
	if u.Latest == nil || !u.Helper || u.Busy || now.Sub(u.Latest.Date) < ripe {
		return false
	}
	if u.Last != nil && u.Last.State != update.Done && u.Last.State != update.Nothing && u.Last.To == u.Latest.Version {
		return false
	}
	h := now.Local().Hour()
	return h == 3 || h == 4
}

func (s *Service) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := s.source.Latest(ctx)
	s.upMu.Lock()
	defer s.upMu.Unlock()
	s.checked, s.checkFailed = time.Now(), err != nil
	if err == nil {
		s.latest = r
	}
	return err
}

// CheckUpdates looks for a new version now.
func (s *Service) CheckUpdates(ctx context.Context, sess *account.Session) error {
	if err := s.accounts.AdminTx(ctx, sess, "update.check", "", nil, func(*dbq.Queries) error { return nil }); err != nil {
		return err
	}
	if !s.source.Works() {
		return errNoHelper
	}
	if err := s.check(ctx); err != nil {
		s.log.Warn("look for a new version", "err", err)
		return fail.Invalid("The newest version could not be looked up. The server log says why.")
	}
	return nil
}

// Update has the helper install the newest version.
func (s *Service) Update(ctx context.Context, sess *account.Session) error {
	u := s.Updates()
	version := ""
	if u.Latest != nil {
		version = u.Latest.Version
	}
	if err := s.accounts.AdminTx(ctx, sess, "update.install", version, nil, func(*dbq.Queries) error { return nil }); err != nil {
		return err
	}
	switch {
	case !u.Helper:
		return errNoHelper
	case u.Busy:
		return fail.Invalid("An update is being installed right now.")
	case u.Latest == nil:
		return fail.Invalid("There is no newer version.")
	}
	return s.source.Ask()
}
