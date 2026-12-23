// Package setup turns a fresh server into a running Cast with a few questions.
// Everything that the admin panel can change is left to the admin panel.
package setup

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/neuronfndn/outcast/internal/config"
	castmail "github.com/neuronfndn/outcast/internal/mail"
)

const (
	configFile  = "/etc/cast.toml"
	unitFile    = unitDir + "/cast.service"
	programFile = "/usr/local/bin/cast"
	dataDir     = "/var/lib/cast"

	byOutcast = "outcast"
	byProxy   = "proxy"
)

const about = `Usage: cast setup [options]

Sets up a Cast on this server: asks for its address, how HTTPS should work and
whether to send email, then installs and starts it. Run it again to change
these. On other computers it offers a Cast to try things out with.

Options, to answer without being asked:

`

type answers struct {
	host  string // with a port only if it is not 443
	https string
	smtp  *config.SMTP // nil: leave as it is
	quiet bool         // --yes
}

// Run asks and installs. If the answer is to try Outcast on this computer, it
// returns the config to run with instead.
func Run(ctx context.Context, args []string, in io.Reader, out io.Writer) (*config.Config, error) {
	return newMachine().setup(ctx, args, newUI(in, out))
}

func (m *machine) setup(ctx context.Context, args []string, u *ui) (*config.Config, error) {
	fs := flag.NewFlagSet("cast setup", flag.ContinueOnError)
	fs.SetOutput(u.out)
	fs.Usage = func() { fmt.Fprint(u.out, about); fs.PrintDefaults() }
	address := fs.String("address", "", "the domain people will use, such as cast.example.com")
	https := fs.String("https", "", `"outcast" to get certificates from Let's Encrypt, which accepts their terms, or "proxy"`)
	var s config.SMTP
	fs.StringVar(&s.Host, "smtp-host", "", "mail server; its password comes from CAST_SMTP_PASSWORD")
	fs.IntVar(&s.Port, "smtp-port", 587, "port of the mail server")
	fs.StringVar(&s.Username, "smtp-user", "", "user name for the mail server")
	fs.StringVar(&s.From, "smtp-from", "", "address that mail comes from")
	yes := fs.Bool("yes", false, "ask nothing; what is not given keeps its value or the usual one")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil, nil
	} else if err != nil {
		return nil, errors.New("see: cast setup -h")
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	fmt.Fprintf(u.out, "\n%s\n\n", u.bold("★ Let's set up your Cast."))
	if !m.server {
		if *yes {
			return nil, errors.New("this needs a Linux server with systemd")
		}
		return m.try(u, "This computer can't run a Cast for others: that takes a Linux server with systemd.")
	}
	if !m.root {
		if *yes {
			return nil, errors.New("this needs root: sudo cast setup")
		}
		return m.try(u, "To set up this server, run it as root: sudo "+m.self+" setup")
	}

	old, err := m.readConfig()
	if err != nil {
		return nil, err
	}
	installGit, err := m.look(ctx, u, old)
	if err != nil {
		return nil, err
	}

	a := answers{quiet: *yes}
	if a.host, err = m.askAddress(ctx, u, old, *address, *yes); err != nil {
		return nil, err
	}
	if a.https, err = m.askHTTPS(u, old, a.host, *https, *yes); err != nil {
		return nil, err
	}
	if s.Host != "" {
		s.Password = os.Getenv("CAST_SMTP_PASSWORD")
		a.smtp = &s
	} else if !*yes {
		if a.smtp, err = m.askMail(ctx, u, old, a.host); err != nil {
			return nil, err
		}
	}

	file, cfg, err := m.newConfig(old, a)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(u.out)
	u.say("%s", u.bold("I'll now:"))
	if installGit != nil {
		u.say("- install Git (%s)", strings.Join(installGit, " "))
	}
	if !m.hasUser() {
		u.say(`- create the system user "cast"`)
	}
	u.say("- write %s, and put the program in %s", configFile, programFile)
	u.say("- start your Cast now, and whenever this server starts")
	u.say("- let admins update it from the admin panel")
	if !*yes {
		if ok, err := u.confirm("Go ahead?", true); err != nil {
			return nil, err
		} else if !ok {
			return nil, errStopped
		}
	}
	fmt.Fprintln(u.out)
	return nil, m.install(ctx, u, installGit, file, cfg)
}

