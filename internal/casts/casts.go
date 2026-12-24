// Package casts shows what is public on other Casts.
//
// Whoever runs another Cast can make it answer anything, so nothing from there
// is used before clean.go has looked at it. Only public things are asked for,
// without telling who wants them.
package casts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/wire"
)

const (
	timeout  = 12 * time.Second // for all of an answer
	patience = 90 * time.Second // when it has to do something first
	fresh    = time.Minute      // how long an answer is used again
	rest     = 20 * time.Second // for a Cast that did not answer

	maxAnswer  = 8 << 20
	maxPicture = 1 << 20
	maxAsking  = 12 // requests at the same time
	maxPerCast = 4  // of these

	// maxKnown is how many Casts people here can add to the search by opening
	// them. More can still be opened, and admins can list more.
	maxKnown = 500
)

type Service struct {
	db       *db.DB
	settings *settings.Store
	log      *slog.Logger
	client   *http.Client
	patient  *http.Client // for notes, as the other Cast may have to fetch something first
	cache    *cache.Cache
	self     *url.URL
	networks []netip.Prefix
	sign     func([]byte) []byte // with the key of this Cast
	repos    *repo.Manager
	pulls    *pull.Service
	keys     chan struct{} // one place for each unknown key that is asked for

	wake, wakeNotes, wakeOut, wakeNews chan struct{}

	mu    sync.Mutex
	all   int
	casts map[string]*load
	seen  map[string]time.Time // IDs of notes that arrived lately
	turn  map[string]int       // grows for a Cast when what it said before is out of date

	guests guestLimits
	onNews func(ctx context.Context, userID, place string, number int64)
}

// load is what goes on with a Cast right now.
type load struct {
	busy int
	down time.Time // nobody asks again before
}

// New returns a Service for the Cast at self. Other Casts are on the public
// internet or in one of the networks. sign uses the key of this one.
func New(d *db.DB, st *settings.Store, log *slog.Logger, self *url.URL, networks []netip.Prefix, sign func([]byte) []byte, repos *repo.Manager, pulls *pull.Service) *Service {
	s := &Service{
		repos: repos, pulls: pulls, seen: map[string]time.Time{}, turn: map[string]int{}, guests: newGuestLimits(),
		db: d, settings: st, log: log, self: self, networks: networks, cache: cache.New(16 << 20), casts: map[string]*load{}, sign: sign, keys: make(chan struct{}, 2),
		wake: make(chan struct{}, 1), wakeNotes: make(chan struct{}, 1), wakeOut: make(chan struct{}, 1), wakeNews: make(chan struct{}, 1),
		client: &http.Client{Transport: netsafe.Transport(netsafe.Within(networks), nil), CheckRedirect: netsafe.Stay, Timeout: timeout},
	}
	patient := *s.client
	patient.Timeout = patience
	s.patient = &patient
	pulls.SetFar(s)
	return s
}

var hostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)

// Host reads the name of a Cast. On the internet that is a domain. Only in the
// private networks can it be an address, or have a port.
func (s *Service) Host(name string) (string, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ":443")
	if name == s.self.Host || len(name) <= 253 && hostRE.MatchString(name) || s.near(name) {
		return name, nil
	}
	return "", fail.Invalid("That is not the address of a Cast. It looks like cast.example.com.")
}

// near tells whether a Cast is on this machine or named by an address in the
// private networks. Those have no certificates.
func (s *Service) near(host string) bool { return netsafe.Near(s.networks, host) }

func (s *Service) base(host string) string {
	if s.near(host) {
		return "http://" + host
	}
	return "https://" + host
}

// Split takes the name of someone on another Cast apart. ok is false for names
// from here, which have no @.
func Split(owner string) (name, host string, ok bool) { return strings.Cut(owner, "@") }

