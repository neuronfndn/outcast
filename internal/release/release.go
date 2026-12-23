// Package release turns tags into versions that people can download, with
// notes and files.
package release

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/repo"
)

// EventPublished says that people can see a release for the first time.
const EventPublished = "release.published"

// Published is the payload of EventPublished.
type Published struct {
	ID string `json:"id"`
}

const (
	maxReleases = 1000 // in a repo
	maxFiles    = 50   // in a release
	maxTitle    = 200
	maxNotes    = 100_000
	maxFileName = 200
	tagRefs     = "refs/tags/"
	headRefs    = "refs/heads/"
)

type Service struct {
	db    *db.DB
	store repo.Store
	repos *repo.Manager
	space func() (free, need uint64) // on the disk
	wake  func()
}

func New(d *db.DB, store repo.Store, repos *repo.Manager, space func() (free, need uint64), wake func()) *Service {
	return &Service{db: d, store: store, repos: repos, space: space, wake: wake}
}

type Release struct {
	dbq.Release
	Author, Avatar string
	Files          []dbq.ReleaseFile
	Commit         string // what the tag points at, or empty if it is gone
	Latest         bool
}

func (r Release) Draft() bool { return r.PublishedAt == nil }

// Overview is what the page with releases and tags shows.
type Overview struct {
	Releases []Release
	Tags     []repo.Tag
	Released map[string]bool // tags with a release that the reader can see
}

func (s *Service) Overview(ctx context.Context, r *repo.Repo) (*Overview, error) {
	drafts := int64(0)
	if r.Access >= repo.Write {
		drafts = 1
	}
	rows, err := s.db.Read().Releases(ctx, dbq.ReleasesParams{RepoID: r.ID, Drafts: drafts, Most: maxReleases})
	if err != nil {
		return nil, err
	}
	o := &Overview{Released: map[string]bool{}}
	if o.Tags, err = s.store.Tags(ctx, r.ID); err != nil {
		return nil, err
	}
	for _, x := range rows {
		o.Releases = append(o.Releases, Release{Release: x.Release, Author: x.Username, Avatar: x.Avatar})
		o.Released[x.Release.Tag] = true
	}
	return o, s.fill(ctx, r, o.Releases, o.Tags)
}