// try offers a Cast that only this computer can reach. It needs no setup.
func (m *machine) try(u *ui, why string) (*config.Config, error) {
	u.say("%s", why)
	fmt.Fprintln(u.out)
	u.say("You can try Outcast here instead. Only this computer can reach it.")
	if ok, err := u.confirm("Start it?", true); err != nil {
		return nil, err
	} else if !ok {
		return nil, errStopped
	}
	port, ssh := m.freePort("127.0.0.1", 8080), m.freePort("127.0.0.1", 2222)
	env := map[string]string{
		"CAST_PUBLIC_URL": "http://localhost:" + port, "CAST_HTTP_ADDR": "127.0.0.1:" + port, "CAST_SSH_ADDR": "127.0.0.1:" + ssh, "CAST_LOG_LEVEL": "warn",
	}
	cfg, err := config.Load("", func(k string) string { return env[k] })
	if err != nil {
		return nil, err
	}
	u.say("Everything is kept in %s. Ctrl-C stops it, and \"cast setup\" starts it again.", cfg.DataDir)
	return cfg, nil
}

// readConfig returns the settings there are, as they are written.
func (m *machine) readConfig() (map[string]any, error) {
	old := map[string]any{}
	if _, err := toml.DecodeFile(m.path(configFile), &old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("cannot read %s, so nothing was changed: %w", configFile, err)
	}
	return old, nil
}

func text(m map[string]any, key string) string { s, _ := m[key].(string); return s }
func table(m map[string]any, key string) map[string]any {
	t, _ := m[key].(map[string]any)
	return t
}

// look checks the machine. It returns the command that installs Git, if needed.
func (m *machine) look(ctx context.Context, u *ui, old map[string]any) ([]string, error) {
	var good []string
	var install []string
	if v, err := m.git(ctx); err == nil {
		good = append(good, "Git "+v)
	} else if install = m.gitInstaller(); install == nil || m.hasGit() {
		return nil, err // too old, or no idea how to get it
	}
	dir := dataDir
	if d := text(old, "data_dir"); d != "" {
		dir = d
	}
	if free, err := m.space(dir); err == nil {
		if free < 2<<30 {
			u.warn("Only %.1f GB of disk space is free. Repos and their backups need more.", float64(free)/(1<<30))
		} else {
			good = append(good, fmt.Sprintf("%d GB free", free>>30))
		}
	}
	u.ok("This server is fine: %s.", strings.Join(append([]string{"Linux with systemd"}, good...), ", "))
	if len(old) > 0 {
		u.say("There is a Cast here already. Enter keeps what it has.")
	}
	return install, nil
}

func (m *machine) askAddress(ctx context.Context, u *ui, old map[string]any, given string, yes bool) (string, error) {
	before := ""
	if p, err := url.Parse(text(old, "public_url")); err == nil && p.Scheme == "https" {
		before = p.Host
	}
	if given != "" || yes {
		if given == "" {
			given = before
		}
		host, err := cleanHost(given)
		if err != nil {
			return "", fmt.Errorf("--address: %w", err)
		}
		m.checkDNS(ctx, u, host)
		return host, nil
	}
	u.title(1, "What address will people use?", "Choose with care: passkeys stop working if it changes.")
	return u.ask("Domain:", before, func(s string) (string, error) {
		host, err := cleanHost(s)
		if err != nil {
			return "", err
		}
		if before != "" && hostname(host) != hostname(before) {
			u.warn("Passkeys made at %s will not work at %s.\nPeople need a recovery code to get back in.", hostname(before), hostname(host))
			if ok, err := u.confirm("Change it anyway?", false); err != nil {
				return "", err
			} else if !ok {
				return "", errors.New("then type the address again")
			}
		}
		if !m.checkDNS(ctx, u, host) {
			if ok, err := u.confirm("Use it anyway?", true); err != nil {
				return "", err
			} else if !ok {
				return "", errors.New("then type another address")
			}
		}
		return host, nil
	})
}

func hostname(host string) string { h, _, _ := strings.Cut(host, ":"); return h }

