package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNewerDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	for range 2 { // again is fine
		d, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
	}
	d, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.w.Exec("INSERT INTO goose_db_version (version_id, is_applied) VALUES (99999, 1)"); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := Open(t.Context(), path); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("opened it: %v", err)
	}
}
