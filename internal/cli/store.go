package cli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// cast is a server that this machine is signed in to. It holds no secrets.
type cast struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Vault    string `json:"vault"` // where the secrets are: "system" or "file"
}

// secrets are the tokens for one Cast.
type secrets struct {
	Refresh string    `json:"refresh"`
	Access  string    `json:"access,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
}

// vault keeps secrets, by the address of a Cast.
type vault interface {
	get(url string) (string, error) // fs.ErrNotExist if there is none
	set(url, secret string) error
	remove(url string) error
}

type store struct {
	dir    string
	system vault // nil when the system has none, or it is turned off
	file   vault
}

func openStore() (*store, error) {
	dir := os.Getenv("OUTCAST_CONFIG_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, "outcast")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &store{dir: dir, file: fileVault(filepath.Join(dir, "logins.json"))}
	if os.Getenv("OUTCAST_KEYCHAIN") != "off" {
		s.system = systemVault(dir)
	}
	return s, nil
}

func (s *store) casts() string { return filepath.Join(s.dir, "casts.json") }

func (s *store) list() ([]cast, error) {
	var out []cast
	err := readJSON(s.casts(), &out)
	return out, err
}

func (s *store) find(url string) (cast, bool, error) {
	list, err := s.list()
	i := slices.IndexFunc(list, func(c cast) bool { return c.URL == url })
	if err != nil || i < 0 {
		return cast{}, false, err
	}
	return list[i], true, nil
}

func (s *store) vault(c cast) (vault, error) {
	if c.Vault == "file" {
		return s.file, nil
	}
	if s.system == nil {
		return nil, errors.New("the sign-in is in the keychain of this system, which is not available now")
	}
	return s.system, nil
}

func (s *store) secrets(c cast) (secrets, error) {
	var x secrets
	v, err := s.vault(c)
	if err != nil {
		return x, err
	}
	raw, err := v.get(c.URL)
	if err != nil {
		return x, err
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return x, err
	}
	return x, json.Unmarshal(b, &x)
}

func (s *store) save(c cast, x secrets) error {
	v, err := s.vault(c)
	if err != nil {
		return err
	}
	return put(v, c.URL, x)
}

func put(v vault, url string, x secrets) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	raw := base64.StdEncoding.EncodeToString(b) // nothing to quote for any tool
	if err := v.set(url, raw); err != nil {
		return err
	}
	if got, err := v.get(url); err != nil || got != raw {
		return errors.Join(errors.New("the sign-in could not be stored"), err)
	}
	return nil
}

// add remembers a new sign-in, in the system's keychain if that works.
func (s *store) add(url, username string, x secrets) (cast, error) {
	c := cast{URL: url, Username: username, Vault: "file"}
	if s.system != nil && put(s.system, url, x) == nil {
		c.Vault = "system"
	} else if err := put(s.file, url, x); err != nil {
		return c, err
	}
	return c, s.change(func(list []cast) []cast {
		return append(slices.DeleteFunc(list, func(o cast) bool { return o.URL == url }), c)
	})
}

func (s *store) forget(c cast) error {
	v, err := s.vault(c)
	if err == nil {
		err = v.remove(c.URL)
	}
	return errors.Join(err, s.change(func(list []cast) []cast {
		return slices.DeleteFunc(list, func(o cast) bool { return o.URL == c.URL })
	}))
}

func (s *store) change(fn func([]cast) []cast) error {
	list, err := s.list()
	if err != nil {
		return err
	}
	return writeJSON(s.casts(), fn(list))
}

// lock keeps two Git commands from renewing the same sign-in at once.
func (s *store) lock() (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil // closing unlocks
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s is damaged: %w", path, err)
	}
	return nil
}

// writeJSON replaces a file as a whole, readable only by its owner.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// fileVault is a file that only its owner can read.
type fileVault string

func (f fileVault) all() (map[string]string, error) {
	m := map[string]string{}
	return m, readJSON(string(f), &m)
}

func (f fileVault) get(url string) (string, error) {
	m, err := f.all()
	if err != nil {
		return "", err
	}
	if m[url] == "" {
		return "", fs.ErrNotExist
	}
	return m[url], nil
}

func (f fileVault) set(url, secret string) error {
	m, err := f.all()
	if err != nil {
		return err
	}
	m[url] = secret
	return writeJSON(string(f), m)
}

func (f fileVault) remove(url string) error {
	m, err := f.all()
	if err != nil {
		return err
	}
	delete(m, url)
	return writeJSON(string(f), m)
}