// cleanHost accepts what people paste and returns the host, with its port if
// that is not the usual one.
func cleanHost(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", errors.New("type a domain, such as cast.example.com")
	}
	if strings.HasPrefix(s, "http://") {
		s = "https://" + strings.TrimPrefix(s, "http://")
	} else if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(strings.TrimRight(s, "/"))
	if err != nil || u.Scheme != "https" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", errors.New("that is not a domain; it should look like cast.example.com")
	}
	h, port := strings.TrimSuffix(u.Hostname(), "."), u.Port()
	if _, err := netip.ParseAddr(h); err == nil {
		return "", errors.New("passkeys need a domain, not an IP address")
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return "", errors.New("other people cannot reach localhost")
	}
	labels := strings.Split(h, ".")
	good := len(labels) > 1 && len(h) <= 253
	for _, l := range labels {
		good = good && l != "" && len(l) <= 63 && l[0] != '-' && l[len(l)-1] != '-' &&
			strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
	}
	if !good {
		return "", errors.New("that is not a domain; it should look like cast.example.com. For other scripts, use the form that starts with xn--")
	}
	if port == "" || port == "443" {
		return h, nil
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", errors.New("that port does not exist")
	}
	return net.JoinHostPort(h, port), nil
}

// checkDNS says where the domain points, and reports whether that looks right.
func (m *machine) checkDNS(ctx context.Context, u *ui, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	h := hostname(host)
	addrs, err := m.lookup(ctx, h)
	if err != nil || len(addrs) == 0 {
		u.warn("%s does not point anywhere yet. Where you manage the domain, add an\nA record with the public IP address of this server. It can take a while to work.", h)
		return false
	}
	public := false
	for _, own := range m.ownIPs() {
		for _, a := range addrs {
			if a.Unmap() == own.Unmap() {
				u.ok("%s points to this server.", h)
				return true
			}
		}
		public = public || own.IsGlobalUnicast() && !own.IsPrivate()
	}
	if !public { // usual in clouds: the server does not know its own address
		u.say("%s points to %s. Make sure that this is the address of this server.", h, addrs[0])
		return true
	}
	u.warn("%s points to %s, which is not this server.\nThat is only right if something in front passes it on.", h, addrs[0])
	return false
}

func (m *machine) askHTTPS(u *ui, old map[string]any, host, given string, yes bool) (string, error) {
	_, port, hasPort := strings.Cut(host, ":")
	had, _ := table(old, "tls")["autocert"].(bool)
	free := had || m.portFree("", 443)
	def := byOutcast
	if hasPort || !free || len(old) > 0 && !had {
		def = byProxy
	}
	switch given {
	case "":
		if yes {
			given = def
		}
	case byOutcast, byProxy:
	default:
		return "", errors.New("--https must be outcast or proxy")
	}
	if given == byOutcast && hasPort {
		return "", fmt.Errorf("only a proxy can do HTTPS on port %s, so use --https proxy", port)
	}
	if given == byOutcast && !free {
		return "", errors.New("something else uses port 443; use --https proxy, or stop it first")
	}
	if given != "" {
		return given, nil
	}
	u.title(2, "How should HTTPS work?", "")
	if hasPort {
		u.say("Your address has a port, so a proxy in front has to do it.")
		return byProxy, nil
	}
	if !free {
		u.say("Something else already uses port 443, so that has to pass visitors on to Outcast.")
		if ok, err := u.confirm("Is it a proxy or web server that you can change?", true); err != nil {
			return "", err
		} else if !ok {
			return "", errors.New("then stop what uses port 443 first, and run this again. This shows it: ss -ltnp 'sport = :443'")
		}
		return byProxy, nil
	}
	u.say("%s", u.dim("With the first one you accept the terms of Let's Encrypt."))
	at := 0
	if def == byProxy {
		at = 1
	}
	n, err := u.choose(at, []string{"Outcast does it (easiest)", "I have a proxy, such as Caddy or nginx"})
	return []string{byOutcast, byProxy}[n], err
}

