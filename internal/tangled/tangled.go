// Package tangled shows the people and public repos of Tangled, and lets people
// follow, star and vouch there with the account they linked.
//
// Lists and searches come from the index that Tangled runs, and code from the
// server that hosts a repo, called a knot. Anyone can run a knot, and anyone
// can write anything into their own records, so nothing is used before it is
// checked, as with other Casts.
package tangled

import (
	"context"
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

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/ratelimit"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
)

// Index is where Tangled answers questions about people and repos. Tests
// replace it.
var Index = "https://api.tangled.org"

const (
	// At ends the names of people on Tangled here. It has no dot, so no Cast can
	// have it.
	At = "@tangled"
	// Label is what pages call it.
	Label = "Tangled"
	site  = "https://tangled.org/"

	timeout = 12 * time.Second // for one answer
	patient = 25 * time.Second // for all that a page needs
	fresh   = time.Minute      // how long an answer is used again
	rest    = 20 * time.Second // for a server that did not answer

	maxAnswer  = 8 << 20
	maxAsking  = 16 // requests at the same time
	maxPerHost = 8  // of these
)

type Service struct {
	db       *db.DB
	settings *settings.Store
	log      *slog.Logger
	people   *atproto.Service
	repos    *repo.Manager
	pulls    *pull.Service
	client   *http.Client
	slow     *http.Client // for what takes a knot a while
	cache    *cache.Cache
	networks []netip.Prefix
	locks    atproto.Locks // around changes to the marks of a person
	making   atproto.Locks // of forks in the account of a person
	opens    *ratelimit.Limiter
	wake     chan struct{} // there is something to send
	onNews   func(ctx context.Context, userID, place string, number int64)

	mu    sync.Mutex
	all   int
	hosts map[string]*load
	seen  time.Time        // the newest event that was looked at
	turns map[string]int64 // of repos, see age
}

// load is what goes on with a server right now.
type load struct {
	busy int
	down time.Time // nobody asks again before
}

func New(d *db.DB, st *settings.Store, log *slog.Logger, people *atproto.Service, networks []netip.Prefix, repos *repo.Manager, pulls *pull.Service) *Service {
	return &Service{
		db: d, settings: st, log: log, people: people, networks: networks, cache: cache.New(16 << 20), hosts: map[string]*load{}, turns: map[string]int64{},
		client: &http.Client{Transport: netsafe.Transport(netsafe.Within(networks), nil), CheckRedirect: netsafe.Stay, Timeout: timeout},
		slow:   &http.Client{Transport: netsafe.Transport(netsafe.Within(networks), nil), CheckRedirect: netsafe.Stay, Timeout: time.Minute},
		repos:  repos, pulls: pulls, opens: ratelimit.New(10, 5*time.Minute), wake: make(chan struct{}, 1),
	}
}

// On tells whether people can open what is on Tangled from here.
func (s *Service) On() bool { return s.settings.Get().OnTangled() }

// Is tells whether a name is of someone on Tangled, like sam.example.com@tangled.
func Is(owner string) bool { return strings.HasSuffix(owner, At) }

var (
	nameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)
	oidRE  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)
)

// Find reads an address or handle that somebody typed or pasted, and returns the
// path of its page here. It is empty for everything else.
func (s *Service) Find(words string) string {
	if !s.On() || strings.ContainsAny(words, " ?#%\\") {
		return ""
	}
	in := strings.Trim(words, "/")
	clear := false // that it is one of Tangled
	for _, start := range []string{"https://tangled.org/", "https://tangled.sh/", "tangled.org/", "tangled.sh/", "at://", "@"} {
		if after, ok := strings.CutPrefix(in, start); ok {
			in, clear = strings.TrimPrefix(after, "@"), true
			break
		}
	}
	parts := strings.Split(in, "/")
	if name, ok := strings.CutSuffix(parts[0], At); ok {
		parts[0], clear = name, true
	}
	who := strings.ToLower(parts[0])
	if !clear || !atproto.ValidHandle(who) && !s.people.ValidDID(parts[0]) {
		return ""
	}
	if strings.HasPrefix(parts[0], "did:") {
		who = parts[0]
	}
	path := "/" + who + At
	if len(parts) > 1 {
		if name := strings.TrimSuffix(parts[1], ".git"); nameRE.MatchString(name) {
			path += "/" + name
		}
	}
	return path
}

