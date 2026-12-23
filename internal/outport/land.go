package outport

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/pod"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	// Keep is how long a pod waits for its owner to choose.
	Keep = 7 * 24 * time.Hour

	maxManifest = 32 << 20 // more than the parts of a pod that are not repos
	askTimeout  = 10 * time.Second
	askMax      = 4 << 10
)

const (
	errNoPod  = fail.Invalid("That is not a pod, or it did not arrive the way its Cast made it. Upload the .pod file again.")
	errForged = fail.Invalid("The Cast that this pod names did not make it.")
	errLater  = fail.Invalid("Repos from your last pod are still arriving. Wait until they are here.")
)

// Arrived is a pod that waits here.
type Arrived struct {
	dbq.Pod
	*pod.File
	f *os.File
}

func (a *Arrived) Close() error { return a.f.Close() }

func (s *Service) path(podID string) string { return filepath.Join(s.dir, podID+".pod") }

// Receive takes in a pod for a user and replaces the one they had.
func (s *Service) Receive(ctx context.Context, userID string, r io.Reader) error {
	select {
	case s.in <- struct{}{}:
		defer func() { <-s.in }()
	default:
		return fail.ErrBusy
	}
	if old, err := s.db.Read().PodOf(ctx, userID); err == nil {
		if busy, err := s.db.Read().PodInUse(ctx, old.ID); err != nil {
			return err
		} else if busy {
			return errLater
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	u, err := s.db.Read().UserByID(ctx, userID)
	if err != nil {
		return err
	}
	// Nobody can land more than they have room for, so nothing larger has to
	// come in. The disk must keep enough for everything else.
	max := s.repos.Space(u) + maxManifest
	free, need := s.space()
	if left := int64(free/2) - int64(need); left < max {
		max = left
	}
	row := dbq.SavePodParams{ID: id.New(), UserID: userID, CreatedAt: time.Now().Unix()}
	f, err := os.OpenFile(s.path(row.ID), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	keep := false
	defer func() {
		if !keep {
			os.Remove(f.Name())
		}
	}()
	n, err := io.Copy(f, io.LimitReader(r, spare(max)+1))
	if err != nil {
		return fail.Invalid("This did not arrive completely. Try again.")
	}
	if n > max {
		return fail.Invalid("This pod is larger than what you have room for on this Cast. Its admins can give you more.")
	}
	p, err := pod.Open(f, n)
	if errors.Is(err, pod.ErrDamaged) {
		return errNoPod
	} else if err != nil {
		return fail.Invalidf("This pod cannot be used here: %s.", err)
	}
	sure, err := s.confirm(ctx, &p.Pod)
	if err != nil {
		return err
	}
	if sure {
		row.Confirmed = 1
	}
	old := ""
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		if o, err := q.PodOf(ctx, userID); err == nil {
			if busy, err := q.PodInUse(ctx, o.ID); err != nil || busy {
				return errors.Join(err, errLater)
			}
			old = o.ID
			if err := q.DeletePod(ctx, o.ID); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return q.SavePod(ctx, row)
	})
	if err != nil {
		return err
	}
	keep = true
	if old != "" {
		os.Remove(s.path(old))
	}
	return nil
}

func spare(n int64) int64 { return max(n, 0) }

// confirm asks the Cast that a pod names for its key. It can be gone, which is
// what pods are for, so no answer is fine; a different key is not.
func (s *Service) confirm(ctx context.Context, p *pod.Pod) (bool, error) {
	if p.Cast == s.cast {
		if !bytes.Equal(p.Key, s.Key()) {
			return false, errForged
		}
		return true, nil
	}
	if !strings.HasPrefix(p.Cast, "https://") || !s.settings.Get().Imports {
		return false, nil
	}
	key, err := s.ask(ctx, p.Cast)
	if err != nil {
		s.log.Info("could not confirm a pod", "cast", p.Host(), "err", err)
		return false, nil
	}
	if !bytes.Equal(key, p.Key) {
		return false, errForged
	}
	return true, nil
}

// ask gets the key of another Cast. Like imports, it only reaches the public
// internet, checked on the connection itself.
func (s *Service) ask(ctx context.Context, cast string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	d := net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !s.reach(a) {
			return errors.New("not on the public internet")
		}
		return nil
	}}
	t := &http.Transport{}
	if s.tls != nil {
		t = s.tls.Clone()
	}
	t.Proxy, t.DialContext, t.DisableKeepAlives, t.MaxResponseHeaderBytes = nil, d.DialContext, true, 16<<10
	c := http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cast+KeyPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "outcast")
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var v KeyAnswer
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, askMax)).Decode(&v); err != nil {
		return nil, err
	}
	if len(v.Key) == 0 {
		return nil, errors.New("it gave no key")
	}
	return v.Key, nil
}

