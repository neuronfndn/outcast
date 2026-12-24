package config

import (
	"os"
	"path/filepath"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaultsWorkWithoutConfig(t *testing.T) {
	c, err := Load("", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.MailEnabled() || c.Secure() || !c.Local() || c.SSHPort() != "2222" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(f, []byte("public_url = \"https://a.example\"\nssh_addr = \":22\"\n[smtp]\nhost = \"m\"\nfrom = \"x@a.example\"\n"), 0o600)
	c, err := Load(f, env(map[string]string{"CAST_PUBLIC_URL": "https://b.example/"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://b.example" || c.Host() != "b.example" || c.SSHAddr != ":22" || !c.MailEnabled() {
		t.Fatalf("got %+v", c)
	}
}

func TestRejects(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"ip address":   {"CAST_PUBLIC_URL": "https://192.0.2.1"},
		"ipv6 address": {"CAST_PUBLIC_URL": "https://[::1]"},
		"plain http":   {"CAST_PUBLIC_URL": "http://git.example.com"},
		"path":         {"CAST_PUBLIC_URL": "https://git.example.com/x"},
		"bad bool":     {"CAST_DEV": "maybe"},
		"bad proxy":    {"CAST_TRUSTED_PROXIES": "nope"},
		"bad network":  {"CAST_WEBHOOK_NETWORKS": "10.0.0.1"},
		"autocert":     {"CAST_TLS_AUTOCERT": "true"},
	} {
		if _, err := Load("", env(m)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	f := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(f, []byte("typo = 1\n"), 0o600)
	if _, err := Load(f, env(nil)); err == nil {
		t.Error("unknown setting accepted")
	}
}
