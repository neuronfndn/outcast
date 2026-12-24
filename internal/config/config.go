// Package config loads what a Cast needs to boot. Everything else is a
// setting stored in SQLite and changed from the admin panel.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/neuronfndn/outcast/internal/update"
)

type Config struct {
	DataDir        string   `toml:"data_dir"`
	BackupDir      string   `toml:"backup_dir"` // "backups" in DataDir if empty
	PublicURL      string   `toml:"public_url"`
	HTTPAddr       string   `toml:"http_addr"`
	SSHAddr        string   `toml:"ssh_addr"`
	SSHPublicPort  int      `toml:"ssh_public_port"`
	TrustedProxies []string `toml:"trusted_proxies"`
	HookNetworks   []string `toml:"webhook_networks"`    // webhooks may go there, besides the public internet
	CastNetworks   []string `toml:"federation_networks"` // the same for other Casts
	LogFormat      string   `toml:"log_format"`
	LogLevel       string   `toml:"log_level"`
	Dev            bool     `toml:"dev"`
	TLS            TLS      `toml:"tls"`
	SMTP           SMTP     `toml:"smtp"`

	Updates update.Source `toml:"-"` // only tests change it

	url     *url.URL
	proxies []netip.Prefix
	hooks   []netip.Prefix
	casts   []netip.Prefix
}

type TLS struct {
	Autocert bool   `toml:"autocert"`
	Email    string `toml:"email"`
}

type SMTP struct {
	Host     string `toml:"host"`
	Port     int    `toml:"port"`
	Username string `toml:"username"`
	Password string `toml:"password"`
	From     string `toml:"from"`
}

func defaults() Config {
	dir := "cast-data"
	if home, err := os.UserHomeDir(); err == nil {
		dir = filepath.Join(home, ".cast")
	}
	return Config{
		DataDir:        dir,
		PublicURL:      "http://localhost:8080",
		HTTPAddr:       "127.0.0.1:8080",
		SSHAddr:        ":2222",
		TrustedProxies: []string{"127.0.0.0/8", "::1/128"},
		LogFormat:      "text",
		LogLevel:       "info",
		SMTP:           SMTP{Port: 587},
		Updates:        update.Here(),
	}
}

// Load reads path if it is not empty, then applies CAST_* overrides.
func Load(path string, getenv func(string) string) (*Config, error) {
	c := defaults()
	if path != "" {
		md, err := toml.DecodeFile(path, &c)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("config file %s does not exist", path)
			}
			return nil, fmt.Errorf("config file %s: %w", path, err)
		}
		if extra := md.Undecoded(); len(extra) > 0 {
			return nil, fmt.Errorf("config file %s: unknown setting %q", path, extra[0].String())
		}
	}
	if err := c.applyEnv(getenv); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyEnv(getenv func(string) string) error {
	str := map[string]*string{
		"CAST_DATA_DIR":      &c.DataDir,
		"CAST_BACKUP_DIR":    &c.BackupDir,
		"CAST_PUBLIC_URL":    &c.PublicURL,
		"CAST_HTTP_ADDR":     &c.HTTPAddr,
		"CAST_SSH_ADDR":      &c.SSHAddr,
		"CAST_LOG_FORMAT":    &c.LogFormat,
		"CAST_LOG_LEVEL":     &c.LogLevel,
		"CAST_TLS_EMAIL":     &c.TLS.Email,
		"CAST_SMTP_HOST":     &c.SMTP.Host,
		"CAST_SMTP_USERNAME": &c.SMTP.Username,
		"CAST_SMTP_PASSWORD": &c.SMTP.Password,
		"CAST_SMTP_FROM":     &c.SMTP.From,
	}
	for k, p := range str {
		if v := getenv(k); v != "" {
			*p = v
		}
	}
	for k, p := range map[string]*bool{"CAST_DEV": &c.Dev, "CAST_TLS_AUTOCERT": &c.TLS.Autocert} {
		if v := getenv(k); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s must be true or false", k)
			}
			*p = b
		}
	}
	for k, p := range map[string]*int{"CAST_SMTP_PORT": &c.SMTP.Port, "CAST_SSH_PUBLIC_PORT": &c.SSHPublicPort} {
		if v := getenv(k); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s must be a number", k)
			}
			*p = n
		}
	}
	if v := getenv("CAST_TRUSTED_PROXIES"); v != "" {
		c.TrustedProxies = strings.Split(v, ",")
	}
	if v := getenv("CAST_WEBHOOK_NETWORKS"); v != "" {
		c.HookNetworks = strings.Split(v, ",")
	}
	if v := getenv("CAST_FEDERATION_NETWORKS"); v != "" {
		c.CastNetworks = strings.Split(v, ",")
	}
	return nil
}

