// Package e2e drives a whole Cast over the network, with a virtual passkey
// authenticator in place of a browser and the real git client.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/neuronfndn/outcast/internal/app"
	"github.com/neuronfndn/outcast/internal/cli"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/hook"
	"github.com/neuronfndn/outcast/internal/update"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type cast struct {
	t       *testing.T
	cfg     *config.Config
	env     map[string]string
	updates *update.Source // instead of none
	url     string
	console *syncBuffer
	log     *syncBuffer
	stop    func()
}

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

func startCast(t *testing.T, extra map[string]string) *cast {
	t.Helper()
	port, sshPort := freePort(t), freePort(t)
	env := map[string]string{
		"CAST_DATA_DIR": t.TempDir(), "CAST_PUBLIC_URL": "http://localhost:" + port,
		"CAST_HTTP_ADDR": "127.0.0.1:" + port, "CAST_SSH_ADDR": "127.0.0.1:" + sshPort,
	}
	for k, v := range extra {
		env[k] = v
	}
	c := &cast{t: t, env: env, console: &syncBuffer{}, log: &syncBuffer{}}
	c.start()
	t.Cleanup(func() {
		c.stop()
		if t.Failed() {
			t.Log(c.log.String())
		}
	})
	return c
}

func (c *cast) start() {
	c.t.Helper()
	cfg, err := config.Load("", func(k string) string { return c.env[k] })
	if err != nil {
		c.t.Fatal(err)
	}
	if c.updates != nil {
		cfg.Updates = *c.updates
	}
	c.cfg, c.url = cfg, cfg.PublicURL
	a, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(c.log, nil)), c.console)
	if err != nil {
		c.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	c.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				c.t.Errorf("shutdown: %v", err)
			}
		case <-time.After(30 * time.Second):
			c.t.Error("Cast did not shut down")
		}
	})
}

func (c *cast) eventually(what string, f func() bool) {
	c.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	c.t.Fatalf("timed out waiting for %s", what)
}

// setupCode waits for the setup link on the console.
func (c *cast) setupCode() string {
	c.t.Helper()
	re := regexp.MustCompile(`/-/setup/(\w+)`)
	var m []string
	c.eventually("setup link", func() bool { m = re.FindStringSubmatch(c.console.String()); return m != nil })
	return m[1]
}

// browser is one person's browser and authenticator.
type browser struct {
	*cast
	http *http.Client
	rp   virtualwebauthn.RelyingParty
	auth virtualwebauthn.Authenticator
	cred virtualwebauthn.Credential
}

func (c *cast) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{cast: c, http: &http.Client{Jar: jar, Timeout: time.Minute},
		rp: virtualwebauthn.RelyingParty{Name: "Outcast", ID: "localhost", Origin: c.url}, auth: virtualwebauthn.NewAuthenticator()}
}

type page struct {
	status int
	path   string
	body   string
	header http.Header
}

