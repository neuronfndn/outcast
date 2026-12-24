package repo

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/gitproc"
)

// Remote is a repo on another server that takes a push. Auth is the header that
// allows it, which must not get into logs or onto command lines.
type Remote struct{ Address, Auth string }

// Store keeps Git repositories. Callers see IDs, never paths, so a store on
// another machine can replace the local one.
type Store interface {
	// Create makes an empty repository. Creating one that exists is fine.
	Create(ctx context.Context, id string) error
	// Delete removes a repository. Deleting one that is gone is fine.
	Delete(ctx context.Context, id string) error

	// AdvertiseRefs writes the first response of the smart HTTP protocol.
	AdvertiseRefs(ctx context.Context, id string, svc Service, s Stream) error
	UploadPack(ctx context.Context, id string, s Stream) error
	ReceivePack(ctx context.Context, id string, p Push, s Stream) error

	// Refs lists refs that start with prefix.
	Refs(ctx context.Context, id, prefix string) ([]Ref, error)
	// UpdateRefs applies all updates or none. Each Old must still match, or
	// it fails with ErrStale.
	UpdateRefs(ctx context.Context, id string, updates []RefUpdate) error

	// WriteObjects stores objects. Nothing refers to them until UpdateRefs.
	WriteObjects(ctx context.Context, id string, objs []gitobj.Object) error
	// ReadObjects returns objects in the order asked for, up to max bytes.
	ReadObjects(ctx context.Context, id string, oids []string, max int) ([]gitobj.Object, error)
	RevList(ctx context.Context, id string, q RevQuery) ([]string, error)
	// MergeBase is empty when the commits share no history.
	MergeBase(ctx context.Context, id, a, b string) (string, error)
	// Published reports whether a branch or tag leads to a commit. Others may
	// exist too, such as ones that were replaced by a forced push.
	Published(ctx context.Context, id, commit string) (bool, error)
	// Diff compares two commits or trees, or fails with ErrTooLarge.
	Diff(ctx context.Context, id, from, to string, o DiffOptions) ([]byte, error)
	// Blame tells which commit last changed each line of a file, in order. path
	// must be one that Git listed for the commit.
	Blame(ctx context.Context, id, commit, path string, max int) ([]BlameHunk, error)
	// Tags lists all tags, newest first.
	Tags(ctx context.Context, id string) ([]Tag, error)
	// Archive writes all files of a commit as "zip" or "tar.gz", in a folder.
	Archive(ctx context.Context, id, commit, format, folder string, w io.Writer) error
	// SaveFile keeps a file with a repo, outside of Git. It fails with
	// ErrTooLarge if there is more than max.
	SaveFile(ctx context.Context, id, file string, r io.Reader, max int64) (size int64, sha256 string, err error)
	OpenFile(ctx context.Context, id, file string) (io.ReadSeekCloser, error)
	DeleteFile(ctx context.Context, id, file string) error
	// ReadFiles returns those of the files that a commit has, up to max bytes in
	// all.
	ReadFiles(ctx context.Context, id, commit string, paths []string, max int) (map[string][]byte, error)
	// Files lists the paths of all files in a commit, or fails with ErrTooLarge.
	Files(ctx context.Context, id, commit string, max int) ([]string, error)
	// Grep finds text in the files of a commit, whatever its case. more means
	// that it stopped early because there was too much.
	Grep(ctx context.Context, id, commit, text string, max int) (hits []GrepHit, more bool, err error)
	// MergeTree applies base..theirs to ours. The tree has conflict markers in
	// the files it lists as conflicts.
	MergeTree(ctx context.Context, id, base, ours, theirs string) (tree string, conflicts []string, err error)

	// Copy brings commits and tags from another repository, with whatever they
	// need that to lacks, and returns how large that was. Nothing refers to them
	// until UpdateRefs. It fails with ErrTooLarge above max bytes.
	Copy(ctx context.Context, from, to string, oids []string, max int64) (int64, error)
	// Import fills an empty repository with the branches and tags at a public
	// https address and returns the name of the default branch, if there is one.
	Import(ctx context.Context, id, url string, max int64) (branch string, err error)
	// Fetch brings the commits of one branch at an address, like Import, and
	// returns how much arrived. Nothing refers to them until UpdateRefs. It fails
	// with ErrTooLarge above max bytes.
	Fetch(ctx context.Context, id, url, branch string, max int64) (int64, error)
	// Send pushes a commit to a branch at an address. It fails unless the branch
	// is at was there, or missing if that is empty.
	Send(ctx context.Context, id string, to Remote, commit, branch, was string) error
	// Export writes a Git bundle with every ref, also those of the server. The
	// repo must have at least one.
	Export(ctx context.Context, id string, w io.Writer) error
	// Unbundle stores the objects of a Git bundle that needs nothing else, and
	// returns its refs. It reads r to its end, checks every object, and fails
	// with ErrTooLarge above max bytes. Nothing refers to the objects until
	// UpdateRefs.
	Unbundle(ctx context.Context, id string, r io.Reader, max int64) ([]Ref, error)
	// SetHead chooses the branch that clones start on.
	SetHead(ctx context.Context, id, branch string) error

	// Maintain repacks and writes indexes that make serving clones cheap.
	Maintain(ctx context.Context, id string, full bool) error
	Size(ctx context.Context, id string) (int64, error)
	// Sweep cleans up after crashes, in all repositories.
	Sweep(ctx context.Context) error
}

