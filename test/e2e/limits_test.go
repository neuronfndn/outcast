package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRateLimits(t *testing.T) {
	c := startCast(t, nil)
	b := c.browser()
	hit := func(f func() page) bool {
		for range 100 {
			if f().status == http.StatusTooManyRequests {
				return true
			}
		}
		return false
	}
	for name, f := range map[string]func() page{
		"signup": func() page {
			return b.json("/-/signup/begin", map[string]string{"kind": "invite", "code": "x", "username": "x"})
		},
		"login":    func() page { return b.json("/-/login/begin", map[string]string{}) },
		"recovery": func() page { return b.post("/-/recover/code", "username", "x", "code", "x") },
		"tokens": func() page {
			res, err := http.Get(c.httpURL("a/b", "outcast_guess") + "/info/refs?service=git-upload-pack")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			return page{status: res.StatusCode}
		},
	} {
		if !hit(f) {
			t.Errorf("%s has no limit", name)
		}
	}
}

func TestMaintenance(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := amy.newRepo("kelp", "private")
	amy.git("", "init", "-q", "-b", "main", "w")
	for _, f := range []string{"a", "b", "c"} {
		amy.commit("w", f, f, f)
		amy.git("w", "push", "-q", c.sshURL(r), "main")
	}
	dir := c.repoDir(repoID(t, c, "kelp"))
	c.eventually("a bitmap", func() bool {
		m, _ := filepath.Glob(filepath.Join(dir, "objects/pack/*.bitmap"))
		return len(m) == 1
	})
	c.eventually("a commit-graph", func() bool { _, err := os.Stat(filepath.Join(dir, "objects/info/commit-graphs")); return err == nil })
	c.eventually("no work left", func() bool { return strings.Contains(root.get("/-/admin").body, "0 repos due") })
	amy.git("", "clone", "-q", c.sshURL(r), "x")
}