func (b *browser) do(method, path, contentType string, body io.Reader) page {
	b.t.Helper()
	req, err := http.NewRequest(method, b.url+path, body)
	if err != nil {
		b.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Origin", b.url)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := b.http.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	return page{res.StatusCode, res.Request.URL.Path, string(out), res.Header}
}

func (b *browser) get(path string) page { b.t.Helper(); return b.do("GET", path, "", nil) }

func (b *browser) post(path string, kv ...string) page {
	b.t.Helper()
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	return b.do("POST", path, "application/x-www-form-urlencoded", strings.NewReader(v.Encode()))
}

func (p page) want(t *testing.T, status int, contains ...string) page {
	t.Helper()
	if p.status != status {
		t.Fatalf("%s: status %d, want %d\n%s", p.path, p.status, status, p.body)
	}
	for _, s := range contains {
		if !strings.Contains(p.body, s) {
			t.Fatalf("%s: missing %q in\n%s", p.path, s, p.body)
		}
	}
	return p
}

func (b *browser) json(path string, in any) page {
	b.t.Helper()
	body, _ := json.Marshal(in)
	return b.do("POST", path, "application/json", bytes.NewReader(body))
}

// create runs a registration ceremony with a new credential.
func (b *browser) create(base string, fields map[string]any) page {
	b.t.Helper()
	p := b.json(base+"/begin", fields)
	if p.status != 200 {
		return p
	}
	opts, err := virtualwebauthn.ParseAttestationOptions(p.body)
	if err != nil {
		b.t.Fatal(err)
	}
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	b.auth.Options.UserHandle = []byte(opts.UserID)
	in := map[string]any{"credential": json.RawMessage(virtualwebauthn.CreateAttestationResponse(b.rp, b.auth, cred, *opts))}
	for k, v := range fields {
		in[k] = v
	}
	p = b.json(base+"/finish", in)
	if p.status == 200 {
		b.auth.AddCredential(cred)
		b.cred = cred
	}
	return p
}

// assert runs a sign-in ceremony with the current credential.
func (b *browser) assert(base string, fields map[string]any) page {
	b.t.Helper()
	p := b.json(base+"/begin", fields)
	if p.status != 200 {
		return p
	}
	opts, err := virtualwebauthn.ParseAssertionOptions(p.body)
	if err != nil {
		b.t.Fatal(err)
	}
	in := map[string]any{"credential": json.RawMessage(virtualwebauthn.CreateAssertionResponse(b.rp, b.auth, b.cred, *opts))}
	for k, v := range fields {
		in[k] = v
	}
	return b.json(base+"/finish", in)
}

func (b *browser) signup(kind, code, username string) []string {
	b.t.Helper()
	p := b.create("/-/signup", map[string]any{"kind": kind, "code": code, "username": username}).want(b.t, 200)
	var out struct{ Codes []string }
	if err := json.Unmarshal([]byte(p.body), &out); err != nil || len(out.Codes) != 10 {
		b.t.Fatalf("signup: %v %s", err, p.body)
	}
	return out.Codes
}

var secretRE = regexp.MustCompile(`<pre data-secret>([^<]+)</pre>`)

func (p page) secret(t *testing.T) string {
	t.Helper()
	m := secretRE.FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("no secret on page: %d %s", p.status, p.body)
	}
	return m[1]
}

func lastSegment(link string) string { return link[strings.LastIndex(link, "/")+1:] }

// admin returns a signed-in admin of a new Cast.
func (c *cast) admin() *browser {
	c.t.Helper()
	b := c.browser()
	b.signup("setup", c.setupCode(), "root")
	return b
}

// invite creates a user through an admin's invite.
func (b *browser) invite(username string) *browser {
	b.t.Helper()
	code := lastSegment(b.post("/-/invites", "note", username).secret(b.t))
	u := b.cast.browser()
	u.signup("invite", code, username)
	return u
}

// userID finds a user or an organization on the admin pages.
func (b *browser) userID(name string) string {
	b.t.Helper()
	re := regexp.MustCompile(`/-/admin/users/(\w+)" aria-label="Manage ` + name + `"`)
	for _, list := range []string{"users", "orgs", "bots"} {
		if m := re.FindStringSubmatch(b.get("/-/admin/"+list+"?q="+name).want(b.t, 200).body); m != nil {
			return m[1]
		}
	}
	b.t.Fatalf("%s is not on the admin pages", name)
	return ""
}

// TestMain also plays both programs: Git hooks call back into the executable of
// the server, and Git asks the outcast program for tokens. Here each of them is
// this test.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "hook" {
		if err := hook.Run(os.Args[2], os.Stdin, os.Stdout, os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, "cast:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("OUTCAST_TEST_PROGRAM") != "" {
		os.Exit(cli.Main(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	stop := startNetwork()
	code := m.Run()
	stop()
	os.Exit(code)
}
