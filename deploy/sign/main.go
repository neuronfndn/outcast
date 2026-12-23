// Command sign signs the packages in bin/release, so that Casts accept them as
// updates. It has ssh-keygen do it, which asks for the passphrase of the key.
//
//	go run ./deploy/sign 0.1.1 ~/.ssh/outcast-release
package main

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/update"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: sign <version> <private key>")
		os.Exit(2)
	}
	if err := run(strings.TrimPrefix(os.Args[1], "v"), os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func run(version, key string) error {
	changes, err := os.ReadFile("CHANGES.md")
	if err != nil {
		return err
	}
	r := update.Release{Program: "cast", Version: version, Date: time.Now().UTC().Truncate(time.Second), Notes: notes(string(changes), version), Files: map[string]update.File{}}
	if len(r.Notes) == 0 {
		return fmt.Errorf("CHANGES.md has no list under \"## %s\"", version)
	}
	for system, pkg := range update.Packages {
		p := filepath.Join("bin/release/npm", pkg, "cast")
		info, err := buildinfo.ReadFile(p)
		if err != nil {
			return err
		}
		if info.Main.Version != "v"+version {
			return fmt.Errorf("%s says that it is %s; build the clean tag v%s", p, info.Main.Version, version)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		r.Files[system] = update.File{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
	}
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}
	sig, err := sign(text, key)
	if err != nil {
		return err
	}
	signed := update.Signed{Release: string(text), Signature: sig}
	if _, err := signed.Open(update.Here().Key); err != nil {
		return fmt.Errorf("no Cast would accept this: %w; is internal/update/release.pub the public half of %s?", err, key)
	}
	for _, pkg := range update.Packages {
		if err := add(filepath.Join("bin/release/npm", pkg, "package.json"), signed); err != nil {
			return err
		}
	}
	fmt.Println("Signed", version, "with", len(r.Notes), "notes.")
	return nil
}

func sign(text []byte, key string) (string, error) {
	dir, err := os.MkdirTemp("", "outcast-sign-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	f := filepath.Join(dir, "release")
	if err := os.WriteFile(f, text, 0o600); err != nil {
		return "", err
	}
	cmd := exec.Command("ssh-keygen", "-q", "-Y", "sign", "-f", key, "-n", update.Namespace, f)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("ssh-keygen: %w", err)
	}
	sig, err := os.ReadFile(f + ".sig")
	return string(sig), err
}

func add(file string, s update.Signed) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var p map[string]any
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if p["name"] == nil {
		return errors.New(file + " is not a package")
	}
	p["outcast"] = s
	if b, err = json.MarshalIndent(p, "", "  "); err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o644)
}

// notes are the points of a list under the heading of a version.
func notes(changes, version string) (out []string) {
	_, part, ok := strings.Cut("\n"+changes, "\n## "+version+"\n")
	if !ok {
		return nil
	}
	part, _, _ = strings.Cut(part, "\n## ")
	for l := range strings.Lines(part) {
		l = strings.TrimRight(l, "\n")
		if t, ok := strings.CutPrefix(l, "- "); ok {
			out = append(out, strings.TrimSpace(t))
		} else if t := strings.TrimSpace(l); t != "" && len(out) > 0 {
			out[len(out)-1] += " " + t
		}
	}
	return out
}
