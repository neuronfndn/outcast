// Package advisory handles private reports of security problems, from the first
// message to the published advisory.
package advisory

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	Open      = "open"
	Closed    = "closed"
	Published = "published"
	Withdrawn = "withdrawn"
	Comment   = "comment"

	maxTitle = 256
	maxText  = 64 << 10
	maxNotes = 500
	// How many open reports one person can have in a repo that is not theirs.
	maxOpen = 5

	// The format for vulnerabilities reserves "x_" for databases like ours.
	prefix = "x_outcast-"
)

var (
	Severities = []string{"low", "moderate", "high", "critical"}

	validID     = regexp.MustCompile(`^` + prefix + `[a-z2-7]{12}$`)
	validCVE    = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,19}$`)
	validCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type Service struct {
	db    *db.DB
	repos *repo.Manager
	pulls *pull.Service
}

func New(d *db.DB, repos *repo.Manager, pulls *pull.Service) *Service {
	return &Service{db: d, repos: repos, pulls: pulls}
}

// Text is what people fill in.
type Text struct {
	Title, Details, Severity, CVSS, CVE, IntroducedCommit, FixedCommit string

	Products []Product
}

func line(s string, max int, what string) (string, error) {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "\uFFFD"), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if utf8.RuneCountInString(s) > max {
		return "", fail.Invalidf("%s can have up to %d characters.", what, max)
	}
	return s, nil
}

func text(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n"))
	if s == "" {
		return "", fail.Invalid("Write something first.")
	}
	if len(s) > maxText {
		return "", fail.Invalidf("Text can be up to %d KB.", maxText>>10)
	}
	return s, nil
}

func (t *Text) clean() (err error) {
	if t.Title, err = line(t.Title, maxTitle, "Titles"); err != nil {
		return err
	}
	if t.Title == "" {
		return fail.Invalid("Give it a title.")
	}
	if t.Details, err = text(t.Details); err != nil {
		return err
	}
	if t.Products, err = cleanProducts(t.Products); err != nil {
		return err
	}
	if t.CVSS != "" { // then the severity follows from it
		rating, err := Rate(t.CVSS)
		if err != nil {
			return err
		}
		t.CVSS, t.Severity = rating.Vector, rating.Severity
	}
	known := t.Severity == ""
	for _, s := range Severities {
		known = known || s == t.Severity
	}
	if !known {
		return fail.Invalid("Choose a severity from the list.")
	}
	t.CVE = strings.ToUpper(strings.TrimSpace(t.CVE))
	if t.CVE != "" && !validCVE.MatchString(t.CVE) {
		return fail.Invalid("A CVE number looks like CVE-2026-12345.")
	}
	for _, c := range []*string{&t.IntroducedCommit, &t.FixedCommit} {
		*c = strings.ToLower(strings.TrimSpace(*c))
		if *c != "" && !validCommit.MatchString(*c) {
			return fail.Invalid("Enter commits in full, with all 40 characters.")
		}
	}
	return nil
}

func public(a *dbq.Advisory) bool { return a.State == Published || a.State == Withdrawn }

// inside reports whether someone takes part in the private side.
func inside(a repo.Actor, r *repo.Repo, x *dbq.Advisory) bool {
	return !a.Anonymous() && (r.Access >= repo.Write || x.ReporterID == a.UserID)
}

// find treats an advisory that a may not see as missing.
func find(ctx context.Context, q *dbq.Queries, a repo.Actor, r *repo.Repo, aid string) (*dbq.Advisory, error) {
	if !validID.MatchString(aid) {
		return nil, fail.ErrNotFound
	}
	x, err := q.AdvisoryByID(ctx, dbq.AdvisoryByIDParams{ID: aid, RepoID: r.ID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && !public(&x) && !inside(a, r, &x) {
		return nil, fail.ErrNotFound
	}
	return &x, err
}

type List struct {
	Private, Published []dbq.Advisory
}

func (s *Service) List(ctx context.Context, a repo.Actor, r *repo.Repo) (*List, error) {
	l := &List{}
	var err error
	if l.Published, err = s.db.Read().PublishedAdvisories(ctx, r.ID); err != nil || a.Anonymous() {
		return l, err
	}
	var all int64
	if r.Access >= repo.Write {
		all = 1
	}
	l.Private, err = s.db.Read().PrivateAdvisories(ctx, dbq.PrivateAdvisoriesParams{RepoID: r.ID, Everything: all, UserID: a.UserID})
	return l, err
}

// Waiting counts open reports and alerts, for people who can deal with them.
func (s *Service) Waiting(ctx context.Context, r *repo.Repo) (int64, error) {
	if r.Access < repo.Write {
		return 0, nil
	}
	q := s.db.Read()
	n, err := q.CountOpenAdvisories(ctx, r.ID)
	if err != nil {
		return 0, err
	}
	alerts, err := q.CountAlerts(ctx, r.ID)
	return n + alerts, err
}

type View struct {
	dbq.Advisory
	Inside bool // sees the notes, and who reported it
	Notes  []dbq.AdvisoryNote
	People map[string]pull.Person
	Fix    string    // full name of the private fork, for those who can see it
	Work   *pull.Fix // what is in it
}

func (v *View) Person(uid string) pull.Person {
	if p, ok := v.People[uid]; ok {
		return p
	}
	return pull.Person{Name: "deleted user"}
}

func (s *Service) Get(ctx context.Context, a repo.Actor, r *repo.Repo, aid string) (*View, error) {
	q := s.db.Read()
	x, err := find(ctx, q, a, r, aid)
	if err != nil {
		return nil, err
	}
	v := &View{Advisory: *x, Inside: inside(a, r, x), People: map[string]pull.Person{}}
	var ids []string
	if v.Inside || v.Credit == 1 {
		ids = append(ids, v.ReporterID)
	} else {
		v.ReporterID = ""
	}
	if v.Inside {
		if v.Notes, err = q.AdvisoryNotes(ctx, aid); err != nil {
			return nil, err
		}
		for _, n := range v.Notes {
			ids = append(ids, n.ActorID)
		}
		names, err := s.repos.Names(ctx, a, v.FixRepo)
		if err != nil {
			return nil, err
		}
		if v.Fix = names[v.FixRepo]; v.Fix != "" {
			if v.Work, err = s.pulls.Fix(ctx, r.ID, v.FixRepo); err != nil {
				return nil, err
			}
		}
	}
	if len(ids) > 0 {
		if v.People, err = pull.People(ctx, q, ids); err != nil {
			return nil, err
		}
		if err := pull.Warn(ctx, q, a.UserID, v.People); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// notify tells the others who take part. It does not say what it is about,
// because notices are not as private as the report.
func notify(ctx context.Context, q *dbq.Queries, r *repo.Repo, x *dbq.Advisory, actorID, body string) error {
	writers, err := q.WritersOf(ctx, r.ID)
	if err != nil {
		return err
	}
	to := map[string]bool{x.ReporterID: true}
	for _, w := range writers {
		to[w.ID] = true
	}
	delete(to, actorID)
	for uid := range to {
		if err := q.CreateNoticeOnce(ctx, dbq.CreateNoticeOnceParams{ID: id.New(), UserID: uid, Body: body, CreatedAt: time.Now().Unix()}); err != nil {
			return err
		}
	}
	return nil
}

// Report files a private report and returns its ID.
func (s *Service) Report(ctx context.Context, a repo.Actor, r *repo.Repo, t Text, credit bool) (string, error) {
	if a.Anonymous() || a.ReadOnly {
		return "", fail.ErrForbidden
	}
	if err := t.clean(); err != nil {
		return "", err
	}
	x := dbq.Advisory{ID: prefix + id.New()[:12], ReporterID: a.UserID}
	var named int64
	if credit {
		named = 1
	}
	now := time.Now().Unix()
	return x.ID, s.db.Tx(ctx, func(q *dbq.Queries) error {
		if r.Access < repo.Write {
			n, err := q.CountOpenAdvisoriesBy(ctx, dbq.CountOpenAdvisoriesByParams{RepoID: r.ID, ReporterID: a.UserID})
			if err != nil {
				return err
			}
			if n >= maxOpen {
				return fail.Invalidf("You have %d open reports here. Wait until someone has looked at them.", n)
			}
		}
		err := q.CreateAdvisory(ctx, dbq.CreateAdvisoryParams{ID: x.ID, RepoID: r.ID, ReporterID: a.UserID, Title: t.Title, Details: t.Details, Severity: t.Severity, Cvss: t.CVSS, Cve: t.CVE,
			Products: encode(t.Products), IntroducedCommit: t.IntroducedCommit, FixedCommit: t.FixedCommit, Credit: named, CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return err
		}
		return notify(ctx, q, r, &x, a.UserID, "There is a new private security report for "+r.Path()+". It is in the Security tab.")
	})
}

// change runs fn on an advisory that a can see.
func (s *Service) change(ctx context.Context, a repo.Actor, r *repo.Repo, aid string, fn func(q *dbq.Queries, x *dbq.Advisory) error) error {
	if a.Anonymous() || a.ReadOnly {
		return fail.ErrForbidden
	}
	defer s.repos.Wake()
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		x, err := find(ctx, q, a, r, aid)
		if err != nil {
			return err
		}
		return fn(q, x)
	})
}

func (s *Service) Edit(ctx context.Context, a repo.Actor, r *repo.Repo, aid string, t Text) error {
	if err := t.clean(); err != nil {
		return err
	}
	return s.change(ctx, a, r, aid, func(q *dbq.Queries, x *dbq.Advisory) error {
		if r.Access < repo.Write {
			return fail.ErrForbidden
		}
		if public(x) && t.Severity == "" {
			return fail.Invalid("A published advisory needs a severity.")
		}
		if x.State == Published {
			if err := events.Emit(ctx, q, EventChanged, r.ID, a.UserID, changedEvent{aid}); err != nil {
				return err
			}
		}
		return q.EditAdvisory(ctx, dbq.EditAdvisoryParams{ID: aid, Title: t.Title, Details: t.Details, Severity: t.Severity, Cvss: t.CVSS, Cve: t.CVE, Products: encode(t.Products),
			IntroducedCommit: t.IntroducedCommit, FixedCommit: t.FixedCommit, UpdatedAt: time.Now().Unix()})
	})
}

func (s *Service) Comment(ctx context.Context, a repo.Actor, r *repo.Repo, aid, body string) error {
	body, err := text(body)
	if err != nil {
		return err
	}
	return s.change(ctx, a, r, aid, func(q *dbq.Queries, x *dbq.Advisory) error {
		if !inside(a, r, x) {
			return fail.ErrForbidden
		}
		n, err := q.CountAdvisoryNotes(ctx, aid)
		if err != nil {
			return err
		}
		if n >= maxNotes {
			return fail.Invalidf("This has %d comments, which is the limit.", maxNotes)
		}
		if err := note(ctx, q, x, a, Comment, body); err != nil {
			return err
		}
		return notify(ctx, q, r, x, a.UserID, "There is a new comment on a private security report for "+r.Path()+". It is in the Security tab.")
	})
}

func note(ctx context.Context, q *dbq.Queries, x *dbq.Advisory, a repo.Actor, kind, body string) error {
	return q.AddAdvisoryNote(ctx, dbq.AddAdvisoryNoteParams{ID: id.New(), AdvisoryID: x.ID, ActorID: a.UserID, Kind: kind, Body: body, CreatedAt: time.Now().Unix()})
}

// DeleteComment is for whoever wrote it, and for owners.
func (s *Service) DeleteComment(ctx context.Context, a repo.Actor, r *repo.Repo, aid, nid string) error {
	return s.change(ctx, a, r, aid, func(q *dbq.Queries, x *dbq.Advisory) error {
		if !inside(a, r, x) {
			return fail.ErrForbidden
		}
		n, err := q.AdvisoryNote(ctx, dbq.AdvisoryNoteParams{ID: nid, AdvisoryID: aid})
		if errors.Is(err, sql.ErrNoRows) {
			return fail.ErrNotFound
		} else if err != nil {
			return err
		}
		if n.ActorID != a.UserID && r.Access < repo.Own {
			return fail.ErrForbidden
		}
		_, err = q.DeleteAdvisoryNote(ctx, dbq.DeleteAdvisoryNoteParams{ID: nid, AdvisoryID: aid})
		return err
	})
}

// SetState publishes, closes, reopens or withdraws. What was public once can
// be withdrawn, but it stays readable: others may refer to it.
func (s *Service) SetState(ctx context.Context, a repo.Actor, r *repo.Repo, aid, state string) error {
	return s.change(ctx, a, r, aid, func(q *dbq.Queries, x *dbq.Advisory) error {
		if r.Access < repo.Own {
			return fail.ErrForbidden
		}
		now := time.Now().Unix()
		p := dbq.SetAdvisoryStateParams{ID: aid, State: state, PublishedAt: x.PublishedAt, UpdatedAt: now}
		switch {
		case state == Published && x.State == Open:
			if x.Severity == "" {
				return fail.Invalid("Choose a severity before you publish this.")
			}
			p.PublishedAt = &now
		case state == Withdrawn && x.State == Published:
			p.WithdrawnAt = &now
		case state == Published && x.State == Withdrawn, state == Closed && x.State == Open, state == Open && x.State == Closed:
		default:
			return fail.Invalid("Someone else changed this in the meantime. Look at it again.")
		}
		if err := q.SetAdvisoryState(ctx, p); err != nil {
			return err
		}
		if state == Published || state == Withdrawn {
			if err := events.Emit(ctx, q, EventChanged, r.ID, a.UserID, changedEvent{aid}); err != nil {
				return err
			}
		}
		if err := note(ctx, q, x, a, state, ""); err != nil {
			return err
		}
		return notify(ctx, q, r, x, a.UserID, "A security report for "+r.Path()+" is now "+state+". It is in the Security tab.")
	})
}

// Fixed is the kind of note for a merged fix.
const Fixed = "fixed"

// StartFix makes a private fork that the reporter and everyone who can write
// to the repo can push to. It belongs to whoever starts it, because in an
// organization everyone who can read its repos would see it.
func (s *Service) StartFix(ctx context.Context, a repo.Actor, r *repo.Repo, owner dbq.User, aid string) (string, error) {
	if a.Anonymous() || a.ReadOnly || owner.ID != a.UserID {
		return "", fail.ErrForbidden
	}
	x, err := find(ctx, s.db.Read(), a, r, aid)
	if err != nil {
		return "", err
	}
	if r.Access < repo.Write {
		return "", fail.ErrForbidden
	}
	if x.State != Open {
		return "", fail.Invalid("Only open reports need a fix.")
	}
	names, err := s.repos.Names(ctx, a, x.FixRepo)
	if err != nil {
		return "", err
	}
	if have := names[x.FixRepo]; have != "" {
		return have, nil
	}
	name := r.Name[:min(len(r.Name), 80)] + "-fix-" + strings.TrimPrefix(aid, prefix)[:6]
	if err := s.repos.Fork(ctx, a, r, owner, name, true); err != nil {
		return "", err
	}
	fork, err := s.repos.Find(ctx, a, owner.Username, name, repo.Own)
	if err != nil {
		return "", err
	}
	writers, err := s.db.Read().WritersOf(ctx, r.ID)
	if err != nil {
		return "", err
	}
	reporter, err := s.db.Read().UserNames(ctx, []string{x.ReporterID})
	if err != nil {
		return "", err
	}
	for _, u := range reporter {
		writers = append(writers, dbq.WritersOfRow{ID: u.ID, Username: u.Username})
	}
	for _, w := range writers {
		if w.ID == owner.ID {
			continue
		}
		var inv fail.Invalid // for example, an account that was disabled just now
		if err := s.repos.SetCollaborator(ctx, fork, w.Username, true); err != nil && !errors.As(err, &inv) {
			return "", err
		}
	}
	return fork.Path(), s.change(ctx, a, r, aid, func(q *dbq.Queries, x *dbq.Advisory) error {
		return q.SetAdvisoryFix(ctx, dbq.SetAdvisoryFixParams{FixRepo: fork.ID, ID: aid})
	})
}

// MergeFix brings the private fix into the repo and notes the commit.
func (s *Service) MergeFix(ctx context.Context, a repo.Actor, r *repo.Repo, aid, head string) error {
	x, err := find(ctx, s.db.Read(), a, r, aid)
	if err != nil {
		return err
	}
	if r.Access < repo.Write {
		return fail.ErrForbidden
	}
	if x.FixRepo == "" || x.State != Open && x.State != Published {
		return fail.ErrNotFound
	}
	commit, err := s.pulls.MergeFix(ctx, a, r, x.FixRepo, head)
	if err != nil {
		return err
	}
	// It is in the repo now, so finish even if the client is gone.
	ctx = context.WithoutCancel(ctx)
	return s.change(ctx, a, r, aid, func(q *dbq.Queries, x *dbq.Advisory) error {
		if err := q.SetFixedCommit(ctx, dbq.SetFixedCommitParams{FixedCommit: commit, UpdatedAt: time.Now().Unix(), ID: aid}); err != nil {
			return err
		}
		if err := note(ctx, q, x, a, Fixed, ""); err != nil {
			return err
		}
		return notify(ctx, q, r, x, a.UserID, "The fix for a security report for "+r.Path()+" is merged. It is in the Security tab.")
	})
}