// KeyPath is where every Cast shows its key, as a KeyAnswer.
const KeyPath = "/-/outport/key"

type KeyAnswer struct {
	Key []byte `json:"key"`
}

// Waiting opens the pod that someone uploaded, or returns nil.
func (s *Service) Waiting(ctx context.Context, userID string) (*Arrived, error) {
	row, err := s.db.Read().PodOf(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	a, err := s.open(row)
	if errors.Is(err, fs.ErrNotExist) { // such as after a restore from a backup
		return nil, s.db.Tx(ctx, func(q *dbq.Queries) error { return q.DeletePod(ctx, row.ID) })
	}
	return a, err
}

func (s *Service) open(row dbq.Pod) (*Arrived, error) {
	f, err := os.Open(s.path(row.ID))
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil {
		var p *pod.File
		if p, err = pod.Open(f, st.Size()); err == nil {
			return &Arrived{row, p, f}, nil
		}
	}
	f.Close()
	return nil, err
}

// Discard removes the pod of a user.
func (s *Service) Discard(ctx context.Context, userID string) error {
	row, err := s.db.Read().PodOf(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		if busy, err := q.PodInUse(ctx, row.ID); err != nil || busy {
			return errors.Join(err, errLater)
		}
		return q.DeletePod(ctx, row.ID)
	})
	if err != nil {
		return err
	}
	return os.Remove(s.path(row.ID))
}

// Sweep removes pods that waited too long, and files that nothing knows of.
func (s *Service) Sweep(ctx context.Context) error {
	rows, err := s.db.Read().AllPods(ctx)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	var errs []error
	for _, r := range rows {
		if time.Since(time.Unix(r.CreatedAt, 0)) > Keep {
			err := s.Discard(ctx, r.UserID)
			if err == nil || errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if !errors.Is(err, errLater) {
				errs = append(errs, err)
			}
		}
		have[r.ID+".pod"] = true
	}
	files, err := os.ReadDir(s.dir)
	errs = append(errs, err)
	for _, f := range files {
		fi, err := f.Info()
		if err != nil || have[f.Name()] || time.Since(fi.ModTime()) < 24*time.Hour { // one may be on its way in
			continue
		}
		errs = append(errs, os.Remove(filepath.Join(s.dir, f.Name())))
	}
	return errors.Join(errs...)
}

// Choice is what someone wants to have from their pod.
type Choice struct {
	Profile, Picture, Links, Showcase, Keys bool
	Repos                                   []RepoChoice
}

type RepoChoice struct {
	Index   int
	Owner   dbq.User
	Name    string
	Private bool
}

// Result is what became of one thing. Problem is empty if it is here, or on
// its way.
type Result struct {
	What, Problem string
	URL           string
}

