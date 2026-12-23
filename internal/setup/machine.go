package setup

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/neuronfndn/outcast/deploy"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/gitproc"
	castmail "github.com/neuronfndn/outcast/internal/mail"
)

// machine is the server that is set up. Tests replace parts of it.
type machine struct {
	server, root bool
	self         string // this program
	prefix       string // put before every path
	run          func(ctx context.Context, name string, args ...string) (string, error)
	lookPath     func(string) (string, error)
	lookup       func(ctx context.Context, host string) ([]netip.Addr, error)
	ownIPs       func() []netip.Addr
	portFree     func(host string, port int) bool
	git          func(ctx context.Context) (string, error)
	mailCheck    func(context.Context, config.SMTP) error
	answers      func(ctx context.Context, cfg *config.Config, local bool) error
	wait         time.Duration
}

func newMachine() *machine {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		self = "cast"
	}
	_, noSystemd := os.Stat("/run/systemd/system")
	return &machine{
		server: runtime.GOOS == "linux" && noSystemd == nil, root: os.Geteuid() == 0, self: self,
		run: run, lookPath: exec.LookPath, ownIPs: ownIPs, portFree: portFree, mailCheck: castmail.Check, answers: isCast, wait: 90 * time.Second,
		lookup: func(ctx context.Context, h string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
		},
		git: func(ctx context.Context) (string, error) {
			_, v, err := gitproc.Find(ctx)
			return v.String(), err
		},
	}
}

func (m *machine) path(p string) string { return filepath.Join(m.prefix, p) }

// run returns what a command prints, and its complaints as the error.
func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		lines := strings.Split(strings.TrimSpace(errOut.String()), "\n")
		return out.String(), fmt.Errorf("%s: %w\n%s", name, err, strings.Join(lines[max(0, len(lines)-5):], "\n"))
	}
	return out.String(), nil
}

func ownIPs() []netip.Addr {
	var ips []netip.Addr
	all, _ := net.InterfaceAddrs()
	for _, a := range all {
		if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLoopback() && !p.Addr().IsLinkLocalUnicast() {
			ips = append(ips, p.Addr())
		}
	}
	return ips
}

