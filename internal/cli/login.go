package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const answerWait = 10 * time.Minute

func (p *program) login(ctx context.Context, args []string) error {
	fs := p.flags("login", "login [options] <address>", "Signs this machine in to a Cast, so that Git can use your repos there.")
	name := fs.String("name", "", "what to call this machine (default: its own name)")
	readOnly := fs.Bool("read-only", false, "only allow to clone and pull")
	code := fs.Bool("code", false, "show a code to type in on another device, instead of opening a browser")
	plain, _, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(plain) != 1 {
		fs.Usage()
		return quiet(2)
	}
	base, err := address(plain[0])
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("this machine does not have Git yet")
	}
	if exe, err := os.Executable(); err == nil && strings.Contains(filepath.ToSlash(exe), "/_npx/") {
		return errors.New("npx does not keep this program, and Git needs it later too. Install it first: npm install -g @outcasts/cli")
	}
	e, err := discover(ctx, base)
	if err != nil {
		return err
	}
	req := url.Values{"client_id": {clientID}, "machine": {machineName(*name)}, "scope": {scopeWrite}}
	if *readOnly {
		req.Set("scope", scopeRead)
	}
	ctx, cancel := context.WithTimeout(ctx, answerWait)
	defer cancel()
	var t tokens
	if *code || !hasBrowser() {
		t, err = p.byCode(ctx, e, req)
	} else {
		t, err = p.byBrowser(ctx, e, req)
	}
	if errors.Is(err, oauthError("access_denied")) {
		return errors.New("you refused, so this machine is not signed in")
	} else if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, oauthError("expired_token")) {
		return errors.New("nobody answered in time. Try again")
	} else if err != nil {
		return err
	}
	return p.remember(ctx, e, t)
}

func machineName(s string) string {
	if s == "" {
		s, _ = os.Hostname()
		s = strings.TrimSuffix(s, ".local")
	}
	s = clean(s)
	return strings.ToValidUTF8(s[:min(len(s), 100)], "")
}

// remember stores a new sign-in and tells Git about it.
func (p *program) remember(ctx context.Context, e endpoints, t tokens) error {
	unlock, err := p.store.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if old, ok, err := p.store.find(e.Issuer); err != nil {
		return err
	} else if ok {
		if x, err := p.store.secrets(old); err == nil && x.Refresh != "" {
			call(ctx, http.MethodPost, e.Revoke, "", url.Values{"token": {x.Refresh}}, &struct{}{}) // or it runs out by itself
		}
	}
	c, err := p.store.add(e.Issuer, t.Username, t.secrets())
	if err == nil {
		err = setHelper(ctx, e.Issuer)
	}
	if err != nil {
		call(ctx, http.MethodPost, e.Revoke, "", url.Values{"token": {t.Refresh}}, &struct{}{})
		return err
	}
	fmt.Fprintf(p.out, "Signed in to %s as %s. Git can use your repos there now.\n", short(c.URL), clean(c.Username))
	if c.Vault == "file" {
		fmt.Fprintf(p.out, "There is no keychain here, so the sign-in is in %s, which only you can read.\n", p.store.file)
	}
	return nil
}

func helperKey(base string) string { return "credential." + base + ".helper" }

// setHelper makes Git ask this program, and only this one, about a Cast. Other
// helpers would keep tokens that stop working within the hour.
func setHelper(ctx context.Context, base string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := helperCommand(exe)
	if _, err := git(ctx, "config", "--global", "--replace-all", helperKey(base), ""); err != nil {
		return fmt.Errorf("could not change the settings of Git: %w", err)
	}
	if _, err := git(ctx, "config", "--global", "--add", helperKey(base), cmd); err != nil {
		return fmt.Errorf("could not change the settings of Git: %w", err)
	}
	return nil
}

// helperCommand is what Git hands to a shell, followed by get, store or erase.
// The program can move, for example with npm when the version of Node changes,
// so the one on the PATH stands in for it.
func helperCommand(exe string) string {
	return "!p='" + strings.ReplaceAll(filepath.ToSlash(exe), "'", `'\''`) + `'; [ -x "$p" ] || p=outcast; "$p" credential`
}

// hasBrowser reports whether a browser on this machine can reach this program.
func hasBrowser() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	if os.Getenv("BROWSER") != "" || runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

