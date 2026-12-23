package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
)

// keychain uses the tool that comes with macOS. Secrets go through its input,
// because other programs can see arguments.
type keychain struct{}

func systemVault(string) vault { return keychain{} }

const security = "/usr/bin/security"

func (keychain) get(url string) (string, error) {
	out, err := exec.Command(security, "find-generic-password", "-s", "outcast", "-a", url, "-w").Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 44 {
		return "", fs.ErrNotExist
	}
	return strings.TrimSpace(string(out)), err
}

func (keychain) set(url, secret string) error {
	cmd := exec.Command(security, "-i")
	// Neither value can hold a quote: see address and put.
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s outcast -l \"Outcast: %s\" -a \"%s\" -w \"%s\"\n", short(url), url, secret))
	return cmd.Run()
}

func (k keychain) remove(url string) error {
	if _, err := k.get(url); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return exec.Command(security, "delete-generic-password", "-s", "outcast", "-a", url).Run()
}
