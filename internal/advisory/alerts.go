package advisory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/deps"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	// EventChanged says that a published advisory is new or different.
	EventChanged = "advisory.changed"
	// EventScan asks to look at the packages of a repo again.
	EventScan = "repo.scan"

	maxPaths    = 8 << 20
	scanTimeout = 2 * time.Minute
)

type changedEvent struct {
	ID string `json:"id"`
}

// Tell lets people know that a repo uses something with a problem. Calling it
// again for the same event must do nothing.
type Tell func(ctx context.Context, eventID int64, repoID, advisoryID string, people []string) error

// Follower keeps track of which repos use what, and warns them.
func (s *Service) Follower(store repo.Store, host string, tell Tell) events.Consumer {
	return follower{s, store, host, tell}
}

type follower struct {
	*Service
	store repo.Store
	host  string // of this Cast, as in the paths of Go packages
	tell  Tell
}

func (follower) Name() string { return "advisory-alerts" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	ctx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	switch e.Type {
	case repo.EventPush, repo.EventFilled, EventScan:
		changed, err := f.scan(ctx, e.RepoID)
		if err != nil || !changed {
			return err
		}
		return f.update(ctx, e.ID, e.RepoID)
	case EventChanged:
		var c changedEvent
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return err
		}
		if err := f.index(ctx, c.ID); err != nil {
			return err
		}
		repos, err := f.db.Read().ReposWithProductsOf(ctx, c.ID)
		if err != nil {
			return err
		}
		for _, r := range repos {
			if err := f.update(ctx, e.ID, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// index saves what an advisory names.
func (f follower) index(ctx context.Context, aid string) error {
	return f.db.Tx(ctx, func(q *dbq.Queries) error {
		x, err := q.AdvisoryForIndex(ctx, aid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if err := q.ClearAdvisoryProducts(ctx, aid); err != nil || x.State != Published {
			return err
		}
		for _, p := range Products(x) {
			if p.Ecosystem == Other {
				continue
			}
			if err := q.AddAdvisoryProduct(ctx, dbq.AddAdvisoryProductParams{AdvisoryID: aid, Ecosystem: p.Ecosystem, Name: deps.Name(p.Ecosystem, p.Package)}); err != nil {
				return err
			}
		}
		return nil
	})
}

// scan reads which packages the default branch uses. It reports whether that
// may be different from before.
func (f follower) scan(ctx context.Context, repoID string) (bool, error) {
	q := f.db.Read()
	r, err := q.RepoByID(ctx, repoID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (r.State != "active" || r.ParentID != "") {
		return false, nil // forks hear of it from where they come from
	} else if err != nil {
		return false, err
	}
	_, tip, err := f.repos.DefaultBranch(ctx, repoID)
	if err != nil {
		return false, err
	}
	old, err := q.PackageScan(ctx, repoID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil && old.Tip == tip {
		return true, nil // the last try may have ended before it told anyone
	}
	list, err := f.packages(ctx, repoID, tip)
	if err != nil {
		return false, err
	}
	h := sha256.New()
	for _, p := range list {
		h.Write([]byte(strings.Join([]string{p.Ecosystem, p.Name, p.Version, p.File}, "\x00") + "\n"))
	}
	sum := hex.EncodeToString(h.Sum(nil))
	return true, f.db.Tx(ctx, func(q *dbq.Queries) error {
		if sum != old.Sum {
			if err := q.ClearPackages(ctx, repoID); err != nil {
				return err
			}
			for _, p := range list {
				if err := q.AddPackage(ctx, dbq.AddPackageParams{RepoID: repoID, Ecosystem: p.Ecosystem, Name: p.Name, Version: p.Version, File: p.File}); err != nil {
					return err
				}
			}
		}
		return q.SetPackageScan(ctx, dbq.SetPackageScanParams{RepoID: repoID, Tip: tip, Sum: sum})
	})
}

func (f follower) packages(ctx context.Context, repoID, tip string) ([]deps.Package, error) {
	if tip == "" {
		return nil, nil
	}
	paths, err := f.store.Files(ctx, repoID, tip, maxPaths)
	if errors.Is(err, repo.ErrTooLarge) || errors.Is(err, repo.ErrMissing) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	wanted := deps.Wanted(paths)
	files, err := f.store.ReadFiles(ctx, repoID, tip, wanted, deps.MaxBytes)
	if errors.Is(err, repo.ErrTooLarge) { // then at least those that fit alone
		files = map[string][]byte{}
		left := deps.MaxBytes
		for _, p := range wanted {
			one, err := f.store.ReadFiles(ctx, repoID, tip, []string{p}, left)
			if errors.Is(err, repo.ErrTooLarge) {
				continue
			} else if err != nil {
				return nil, err
			}
			files[p] = one[p]
			left -= len(one[p])
		}
	} else if err != nil {
		return nil, err
	}
	list := deps.Read(wanted, files)
	slices.SortFunc(list, func(a, b deps.Package) int {
		return strings.Compare(a.Ecosystem+"\x00"+a.Name+"\x00"+a.Version, b.Ecosystem+"\x00"+b.Name+"\x00"+b.Version)
	})
	return list, nil
}

// has reports whether a version is one of those with the problem.
func (p Product) has(version string) bool {
	v, ok := parseVersions(p.Affected)
	switch {
	case !ok:
		return false
	case v.Only != "":
		return deps.Compare(version, v.Only) == 0
	case v.From != "" && deps.Compare(version, v.From) < 0,
		v.To != "" && deps.Compare(version, v.To) > 0,
		v.Before != "" && deps.Compare(version, v.Before) >= 0:
		return false
	}
	return v.To != "" || v.Before != "" || p.Patched == "" || deps.Compare(version, p.Patched) < 0
}

// update makes the alerts of a repo match what it uses and what is published.
func (f follower) update(ctx context.Context, eventID int64, repoID string) error {
	q := f.db.Read()
	rows, err := q.AlertCandidates(ctx, dbq.AlertCandidatesParams{RepoID: repoID, Host: f.host})
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	want := map[string]dbq.PutAlertParams{}
	for _, r := range rows {
		if _, ok := want[r.ID]; ok {
			continue
		}
		for _, p := range Products(dbq.Advisory{Products: r.Products}) {
			if p.Ecosystem == r.Ecosystem && deps.Name(p.Ecosystem, p.Package) == r.Name && p.has(r.Version) {
				want[r.ID] = dbq.PutAlertParams{RepoID: repoID, AdvisoryID: r.ID, Package: r.Name, Version: r.Version, File: r.File, Patched: p.Patched, CreatedAt: now}
				break
			}
		}
	}
	have, err := q.AlertsOf(ctx, repoID)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, a := range have {
		known[a.AdvisoryID] = true
	}
	var people []string
	for aid := range want {
		if known[aid] {
			continue
		}
		if people == nil {
			writers, err := q.WritersOf(ctx, repoID)
			if err != nil {
				return err
			}
			for _, w := range writers {
				people = append(people, w.ID)
			}
		}
		// First, because saving it is what makes it old news.
		if err := f.tell(ctx, eventID, repoID, aid, people); err != nil {
			return err
		}
	}
	if len(want) == 0 && len(have) == 0 {
		return nil
	}
	return f.db.Tx(ctx, func(q *dbq.Queries) error {
		for aid := range known {
			if _, ok := want[aid]; !ok {
				if err := q.DeleteAlert(ctx, dbq.DeleteAlertParams{RepoID: repoID, AdvisoryID: aid}); err != nil {
					return err
				}
			}
		}
		for _, a := range want {
			if err := q.PutAlert(ctx, a); err != nil {
				return err
			}
		}
		return nil
	})
}

// Alerts are for people who can do something about them.
func (s *Service) Alerts(ctx context.Context, r *repo.Repo) (open, dismissed []dbq.ListAlertsRow, err error) {
	if r.Access < repo.Write {
		return nil, nil, nil
	}
	rows, err := s.db.Read().ListAlerts(ctx, r.ID)
	for _, a := range rows {
		if a.Alert.DismissedAt == nil {
			open = append(open, a)
		} else {
			dismissed = append(dismissed, a)
		}
	}
	return open, dismissed, err
}

func (s *Service) Dismiss(ctx context.Context, a repo.Actor, r *repo.Repo, aid string, on bool) error {
	if a.Anonymous() || a.ReadOnly || r.Access < repo.Write {
		return fail.ErrForbidden
	}
	var at *int64
	if on {
		now := time.Now().Unix()
		at = &now
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.DismissAlert(ctx, dbq.DismissAlertParams{DismissedAt: at, RepoID: r.ID, AdvisoryID: aid})
		if err == nil && n == 0 {
			return fail.ErrNotFound
		}
		return err
	})
}