// Find reads an address that somebody typed or pasted, and returns the path of
// its page here. It is empty for everything that is not clearly an address.
func (s *Service) Find(words string) string {
	if !s.settings.Get().Federated() || strings.ContainsAny(words, " ?#%\\") {
		return ""
	}
	in, isURL := strings.CutPrefix(words, "https://")
	if !isURL {
		in, isURL = strings.CutPrefix(words, "http://")
	}
	parts := strings.Split(strings.Trim(in, "/"), "/")
	host, owner, more := parts[0], "", parts[1:]
	if name, at, ok := Split(parts[0]); ok && !isURL {
		host, owner = at, name
	} else if isURL && len(more) > 0 || len(more) == 2 {
		owner, more = more[0], more[1:]
	} else {
		return ""
	}
	// Later parts mean pages that are not all here, so they lead to the repo.
	repoName := ""
	if len(more) > 0 {
		repoName = strings.TrimSuffix(more[0], ".git")
	}
	host, err := s.Host(host)
	owner = strings.ToLower(owner)
	if err != nil || account.CheckUsername(owner) != nil || repoName != "" && !nameRE.MatchString(repoName) {
		return ""
	}
	path := "/" + owner
	if host != s.self.Host {
		path += "@" + host
	}
	if repoName != "" {
		path += "/" + repoName
	}
	return path
}

// allow says no to Casts that the admins do not want to see here.
func (s *Service) allow(ctx context.Context, host string) error {
	v := s.settings.Get()
	if !v.Federated() {
		return fail.ErrNotFound
	}
	q := s.db.Read()
	if blocked, err := q.CastBlocked(ctx, host); err != nil {
		return err
	} else if blocked {
		return fail.Invalidf("An admin of this Cast blocked %s.", host)
	}
	if v.Federation == settings.AnyCast {
		return nil
	}
	if c, err := q.CastByHost(ctx, host); err == nil && c.State == "listed" {
		return nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return fail.Invalidf("This Cast only opens others that its admins chose, and %s is not one of them.", host)
}

// open checks a name from an address and that its Cast can be asked.
func (s *Service) open(ctx context.Context, host string) (string, error) {
	good, err := s.Host(host)
	if err != nil || good != host || host == s.self.Host {
		return "", fail.ErrNotFound // so that every Cast has one address here
	}
	if err := s.allow(ctx, host); err != nil {
		return "", err
	}
	_, err = s.db.Read().CastByHost(ctx, host)
	if !errors.Is(err, sql.ErrNoRows) {
		return host, err
	}
	about, err := s.about(ctx, host)
	if err != nil {
		return "", err
	}
	// The search covers it from now on.
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		if n, err := q.CountCasts(ctx); err != nil || n >= maxKnown {
			return err
		}
		return q.MeetCast(ctx, dbq.MeetCastParams{Host: host, Name: about.Name, AddedAt: time.Now().Unix()})
	})
	poke(s.wake)
	return host, err
}

