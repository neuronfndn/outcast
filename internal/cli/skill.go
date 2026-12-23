package cli

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// skill tells coding agents how to use Outcast.
//
//go:embed skill.md
var skill []byte

// skillMark is in every version of the file, so that no other one is replaced.
var skillMark = []byte(`<!-- Written by "outcast skill install"`)

const skillUsage = `Usage: outcast skill <command>

Teaches coding agents how to use Outcast, with a skill: a text file that they
read when they need it.

Commands:
  install    Put it where Claude Code, Codex and others look, in your home folder
  remove     Take it away again
  show       Print it, for agents that look somewhere else

An installed skill is renewed by itself after an update of this program.
`

// skillFiles are the places where agents look: Claude Code has its own, others
// share one.
func skillFiles() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	if claude == "" {
		claude = filepath.Join(home, ".claude")
	}
	var files []string
	for _, dir := range []string{claude, filepath.Join(home, ".agents")} {
		files = append(files, filepath.Join(dir, "skills", "outcast", "SKILL.md"))
	}
	return files, nil
}

// readSkill returns nil if there is no skill, and an error if it is not ours.
func readSkill(file string) ([]byte, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !bytes.Contains(b, skillMark) {
		err = fmt.Errorf("%s is there already and is not from this program, so it was left alone", file)
	}
	return b, err
}

func writeSkill(file string) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".skill-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(skill)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}

func (p *program) skill(_ context.Context, args []string) error {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if len(args) > 0 {
		fmt.Fprint(p.err, skillUsage)
		return quiet(2)
	}
	switch cmd {
	case "show":
		_, err := p.out.Write(skill)
		return err
	case "install", "remove":
	case "", "help", "-h", "--help":
		fmt.Fprint(p.out, skillUsage)
		return nil
	default:
		return fmt.Errorf("there is no command %q\n\n%s", "skill "+cmd, skillUsage)
	}
	files, err := skillFiles()
	if err != nil {
		return err
	}
	var errs []error
	for _, file := range files {
		had, err := readSkill(file)
		switch {
		case err != nil:
		case cmd == "install":
			if err = os.MkdirAll(filepath.Dir(file), 0o755); err == nil {
				err = writeSkill(file)
			}
			if err == nil {
				fmt.Fprintln(p.out, "Installed", file)
			}
		case had != nil:
			if err = os.Remove(file); err == nil {
				os.Remove(filepath.Dir(file)) // stays if there is something else in it
				fmt.Fprintln(p.out, "Removed", file)
			}
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// renewSkill replaces installed skills of another version. It is a courtesy, so
// no command fails because of it.
func renewSkill() {
	files, err := skillFiles()
	if err != nil {
		return
	}
	for _, file := range files {
		if had, err := readSkill(file); err == nil && had != nil && !bytes.Equal(had, skill) {
			writeSkill(file)
		}
	}
}
