package pull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/diff"
	"github.com/neuronfndn/outcast/internal/fail"
)

const (
	maxViewed  = 20000 // files that one person can have ticked off
	maxPath    = 4096
	keepViewed = 180 * 24 * time.Hour
)

var markForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Mark stands for what a pull request changes in a file. It stays the same
// when the pull request only moved to a newer base.
func Mark(f diff.File) string {
	h := sha256.New()
	head := true
	for line := range strings.Lines(f.Patch) {
		if strings.HasPrefix(line, "@@") {
			head = false
			line = "@@\n" // where the lines are can change
		}
		if head && strings.HasPrefix(line, "index ") && len(f.Hunks) > 0 {
			continue
		}
		io.WriteString(h, line)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Viewed returns the marks of the files that a person ticked off, by path. The
// repo is an ID, or a full name on another Cast or Tangled.
func (s *Service) Viewed(ctx context.Context, user, repo string, number int64) (map[string]string, error) {
	rows, err := s.db.Read().ViewedFiles(ctx, dbq.ViewedFilesParams{UserID: user, Repo: repo, Number: number})
	out := map[string]string{}
	for _, r := range rows {
		out[r.Path] = r.Mark
	}
	return out, err
}

// SetViewed ticks a file off, or takes the tick back. The mark comes from the
// page: a wrong one only misleads the person who sent it.
func (s *Service) SetViewed(ctx context.Context, user, repo string, number int64, path, mark string, on bool) error {
	if path == "" || len(path) > maxPath || !markForm.MatchString(mark) {
		return fail.Invalid("This is not a file of the push request.")
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if !on {
			return q.UnsetViewed(ctx, dbq.UnsetViewedParams{UserID: user, Repo: repo, Number: number, Path: path})
		}
		n, err := q.CountViewed(ctx, user)
		if err != nil {
			return err
		}
		if n >= maxViewed {
			return fail.Invalidf("You can tick off up to %d files. Old ticks go away after half a year.", maxViewed)
		}
		return q.SetViewed(ctx, dbq.SetViewedParams{UserID: user, Repo: repo, Number: number, Path: path, Mark: mark, At: time.Now().Unix()})
	})
}

// Has reports whether there is a pull request with this number.
func (s *Service) Has(ctx context.Context, repoID string, number int64) error {
	_, _, err := s.byNumber(ctx, repoID, number)
	return err
}

func (s *Service) PruneViewed(ctx context.Context) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error { return q.PruneViewed(ctx, time.Now().Add(-keepViewed).Unix()) })
}