func poke(wake chan struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (s *Service) about(ctx context.Context, host string) (*wire.Cast, error) {
	c, err := get[wire.Cast](ctx, s, host, "/cast")
	if errors.Is(err, fail.ErrNotFound) || err == nil && c.URL != s.base(host) {
		return nil, fail.Invalidf("%s is not a Cast, or it runs a version of Outcast that cannot be opened from here yet.", host)
	} else if err != nil {
		return nil, err
	}
	return &wire.Cast{Name: clean.Line(c.Name, 60), URL: c.URL}, nil
}

// get asks for something from the API of a Cast. What it returns can be shared
// with others, so it must not be changed.
func get[T any](ctx context.Context, s *Service, host, path string) (*T, error) {
	s.mu.Lock()
	turn := s.turn[host]
	s.mu.Unlock()
	key := fmt.Sprint(host, " ", path, " ", turn, " ", time.Now().Unix()/int64(fresh.Seconds()))
	return cache.Through(s.cache, key, func() (*T, int, error) {
		data, _, err := s.fetch(ctx, host, "/-/api/v1"+path, maxAnswer)
		if err != nil {
			return nil, 0, err
		}
		v := new(T)
		if err := json.Unmarshal(data, v); err != nil {
			return nil, 0, silent(host)
		}
		return v, 3 * len(data), nil
	})
}

// silent is also for answers that make no sense. What went wrong is nothing
// that a visitor could use, and it could tell them about networks.
func silent(host string) error {
	return fail.Invalidf("%s does not answer right now. Try again in a moment.", host)
}

func (s *Service) fetch(ctx context.Context, host, path string, most int64) (data []byte, kind string, err error) {
	if err := s.begin(host); err != nil {
		return nil, "", err
	}
	down := false
	defer func() { s.end(host, down) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base(host)+path, nil)
	if err != nil {
		return nil, "", fail.ErrNotFound
	}
	req.Header.Set("User-Agent", "Outcast")
	res, err := s.client.Do(req)
	if err != nil {
		down = ctx.Err() == nil // or else the visitor left
		return nil, "", silent(host)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == http.StatusTooManyRequests:
		return nil, "", fail.ErrBusy
	case res.StatusCode >= 500:
		down = true
		return nil, "", silent(host)
	default:
		return nil, "", fail.ErrNotFound
	}
	data, err = io.ReadAll(io.LimitReader(res.Body, most+1))
	if err != nil {
		down = ctx.Err() == nil
		return nil, "", silent(host)
	}
	if int64(len(data)) > most {
		return nil, "", fail.Invalidf("This is too large to show here. Open it on %s.", host)
	}
	return data, res.Header.Get("Content-Type"), nil
}

// begin keeps slow Casts from holding up everything else.
func (s *Service) begin(host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.casts[host]
	if l == nil {
		l = &load{}
	}
	if time.Now().Before(l.down) {
		return silent(host)
	}
	if s.all >= maxAsking || l.busy >= maxPerCast {
		return fail.ErrBusy
	}
	s.all++
	l.busy++
	s.casts[host] = l
	return nil
}

func (s *Service) end(host string, down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.casts[host]
	s.all--
	l.busy--
	if down {
		l.down = time.Now().Add(rest)
	}
	for h, l := range s.casts {
		if l.busy == 0 && time.Now().After(l.down) {
			delete(s.casts, h)
		}
	}
}

// Picture is a profile picture, by the hash in its address.
func (s *Service) Picture(ctx context.Context, host, hash string) (kind string, data []byte, err error) {
	if host, err = s.open(ctx, host); err != nil {
		return "", nil, err
	}
	if !pictureRE.MatchString(hash) {
		return "", nil, fail.ErrNotFound
	}
	// The address changes with the picture, so it is never out of date.
	data, err = cache.Through(s.cache, host+" picture "+hash, func() ([]byte, int, error) {
		b, _, err := s.fetch(ctx, host, "/-/avatars/"+hash, maxPicture)
		return b, len(b), err
	})
	if err != nil {
		return "", nil, err
	}
	kind = http.DetectContentType(data)
	if kind != "image/png" && kind != "image/jpeg" {
		return "", nil, fail.ErrNotFound
	}
	return kind, data, nil
}

// Directory is what this Cast tells others about itself.
func (s *Service) Directory(ctx context.Context, n, skip int) ([]dbq.DirectoryReposRow, error) {
	return s.db.Read().DirectoryRepos(ctx, dbq.DirectoryReposParams{Limit: int64(n), Offset: int64(skip)})
}

// SetBookmark saves a repo elsewhere, or stops doing so.
func (s *Service) SetBookmark(ctx context.Context, userID string, r *repo.Repo, on bool) error {
	name, host, _ := Split(r.Owner)
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if !on {
			return q.RemoveCastBookmark(ctx, dbq.RemoveCastBookmarkParams{UserID: userID, Host: host, Owner: name, Name: r.Name})
		}
		n, err := q.CountCastBookmarks(ctx, userID)
		if err != nil {
			return err
		}
		if n >= repo.MaxBookmarks {
			return fail.Invalidf("You can have up to %d bookmarks on other Casts. Remove some first.", repo.MaxBookmarks)
		}
		return q.AddCastBookmark(ctx, dbq.AddCastBookmarkParams{UserID: userID, Host: host, Owner: name, Name: r.Name, Description: r.Description, CreatedAt: time.Now().Unix()})
	})
}

func (s *Service) Bookmarked(ctx context.Context, userID string, r *repo.Repo) (bool, error) {
	name, host, _ := Split(r.Owner)
	return s.db.Read().IsCastBookmarked(ctx, dbq.IsCastBookmarkedParams{UserID: userID, Host: host, Owner: name, Name: r.Name})
}

// Bookmarks lists the newest ones, without those that cannot be opened now.
func (s *Service) Bookmarks(ctx context.Context, userID string, most int64) ([]dbq.CastBookmark, error) {
	if !s.settings.Get().Federated() {
		return nil, nil
	}
	return s.db.Read().CastBookmarks(ctx, dbq.CastBookmarksParams{UserID: userID, ListedOnly: s.listedOnly(), Most: most})
}

func (s *Service) listedOnly() int64 {
	if s.settings.Get().Federation == settings.ListedCasts {
		return 1
	}
	return 0
}
