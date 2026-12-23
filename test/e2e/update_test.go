package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/app"
	"github.com/neuronfndn/outcast/internal/update"
)

// fakeNPM offers one version, signed by the real ssh-keygen.
func fakeNPM(t *testing.T, r update.Release) update.Source {
	t.Helper()
	dir := t.TempDir()
	key, msg := filepath.Join(dir, "key"), filepath.Join(dir, "msg")
	b, _ := json.Marshal(r)
	if err := os.WriteFile(msg, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]string{{"-q", "-t", "ed25519", "-N", "", "-f", key}, {"-q", "-Y", "sign", "-f", key, "-n", update.Namespace, msg}} {
		if out, err := exec.Command("ssh-keygen", c...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	sig, _ := os.ReadFile(msg + ".sig")
	pub, _ := os.ReadFile(key + ".pub")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if a := req.UserAgent(); a != "outcast" || req.Header.Get("Referer") != "" {
			t.Errorf("tells npm about itself: %q", a)
		}
		json.NewEncoder(w).Encode(map[string]any{"version": r.Version, "outcast": update.Signed{Release: string(b), Signature: string(sig)}})
	}))
	t.Cleanup(srv.Close)
	return update.Source{Registry: srv.URL, Key: string(pub), System: "linux/amd64", Version: "v0.1.0", Root: dir}
}

func TestUpdatesPage(t *testing.T) {
	src := fakeNPM(t, update.Release{
		Program: "cast", Version: "0.2.0", Date: time.Now().Add(-time.Hour), Notes: []string{"A nicer <b>page</b>"},
		Files: map[string]update.File{"linux/amd64": {SHA256: strings.Repeat("0", 64), Size: 1}},
	})
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	root.get("/-/admin/updates").want(t, 200, "No updates for this program") // built by a test
	c.stop()
	c.updates = &src
	c.start()

	c.eventually("the daily check", func() bool { return strings.Contains(root.get("/-/admin/updates").body, "0.2.0 is available") })
	page := root.get("/-/admin/updates").want(t, 200, "A nicer &lt;b&gt;page", "setup --yes")
	lacks(t, "the page without a helper", page, "/-/admin/updates/install", "automatically")
	root.get("/-/admin").want(t, 200, "0.2.0 is available")
	root.get("/").want(t, 200, "Outcast 0.2.0 is available")
	lacks(t, "the home page of others", amy.get("/").want(t, 200), "0.2.0")
	for _, p := range []string{"check", "install", "settings"} {
		amy.post("/-/admin/updates/"+p).want(t, 404)
	}
	amy.get("/-/admin/updates").want(t, 404)
	root.post("/-/admin/updates/install").want(t, 422, "cannot install updates by itself")
	root.post("/-/admin/updates/check").want(t, 200, "0.2.0 is available")

	// With the helper, the button leaves it a file and nothing else.
	for _, f := range []string{update.HelperFile, update.StatusFile} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src.Root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(src.Root, update.HelperFile), nil, 0o644)
	os.MkdirAll(filepath.Dir(filepath.Join(src.Root, update.RequestFile)), 0o755)
	root.get("/-/admin/updates").want(t, 200, "/-/admin/updates/install", "automatically")
	root.post("/-/admin/updates/settings", "auto", "on").want(t, 422, "Turn both on")
	root.post("/-/admin/updates/settings", "check", "on", "auto", "on").want(t, 200)
	root.post("/-/admin/updates/install").want(t, 200, "Starting the update")
	if !src.Asked() {
		t.Error("the helper was not asked")
	}
	root.post("/-/admin/updates/install").want(t, 422, "right now")
	os.Remove(filepath.Join(src.Root, update.RequestFile))
	status := func(s update.Status) {
		b, _ := json.Marshal(s)
		if err := os.WriteFile(filepath.Join(src.Root, update.StatusFile), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	status(update.Status{State: update.Working, From: "0.1.0", To: "0.2.0", At: time.Now()})
	root.get("/-/admin/updates").want(t, 200, "Installing 0.2.0")
	status(update.Status{State: update.Failed, From: "0.1.0", To: "0.2.0", At: time.Now(), Message: "It broke."})
	root.get("/-/admin/updates").want(t, 200, "The update to 0.2.0 did not work", "It broke.", "/-/admin/updates/install")
	root.get("/-/admin").want(t, 200, "The last update did not work")
	root.get("/-/admin/audit?only=update").want(t, 200, "started the update to")
	root.post("/-/admin/updates/settings").want(t, 200) // both off
}

func TestSnapshot(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy")
	ctx := context.Background()
	if app.Snapshot(ctx, c.cfg, "save") == nil {
		t.Error("copied the database of a Cast that runs")
	}
	c.stop()
	if app.Snapshot(ctx, c.cfg, "back") == nil {
		t.Error("put back what was never saved")
	}
	if err := app.Snapshot(ctx, c.cfg, "save"); err != nil {
		t.Fatal(err)
	}
	c.start()
	amy.post("/-/repos", "name", "later", "visibility", "private").want(t, 200)
	c.stop()
	if err := app.Snapshot(ctx, c.cfg, "back"); err != nil {
		t.Fatal(err)
	}
	c.start()
	amy.get("/amy/later").want(t, 404)
	amy.get("/amy").want(t, 200)
	c.stop()
	for range 2 {
		if err := app.Snapshot(ctx, c.cfg, "drop"); err != nil {
			t.Error(err)
		}
	}
	if l, _ := filepath.Glob(filepath.Join(c.cfg.DataDir, "before-update*")); len(l) > 0 {
		t.Error(l)
	}
}
