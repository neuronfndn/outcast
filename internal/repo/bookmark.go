package repo

import (
	"context"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// MaxBookmarks is how many one person can have.
const MaxBookmarks = 1000

// SetBookmark saves a repo for later, or stops doing so. Nobody else can see
// it, the owner of the repo included.
func (m *Manager) SetBookmark(ctx context.Context, a Actor, r *Repo, on bool) error {
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		if !on {
			return q.RemoveBookmark(ctx, dbq.RemoveBookmarkParams{UserID: a.UserID, RepoID: r.ID})
		}
		n, err := q.CountBookmarks(ctx, a.UserID)
		if err != nil {
			return err
		}
		if n >= MaxBookmarks {
			return fail.Invalidf("You can have up to %d bookmarks. Remove some first.", MaxBookmarks)
		}
		return q.AddBookmark(ctx, dbq.AddBookmarkParams{UserID: a.UserID, RepoID: r.ID, CreatedAt: time.Now().Unix()})
	})
}

func (m *Manager) Bookmarked(ctx context.Context, a Actor, r *Repo) (bool, error) {
	if a.Anonymous() {
		return false, nil
	}
	n, err := m.db.Read().IsBookmarked(ctx, dbq.IsBookmarkedParams{UserID: a.UserID, RepoID: r.ID})
	return n, err
}

// Bookmarks lists the newest ones that the user can still see.
func (m *Manager) Bookmarks(ctx context.Context, userID string, most int64) ([]dbq.BookmarksRow, error) {
	return m.db.Read().Bookmarks(ctx, dbq.BookmarksParams{UserID: userID, Most: most})
}

const maxFound = 50

// Search finds repos by name and description, the best fit first.
func (m *Manager) Search(ctx context.Context, a Actor, words string) ([]dbq.SearchReposRow, error) {
	return m.db.Read().SearchRepos(ctx, dbq.SearchReposParams{Words: strings.ToLower(words), Viewer: a.UserID, Most: maxFound})
}
