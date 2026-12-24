package pull

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"time"

	"database/sql"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/repo"
)

// Programs such as CI try out a commit and report what they found. A branch
// can require some of these checks to pass.

const (
	CheckRunning = "running"
	CheckPassed  = "passed"
	CheckFailed  = "failed"
	CheckMissing = "missing" // required, but nobody has reported it

	// EventCheck says that the state of a check is different.
	EventCheck = "check.changed"

	maxChecks    = 50 // of a commit
	maxSummary   = 300
	maxCheckURL  = 1000
	keepChecks   = 180 * 24 * time.Hour
	checkedBytes = 1 << 20 // of one commit
)

// CheckChanged is the payload of EventCheck.
type CheckChanged struct {
	Commit string `json:"commit"`
	Name   string `json:"name"`
}

type Check struct {
	dbq.Check
	By       string // name of who reported it
	Required bool
}

// Report is what a program says about a commit.
type Report struct{ Name, State, Summary, URL string }

var oidRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (in *Report) clean() (err error) {
	if in.Name, err = plain.Line(in.Name, "The name of a check", repo.MaxCheckName); err != nil {
		return err
	}
	if in.Name == "" {
		return fail.Invalid("Give the check a name.")
	}
	if in.State != CheckRunning && in.State != CheckPassed && in.State != CheckFailed {
		return fail.Invalid("The state of a check is running, passed or failed.")
	}
	if in.Summary, err = plain.Line(in.Summary, "The summary", maxSummary); err != nil {
		return err
	}
	if in.URL == "" {
		return nil
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || len(in.URL) > maxCheckURL {
		return fail.Invalid("The address of a check must start with https:// or http://.")
	}
	in.URL = u.String()
	return nil
}

// SetCheck records a check of a commit. It takes write access, also when the
// token can only report checks.
func (s *Service) SetCheck(ctx context.Context, a repo.Actor, r *repo.Repo, commit string, in Report) (*Check, error) {
	if a.Anonymous() || a.ReadOnly && !a.Checks {
		return nil, fail.ErrForbidden
	}
	// The access of r is that of the token, which may be less.
	if level, err := s.repos.Level(ctx, a.UserID, r.ID); err != nil {
		return nil, err
	} else if level < repo.Write {
		return nil, fail.ErrForbidden
	}
	if err := in.clean(); err != nil {
		return nil, err
	}
	if !oidRE.MatchString(commit) {
		return nil, fail.Invalid("Give the whole ID of the commit, 40 characters.")
	}
	objs, err := s.store.ReadObjects(ctx, r.ID, []string{commit}, checkedBytes)
	if errors.Is(err, repo.ErrMissing) || err == nil && objs[0].Type != "commit" {
		return nil, fail.ErrNotFound
	} else if err != nil && !errors.Is(err, repo.ErrTooLarge) {
		return nil, err
	}
	now := time.Now().Unix()
	out := &Check{By: a.Username}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		key := dbq.CheckParams{RepoID: r.ID, CommitOid: commit, Name: in.Name}
		was, err := q.Check(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			if n, err := q.CountChecks(ctx, dbq.CountChecksParams{RepoID: r.ID, CommitOid: commit}); err != nil {
				return err
			} else if n >= maxChecks {
				return fail.Invalidf("A commit can have up to %d checks.", maxChecks)
			}
		} else if err != nil {
			return err
		}
		if err := q.SetCheck(ctx, dbq.SetCheckParams{
			RepoID: r.ID, CommitOid: commit, Name: in.Name, State: in.State, Summary: in.Summary, Url: in.URL, ActorID: a.UserID, Now: now,
		}); err != nil {
			return err
		}
		if out.Check, err = q.Check(ctx, key); err != nil || was.State == in.State {
			return err
		}
		return events.Emit(ctx, q, EventCheck, r.ID, a.UserID, CheckChanged{commit, in.Name})
	})
	if err != nil {
		return nil, err
	}
	s.wake()
	return out, nil
}

