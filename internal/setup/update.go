package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/neuronfndn/outcast/deploy"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/update"
)

const (
	unitDir = "/etc/systemd/system"
	oldFile = programFile + ".old"
	newFile = programFile + ".new"
)

// Units writes the systemd units of this version. An update has the new
// program do this.
func Units() error { return newMachine().putUnits() }

func (m *machine) putUnits() error {
	for name, b := range deploy.Units() {
		if err := m.put(filepath.Join(unitDir, name), 0o644, -1, b); err != nil {
			return err
		}
	}
	return nil
}

// Update installs the newest version. It runs as root, when the Cast asks or
// when somebody types "sudo cast update".
func Update(ctx context.Context, out io.Writer) error {
	return newMachine().update(ctx, newUI(strings.NewReader(""), out), update.Here())
}

// trouble is an error with words for the admin panel.
type trouble struct {
	text string
	err  error
}

func (t trouble) Error() string { return t.text + " " + t.err.Error() }
func (t trouble) Unwrap() error { return t.err }

func (m *machine) update(ctx context.Context, u *ui, src update.Source) error {
	if !m.server || !m.root {
		return errors.New("this needs root, on a Linux server with systemd: sudo cast update")
	}
	// First, or systemd would start this over and over. The folder belongs to
	// the user cast, and RemoveAll follows no links in it.
	if err := os.RemoveAll(m.path(update.RequestFile)); err != nil {
		return err
	}
	if a, err := os.Stat(m.self); err != nil {
		return err
	} else if b, err := os.Stat(m.path(programFile)); err != nil || !os.SameFile(a, b) {
		return fmt.Errorf("this only updates %s, so run that one", programFile)
	}
	if !src.Works() {
		return fmt.Errorf("%s was not made for updates. Install a release instead: sudo npx @outcasts/cast@latest setup --yes", src.Version)
	}
	if err := os.MkdirAll(m.path(update.StateDir), 0o755); err != nil {
		return err
	}
	l, err := os.OpenFile(m.path(update.StateDir+"/lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("an update is being installed already")
	}

	st := update.Status{State: update.Working, From: strings.TrimPrefix(src.Version, "v")}
	say := func(state, message string) error {
		st.State, st.Message, st.At = state, message, time.Now().UTC().Truncate(time.Second)
		b, err := json.Marshal(st)
		if err != nil {
			return err
		}
		return replace(m.path(update.StatusFile), 0o644, -1, strings.NewReader(string(b)))
	}
	err = m.updateTo(ctx, u, src, func(to string) error { st.To = to; return say(update.Working, "") })
	var t trouble
	switch {
	case errors.As(err, &t):
		return errors.Join(err, say(update.Failed, t.text))
	case err != nil:
		return errors.Join(err, say(update.Failed, "Something went wrong."))
	case st.To == "":
		u.ok("%s is the newest version.", st.From)
		return say(update.Nothing, "")
	}
	u.ok("This Cast now runs %s.", st.To)
	return say(update.Done, "")
}

func (m *machine) updateTo(ctx context.Context, u *ui, src update.Source, begin func(string) error) error {
	cfg, err := config.Load(m.path(configFile), func(string) string { return "" })
	if err != nil {
		return trouble{"The settings in " + configFile + " could not be read. Nothing was changed.", err}
	}
	look, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r, err := src.Latest(look)
	if err != nil {
		return trouble{"The newest version could not be looked up, or is not signed as it should be. Nothing was changed.", err}
	}
	if r == nil {
		return nil
	}
	if err := begin(r.Version); err != nil {
		return err
	}
	u.say("Getting %s …", r.Version)
	defer os.Remove(m.path(newFile))
	if err := m.fetch(ctx, src, r); err != nil {
		return trouble{"The new version could not be downloaded, or does not run here. Nothing was changed.", err}
	}

	// From here on, being stopped halfway would be worse than going on.
	ctx = context.WithoutCancel(ctx)
	before, err := m.readUnits()
	if err != nil {
		return err
	}
	u.say("Installing it …")
	if err := m.systemctl(ctx, "stop", "cast"); err != nil {
		return trouble{"The Cast could not be stopped. Nothing was changed.", errors.Join(err, m.systemctl(ctx, "start", "cast"))}
	}
	err = m.snapshot(ctx, programFile, "save")
	if err == nil {
		err = m.keepOld()
	}
	if err != nil {
		return trouble{"The data could not be saved before the update, maybe because the disk is full. Nothing was changed.", errors.Join(err, m.systemctl(ctx, "start", "cast"))}
	}
	if err := m.swap(ctx, cfg); err != nil {
		u.warn("%s does not work here: %v", r.Version, err)
		if berr := m.goBack(ctx, cfg, before); berr != nil {
			return trouble{"The new version did not start, and neither did the one before. The server log says why: journalctl -u cast", errors.Join(err, berr)}
		}
		return trouble{"The new version did not start, so the one before is back, with its data. The server log says why: journalctl -u cast -u cast-update", err}
	}
	// It works, so what is left over does no harm if it stays.
	if err := m.snapshot(ctx, programFile, "drop"); err != nil {
		u.warn("The copy of the database stays: %v", err)
	}
	return nil
}

func (m *machine) systemctl(ctx context.Context, args ...string) error {
	_, err := m.run(ctx, "systemctl", args...)
	return err
}

// snapshot runs as the user cast. Root must not touch files in a folder that
// somebody else could have filled with links.
func (m *machine) snapshot(ctx context.Context, program, do string) error {
	_, err := m.run(ctx, "runuser", "-u", "cast", "--", program, "snapshot", "-config", configFile, do)
	return err
}

// fetch downloads the program and tries it.
func (m *machine) fetch(ctx context.Context, src update.Source, r *update.Release) error {
	if free, err := m.space(filepath.Dir(programFile)); err != nil {
		return err
	} else if free < 2*uint64(r.Files[src.System].Size) {
		return errors.New("there is too little room on the disk")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	p := m.path(newFile)
	if err := os.RemoveAll(p); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = src.Program(ctx, r, f)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Chmod(p, 0o755); err != nil {
		return err
	}
	out, err := m.run(ctx, newFile, "version")
	if err != nil {
		return err
	}
	if out = strings.TrimSpace(out); out != "cast v"+r.Version {
		return fmt.Errorf("it says that it is %.60q", out)
	}
	return nil
}

func (m *machine) readUnits() (map[string][]byte, error) {
	out := map[string][]byte{}
	for name := range deploy.Units() {
		b, err := os.ReadFile(m.path(filepath.Join(unitDir, name)))
		if errors.Is(err, os.ErrNotExist) {
			continue // installed by hand, without the helper
		} else if err != nil {
			return nil, err
		}
		out[name] = b
	}
	return out, nil
}

func (m *machine) keepOld() error {
	if err := os.RemoveAll(m.path(oldFile)); err != nil {
		return err
	}
	return os.Link(m.path(programFile), m.path(oldFile))
}

func (m *machine) swap(ctx context.Context, cfg *config.Config) error {
	if err := os.Rename(m.path(newFile), m.path(programFile)); err != nil {
		return err
	}
	if _, err := m.run(ctx, programFile, "units"); err != nil {
		return err
	}
	return m.up(ctx, cfg)
}

// goBack undoes swap. The data goes first: if the power fails in between, the
// new program can still read the old data, but not the other way round.
func (m *machine) goBack(ctx context.Context, cfg *config.Config, units map[string][]byte) error {
	if err := m.systemctl(ctx, "stop", "cast"); err != nil {
		return err
	}
	if err := m.snapshot(ctx, oldFile, "back"); err != nil {
		return err
	}
	if err := os.Rename(m.path(oldFile), m.path(programFile)); err != nil {
		return err
	}
	for name, b := range units {
		if err := replace(m.path(filepath.Join(unitDir, name)), 0o644, -1, strings.NewReader(string(b))); err != nil {
			return err
		}
	}
	return m.up(ctx, cfg)
}

// up starts the Cast and waits until it answers and stays up. Changing a large
// database can take minutes.
func (m *machine) up(ctx context.Context, cfg *config.Config) error {
	restarts := func() string {
		n, _ := m.run(ctx, "systemctl", "show", "-p", "NRestarts", "--value", "cast")
		return strings.TrimSpace(n)
	}
	if err := m.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	before := restarts() // systemd goes on counting where the other version stopped
	if err := m.systemctl(ctx, "start", "cast"); err != nil {
		return err
	}
	end := time.Now().Add(10 * m.wait)
	good := 0
	for time.Now().Before(end) {
		if n := restarts(); n != before && n != "" && n != "0" {
			return errors.New("it stops right after it starts")
		}
		state, _ := m.run(ctx, "systemctl", "is-active", "cast")
		if strings.TrimSpace(state) == "active" && m.answers(ctx, cfg, true) == nil {
			if good++; good == 5 {
				return nil
			}
		} else {
			good = 0
		}
		time.Sleep(m.wait / 90)
	}
	return errors.New("it does not answer")
}
