package e2e

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/admin"
	"github.com/neuronfndn/outcast/internal/app"
)

// backups lists the whole ones, oldest first.
func (c *cast) backups() []string {
	list, _ := filepath.Glob(filepath.Join(c.cfg.BackupDir, "cast-*[0-9]", "backup.json"))
	for i, f := range list {
		list[i] = filepath.Dir(f)
	}
	return list
}

// backup makes one that is newer than all others.
func (b *browser) backup() string {
	b.t.Helper()
	old := b.backups()
	last := ""
	if len(old) > 0 {
		last = old[len(old)-1]
	}
	idle := func() bool { return !strings.Contains(b.get("/-/admin/backups").body, "being made right now") }
	b.eventually("the end of an earlier backup", idle)
	b.eventually("the next second, which names it", func() bool {
		return "cast-"+time.Now().UTC().Format("20060102-150405") > filepath.Base(last)
	})
	b.post("/-/admin/backups").want(b.t, 200) // only once, or there may be two
	made := ""
	b.eventually("a new backup", func() bool {
		if l := b.backups(); len(l) > 0 && l[len(l)-1] > last {
			made = l[len(l)-1]
		}
		return made != ""
	})
	b.eventually("the end of the backup", idle)
	return made
}

func TestBackups(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	c.eventually("the daily backup", func() bool { return len(c.backups()) == 1 })
	amy.post("/-/admin/backups").want(t, 404)
	root.post("/-/admin/backups/settings", "keep", "0").want(t, 422)
	root.post("/-/admin/backups/settings", "keep", "2").want(t, 200)

	m := amy.machine("amy")
	kelp := m.project("kelp", "private")
	gone := m.project("gone", "public")
	first := root.backup()
	c.stop()
	c.start()
	amy.post("/"+gone+"/settings/delete", "confirm", "gone").want(t, 200)
	m.git("kelp", "push", "-q", c.sshURL(kelp), "HEAD:refs/heads/later")
	second, third := root.backup(), root.backup()

	if l := c.backups(); len(l) != 2 || l[0] != second || l[1] != third {
		t.Fatalf("kept %v", l)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("the oldest is still there: %v", err)
	}
	lacks(t, "the page", root.get("/-/admin/backups").want(t, 200, filepath.Base(second), filepath.Base(third), "with 1 repo", "cast restore"), filepath.Base(first))
	filepath.WalkDir(third, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		// Git makes its objects readable for all, but the folders keep others out.
		if st, _ := d.Info(); st.Mode().Perm()&0o077 != 0 && !strings.Contains(p, "/objects/") {
			t.Errorf("%s has mode %v", p, st.Mode())
		}
		return nil
	})
	copies, _ := filepath.Glob(filepath.Join(third, "repos", "*", "*.git"))
	if len(copies) != 1 {
		t.Fatalf("repos in the backup: %v", copies)
	}
	m.git("", "-c", "safe.directory=*", "--git-dir", copies[0], "fsck", "--strict")
	if refs := m.git("", "-c", "safe.directory=*", "--git-dir", copies[0], "for-each-ref"); !strings.Contains(refs, "refs/heads/later") {
		t.Errorf("refs in the backup:\n%s", refs)
	}
}

func TestRestore(t *testing.T) {
	// Another place than the data directory, as it would be on another disk.
	c := startCast(t, map[string]string{"CAST_BACKUP_DIR": filepath.Join(t.TempDir(), "elsewhere")})
	root := c.admin()
	amy := root.invite("amy")
	m := amy.machine("amy")
	kelp := m.project("kelp", "private")
	head := m.git("kelp", "rev-parse", "HEAD")
	from := root.backup()

	late := m.commit("kelp", "late.txt", "late\n", "Too late")
	m.git("kelp", "push", "-q", c.sshURL(kelp), "main")
	after := m.project("after", "public")

	ctx := context.Background()
	if _, err := app.Restore(ctx, c.cfg, from); err == nil || !strings.Contains(err.Error(), "stop the Cast first") {
		t.Fatalf("restored under a running Cast: %v", err)
	}
	amy.get("/"+after).want(t, 200)
	c.stop()
	if _, err := app.Restore(ctx, c.cfg, filepath.Dir(from)); err == nil || !strings.Contains(err.Error(), "is not a backup") {
		t.Fatalf("restored a folder that is no backup: %v", err)
	}

	// A backup that lost a repo changes nothing.
	broken := filepath.Join(t.TempDir(), "cast-20200101-000000")
	if err := os.CopyFS(broken, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(broken, admin.ReposDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(broken, admin.ReposDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Restore(ctx, c.cfg, broken); err == nil || !strings.Contains(err.Error(), "should have 1 repos") {
		t.Fatalf("restored a broken backup: %v", err)
	}
	c.start()
	amy.get("/"+after).want(t, 200)
	c.stop()

	r, err := app.Restore(ctx, c.cfg, from)
	if err != nil {
		t.Fatal(err)
	}
	if r.Repos != 1 || r.Aside == "" {
		t.Errorf("restored %+v", r)
	}
	if _, err := os.Stat(filepath.Join(r.Aside, admin.DBFile)); err != nil {
		t.Errorf("the data from before: %v", err)
	}
	c.start()
	amy.get("/"+after).want(t, 404)
	if got := m.git("", "ls-remote", c.sshURL(kelp), "refs/heads/main"); !strings.HasPrefix(got, strings.TrimSpace(head)) {
		t.Errorf("main is at %s, not %s", got, head)
	}
	key, _ := os.ReadFile(filepath.Join(c.cfg.DataDir, admin.KeyFile))
	if saved, err := os.ReadFile(filepath.Join(from, admin.KeyFile)); err != nil || string(saved) != string(key) {
		t.Errorf("the host key changed: %v", err)
	}
	m.git("kelp", "push", "-q", c.sshURL(kelp), "main")
	m.git("", "clone", "-q", c.sshURL(kelp), "again")
	if got := m.git("again", "rev-parse", "HEAD"); strings.TrimSpace(got) != strings.TrimSpace(late) {
		t.Errorf("cloned %s, not %s", got, late)
	}
	// The backup did not change with it, so it can be used again.
	copies, _ := filepath.Glob(filepath.Join(from, "repos", "*", "*.git"))
	if len(copies) != 1 {
		t.Fatalf("repos in the backup: %v", copies)
	}
	if got := m.git("", "-c", "safe.directory=*", "--git-dir", copies[0], "rev-parse", "main"); strings.TrimSpace(got) != strings.TrimSpace(head) {
		t.Errorf("the backup moved to %s", got)
	}
	m.git("", "-c", "safe.directory=*", "--git-dir", copies[0], "fsck", "--strict")
}

func TestOneServerPerDataDir(t *testing.T) {
	c := startCast(t, nil)
	if _, err := app.New(context.Background(), c.cfg, slog.New(slog.DiscardHandler), c.console); err == nil || !strings.Contains(err.Error(), "another Outcast server") {
		t.Errorf("a second server: %v", err)
	}
}
