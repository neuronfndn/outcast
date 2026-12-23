//go:build unix && !darwin

package cli

import (
	"io/fs"
	"os/exec"
	"strings"
)

// secretTool is the command of libsecret, which reaches the keyrings of GNOME,
// KDE and others.
type secretTool string

func systemVault(string) vault {
	path, err := exec.LookPath("secret-tool")
	if err != nil {
		return nil
	}
	return secretTool(path)
}

func (t secretTool) get(url string) (string, error) {
	out, err := exec.Command(string(t), "lookup", "service", "outcast", "cast", url).Output()
	if err != nil || len(out) == 0 {
		return "", fs.ErrNotExist
	}
	return strings.TrimSpace(string(out)), nil
}

func (t secretTool) set(url, secret string) error {
	cmd := exec.Command(string(t), "store", "--label=Outcast: "+short(url), "service", "outcast", "cast", url)
	cmd.Stdin = strings.NewReader(secret)
	return cmd.Run()
}

func (t secretTool) remove(url string) error {
	return exec.Command(string(t), "clear", "service", "outcast", "cast", url).Run()
}