func (s *Service) person(ctx context.Context, owner string) (*atproto.Person, error) {
	name, ok := strings.CutSuffix(owner, At)
	if !ok || !s.On() || !atproto.ValidHandle(name) && !s.people.ValidDID(name) {
		return nil, fail.ErrNotFound
	}
	return s.people.Person(ctx, name)
}

// index asks the index of Tangled.
func index[T any](ctx context.Context, s *Service, method string, q url.Values) (*T, error) {
	return get[T](ctx, s, Index, "org.tangled."+method, q, time.Now().Unix()/int64(fresh.Seconds()))
}

// get asks for something. What it returns can be shared with others, so it must
// not be changed. An answer is used again as long as the age is the same.
func get[T any](ctx context.Context, s *Service, base, method string, q url.Values, age int64) (*T, error) {
	at := base + "/xrpc/" + method + "?" + q.Encode()
	return cache.Through(s.cache, fmt.Sprint(at, " ", age), func() (*T, int, error) {
		data, err := s.fetch(ctx, at, maxAnswer)
		if err != nil {
			return nil, 0, err
		}
		v := new(T)
		if err := json.Unmarshal(data, v); err != nil {
			return nil, 0, errSilent
		}
		return v, 3 * len(data), nil
	})
}

// errSilent is also for answers that make no sense. What went wrong is nothing
// that a visitor could use, and it could tell them about networks.
const (
	errSilent = fail.Invalid("Tangled does not answer right now. Try again in a moment.")
	errLarge  = fail.Invalid("This is too large to show here. Open it on Tangled.")
)

func (s *Service) fetch(ctx context.Context, at string, most int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, fail.ErrNotFound
	}
	req.Header.Set("User-Agent", "Outcast")
	host := req.URL.Host
	if err := s.begin(host); err != nil {
		return nil, err
	}
	down := false
	defer func() { s.end(host, down) }()
	res, err := s.client.Do(req)
	if err != nil {
		down = ctx.Err() == nil // or else the visitor left
		return nil, errSilent
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == http.StatusTooManyRequests:
		return nil, fail.ErrBusy
	case res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotFound:
		return nil, fail.ErrNotFound
	default:
		down = res.StatusCode >= 500
		return nil, errSilent
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err != nil {
		down = ctx.Err() == nil
		return nil, errSilent
	}
	if int64(len(data)) > most {
		return nil, errLarge
	}
	return data, nil
}

// begin keeps slow servers from holding up everything else.
func (s *Service) begin(host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.hosts[host]
	if l == nil {
		l = &load{}
	}
	if time.Now().Before(l.down) {
		return errSilent
	}
	if s.all >= maxAsking || l.busy >= maxPerHost {
		return fail.ErrBusy
	}
	s.all++
	l.busy++
	s.hosts[host] = l
	return nil
}

func (s *Service) end(host string, down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.hosts[host]
	s.all--
	l.busy--
	if down {
		l.down = time.Now().Add(rest)
	}
	for h, l := range s.hosts {
		if l.busy == 0 && time.Now().After(l.down) {
			delete(s.hosts, h)
		}
	}
}

// each runs do for all numbers below n, a few at a time, and returns the first
// error.
func each(n, atOnce int, do func(i int) error) error {
	var wg sync.WaitGroup
	places, errs := make(chan struct{}, atOnce), make([]error, n)
	for i := range n {
		places <- struct{}{}
		wg.Go(func() {
			defer func() { <-places }()
			errs[i] = do(i)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func missing(err error) bool { return errors.Is(err, fail.ErrNotFound) }

func first[T any](list []T, n int) []T { return list[:min(len(list), n)] }
