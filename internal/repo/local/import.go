package local

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	maxImportList = 4 << 20 // of refs, about 50,000
	errNoPublic   = fail.Invalid("There is no public Git repo at that address.")
	errNotPublic  = fail.Invalid("That address does not lead to the public internet.")
	errImportSize = fail.Invalid("That repo is larger than what you have room for here.")
	errNoBranches = fail.Invalid("That repo has no branches yet.")
	errImport     = fail.Invalid("The other server did not send the whole repo. Try again later.")
)

var importRefRE = regexp.MustCompile(`^refs/(heads|tags)/[^\x00-\x20\x7f:^~?*\[\\]+$`)

func (s *Store) Import(ctx context.Context, rid, url string, max int64) (string, error) {
	dir, err := s.path(rid)
	if err != nil {
		return "", err
	}
	g, err := s.gateFor(url, max)
	if err != nil {
		return "", err
	}
	defer g.close()
	run := s.outside(g, rid, dir)

	list, err := run(ctx, maxImportList, "", "ls-remote", "--symref", "--", url, "HEAD", "refs/heads/*", "refs/tags/*")
	var inv fail.Invalid
	switch {
	case errors.Is(err, repo.ErrTooLarge):
		return "", fail.Invalid("That repo has too many branches and tags.")
	case errors.As(err, &inv) || errors.Is(err, fail.ErrBusy) || ctx.Err() != nil:
		return "", err
	case err != nil:
		return "", errNoPublic
	}
	branch := ""
	var specs strings.Builder
	heads := map[string]bool{}
	for line := range strings.Lines(string(list)) {
		left, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if to, ok := strings.CutPrefix(left, "ref: refs/heads/"); ok && name == "HEAD" {
			branch = to
			continue
		}
		if !importRefRE.MatchString(name) { // also skips HEAD and peeled tags
			continue
		}
		if b, ok := strings.CutPrefix(name, "refs/heads/"); ok {
			heads[b] = true
		}
		specs.WriteString("+" + name + ":" + name + "\n")
	}
	if len(heads) == 0 {
		return "", errNoBranches
	}
	_, err = run(ctx, 1<<20, specs.String(), "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", "--no-recurse-submodules", "--stdin", "--", url)
	if err != nil && !errors.As(err, &inv) && !errors.Is(err, fail.ErrBusy) && ctx.Err() == nil {
		return "", errImport
	}
	if !heads[branch] {
		branch = ""
	}
	return branch, err
}

// Fetch brings the commits of one branch at an address into a repo, and returns
// how much arrived. No ref leads to them.
func (s *Store) Fetch(ctx context.Context, rid, url, branch string, max int64) (int64, error) {
	dir, err := s.path(rid)
	if err != nil {
		return 0, err
	}
	ref := "refs/heads/" + branch
	if !importRefRE.MatchString(ref) {
		return 0, errNoPublic
	}
	g, err := s.gateFor(url, max)
	if err != nil {
		return 0, err
	}
	defer g.close()
	_, err = s.outside(g, rid, dir)(ctx, 1<<20, ref+"\n", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", "--no-recurse-submodules", "--stdin", "--", url)
	var inv fail.Invalid
	switch {
	case errors.Is(err, errImportSize):
		return 0, repo.ErrTooLarge
	case err == nil:
		return max - g.left.Load(), nil
	case errors.As(err, &inv) || errors.Is(err, fail.ErrBusy) || ctx.Err() != nil:
		return 0, err
	}
	return 0, errImport
}

// Send pushes one commit to a branch at an address.
func (s *Store) Send(ctx context.Context, rid string, to repo.Remote, commit, branch, was string) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	if !importRefRE.MatchString(ref) || !commitRE.MatchString(commit) || was != "" && !commitRE.MatchString(was) || strings.ContainsFunc(to.Auth, unicode.IsControl) {
		return errSend
	}
	g, err := s.gateFor(to.Address, maxImportList)
	if err != nil {
		return err
	}
	defer g.close()
	// It stays on the server that the proof is for.
	g.conf = []string{"http.followRedirects", "false", "http.extraHeader", "Authorization: " + to.Auth}
	_, err = s.outside(g, rid, dir)(ctx, 1<<20, "", "push", "--quiet", "--no-verify", "--no-follow-tags", "--no-signed", "--recurse-submodules=no", "--force-with-lease="+ref+":"+was, "--", to.Address, commit+":"+ref)
	var inv fail.Invalid
	if err == nil || errors.As(err, &inv) || errors.Is(err, fail.ErrBusy) || ctx.Err() != nil {
		return err
	}
	return errSend
}

const errSend = fail.Invalid("The other server did not take the branch.")

var commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// gateFor opens a way out to an address. The repo manager checks addresses for
// people; this is about safety. Without encryption it is only for the private
// networks where admins expect other Casts.
func (s *Store) gateFor(url string, max int64) (*gate, error) {
	host, plain := strings.CutPrefix(url, "http://")
	host, _, _ = strings.Cut(host, "/")
	if plain && netsafe.Near(s.networks, host) {
		g, err := openGate(max, netsafe.Within(s.networks))
		if err == nil {
			g.plain.Store(true)
		}
		return g, err
	}
	if !strings.HasPrefix(url, "https://") {
		return nil, errNoPublic
	}
	return openGate(max, s.reach)
}