func (s *Service) fill(ctx context.Context, r *repo.Repo, list []Release, tags []repo.Tag) error {
	if len(list) == 0 {
		return nil
	}
	files, err := s.db.Read().ReleaseFiles(ctx, r.ID)
	if err != nil {
		return err
	}
	latest, err := s.db.Read().LatestRelease(ctx, r.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	commits := map[string]string{}
	for _, t := range tags {
		commits[t.Name] = t.Commit
	}
	for i := range list {
		x := &list[i]
		x.Commit, x.Latest = commits[x.Tag], x.ID == latest.ID
		for _, f := range files {
			if f.ReleaseID == x.ID {
				x.Files = append(x.Files, f)
			}
		}
	}
	return nil
}

func (s *Service) one(ctx context.Context, r *repo.Repo, x dbq.Release, author, avatar string, err error) (*Release, error) {
	if errors.Is(err, sql.ErrNoRows) || err == nil && x.PublishedAt == nil && r.Access < repo.Write {
		return nil, fail.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	tags, err := s.store.Tags(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	list := []Release{{Release: x, Author: author, Avatar: avatar}}
	return &list[0], s.fill(ctx, r, list, tags)
}

func (s *Service) ByTag(ctx context.Context, r *repo.Repo, tag string) (*Release, error) {
	x, err := s.db.Read().ReleaseByTag(ctx, dbq.ReleaseByTagParams{RepoID: r.ID, Tag: tag})
	return s.one(ctx, r, x.Release, x.Username, x.Avatar, err)
}

func (s *Service) ByID(ctx context.Context, r *repo.Repo, rid string) (*Release, error) {
	x, err := s.db.Read().ReleaseByID(ctx, dbq.ReleaseByIDParams{RepoID: r.ID, ID: rid})
	return s.one(ctx, r, x.Release, x.Username, x.Avatar, err)
}

// Input is what someone writes about a release.
type Input struct {
	Tag, Target, Title, Notes string
	Early, Publish            bool
}

// Git allows more, but nobody needs it. Tags that exist can have any name.
var tagRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*(/[A-Za-z0-9][A-Za-z0-9._+-]*)*$`)

func checkTag(t string) error {
	bad := len(t) > 100 || !tagRE.MatchString(t) || strings.Contains(t, "..") || strings.HasSuffix(t, ".")
	for part := range strings.SplitSeq(t, "/") {
		bad = bad || strings.HasSuffix(part, ".lock")
	}
	if bad {
		return fail.Invalid("Tags use letters, digits, “.”, “-”, “_”, “+” and “/”, up to 100 characters, such as v1.0.0.")
	}
	return nil
}

func (in *Input) check() (err error) {
	in.Tag, in.Notes = strings.TrimSpace(in.Tag), plain.Text(in.Notes)
	if in.Tag == "" {
		return fail.Invalid("Choose a tag.")
	}
	if in.Title, err = plain.Line(in.Title, "A title", maxTitle); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Notes) > maxNotes {
		return fail.Invalidf("Notes can have up to %d characters.", maxNotes)
	}
	return nil
}

// Save makes a release, or changes the one with this ID. Publishing also makes
// the tag if there is none.
func (s *Service) Save(ctx context.Context, a repo.Actor, r *repo.Repo, rid string, in Input) (*Release, error) {
	if r.Access < repo.Write || a.Anonymous() {
		return nil, fail.ErrForbidden
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	x := dbq.Release{ID: id.New(), RepoID: r.ID, AuthorID: a.UserID, CreatedAt: time.Now().Unix()}
	fresh := rid == ""
	if !fresh {
		old, err := s.ByID(ctx, r, rid)
		if err != nil {
			return nil, err
		}
		x = old.Release
		if x.PublishedAt != nil {
			in.Tag, in.Target, in.Publish = x.Tag, x.Target, false // links to it must keep working
		}
	}
	if x.PublishedAt == nil {
		if err := s.checkTarget(ctx, r, in); err != nil {
			return nil, err
		}
		// Look before the tag is there.
		if o, err := s.db.Read().ReleaseByTag(ctx, dbq.ReleaseByTagParams{RepoID: r.ID, Tag: in.Tag}); err == nil && o.Release.ID != x.ID {
			return nil, errTaken
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	x.Tag, x.Target, x.Title, x.Notes, x.Early = in.Tag, in.Target, in.Title, in.Notes, flag(in.Early)
	if in.Publish {
		if err := s.makeTag(ctx, a, r, in); err != nil {
			return nil, err
		}
		now := time.Now().Unix()
		x.PublishedAt = &now
	}
	err := s.db.Tx(ctx, func(q *dbq.Queries) error {
		if fresh {
			if n, err := q.CountReleases(ctx, r.ID); err != nil {
				return err
			} else if n >= maxReleases {
				return fail.Invalidf("A repo can have up to %d releases.", maxReleases)
			}
			if err := q.CreateRelease(ctx, dbq.CreateReleaseParams(x)); err != nil {
				return err
			}
		} else if n, err := q.UpdateRelease(ctx, dbq.UpdateReleaseParams{Tag: x.Tag, Target: x.Target, Title: x.Title, Notes: x.Notes, Early: x.Early, PublishedAt: x.PublishedAt, ID: x.ID, RepoID: r.ID}); err != nil {
			return err
		} else if n == 0 {
			return fail.ErrNotFound
		}
		if !in.Publish {
			return nil
		}
		return events.Emit(ctx, q, EventPublished, r.ID, a.UserID, Published{x.ID})
	})
	if db.IsUnique(err) {
		return nil, errTaken
	} else if err != nil {
		return nil, err
	}
	s.wake()
	return s.ByID(ctx, r, x.ID)
}

const errTaken = fail.Invalid("There is already a release of this tag.")

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// find returns what a ref points at, or an empty string.
func (s *Service) find(ctx context.Context, r *repo.Repo, ref string) (string, error) {
	refs, err := s.store.Refs(ctx, r.ID, ref)
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(refs, func(x repo.Ref) bool { return x.Name == ref }); i >= 0 {
		return refs[i].OID, nil
	}
	return "", nil
}

func (s *Service) checkTarget(ctx context.Context, r *repo.Repo, in Input) error {
	if oid, err := s.find(ctx, r, tagRefs+in.Tag); err != nil || oid != "" {
		return err
	}
	if err := checkTag(in.Tag); err != nil {
		return err
	}
	if oid, err := s.find(ctx, r, headRefs+in.Target); err != nil {
		return err
	} else if oid == "" {
		return fail.Invalid("Choose a branch to make the tag from.")
	}
	return nil
}

func (s *Service) makeTag(ctx context.Context, a repo.Actor, r *repo.Repo, in Input) error {
	if oid, err := s.find(ctx, r, tagRefs+in.Tag); err != nil || oid != "" {
		return err
	}
	oid, err := s.find(ctx, r, headRefs+in.Target)
	if err != nil {
		return err
	}
	if oid == "" {
		return fail.Invalid("Choose a branch to make the tag from.")
	}
	err = s.repos.MoveRefs(ctx, a.UserID, r.ID, repo.Move{Branches: []repo.RefUpdate{{Ref: tagRefs + in.Tag, Old: repo.ZeroOID, New: oid}}})
	if errors.Is(err, repo.ErrStale) {
		return fail.Invalidf("The tag %s cannot be made, because another tag is in its way.", in.Tag)
	}
	return err
}

// Delete keeps the tag.
func (s *Service) Delete(ctx context.Context, r *repo.Repo, rid string) error {
	if r.Access < repo.Write {
		return fail.ErrForbidden
	}
	x, err := s.ByID(ctx, r, rid)
	if err != nil {
		return err
	}
	for _, f := range x.Files {
		if err := s.DeleteFile(ctx, r, rid, f.ID); err != nil && !errors.Is(err, fail.ErrNotFound) {
			return err
		}
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		_, err := q.DeleteRelease(ctx, dbq.DeleteReleaseParams{ID: rid, RepoID: r.ID})
		return err
	})
}

// AddFile attaches a file. Its name is only ever shown and offered to those
// who download it, and never used on the server.
func (s *Service) AddFile(ctx context.Context, r *repo.Repo, rid, name string, in io.Reader) error {
	if r.Access < repo.Write {
		return fail.ErrForbidden
	}
	name = name[strings.LastIndexAny(name, `/\`)+1:] // some browsers send a path
	name, err := plain.Line(name, "The name of a file", maxFileName)
	if err != nil {
		return err
	}
	if name == "" || strings.Trim(name, ".") == "" {
		return fail.Invalid("This file needs a name.")
	}
	x, err := s.ByID(ctx, r, rid)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(x.Files, func(f dbq.ReleaseFile) bool { return f.Name == name }) {
		return errFileTaken
	}
	if len(x.Files) >= maxFiles {
		return fail.Invalidf("A release can have up to %d files.", maxFiles)
	}
	left, err := s.repos.Room(ctx, r.ID)
	if err != nil {
		return err
	}
	free, need := s.space()
	left = min(left, int64(free/2)-int64(need))
	if left <= 0 {
		return errNoRoom
	}
	f := dbq.AddReleaseFileParams{ID: id.New(), ReleaseID: rid, Name: name, CreatedAt: time.Now().Unix()}
	f.Size, f.Sha256, err = s.store.SaveFile(ctx, r.ID, f.ID, in, left)
	if errors.Is(err, repo.ErrTooLarge) {
		return errNoRoom
	} else if err != nil {
		return err
	}
	// Others may have added something meanwhile.
	if left, err = s.repos.Room(ctx, r.ID); err == nil && f.Size > left {
		err = errNoRoom
	}
	if err == nil {
		err = s.db.Tx(ctx, func(q *dbq.Queries) error {
			if n, err := q.CountReleaseFiles(ctx, rid); err != nil {
				return err
			} else if n >= maxFiles {
				return fail.Invalidf("A release can have up to %d files.", maxFiles)
			}
			if err := q.AddReleaseFile(ctx, f); err != nil {
				return err
			}
			return q.ResizeRepo(ctx, dbq.ResizeRepoParams{Bytes: f.Size, ID: r.ID})
		})
	}
	if err != nil {
		err = errors.Join(err, s.store.DeleteFile(context.WithoutCancel(ctx), r.ID, f.ID))
	}
	if db.IsUnique(err) {
		return errFileTaken
	}
	return err
}

const (
	errFileTaken = fail.Invalid("This release already has a file with that name.")
	errNoRoom    = fail.Invalid("There is not enough storage left for this file.")
)

func (s *Service) DeleteFile(ctx context.Context, r *repo.Repo, rid, fid string) error {
	if r.Access < repo.Write {
		return fail.ErrForbidden
	}
	f, err := s.db.Read().ReleaseFile(ctx, dbq.ReleaseFileParams{RepoID: r.ID, ReleaseID: rid, ID: fid})
	if errors.Is(err, sql.ErrNoRows) {
		return fail.ErrNotFound
	} else if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(q *dbq.Queries) error {
		if n, err := q.DeleteReleaseFile(ctx, fid); err != nil || n == 0 {
			return err
		}
		return q.ResizeRepo(ctx, dbq.ResizeRepoParams{Bytes: -f.ReleaseFile.Size, ID: r.ID})
	})
	if err != nil {
		return err
	}
	return s.store.DeleteFile(ctx, r.ID, fid)
}

// OpenFile returns a file for someone who can see its release.
func (s *Service) OpenFile(ctx context.Context, r *repo.Repo, rid, fid string) (dbq.ReleaseFile, io.ReadSeekCloser, error) {
	f, err := s.db.Read().ReleaseFile(ctx, dbq.ReleaseFileParams{RepoID: r.ID, ReleaseID: rid, ID: fid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && f.PublishedAt == nil && r.Access < repo.Write {
		return dbq.ReleaseFile{}, nil, fail.ErrNotFound
	} else if err != nil {
		return dbq.ReleaseFile{}, nil, err
	}
	in, err := s.store.OpenFile(ctx, r.ID, fid)
	return f.ReleaseFile, in, err
}

// Source is the code at a tag or branch, for downloading.
type Source struct {
	Name           string // of the file
	repoID, commit string
	format, folder string
}

// Source finds what an address such as "tags/v1.0.zip" means.
func (s *Service) Source(ctx context.Context, r *repo.Repo, kind, file string) (*Source, error) {
	x := &Source{repoID: r.ID}
	name := ""
	for _, f := range []string{"zip", "tar.gz"} {
		if n, ok := strings.CutSuffix(file, "."+f); ok {
			name, x.format = n, f
		}
	}
	if name == "" {
		return nil, fail.ErrNotFound
	}
	switch kind {
	case "tags":
		tags, err := s.store.Tags(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tags {
			if t.Name == name {
				x.commit = t.Commit
			}
		}
	case "branches":
		oid, err := s.find(ctx, r, headRefs+name)
		if err != nil {
			return nil, err
		}
		x.commit = oid
	}
	if x.commit == "" {
		return nil, fail.ErrNotFound
	}
	x.folder = r.Name + "-" + safe(name)
	x.Name = x.folder + "." + x.format
	return x, nil
}

// safe keeps what every system allows in the name of a file.
func safe(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._+-", c) {
			return c
		}
		return '-'
	}, s)
}

func (s *Service) WriteSource(ctx context.Context, x *Source, w io.Writer) error {
	return s.store.Archive(ctx, x.repoID, x.commit, x.format, x.folder, w)
}
