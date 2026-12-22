// Package gitproc runs the system git as subprocesses.
package gitproc

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

// MinVersion is the oldest supported git. It is what Ubuntu 24.04 ships and
// covers `git merge-tree --write-tree --merge-base`.
var MinVersion = Version{2, 43}

type Version struct{ Major, Minor int }

func (v Version) String() string { return fmt.Sprintf("%d.%d", v.Major, v.Minor) }

func (v Version) Less(o Version) bool {
	return v.Major < o.Major || v.Major == o.Major && v.Minor < o.Minor
}

var versionRE = regexp.MustCompile(`^git version (\d+)\.(\d+)`)

func parseVersion(s string) (Version, error) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, fmt.Errorf("cannot read git version from %q", s)
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	return Version{major, minor}, errors.Join(err1, err2)
}

// Find locates git and checks that it is new enough.
func Find(ctx context.Context) (path string, v Version, err error) {
	path, err = exec.LookPath("git")
	if err != nil {
		return "", v, fmt.Errorf("git is not installed or not in PATH; Outcast needs git %s or newer", MinVersion)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return "", v, fmt.Errorf("run %s version: %w", path, err)
	}
	if v, err = parseVersion(string(out)); err != nil {
		return "", v, err
	}
	if v.Less(MinVersion) {
		return "", v, fmt.Errorf("%s is git %s; Outcast needs git %s or newer", path, v, MinVersion)
	}
	return path, v, nil
}