var (
	// ErrStale means a ref moved in the meantime.
	ErrStale    = errors.New("a ref has moved")
	ErrTooLarge = gitproc.ErrTooLarge
	// ErrMissing means the repo does not have an object.
	ErrMissing = errors.New("object not found")
)

// RevQuery lists commits reachable from To but not From, newest first.
type RevQuery struct {
	From, To    string // From may be empty
	FirstParent bool
	// ByDate skips sorting by topology, which would read the whole history
	// first when From is empty.
	ByDate    bool
	Skip, Max int
}

// EmptyTree is what the first commit of a repo is compared with.
const EmptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

type DiffOptions struct {
	Context int
	Max     int  // bytes
	Stat    bool // only file names, without contents
}

// BlameHunk is a run of lines that came from one commit.
type BlameHunk struct {
	OID             string
	Start, Lines    int
	Author, Subject string // as written in the commit, for display only
	When            time.Time
}

// GrepHit is a line that has what someone searched for.
type GrepHit struct {
	Path string
	Line int
	Text string // long lines are cut
}

type Service string

const (
	UploadPack  Service = "git-upload-pack"
	ReceivePack Service = "git-receive-pack"
)

func ParseService(s string) (Service, bool) {
	svc := Service(s)
	return svc, svc == UploadPack || svc == ReceivePack
}

// Stream is a Git client on the other end of a connection.
type Stream struct {
	In       io.Reader
	Out      io.Writer
	Protocol string // the client's GIT_PROTOCOL value
	// Stateless is set for HTTP, where one request is one round trip.
	Stateless bool
	// Light marks requests known to be cheap, such as listing refs.
	Light bool
}

// Push describes a push to the store, which calls back as it progresses.
type Push struct {
	ID       string
	MaxBytes int64 // largest pack to accept
	// Before runs when all objects have arrived but no ref has moved. An error
	// rejects the push; fail.Invalid messages reach the user, and so does the
	// note.
	Before func(ctx context.Context, updates []RefUpdate, in Incoming) (note string, err error)
	// After runs once refs have moved, with those that did and the options of
	// git push -o. The note is shown to whoever pushes.
	After func(ctx context.Context, updates []RefUpdate, options []string) (note string, err error)
}

// Incoming is what a push brings.
type Incoming struct {
	Bytes   int64
	Options []string // of git push -o
	// Patch writes the lines that commits add which no ref leads to yet, as
	// secret.Scanner reads them.
	Patch func(ctx context.Context, oids []string, w io.Writer) error
}

type alsoKey struct{}

// WithObjectsOf lets ReadObjects, RevList and MergeBase also find what another
// repository has, so that two can be compared without copying anything.
func WithObjectsOf(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, alsoKey{}, id)
}

// AlsoObjectsOf returns what WithObjectsOf set, or nothing. Stores ask for it.
func AlsoObjectsOf(ctx context.Context) string {
	id, _ := ctx.Value(alsoKey{}).(string)
	return id
}

type Ref struct{ Name, OID string }

type Tag struct {
	Name   string
	OID    string // of the tag itself, if it has a message
	Commit string // empty for the rare tag of something else
	At     int64
}

// ZeroOID stands for "does not exist" in a RefUpdate.
const ZeroOID = "0000000000000000000000000000000000000000"

type RefUpdate struct {
	Ref string `json:"ref"`
	Old string `json:"old"`
	New string `json:"new"`
}
