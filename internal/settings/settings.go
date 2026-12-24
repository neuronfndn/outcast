// Package settings holds what admins change from the panel, stored in SQLite.
package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

const (
	MB = int64(1) << 20
	GB = int64(1) << 30

	MaxAbout = 500
)

// Which other Casts people can open from here. Until an admin chooses, none.
const (
	NoCasts     = "off"
	ListedCasts = "listed"
	AnyCast     = "any"
)

// Federated tells whether this Cast knows any others.
func (v Values) Federated() bool { return v.Federation == ListedCasts || v.Federation == AnyCast }

// OnTangled tells whether people can open what is on Tangled from here. Until an
// admin chooses, they can if any Cast can be opened.
func (v Values) OnTangled() bool {
	return v.Tangled == "on" || v.Tangled == "" && v.Federation == AnyCast
}

type Values struct {
	Name            string `json:"name"`
	About           string `json:"about"` // for visitors without an account
	UsersCanInvite  bool   `json:"users_can_invite"`
	InviteDays      int64  `json:"invite_days"`
	Forks           bool   `json:"forks"`
	Imports         bool   `json:"imports"`
	NewOrgs         bool   `json:"new_orgs"` // for people who are not admins
	Webhooks        bool   `json:"webhooks"`
	PublicRepos     bool   `json:"public_repos"` // new ones
	Federation      string `json:"federation"`   // one of the constants below, or empty if nobody chose yet
	Tangled         string `json:"tangled"`      // on, off, or empty if nobody chose yet
	Accent          string `json:"accent"`       // one of Accents, or empty for blue
	Logo            string `json:"logo"`         // hash of the picture, or empty for the star
	BackupDaily     bool   `json:"backup_daily"`
	BackupKeep      int64  `json:"backup_keep"`
	UpdateCheck     bool   `json:"update_check"` // ask npm for new versions
	AutoUpdate      bool   `json:"auto_update"`  // install them at night
	MaxReposPerUser int64  `json:"max_repos_per_user"`
	MaxOrgsPerUser  int64  `json:"max_orgs_per_user"`
	MaxBytesPerUser int64  `json:"max_bytes_per_user"`
	MaxBytesPerRepo int64  `json:"max_bytes_per_repo"`
	MaxPushBytes    int64  `json:"max_push_bytes"`
	GitProcs        int64  `json:"git_procs"`          // heavy Git processes at once
	GitProcsPerRepo int64  `json:"git_procs_per_repo"` // of those, for one repo
	GitQueue        int64  `json:"git_queue"`          // requests allowed to wait
	GitQueueSeconds int64  `json:"git_queue_seconds"`  // longest wait
	GitRunSeconds   int64  `json:"git_run_seconds"`    // longest run
}

// Defaults suit a small server.
func Defaults() Values {
	procs := int64(min(max(runtime.NumCPU()*2, 4), 32))
	return Values{
		Name: "Outcast", InviteDays: 7,
		Forks: true, Imports: true, NewOrgs: true, Webhooks: true, PublicRepos: true, BackupDaily: true, BackupKeep: 3, UpdateCheck: true,
		MaxReposPerUser: 100, MaxOrgsPerUser: 3, MaxBytesPerUser: 5 * GB, MaxBytesPerRepo: 2 * GB, MaxPushBytes: 1 * GB,
		GitProcs: procs, GitProcsPerRepo: max(procs*3/4, 1), GitQueue: 500, GitQueueSeconds: 900, GitRunSeconds: 3600,
	}
}

// Accents are the colours a Cast can have, besides blue. style.css defines them.
var Accents = []string{"teal", "green", "orange", "red", "pink", "purple"}

func (v Values) Validate() error {
	if v.Accent != "" && !slices.Contains(Accents, v.Accent) {
		return fmt.Errorf("the accent must be one of the colours on the page")
	}
	if !slices.Contains([]string{"", NoCasts, ListedCasts, AnyCast}, v.Federation) {
		return fmt.Errorf("choose which other Casts people can open")
	}
	if !slices.Contains([]string{"", "on", "off"}, v.Tangled) {
		return fmt.Errorf("choose whether people can open Tangled")
	}
	if v.Name == "" || len(v.Name) > 80 {
		return fmt.Errorf("the name must be 1 to 80 characters")
	}
	if utf8.RuneCountInString(v.About) > MaxAbout {
		return fmt.Errorf("the text about this Cast can be up to %d characters", MaxAbout)
	}
	for _, f := range []struct {
		name     string
		v        int64
		min, max int64
	}{
		{"invite lifetime", v.InviteDays, 1, 90},
		{"number of backups", v.BackupKeep, 1, 30},
		{"repos per user", v.MaxReposPerUser, 0, 1e6},
		{"organizations per user", v.MaxOrgsPerUser, 0, 1e6},
		{"storage per user", v.MaxBytesPerUser, 0, 1 << 50},
		{"storage per repo", v.MaxBytesPerRepo, MB, 1 << 50},
		{"push size", v.MaxPushBytes, MB, 1 << 50},
		{"Git processes", v.GitProcs, 1, 1024},
		{"Git processes per repo", v.GitProcsPerRepo, 1, 1024},
		{"Git queue length", v.GitQueue, 0, 100000},
		{"Git queue wait", v.GitQueueSeconds, 1, 86400},
		{"Git run time", v.GitRunSeconds, 10, 86400},
	} {
		if f.v < f.min || f.v > f.max {
			return fmt.Errorf("%s must be between %d and %d", f.name, f.min, f.max)
		}
	}
	return nil
}

const key = "instance"

// Store caches the current values so readers never touch the database.
type Store struct{ cur atomic.Pointer[Values] }

func Load(ctx context.Context, d *db.DB) (*Store, error) {
	v := Defaults()
	rows, err := d.Read().GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Key == key {
			if err := json.Unmarshal([]byte(r.Value), &v); err != nil {
				return nil, fmt.Errorf("stored settings: %w", err)
			}
		}
	}
	s := &Store{}
	s.cur.Store(&v)
	return s, nil
}

func (s *Store) Get() Values { return *s.cur.Load() }

// Save writes v in a transaction. Call Apply once it has committed.
func (s *Store) Save(ctx context.Context, q *dbq.Queries, v Values) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return q.SetSetting(ctx, dbq.SetSettingParams{Key: key, Value: string(b), UpdatedAt: time.Now().Unix()})
}

func (s *Store) Apply(v Values) { s.cur.Store(&v) }