func openBrowser(u string) error {
	var cmd *exec.Cmd
	switch b := os.Getenv("BROWSER"); {
	case b != "":
		cmd = exec.Command(b, u)
	case runtime.GOOS == "darwin":
		cmd = exec.Command("/usr/bin/open", u)
	case runtime.GOOS == "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func secret() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// byBrowser lets the browser on this machine answer to a port that only this
// machine can reach (RFC 8252).
func (p *program) byBrowser(ctx context.Context, e endpoints, req url.Values) (tokens, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return tokens{}, err
	}
	redirect := "http://" + ln.Addr().String() + "/callback"
	state, verifier := secret(), secret()
	sum := sha256.Sum256([]byte(verifier))
	req.Set("response_type", "code")
	req.Set("redirect_uri", redirect)
	req.Set("state", state)
	req.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	req.Set("code_challenge_method", "S256")

	type result struct {
		t   tokens
		err error
	}
	done := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/callback" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 || q.Get("iss") != e.Issuer {
			http.Error(w, "This is not the sign-in that outcast is waiting for.", http.StatusBadRequest)
			return
		}
		var res result
		if msg := q.Get("error"); msg != "" {
			res.err = oauthError(msg)
		} else {
			res.t, res.err = trade(ctx, e, "grant_type", "authorization_code", "code", q.Get("code"), "redirect_uri", redirect, "code_verifier", verifier)
		}
		if res.err != nil {
			http.Error(w, "This machine is not signed in. You can close this page.", http.StatusOK)
		} else {
			http.Redirect(w, r, e.Issuer+"/-/oauth/done", http.StatusSeeOther)
		}
		select {
		case done <- res:
		default: // a reload
		}
	})}
	go srv.Serve(ln)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx) // lets the browser have its answer
	}()

	to := e.Authorize + "?" + req.Encode()
	fmt.Fprintf(p.out, "Continue in your browser. If it did not open, go to:\n\n  %s\n\n", to)
	if err := openBrowser(to); err != nil {
		fmt.Fprintf(p.out, "It could not be opened (%v). Or run this again with -code.\n", err)
	}
	select {
	case r := <-done:
		return r.t, r.err
	case <-ctx.Done():
		return tokens{}, ctx.Err()
	}
}

// byCode has the person type a code in on a device that has a browser
// (RFC 8628).
func (p *program) byCode(ctx context.Context, e endpoints, req url.Values) (tokens, error) {
	var d struct {
		Device   string `json:"device_code"`
		User     string `json:"user_code"`
		URL      string `json:"verification_uri"`
		Interval int    `json:"interval"`
	}
	if err := call(ctx, http.MethodPost, e.Device, "", req, &d); err != nil {
		return tokens{}, err
	}
	if !strings.HasPrefix(d.URL, e.Issuer+"/") {
		return tokens{}, errors.New("the Cast sent an address that is not its own")
	}
	fmt.Fprintf(p.out, "On any device with a browser, open\n\n  %s\n\nand type in this code:\n\n  %s\n\nWaiting…\n", clean(d.URL), clean(d.User))
	wait := time.Duration(min(max(d.Interval, 1), 60)) * time.Second
	for {
		select {
		case <-ctx.Done():
			return tokens{}, ctx.Err()
		case <-time.After(wait):
		}
		t, err := trade(ctx, e, "grant_type", "urn:ietf:params:oauth:grant-type:device_code", "device_code", d.Device)
		var oe oauthError
		switch {
		case err == nil:
			return t, nil
		case errors.Is(err, oauthError("slow_down")):
			wait += 5 * time.Second
		case errors.Is(err, oauthError("authorization_pending")):
		case errors.As(err, &oe):
			return tokens{}, err
		} // anything else is the network, which may come back
	}
}

func (p *program) logout(ctx context.Context, args []string) error {
	fs := p.flags("logout", "logout [address]", "Signs this machine out of a Cast.")
	plain, _, err := parse(fs, args)
	if err != nil {
		return err
	}
	casts, err := p.store.list()
	if err != nil {
		return err
	}
	var c cast
	switch {
	case len(plain) > 1:
		fs.Usage()
		return quiet(2)
	case len(plain) == 1:
		base, err := address(plain[0])
		if err != nil {
			return err
		}
		var ok bool
		if c, ok, err = p.store.find(base); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("this machine is not signed in to %s", short(base))
		}
	case len(casts) == 0:
		return errors.New("this machine is not signed in anywhere")
	case len(casts) > 1:
		return errors.New("say which one: this machine is signed in to more than one Cast. \"outcast status\" lists them")
	default:
		c = casts[0]
	}
	unlock, err := p.store.lock()
	if err != nil {
		return err
	}
	defer unlock()
	var left error
	if x, err := p.store.secrets(c); err == nil && x.Refresh != "" {
		e, err := discover(ctx, c.URL)
		if err == nil {
			err = call(ctx, http.MethodPost, e.Revoke, "", url.Values{"token": {x.Refresh}}, &struct{}{})
		}
		left = err
	}
	if err := p.store.forget(c); err != nil {
		return err
	}
	git(ctx, "config", "--global", "--unset-all", helperKey(c.URL)) // fails if it is gone already
	fmt.Fprintf(p.out, "Signed out of %s.\n", short(c.URL))
	if left != nil {
		return fmt.Errorf("the Cast does not know yet, because of a problem: %v. Remove this machine in your settings there: %s/-/settings#machines", left, c.URL)
	}
	return nil
}
