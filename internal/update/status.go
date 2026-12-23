package update

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The Cast cannot change its own program. It leaves a file for a helper that
// runs as root, which "cast setup" installs, and reads what became of it.
const (
	RequestFile = "/run/cast/update"
	StateDir    = "/var/lib/cast-update"
	StatusFile  = StateDir + "/status.json"
	HelperFile  = "/etc/systemd/system/cast-update.path"
)

const (
	Working = "working"
	Done    = "done"
	Failed  = "failed"
	Nothing = "nothing" // there was no newer version
)

// Status is what the helper did last.
type Status struct {
	State   string    `json:"state"`
	From    string    `json:"from"` // versions without a v
	To      string    `json:"to"`
	At      time.Time `json:"at"`
	Message string    `json:"message"` // for the admin, if it failed
}

// Status returns nil if the helper never ran.
func (s Source) Status() (*Status, error) {
	b, err := os.ReadFile(filepath.Join(s.Root, StatusFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var st Status
	return &st, json.Unmarshal(b, &st)
}

// HasHelper reports whether something would act on Ask.
func (s Source) HasHelper() bool {
	_, err := os.Stat(filepath.Join(s.Root, HelperFile))
	if err == nil {
		_, err = os.Stat(filepath.Dir(filepath.Join(s.Root, RequestFile)))
	}
	return err == nil
}

// Ask has the helper install the newest version. It takes no other wishes.
func (s Source) Ask() error {
	return os.WriteFile(filepath.Join(s.Root, RequestFile), nil, 0o600)
}

// Asked reports whether the helper has not seen it yet.
func (s Source) Asked() bool {
	_, err := os.Lstat(filepath.Join(s.Root, RequestFile))
	return err == nil
}
