package local

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/repo"
)

func git(t *testing.T, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=x", "GIT_AUTHOR_EMAIL=x@x", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@x")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestImport(t *testing.T) {
	root := t.TempDir()
	work, bare := filepath.Join(root, "w"), filepath.Join(root, "kelp.git")
	git(t, "init", "-q", "-b", "trunk", work)
	os.WriteFile(filepath.Join(work, "a"), []byte("hello\n"), 0o644)
	git(t, "-C", work, "add", ".")
	git(t, "-C", work, "commit", "-qm", "One")
	git(t, "-C", work, "tag", "-am", "First", "v1")
	git(t, "-C", work, "branch", "apple")
	git(t, "-C", work, "update-ref", "refs/pull/1/head", "HEAD")
	git(t, "clone", "-q", "--mirror", work, bare)
	head := git(t, "-C", work, "rev-parse", "HEAD")
	git(t, "init", "-q", "--bare", filepath.Join(root, "empty.git"))

	var seen []string
	backend := &cgi.Handler{Path: filepath.Join(git(t, "--exec-path"), "git-http-backend"), Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}, Stderr: io.Discard}
	inside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("reached a plain http server") }))
	defer inside.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/down/"):
			http.Redirect(w, r, inside.URL+r.URL.RequestURI(), http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/moved/"):
			http.Redirect(w, r, "/"+strings.TrimPrefix(r.URL.RequestURI(), "/moved/"), http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/private/"):
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			backend.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	ca := filepath.Join(root, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	u, _ := url.Parse(srv.URL)
	addr := netip.MustParseAddrPort(u.Host)

	s := open(t)
	s.importEnv = []string{"GIT_SSL_CAINFO=" + ca}
	fresh := func() string {
		rid := id.New()
		if err := s.Create(t.Context(), rid); err != nil {
			t.Fatal(err)
		}
		return rid
	}
	fails := func(path string, max int64, want string) {
		t.Helper()
		if _, err := s.Import(t.Context(), fresh(), srv.URL+path, max); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Import(%s): %v, want %q", path, err, want)
		}
	}
	fails("/kelp.git", 1<<20, "public internet") // the real rule
	if len(seen) > 0 {
		t.Fatalf("reached a private address: %q", seen)
	}
	s.reach = func(a netip.AddrPort) bool { return a == addr }

	for _, path := range []string{"/kelp.git", "/moved/kelp.git"} {
		rid := fresh()
		branch, err := s.Import(t.Context(), rid, srv.URL+path, 1<<20)
		if err != nil || branch != "trunk" {
			t.Fatalf("%s: branch %q, %v", path, branch, err)
		}
		refs, err := s.Refs(t.Context(), rid, "refs/")
		if err != nil || len(refs) != 3 || refs[0] != (repo.Ref{Name: "refs/heads/apple", OID: head}) || refs[2].Name != "refs/tags/v1" {
			t.Errorf("%s: refs %v, %v", path, refs, err)
		}
	}
	fails("/kelp.git", 3000, "larger")
	fails("/none.git", 1<<20, "no public Git repo")
	fails("/private/kelp.git", 1<<20, "no public Git repo")
	fails("/empty.git", 1<<20, "no branches")
	fails("/down/kelp.git", 1<<20, "")
}

func TestCopy(t *testing.T) {
	s := open(t)
	a, b := id.New(), id.New()
	for _, r := range []string{a, b} {
		if err := s.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	dirA, _ := s.path(a)
	dirB, _ := s.path(b)
	const tree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	git(t, "-C", dirA, "mktree", "--missing") // the empty tree
	c1 := git(t, "-C", dirA, "commit-tree", "-m", "1", tree)
	c2 := git(t, "-C", dirA, "commit-tree", "-m", "2", "-p", c1, tree)
	hidden := git(t, "-C", dirA, "commit-tree", "-m", "hidden", tree)

	if _, err := s.Copy(t.Context(), a, b, []string{c2}, 50); err != repo.ErrTooLarge {
		t.Errorf("tiny limit: %v", err)
	}
	if _, err := s.Copy(t.Context(), a, b, []string{"--all"}, 1<<20); err == nil {
		t.Error("took an option for an ID")
	}
	n, err := s.Copy(t.Context(), a, b, []string{c2}, 1<<20)
	if err != nil || n == 0 {
		t.Fatal(n, err)
	}
	git(t, "-C", dirB, "cat-file", "-e", c1)
	if exec.Command("git", "-C", dirB, "cat-file", "-e", hidden).Run() == nil {
		t.Error("copied a commit nobody asked for")
	}
	if err := s.UpdateRefs(t.Context(), b, []repo.RefUpdate{{Ref: "refs/heads/x", Old: repo.ZeroOID, New: c2}}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Copy(t.Context(), a, b, []string{c2}, 1<<20); n != 0 || err != nil {
		t.Errorf("second copy: %d, %v", n, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dirB, "trash-*")); len(left) > 0 {
		t.Errorf("left %v behind", left)
	}

	// Reading two repos at once copies nothing.
	ctx := repo.WithObjectsOf(t.Context(), a)
	if _, err := s.ReadObjects(ctx, b, []string{hidden}, 1<<20); err != nil {
		t.Error(err)
	}
	if _, err := s.ReadObjects(t.Context(), b, []string{hidden}, 1<<20); err == nil {
		t.Error("found an object of another repo")
	}
}

func TestSend(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "kelp.git")
	git(t, "init", "-q", "--bare", bare)
	git(t, "-C", bare, "config", "http.receivepack", "true")
	backend := &cgi.Handler{Path: filepath.Join(git(t, "--exec-path"), "git-http-backend"), Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}, Stderr: io.Discard}
	stolen := false
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { stolen = true }))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic c2VjcmV0" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/moved/") {
			http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusFound)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer srv.Close()
	ca := filepath.Join(root, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	s := open(t)
	s.importEnv = []string{"GIT_SSL_CAINFO=" + ca}
	rid := id.New()
	if err := s.Create(t.Context(), rid); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.path(rid)
	tree := git(t, "-C", dir, "mktree", "--missing")
	c1 := git(t, "-C", dir, "commit-tree", "-m", "1", tree)
	c2 := git(t, "-C", dir, "commit-tree", "-m", "2", tree) // not after c1
	to := repo.Remote{Address: srv.URL + "/kelp.git", Auth: "Basic c2VjcmV0"}
	send := func(to repo.Remote, commit, branch, was string) error {
		return s.Send(t.Context(), rid, to, commit, branch, was)
	}
	if err := send(to, c1, "tide", ""); err == nil || !strings.Contains(err.Error(), "public internet") {
		t.Errorf("a private address: %v", err)
	}
	u, _ := url.Parse(srv.URL)
	addr := netip.MustParseAddrPort(u.Host)
	s.reach = func(a netip.AddrPort) bool { return a == addr }

	for _, x := range []struct{ commit, branch, was string }{
		{"--all", "tide", ""}, {c1, "a:refs/heads/b", ""}, {c1, "../x", ""}, {c1, "tide", "--force"}, {c1, "x\ny", ""}, {"HEAD", "tide", ""}, {"", "tide", ""},
	} {
		if err := send(to, x.commit, x.branch, x.was); err == nil {
			t.Errorf("took %q", x)
		}
	}
	for _, bad := range []repo.Remote{
		{Address: to.Address, Auth: "Basic wrong"}, {Address: to.Address, Auth: to.Auth + "\r\nX-Evil: 1"},
		{Address: srv.URL + "/moved/kelp.git", Auth: to.Auth}, {Address: "ext::sh -c true", Auth: to.Auth}, {Address: "--upload-pack=x", Auth: to.Auth},
	} {
		err := send(bad, c1, "tide", "")
		if err == nil || strings.Contains(err.Error(), "c2VjcmV0") {
			t.Errorf("%q: %v", bad.Address, err)
		}
	}
	if refs := git(t, "-C", bare, "for-each-ref"); refs != "" || stolen {
		t.Fatalf("refs %q, went elsewhere: %v", refs, stolen)
	}

	at := func() string { return git(t, "-C", bare, "rev-parse", "refs/heads/tide") }
	if err := send(to, c1, "tide", ""); err != nil || at() != c1 {
		t.Fatal(err)
	}
	if send(to, c2, "tide", "") == nil || send(to, c2, "tide", c2) == nil || at() != c1 {
		t.Error("replaced a branch that was not where it had to be")
	}
	if err := send(to, c2, "tide", c1); err != nil || at() != c2 {
		t.Error(err)
	}
	if refs := git(t, "-C", bare, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/tide" {
		t.Errorf("refs %q", refs)
	}
}