func (m *machine) askMail(ctx context.Context, u *ui, old map[string]any, host string) (*config.SMTP, error) {
	had := text(table(old, "smtp"), "host")
	u.title(3, "Set up email?", "Only for recovery links and confirming addresses. You can add it later.")
	options := []string{"Skip it", "Yes"}
	if had != "" {
		options = []string{"Keep " + had, "Change it", "Turn it off"}
	}
	n, err := u.choose(0, options)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	if n == 2 {
		return &config.SMTP{}, nil
	}
	var s config.SMTP
	for {
		plain := func(s string) (string, error) {
			if s == "" || strings.ContainsAny(s, " \t/@") {
				return "", errors.New("type a name such as smtp.example.com")
			}
			return s, nil
		}
		if s.Host, err = u.ask("Mail server:", first(s.Host, had), plain); err != nil {
			return nil, err
		}
		port, err := u.ask("Port:", strconv.Itoa(first(s.Port, 587)), func(s string) (string, error) {
			if n, err := strconv.Atoi(s); err != nil || n < 1 || n > 65535 {
				return "", errors.New("type a port, usually 587 or 465")
			}
			return s, nil
		})
		if err != nil {
			return nil, err
		}
		s.Port, _ = strconv.Atoi(port)
		anything := func(s string) (string, error) { return s, nil }
		if s.Username, err = u.ask("User name:", s.Username, anything); err != nil {
			return nil, err
		}
		if s.Username != "" {
			if s.Password, err = u.secret("Password (not shown):"); err != nil {
				return nil, err
			}
		}
		if s.From, err = u.ask("Mail comes from:", first(s.From, "cast@"+hostname(host)), castmail.Address); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = m.mailCheck(ctx, s)
		cancel()
		if err == nil {
			u.ok("%s accepts this.", s.Host)
			return &s, nil
		}
		u.warn("That did not work: %v", err)
		n, err := u.choose(0, []string{"Try again", "Use it anyway", "Skip email"})
		if err != nil {
			return nil, err
		}
		if n == 1 {
			return &s, nil
		} else if n == 2 {
			return nil, nil
		}
	}
}

func first[T comparable](a, b T) T {
	var zero T
	if a != zero {
		return a
	}
	return b
}

// newConfig puts the answers into the settings there are, leaves the others
// alone, and makes sure that a Cast would start with the result.
func (m *machine) newConfig(old map[string]any, a answers) ([]byte, *config.Config, error) {
	n := map[string]any{"data_dir": dataDir}
	for k, v := range old {
		n[k] = v
	}
	n["public_url"] = "https://" + a.host
	sub := func(key string) map[string]any {
		t := map[string]any{}
		for k, v := range table(old, key) {
			t[k] = v
		}
		return t
	}
	tls := sub("tls")
	_, port, _ := net.SplitHostPort(text(old, "http_addr"))
	if a.https == byOutcast {
		tls["autocert"] = true
		if port != "443" {
			n["http_addr"] = ":443"
		}
	} else {
		delete(tls, "autocert")
		if port == "" || port == "443" {
			n["http_addr"] = "127.0.0.1:" + m.freePort("127.0.0.1", 8080)
		}
	}
	if n["tls"] = tls; len(tls) == 0 {
		delete(n, "tls")
	}
	if text(old, "ssh_addr") == "" {
		n["ssh_addr"] = ":" + m.freePort("", 2222)
	}
	if a.smtp != nil {
		if a.smtp.Host == "" {
			delete(n, "smtp")
		} else {
			if _, err := mail.ParseAddress(a.smtp.From); err != nil {
				return nil, nil, errors.New("--smtp-from must be an email address")
			}
			t := map[string]any{"host": a.smtp.Host, "port": a.smtp.Port, "from": a.smtp.From}
			if a.smtp.Username != "" {
				t["username"], t["password"] = a.smtp.Username, a.smtp.Password
			}
			n["smtp"] = t
		}
	}
	var b bytes.Buffer
	b.WriteString("# Written by \"cast setup\". Run it again to change this, or edit it and then\n# run: systemctl restart cast\n\n")
	enc := toml.NewEncoder(&b)
	enc.Indent = ""
	if err := enc.Encode(n); err != nil {
		return nil, nil, err
	}

	dir, err := os.MkdirTemp("", "cast-setup-") // only for this user
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	try := filepath.Join(dir, "cast.toml")
	if err := os.WriteFile(try, b.Bytes(), 0o600); err != nil {
		return nil, nil, err
	}
	cfg, err := config.Load(try, func(string) string { return "" })
	if err != nil {
		return nil, nil, fmt.Errorf("the settings do not work, so nothing was changed: %w", err)
	}
	return b.Bytes(), cfg, nil
}