func portFree(host string, port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// freePort returns the first free port from want on.
func (m *machine) freePort(host string, want int) string {
	for p := want; p < want+20; p++ {
		if m.portFree(host, p) {
			return strconv.Itoa(p)
		}
	}
	return strconv.Itoa(want)
}

func (m *machine) hasGit() bool { _, err := m.lookPath("git"); return err == nil }

func (m *machine) gitInstaller() []string {
	for _, c := range [][]string{
		{"apt-get", "install", "-y", "git"}, {"dnf", "install", "-y", "git-core"},
		{"zypper", "--non-interactive", "install", "git-core"}, {"pacman", "-S", "--noconfirm", "git"},
	} {
		if _, err := m.lookPath(c[0]); err == nil {
			return c
		}
	}
	return nil
}

// space returns the free bytes where dir is or will be.
func (m *machine) space(dir string) (uint64, error) {
	for {
		var st unix.Statfs_t
		err := unix.Statfs(m.path(dir), &st)
		if err == nil {
			return st.Bavail * uint64(st.Bsize), nil
		}
		if !errors.Is(err, unix.ENOENT) || dir == "/" {
			return 0, err
		}
		dir = filepath.Dir(dir)
	}
}

func (m *machine) hasUser() bool {
	b, err := os.ReadFile(m.path("/etc/passwd"))
	return err == nil && strings.Contains("\n"+string(b), "\ncast:")
}

// put writes a file in one step. The one that was there is kept as .old if it
// says something else.
func (m *machine) put(file string, mode os.FileMode, gid int, content []byte) error {
	p := m.path(file)
	if old, err := os.ReadFile(p); err == nil && !bytes.Equal(old, content) {
		if err := replace(p+".old", 0o600, -1, bytes.NewReader(old)); err != nil {
			return err
		}
	}
	return replace(p, mode, gid, bytes.NewReader(content))
}

func replace(p string, mode os.FileMode, gid int, content io.Reader) (err error) {
	f, err := os.CreateTemp(filepath.Dir(p), ".cast-setup-") // starts as 0600
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err = io.Copy(f, content); err != nil {
		return err
	}
	if gid >= 0 {
		if err = f.Chown(0, gid); err != nil {
			return err
		}
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

func (m *machine) putProgram() error {
	if a, err := os.Stat(m.self); err != nil {
		return err
	} else if b, err := os.Stat(m.path(programFile)); err == nil && os.SameFile(a, b) {
		return nil
	}
	f, err := os.Open(m.self)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(filepath.Dir(m.path(programFile)), 0o755); err != nil {
		return err
	}
	return replace(m.path(programFile), 0o755, -1, f)
}

func (m *machine) group() (int, error) {
	if m.prefix != "" {
		return -1, nil
	}
	g, err := user.LookupGroup("cast")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

func (m *machine) install(ctx context.Context, u *ui, git []string, file []byte, cfg *config.Config) error {
	again := func(err error) error { return fmt.Errorf("%w\nWhen that is solved, run this again", err) }
	if git != nil {
		u.say("%s", u.dim("Installing Git …"))
		if git[0] == "apt-get" {
			if _, err := m.run(ctx, "apt-get", "update"); err != nil {
				return again(err)
			}
		}
		if _, err := m.run(ctx, git[0], git[1:]...); err != nil {
			return again(err)
		}
		v, err := m.git(ctx)
		if err != nil {
			return again(err)
		}
		u.ok("Git %s is installed.", v)
	}
	if !m.hasUser() {
		shell := "/usr/sbin/nologin"
		if _, err := os.Stat(m.path(shell)); err != nil {
			shell = "/bin/false"
		}
		if _, err := m.run(ctx, "useradd", "--system", "--user-group", "--home-dir", dataDir, "--shell", shell, "cast"); err != nil {
			return again(err)
		}
		u.ok(`The user "cast" exists.`)
	}
	gid, err := m.group()
	if err != nil {
		return again(err)
	}
	if err := m.putProgram(); err != nil {
		return again(err)
	}
	if err := m.put(configFile, 0o640, gid, file); err != nil {
		return again(err)
	}
	if err := m.put(unitFile, 0o644, -1, []byte(deploy.Service)); err != nil {
		return again(err)
	}
	u.ok("The program and its settings are in place.")

	for _, c := range [][]string{{"daemon-reload"}, {"enable", "cast"}, {"restart", "cast"}} {
		if _, err := m.run(ctx, "systemctl", c...); err != nil {
			return m.failed(ctx, u, err)
		}
	}
	if err := m.started(ctx, cfg); err != nil {
		return m.failed(ctx, u, err)
	}
	u.ok("Your Cast is running.")
	reachable := m.reach(ctx, u, cfg)

	link, err := m.run(ctx, "runuser", "-u", "cast", "--", programFile, "admin-link", "-first", "-config", configFile)
	if err != nil {
		return again(err)
	}
	fmt.Fprintln(u.out)
	if link = strings.TrimSpace(link); link != "" {
		when := "Open this link to become the admin."
		if !reachable {
			when = "Once that works, open this link to become the admin."
		}
		u.say("%s It works once, for an hour:\n\n  %s\n", u.bold(when), link)
		u.say("%s", u.dim("For a new one: sudo -u cast cast admin-link -config "+configFile))
	}
	ports := cfg.SSHPort()
	if cfg.TLS.Autocert {
		ports = "443 and " + ports
	}
	u.say("If this server has a firewall, open port %s. Invite people from the admin panel.", ports)
	return nil
}

// failed shows why the service did not start.
func (m *machine) failed(ctx context.Context, u *ui, err error) error {
	u.warn("Your Cast did not start. The end of its log:")
	log, _ := m.run(ctx, "journalctl", "-u", "cast", "-n", "8", "--no-pager", "-o", "cat")
	for l := range strings.Lines(log) {
		u.say("  %s", strings.TrimSpace(l))
	}
	return fmt.Errorf("%w\nEverything is installed. When that is solved, run this again", err)
}

// started waits until the Cast listens. It must also stay up for a moment,
// since systemd restarts one that fails.
func (m *machine) started(ctx context.Context, cfg *config.Config) error {
	ctx, cancel := context.WithTimeout(ctx, min(m.wait, 30*time.Second))
	defer cancel()
	for {
		state, _ := m.run(ctx, "systemctl", "is-active", "cast")
		if strings.TrimSpace(state) == "active" {
			err := m.answers(ctx, cfg, true)
			if err == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("it does not answer")
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// reach tries the public address, as a visitor would.
func (m *machine) reach(ctx context.Context, u *ui, cfg *config.Config) bool {
	wait := min(m.wait, 10*time.Second)
	if cfg.TLS.Autocert {
		u.say("%s", u.dim("Getting a certificate for HTTPS. This can take a minute …"))
		wait = m.wait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	// One try only: Let's Encrypt allows few failures an hour.
	err := m.answers(ctx, cfg, false)
	if err == nil {
		u.ok("%s works.", cfg.PublicURL)
		return true
	}
	if cfg.TLS.Autocert {
		u.warn("There is no certificate for %s yet.\nLet's Encrypt has to reach this server at that address on port 443. Check that the\ndomain points here and that no firewall is in the way, then open the address in a\nbrowser: that tries again. Reasons are in: journalctl -u cast", cfg.Host())
		return false
	}
	u.warn("%s does not lead here yet. Have your proxy pass it on to %s.\nIn Caddy, this is all of it:\n\n    %s {\n        reverse_proxy %s\n    }\n\nOthers need more, see 'A proxy does it' in install.md, which came with this program.", cfg.PublicURL, cfg.HTTPAddr, strings.TrimPrefix(cfg.PublicURL, "https://"), cfg.HTTPAddr)
	return false
}

// isCast checks that this very Cast answers: at the port it listens on, or at
// its public address.
func isCast(ctx context.Context, cfg *config.Config, local bool) error {
	host, port, err := net.SplitHostPort(cfg.HTTPAddr)
	if err != nil {
		return err
	}
	if ip, err := netip.ParseAddr(host); err != nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	near := net.JoinHostPort(host, port)
	d := &net.Dialer{}
	if local && cfg.TLS.Autocert { // more than this would already ask for a certificate
		c, err := d.DialContext(ctx, "tcp", near)
		if err == nil {
			c.Close()
		}
		return err
	}
	t := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{}, ForceAttemptHTTP2: false}
	base := cfg.PublicURL
	if local {
		base = "http://" + near
	}
	if cfg.TLS.Autocert {
		// Many networks cannot reach their own public address. Getting the
		// certificate already proves that Let's Encrypt could.
		t.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, near)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return err
	}
	req.Host = strings.TrimPrefix(cfg.PublicURL, "https://")
	res, err := (&http.Client{Transport: t}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var is struct{ Issuer string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&is); err != nil || is.Issuer != cfg.PublicURL {
		return errors.New("something else answers there")
	}
	return nil
}