// Land brings over what was chosen. One thing that does not work, such as a
// name that is taken, does not stop the others.
func (s *Service) Land(ctx context.Context, sess *account.Session, c Choice) ([]Result, error) {
	if !s.accounts.Fresh(sess) { // keys can let someone in
		return nil, fail.ErrReauth
	}
	a, err := s.Waiting(ctx, sess.User.ID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, fail.Invalid("There is no pod any more. Upload it again.")
	}
	defer a.Close()
	var out []Result
	note := func(what, url string, err error) error {
		var inv fail.Invalid
		r := Result{What: what, URL: url}
		if errors.As(err, &inv) {
			r.Problem = inv.Error()
		} else if err != nil {
			return err
		}
		out = append(out, r)
		return nil
	}
	me, old := sess.User, a.User
	if c.Profile || c.Links {
		d := profile.Details{Pronouns: me.Pronouns, Bio: me.Bio, Location: me.Location, ShowPrivate: me.ShowPrivate == 1}
		for _, l := range profile.Links(me) {
			d.Links = append(d.Links, l.URL)
		}
		what := "Links"
		if c.Profile {
			d.Pronouns, d.Bio, d.Location, what = old.Pronouns, old.Bio, old.Location, "Bio, pronouns and location"
		}
		if c.Links {
			d.Links = old.Links
			if c.Profile {
				what = "Bio, pronouns, location and links"
			}
		}
		if err := note(what, "", s.profiles.Update(ctx, me.ID, d)); err != nil {
			return out, err
		}
	}
	if c.Picture && len(old.Picture) > 0 {
		err := fail.Invalid("The picture is too large.")
		if len(old.Picture) <= profile.MaxPicture {
			if err := note("Picture", "", s.profiles.SetAvatar(ctx, me.ID, old.Picture)); err != nil {
				return out, err
			}
		} else if err := note("Picture", "", err); err != nil {
			return out, err
		}
	}
	if c.Keys {
		for _, k := range old.Keys[:min(len(old.Keys), 100)] {
			if err := note("SSH key “"+short(k.Name)+"”", "", s.accounts.AddSSHKey(ctx, sess, k.Name, k.Line)); err != nil {
				return out, err
			}
		}
	}
	if c.Showcase {
		for _, k := range old.Showcase[:min(len(old.Showcase), 20)] {
			if k.Kind == profile.KindCVE || k.Kind == profile.KindLink {
				if err := note("“"+short(k.Title)+"” in your showcase", "", s.profiles.AddCard(ctx, me.ID, profile.NewCard{Kind: k.Kind, Title: k.Title, About: k.About, URL: k.URL})); err != nil {
					return out, err
				}
			}
		}
	}
	for _, x := range c.Repos {
		if x.Index < 0 || x.Index >= len(a.Repos) {
			return out, fail.ErrNotFound
		}
		r := a.Repos[x.Index]
		err := s.repos.Land(ctx, me.ID, x.Owner, x.Name, x.Private, place{a.ID, x.Index, c.Showcase}.String(), r.Size)
		if err == nil {
			err = s.describe(ctx, me, x, r)
		}
		if err := note(x.Owner.Username+"/"+x.Name, "/"+x.Owner.Username+"/"+x.Name, err); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (s *Service) describe(ctx context.Context, me dbq.User, x RepoChoice, r pod.Repo) error {
	found, err := s.repos.Find(ctx, repo.Actor{UserID: me.ID, Username: me.Username}, x.Owner.Username, x.Name, repo.Own)
	if err != nil {
		return err
	}
	var inv fail.Invalid
	if err := s.repos.SetDescription(ctx, found, r.Description); err != nil && !errors.As(err, &inv) {
		return err
	}
	return nil
}

func short(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

// place tells the worker what to fill a repo from.
type place struct {
	pod      string
	index    int
	showcase bool
}

func (p place) String() string {
	s := p.pod + "/" + strconv.Itoa(p.index)
	if p.showcase {
		s += "/showcase"
	}
	return s
}

func parsePlace(s string) (place, error) {
	f := strings.Split(s, "/")
	if len(f) < 2 || !id.Valid(f[0]) {
		return place{}, fmt.Errorf("no place in a pod: %q", s)
	}
	n, err := strconv.Atoi(f[1])
	return place{f[0], n, len(f) == 3}, err
}

var plainRef = regexp.MustCompile(`^refs/(heads|tags)/[^\x00-\x20\x7f:^~?*\[\\]+$`)

// fill gives a new repo its code and push requests. It runs again after a
// crash, so every step copes with being done already.
func (s *Service) fill(ctx context.Context, f dbq.Fill, max int64) (string, error) {
	const errGone = fail.Invalid("The pod is no longer on this Cast. Delete this repo, upload the pod again and choose the repo there.")
	at, err := parsePlace(f.Source)
	if err != nil {
		return "", err
	}
	row, err := s.db.Read().PodByID(ctx, at.pod)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errGone
	} else if err != nil {
		return "", err
	}
	a, err := s.open(row)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errGone
	} else if err != nil {
		return "", err
	}
	defer a.Close()
	if at.index >= len(a.Repos) {
		return "", errGone
	}
	r := a.Repos[at.index]
	ids := map[string]string{}
	if r.File != "" {
		if ids, err = s.fillCode(ctx, f, a, r, max); err != nil {
			return "", err
		}
	}
	if at.showcase {
		return "", s.show(ctx, f, a.User, r, ids)
	}
	return "", nil
}

func (s *Service) fillCode(ctx context.Context, f dbq.Fill, a *Arrived, r pod.Repo, max int64) (map[string]string, error) {
	in, err := a.Bundle(r)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	refs, err := s.store.Unbundle(ctx, f.RepoID, in, max)
	if errors.Is(err, repo.ErrTooLarge) {
		return nil, fail.Invalid("There is not enough storage left for this repo.")
	} else if err != nil {
		return nil, err
	}
	// The branches come last: once a repo has some, its page shows the code
	// instead of what went wrong.
	ids, err := s.pulls.Land(ctx, f.RepoID, pull.Origin{Host: a.Host(), Confirmed: a.Confirmed == 1, Self: a.User.ID, User: f.ActorID, People: r.People, Hidden: r.Hidden}, refs)
	if err != nil {
		return nil, err
	}
	have, err := s.store.Refs(ctx, f.RepoID, "refs/")
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(have, func(x repo.Ref) bool { return plainRef.MatchString(x.Name) }) {
		var updates []repo.RefUpdate
		seen := map[string]bool{}
		for _, x := range refs {
			if plainRef.MatchString(x.Name) && !seen[x.Name] {
				seen[x.Name] = true
				updates = append(updates, repo.RefUpdate{Ref: x.Name, Old: repo.ZeroOID, New: x.OID})
			}
		}
		if len(updates) > 0 {
			if err := s.store.UpdateRefs(ctx, f.RepoID, updates); err != nil {
				s.log.Info("branches from a pod refused", "repo", f.RepoID, "err", err)
				return nil, fail.Invalid("The branches and tags of this repo are damaged in the pod.")
			}
		}
	}
	return ids, nil
}

// show puts a repo and its push requests in the showcase, if they were in the
// old one.
func (s *Service) show(ctx context.Context, f dbq.Fill, u pod.User, r pod.Repo, ids map[string]string) error {
	for _, c := range u.Showcase[:min(len(u.Showcase), 20)] {
		if c.Repo != r.ID {
			continue
		}
		n := profile.NewCard{Kind: c.Kind, Repo: f.RepoID}
		switch {
		case c.Kind == profile.KindPull && ids[c.Pull] != "":
			n.Pull = ids[c.Pull]
		case c.Kind != profile.KindRepo:
			continue
		}
		// A full showcase, or a repo that went to an organization, is no reason
		// to fail.
		var inv fail.Invalid
		if err := s.profiles.AddCard(ctx, f.ActorID, n); err != nil && !errors.As(err, &inv) && !errors.Is(err, fail.ErrNotFound) {
			return err
		}
	}
	return nil
}

// Old tells whose repo r was, as an address without the protocol.
func Old(p *pod.Pod, r pod.Repo) string { return p.Host() + "/" + r.Owner + "/" + r.Name }

// Marks lists the bookmarks of a pod that are safe to link to.
func Marks(p *pod.Pod) []string {
	return slices.DeleteFunc(slices.Clone(p.User.Bookmarks[:min(len(p.User.Bookmarks), repo.MaxBookmarks)]), func(m string) bool {
		u, err := url.Parse(m)
		return err != nil || u.Scheme != "https" && u.Scheme != "http" || pod.HostOf(u.Scheme+"://"+u.Host) == "" || u.User != nil
	})
}