// ChecksOf lists what is known about a commit. The caller makes sure that the
// reader may see it.
func (s *Service) ChecksOf(ctx context.Context, repoID, commit string) ([]Check, error) {
	rows, err := s.db.Read().ChecksOf(ctx, dbq.ChecksOfParams{RepoID: repoID, Commits: []string{commit}})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ids := map[string]bool{}
	for _, c := range rows {
		ids[c.ActorID] = true
	}
	names, err := s.people(ctx, ids)
	out := make([]Check, len(rows))
	for i, c := range rows {
		out[i] = Check{Check: c, By: names[c.ActorID].Name}
	}
	return out, err
}

// checksOn returns the checks of the newest revision, with those that its
// target branch requires, and says which of these have not passed.
func (s *Service) checksOn(ctx context.Context, repoID string, rules []dbq.ReviewRule, p *Pull) (list []Check, missing []string, err error) {
	if len(p.Revisions) == 0 {
		return nil, nil, nil
	}
	head := p.Last().Head
	if list, err = s.ChecksOf(ctx, repoID, head); err != nil {
		return nil, nil, err
	}
	for _, name := range repo.Checks(rules, p.Target) {
		i := slices.IndexFunc(list, func(c Check) bool { return c.Name == name })
		if i < 0 {
			i = len(list)
			list = append(list, Check{Check: dbq.Check{RepoID: repoID, CommitOid: head, Name: name, State: CheckMissing}})
		}
		list[i].Required = true
		if list[i].State != CheckPassed {
			missing = append(missing, fmt.Sprintf("#%d needs the check “%s” to pass.", p.Number, name))
		}
	}
	return list, missing, nil
}

// CheckState sums up a list: failed, then running, then passed.
func CheckState(list []Check) string {
	state := ""
	for _, c := range list {
		switch {
		case c.State == CheckFailed:
			return CheckFailed
		case c.State != CheckPassed:
			state = CheckRunning
		case state == "":
			state = CheckPassed
		}
	}
	return state
}

// CheckStates sums up the checks of commits. Those without any are left out.
func (s *Service) CheckStates(ctx context.Context, repoID string, commits ...string) (map[string]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	rows, err := s.db.Read().ChecksOf(ctx, dbq.ChecksOfParams{RepoID: repoID, Commits: commits})
	by := map[string][]Check{}
	for _, c := range rows {
		by[c.CommitOid] = append(by[c.CommitOid], Check{Check: c})
	}
	out := map[string]string{}
	for oid, list := range by {
		out[oid] = CheckState(list)
	}
	return out, err
}

// CheckOf finds a check for an event. It is nil when it is gone.
func (s *Service) CheckOf(ctx context.Context, repoID string, payload json.RawMessage) (*Check, error) {
	var e CheckChanged
	if err := json.Unmarshal(payload, &e); err != nil {
		return nil, err
	}
	list, err := s.ChecksOf(ctx, repoID, e.Commit)
	i := slices.IndexFunc(list, func(c Check) bool { return c.Name == e.Name })
	if err != nil || i < 0 {
		return nil, err
	}
	return &list[i], nil
}

// PruneChecks forgets old ones. What still matters can run again.
func (s *Service) PruneChecks(ctx context.Context) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error { return q.PruneChecks(ctx, time.Now().Add(-keepChecks).Unix()) })
}

// Brief is a pull request to tell a program about, without what takes Git.
type Brief struct {
	*Pull
	Fork   string            // full name of where it comes from, if everyone may know
	People map[string]string // names by ID; those of deleted accounts are missing
}

func (s *Service) Brief(ctx context.Context, repoID string, number int64) (*Brief, error) {
	p, _, err := s.byNumber(ctx, repoID, number)
	if err != nil {
		return nil, err
	}
	if err := s.hide(ctx, repoID, p); err != nil {
		return nil, err
	}
	b := &Brief{Pull: p, People: map[string]string{}}
	forks, err := s.repos.Names(ctx, repo.Actor{}, p.From)
	if err != nil {
		return nil, err
	}
	b.Fork = forkName(forks, p.From)
	ids := map[string]bool{p.Author: true}
	for _, u := range slices.Concat(p.Assignees, p.Requested) {
		ids[u] = true
	}
	for _, it := range p.Items {
		ids[it.Actor] = true
	}
	names, err := s.people(ctx, ids)
	for id, x := range names {
		b.People[id] = x.Full()
	}
	return b, err
}
