package e2e

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// openDB looks behind the scenes, to set up states and check what is stored.
func openDB(t *testing.T, c *cast) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+filepath.Join(c.cfg.DataDir, "cast.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// exec changes the database behind the back of the Cast.
func (c *cast) exec(query string, args ...any) {
	c.t.Helper()
	if _, err := openDB(c.t, c).Exec(query, args...); err != nil {
		c.t.Fatal(err)
	}
}