func (c *Config) validate() error {
	if c.DataDir == "" {
		return errors.New("data_dir must not be empty")
	}
	dir, err := filepath.Abs(c.DataDir)
	if err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	c.DataDir = dir
	if c.BackupDir == "" {
		c.BackupDir = filepath.Join(dir, "backups")
	} else if c.BackupDir, err = filepath.Abs(c.BackupDir); err != nil {
		return fmt.Errorf("backup_dir: %w", err)
	}

	u, err := url.Parse(strings.TrimSuffix(c.PublicURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("public_url %q must look like https://git.example.com", c.PublicURL)
	}
	host := u.Hostname()
	// Browsers refuse passkeys on IP addresses and on plain HTTP other than localhost.
	if _, err := netip.ParseAddr(host); err == nil {
		return fmt.Errorf("public_url %q uses an IP address, but passkeys need a domain name", c.PublicURL)
	}
	if u.Scheme == "http" && !isLocalhost(host) {
		return fmt.Errorf("public_url %q must use https: passkeys only work over plain http on localhost", c.PublicURL)
	}
	c.url, c.PublicURL = u, u.String()

	if c.TLS.Autocert && u.Scheme != "https" {
		return errors.New("tls.autocert needs an https public_url")
	}
	for _, a := range []struct{ name, v string }{{"http_addr", c.HTTPAddr}, {"ssh_addr", c.SSHAddr}} {
		if _, _, err := net.SplitHostPort(a.v); err != nil {
			return fmt.Errorf("%s %q must look like host:port", a.name, a.v)
		}
	}
	if c.proxies, err = networks("trusted_proxies", c.TrustedProxies); err != nil {
		return err
	}
	if c.hooks, err = networks("webhook_networks", c.HookNetworks); err != nil {
		return err
	}
	if c.casts, err = networks("federation_networks", c.CastNetworks); err != nil {
		return err
	}
	if c.LogFormat != "text" && c.LogFormat != "json" {
		return errors.New("log_format must be text or json")
	}
	if c.SMTP.Host != "" && c.SMTP.From == "" {
		return errors.New("smtp.from is required when smtp.host is set")
	}
	return nil
}

func networks(name string, list []string) (out []netip.Prefix, err error) {
	for _, s := range list {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a CIDR range", name, s)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func isLocalhost(h string) bool { return h == "localhost" || strings.HasSuffix(h, ".localhost") }

func (c *Config) URL() *url.URL           { return c.url }
func (c *Config) Host() string            { return c.url.Hostname() }
func (c *Config) Secure() bool            { return c.url.Scheme == "https" }
func (c *Config) Local() bool             { return isLocalhost(c.url.Hostname()) }
func (c *Config) Proxies() []netip.Prefix { return c.proxies }

// WebhookNetworks are private networks that webhooks may reach.
func (c *Config) WebhookNetworks() []netip.Prefix { return c.hooks }

// FederationNetworks are private networks where other Casts can be.
func (c *Config) FederationNetworks() []netip.Prefix { return c.casts }

// MailEnabled reports whether email features should be offered. In
// development, mail goes to the log.
func (c *Config) MailEnabled() bool { return c.SMTP.Host != "" || c.Dev }

// SSHPort is the port users see in clone URLs.
func (c *Config) SSHPort() string {
	if c.SSHPublicPort != 0 {
		return strconv.Itoa(c.SSHPublicPort)
	}
	_, port, _ := net.SplitHostPort(c.SSHAddr)
	return port
}
