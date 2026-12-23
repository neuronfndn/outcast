package setup

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/config"
)

type fake struct {
	*machine
	dir  string
	ran  []string
	busy []int
	fail string
}

func newFake(t *testing.T) *fake {
	f := &fake{dir: t.TempDir()}
	for _, d := range []string{"etc/systemd/system", "usr/local/bin", "var/lib"} {
		if err := os.MkdirAll(filepath.Join(f.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	self := filepath.Join(f.dir, "download")
	if err := os.WriteFile(self, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.machine = &machine{
		server: true, root: true, self: self, prefix: f.dir, wait: 50 * time.Millisecond,
		run: func(_ context.Context, name string, args ...string) (string, error) {
			c := strings.Join(append([]string{name}, args...), " ")
			f.ran = append(f.ran, c)
			switch {
			case f.fail != "" && strings.HasPrefix(c, f.fail):
				return "", errors.New("exit status 1")
			case strings.Contains(c, "is-active"):
				return "active\n", nil
			case strings.Contains(c, "admin-link"):
				return "https://cast.example.com/-/setup/abc\n", nil
			}
			return "", nil
		},
		lookPath: func(string) (string, error) { return "", os.ErrNotExist },
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
		},
		ownIPs:    func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("203.0.113.5")} },
		portFree:  func(_ string, p int) bool { return !slices.Contains(f.busy, p) },
		git:       func(context.Context) (string, error) { return "2.47", nil },
		mailCheck: func(context.Context, config.SMTP) error { return nil },
		answers:   func(context.Context, *config.Config, bool) error { return nil },
	}
	return f
}

// setup answers the questions with one line each.
func (f *fake) setup(input string, args ...string) (string, error) {
	var out strings.Builder
	_, err := f.machine.setup(context.Background(), args, newUI(strings.NewReader(input), &out))
	return out.String(), err
}

func (f *fake) read(p string) string { b, _ := os.ReadFile(f.path(p)); return string(b) }

func (f *fake) load(t *testing.T) *config.Config {
	t.Helper()
	c, err := config.Load(f.path(configFile), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func want(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("missing %q in\n%s", p, out)
		}
	}
}

func TestQuestions(t *testing.T) {
	f := newFake(t)
	out, err := f.setup("nonsense\n10.0.0.1\nhttps://Cast.Example.com/\n1\n1\ny\n")
	if err != nil {
		t.Fatal(err, out)
	}
	want(t, out, "not a domain", "not an IP address", "points to this server", "Your Cast is running", "https://cast.example.com/-/setup/abc", "443 and 2222")
	c := f.load(t)
	if c.PublicURL != "https://cast.example.com" || c.HTTPAddr != ":443" || !c.TLS.Autocert || c.DataDir != dataDir || c.SMTP.Host != "" {
		t.Errorf("%+v", c)
	}
	if f.read(programFile) != "program" || !strings.Contains(f.read(unitFile), "ExecStart="+programFile) {
		t.Error("not installed")
	}
	if i, _ := os.Stat(f.path(configFile)); i.Mode().Perm() != 0o640 {
		t.Error(i.Mode())
	}
	ran := strings.Join(f.ran, "\n")
	want(t, ran, "useradd --system", "systemctl enable cast", "systemctl restart cast", "runuser -u cast")

	// Again: Enter everywhere changes nothing, and settings made by hand stay.
	mine := f.read(configFile) + "\n[smtp]\nhost = \"smtp.example.com\"\npassword = \"p\\\"w\"\nfrom = \"cast@example.com\"\n"
	mine = strings.Replace(mine, "\n\n", "\n\nlog_level = \"warn\"\n", 1)
	if err := os.WriteFile(f.path(configFile), []byte(mine), 0o640); err != nil {
		t.Fatal(err)
	}
	f.busy = []int{443, 2222} // by the Cast itself
	if out, err = f.setup("\n\n\n\n"); err != nil {
		t.Fatal(err, out)
	}
	c = f.load(t)
	if c.LogLevel != "warn" || c.SMTP.Password != `p"w` || c.HTTPAddr != ":443" || c.SSHAddr != ":2222" || !c.TLS.Autocert {
		t.Errorf("%+v", c)
	}
	if i, err := os.Stat(f.path(configFile + ".old")); err != nil || i.Mode().Perm() != 0o600 || f.read(configFile+".old") != mine {
		t.Error("the old settings are gone or open to others", err)
	}

	// Another domain breaks passkeys, so it asks. Mail can be turned off.
	if out, err = f.setup("other.example.com\ny\n2\n3\n\n"); err != nil {
		t.Fatal(err, out)
	}
	want(t, out, "will not work at other.example.com")
	if c = f.load(t); c.PublicURL != "https://other.example.com" || c.TLS.Autocert || c.SMTP.Host != "" || c.HTTPAddr != "127.0.0.1:8080" {
		t.Errorf("%+v", c)
	}
}

func TestNothingChanges(t *testing.T) {
	for name, input := range map[string]string{"no": "cast.example.com\n1\n1\nn\n", "hangs up": "cast.example.com\n1\n", "at once": ""} {
		f := newFake(t)
		if out, err := f.setup(input); !errors.Is(err, errStopped) || f.ran != nil || f.read(configFile) != "" || f.read(programFile) != "" {
			t.Errorf("%s: %v %v\n%s", name, err, f.ran, out)
		}
	}
	f := newFake(t)
	os.WriteFile(f.path(configFile), []byte("broken = ["), 0o600)
	if _, err := f.setup("cast.example.com\n1\n1\ny\n"); err == nil || f.ran != nil {
		t.Error("overwrote settings that it cannot read")
	}
	f = newFake(t)
	os.WriteFile(f.path(configFile), []byte("nope = 1"), 0o600)
	if _, err := f.setup("cast.example.com\n1\n1\ny\n"); err == nil || f.ran != nil || f.read(configFile) != "nope = 1" {
		t.Error("kept a setting that does not exist")
	}
}

func TestWithoutQuestions(t *testing.T) {
	f := newFake(t)
	if _, err := f.setup("", "--yes"); err == nil || f.ran != nil {
		t.Error("went on without an address")
	}
	f.busy = []int{443, 8080, 2222}
	if _, err := f.setup("", "--yes", "--address", "cast.example.com", "--https", "outcast"); err == nil {
		t.Error("took a port that is in use")
	}
	t.Setenv("CAST_SMTP_PASSWORD", "secret")
	out, err := f.setup("", "--yes", "--address", "cast.example.com:8443", "--smtp-host", "smtp.example.com", "--smtp-user", "me", "--smtp-from", "cast@example.com")
	if err != nil {
		t.Fatal(err, out)
	}
	c := f.load(t)
	if c.PublicURL != "https://cast.example.com:8443" || c.HTTPAddr != "127.0.0.1:8081" || c.SSHAddr != ":2223" || c.TLS.Autocert || c.SMTP.Password != "secret" {
		t.Errorf("%+v", c)
	}
	if strings.Contains(out, "secret") || strings.Contains(strings.Join(f.ran, " "), "secret") {
		t.Error("shows the password")
	}
}

func TestTrouble(t *testing.T) {
	f := newFake(t)
	f.lookup = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no such host") }
	f.answers = func(_ context.Context, _ *config.Config, local bool) error {
		if local {
			return nil
		}
		return errors.New("refused")
	}
	out, err := f.setup("cast.example.com\ny\n2\n1\ny\n")
	if err != nil {
		t.Fatal(err, out)
	}
	want(t, out, "does not point anywhere yet", "reverse_proxy 127.0.0.1:8080", "Once that works")

	f = newFake(t)
	f.fail = "systemctl restart"
	if out, err = f.setup("cast.example.com\n1\n1\ny\n"); err == nil {
		t.Error("said that all is well")
	}
	want(t, out, "did not start")

	// Git comes with the package manager, but only after the yes.
	f = newFake(t)
	has := false
	f.git = func(context.Context) (string, error) {
		if !has {
			return "", errors.New("no git")
		}
		return "2.47", nil
	}
	f.lookPath = func(s string) (string, error) {
		if s == "apt-get" {
			return s, nil
		}
		return "", os.ErrNotExist
	}
	in := f.run
	f.run = func(ctx context.Context, name string, args ...string) (string, error) {
		has = has || strings.Join(args, " ") == "install -y git"
		return in(ctx, name, args...)
	}
	if out, err = f.setup("cast.example.com\n1\n1\ny\n"); err != nil || !has {
		t.Fatal(err, out)
	}
	want(t, out, "- install Git (apt-get install -y git)", "Git 2.47 is installed")
}

func TestCleanHost(t *testing.T) {
	for in, want := range map[string]string{
		"cast.example.com": "cast.example.com", " HTTPS://Cast.Example.com./ ": "cast.example.com", "http://a.b:443": "a.b", "a.b:8443": "a.b:8443", "xn--bcher-kva.example": "xn--bcher-kva.example",
		"": "", "localhost": "", "x.localhost": "", "example": "", "a..b": "", "-a.b": "", "a.b/c": "", "a.b?x": "", "u@a.b": "", "[::1]": "", "1.2.3.4": "", "a b.c": "", "a.b:0": "", "a.b:x": "", "ssh://a.b": "", "bücher.example": "", "a\n.b": "", `a".b`: "",
	} {
		if got, err := cleanHost(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
}