// outside returns what runs Git with a gate as its only way out.
func (s *Store) outside(g *gate, rid, dir string) func(ctx context.Context, max int, stdin string, args ...string) ([]byte, error) {
	return func(ctx context.Context, max int, stdin string, args ...string) ([]byte, error) {
		out, err := s.run.Output(ctx, max, gitproc.Cmd{Repo: rid, Class: gitproc.Heavy, Dir: dir, Env: append(g.env(), s.importEnv...), Stdin: strings.NewReader(stdin), Args: args})
		switch {
		case err == nil:
			return out, nil
		case ctx.Err() != nil || errors.Is(err, fail.ErrBusy):
			return nil, err
		case g.over.Load():
			return nil, errImportSize
		case g.refused.Load():
			return nil, errNotPublic
		}
		s.log.Info("import failed", "repo", rid, "err", err)
		return nil, err
	}
}

// gate is the only way out for Git while it imports. It is an HTTP proxy that
// opens connections to port 443 of public addresses and counts what comes
// back. Checking the address of the connection itself, not of a name looked
// up before, covers redirects and names that change what they point to.
type gate struct {
	ln            net.Listener
	secret        string
	conf          []string // more for Git
	reach         func(netip.AddrPort) bool
	left          atomic.Int64
	over, refused atomic.Bool
	plain         atomic.Bool // requests without encryption pass, too

	mu    sync.Mutex
	conns map[net.Conn]bool // nil once closed
	wg    sync.WaitGroup
}

const (
	gateIdle  = 2 * time.Minute
	gateConns = 16
)

func openGate(max int64, reach func(netip.AddrPort) bool) (*gate, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g := &gate{ln: ln, secret: id.Secret(), reach: reach, conns: map[net.Conn]bool{}}
	g.left.Store(max)
	g.wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if g.track(c) {
				g.wg.Go(func() { defer g.drop(c); g.serve(c) })
			}
		}
	})
	return g, nil
}

// env configures Git without putting the secret on its command line, which
// other users of the machine can see.
func (g *gate) env() []string {
	conf := []string{
		"http.proxy", "http://git:" + g.secret + "@" + g.ln.Addr().String(),
		"http.proxyAuthMethod", "basic",
		"http.followRedirects", "initial",
		"http.lowSpeedLimit", "1000",
		"http.lowSpeedTime", "60",
		"protocol.allow", "never",
		"protocol.https.allow", "always",
	}
	if g.plain.Load() {
		conf = append(conf, "protocol.http.allow", "always")
	}
	conf = append(conf, g.conf...)
	env := []string{"GIT_CONFIG_COUNT=" + strconv.Itoa(len(conf)/2)}
	for i := 0; i < len(conf); i += 2 {
		n := strconv.Itoa(i / 2)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+conf[i], "GIT_CONFIG_VALUE_"+n+"="+conf[i+1])
	}
	return env
}

func (g *gate) track(c net.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conns == nil || len(g.conns) >= gateConns {
		c.Close()
		return false
	}
	g.conns[c] = true
	return true
}

func (g *gate) drop(c net.Conn) {
	c.Close()
	g.mu.Lock()
	delete(g.conns, c)
	g.mu.Unlock()
}

func (g *gate) close() {
	g.ln.Close()
	g.mu.Lock()
	for c := range g.conns {
		c.Close()
	}
	g.conns = nil
	g.mu.Unlock()
	g.wg.Wait()
}

func (g *gate) serve(c net.Conn) {
	c.SetDeadline(time.Now().Add(30 * time.Second))
	head := &io.LimitedReader{R: c, N: 16 << 10}
	in := bufio.NewReader(head)
	r, err := http.ReadRequest(in)
	if err != nil {
		return
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("git:"+g.secret))
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(want)) != 1 {
		io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"import\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	refuse := func() {
		g.refused.Store(true)
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}
	open := r.Method != http.MethodConnect
	if open && (!g.plain.Load() || r.URL.Scheme != "http" || r.URL.Host == "") {
		refuse()
		return
	}
	blocked := false
	d := net.Dialer{Timeout: 15 * time.Second, FallbackDelay: -1, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !g.reach(a) {
			blocked = true
			return errNotPublic
		}
		return nil
	}}
	up, err := d.Dial("tcp", r.Host)
	if err != nil {
		if blocked {
			refuse()
		} else {
			io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		}
		return
	}
	if !g.track(up) {
		return
	}
	defer g.drop(up)
	if open { // one request on each connection
		head.N = maxImportList
		for _, h := range []string{"Proxy-Authorization", "Proxy-Connection", "Connection"} {
			r.Header.Del(h)
		}
		r.Close = true
		up.SetDeadline(time.Now().Add(gateIdle))
		c.SetDeadline(time.Now().Add(gateIdle))
		if err := r.Write(up); err != nil {
			return
		}
		g.pipe(c, up, &g.left)
		return
	}
	io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The client speaks first in TLS, so some of it may be buffered already.
		if b, _ := in.Peek(in.Buffered()); len(b) > 0 {
			up.Write(b)
		}
		g.pipe(up, c, nil)
		up.Close()
	}()
	g.pipe(c, up, &g.left)
	c.Close()
	up.Close()
	<-done
}

// pipe copies until either side ends, stalls, or the limit is used up.
func (g *gate) pipe(dst, src net.Conn, limit *atomic.Int64) {
	buf := make([]byte, 32<<10)
	for {
		t := time.Now().Add(gateIdle)
		src.SetDeadline(t)
		dst.SetDeadline(t)
		n, err := src.Read(buf)
		if limit != nil && limit.Add(-int64(n)) < 0 {
			g.over.Store(true)
			return
		}
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
