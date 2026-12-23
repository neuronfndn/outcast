package setup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

var errStopped = errors.New("stopped, and nothing was changed")

// ui asks questions in a terminal. Without one it still works, line by line.
type ui struct {
	in    io.Reader
	out   io.Writer
	term  *os.File // nil without a terminal that can move the cursor
	color bool
}

func newUI(in io.Reader, out io.Writer) *ui {
	u := &ui{in: in, out: out}
	i, ok1 := in.(*os.File)
	o, ok2 := out.(*os.File)
	if ok1 && ok2 && term.IsTerminal(int(i.Fd())) && term.IsTerminal(int(o.Fd())) && os.Getenv("TERM") != "dumb" {
		u.term, u.color = i, os.Getenv("NO_COLOR") == ""
	}
	return u
}

func (u *ui) style(code, s string) string {
	if !u.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *ui) bold(s string) string        { return u.style("1", s) }
func (u *ui) dim(s string) string         { return u.style("2", s) }
func (u *ui) say(format string, a ...any) { fmt.Fprintf(u.out, "  "+format+"\n", a...) }
func (u *ui) ok(format string, a ...any)  { u.mark("32", "✓", format, a...) }
func (u *ui) warn(format string, a ...any) {
	u.mark("33", "!", format, a...)
}
func (u *ui) mark(color, sign, format string, a ...any) {
	fmt.Fprintf(u.out, "  %s %s\n", u.style(color, sign), strings.ReplaceAll(fmt.Sprintf(format, a...), "\n", "\n    "))
}

func (u *ui) title(n int, s, hint string) {
	fmt.Fprintf(u.out, "\n%s %s\n", u.bold(strconv.Itoa(n)), u.bold(s))
	if hint != "" {
		u.say("%s", u.dim(hint))
	}
}

// key reads one byte. Nothing is read ahead, since the next question may need
// the terminal in another mode.
func (u *ui) key() (byte, error) {
	var b [1]byte
	if _, err := io.ReadFull(u.in, b[:]); err != nil {
		return 0, errStopped
	}
	return b[0], nil
}

func (u *ui) line() (string, error) {
	var s []byte
	for {
		b, err := u.key()
		if err != nil && len(s) == 0 {
			return "", err
		}
		if err != nil || b == '\n' {
			return strings.TrimSpace(string(s)), nil
		}
		if len(s) < 1000 {
			s = append(s, b)
		}
	}
}

// ask repeats until check accepts the answer. Enter alone takes def.
func (u *ui) ask(label, def string, check func(string) (string, error)) (string, error) {
	for {
		fmt.Fprintf(u.out, "  %s ", u.bold(label))
		if def != "" {
			fmt.Fprint(u.out, u.dim("["+def+"] "))
		}
		s, err := u.line()
		if err != nil {
			fmt.Fprintln(u.out)
			return "", err
		}
		if s == "" {
			s = def
		}
		if s, err = check(s); err == nil {
			return s, nil
		} else if errors.Is(err, errStopped) {
			return "", err
		}
		u.warn("%v", err)
	}
}

func (u *ui) confirm(question string, def bool) (bool, error) {
	d := "y"
	if !def {
		d = "n"
	}
	s, err := u.ask(question+" (y/n)", d, func(s string) (string, error) {
		switch strings.ToLower(s) {
		case "y", "yes":
			return "y", nil
		case "n", "no":
			return "n", nil
		}
		return "", errors.New("type y or n")
	})
	return s == "y", err
}

// raw runs f while every key arrives at once and unseen.
func (u *ui) raw(f func() error) error {
	old, err := term.MakeRaw(int(u.term.Fd()))
	if err != nil {
		return err
	}
	defer term.Restore(int(u.term.Fd()), old)
	return f()
}

const (
	ctrlC     = 3
	ctrlD     = 4
	backspace = 8
	escape    = 27
	del       = 127
)

func (u *ui) secret(label string) (string, error) {
	fmt.Fprintf(u.out, "  %s ", u.bold(label))
	if u.term == nil {
		return u.line()
	}
	var s []byte
	err := u.raw(func() error {
		for {
			b, err := u.key()
			switch {
			case err != nil || b == ctrlC || b == ctrlD:
				return errStopped
			case b == '\r' || b == '\n':
				return nil
			case b == backspace || b == del:
				s = s[:max(0, len(s)-1)]
			case b >= ' ' && len(s) < 1000:
				s = append(s, b)
			}
		}
	})
	fmt.Fprintln(u.out)
	return string(s), err
}

// choose lets one of a few options be picked with the arrow keys, or by number.
// Each option should fit on one line.
func (u *ui) choose(def int, options []string) (int, error) {
	fits := u.term != nil
	if fits {
		w, _, err := term.GetSize(int(u.term.Fd()))
		for _, o := range options {
			fits = fits && err == nil && len([]rune(o))+5 < w
		}
	}
	if !fits {
		for i, o := range options {
			u.say("%d  %s", i+1, o)
		}
		s, err := u.ask("Number", strconv.Itoa(def+1), func(s string) (string, error) {
			if n, err := strconv.Atoi(s); err != nil || n < 1 || n > len(options) {
				return "", fmt.Errorf("type a number from 1 to %d", len(options))
			}
			return s, nil
		})
		n, _ := strconv.Atoi(s)
		return n - 1, err
	}
	at := def
	draw := func() {
		for i, o := range options {
			if i == at {
				fmt.Fprintf(u.out, "\r\x1b[K  %s %s\r\n", u.style("36", "›"), u.bold(o))
			} else {
				fmt.Fprintf(u.out, "\r\x1b[K    %s\r\n", o)
			}
		}
	}
	err := u.raw(func() error {
		draw()
		for {
			b, err := u.key()
			if err != nil {
				return err
			}
			switch {
			case b == ctrlC || b == ctrlD || b == 'q':
				return errStopped
			case b == '\r' || b == '\n':
				return nil
			case b == 'k':
				at = max(0, at-1)
			case b == 'j':
				at = min(len(options)-1, at+1)
			case b >= '1' && int(b-'1') < len(options):
				at = int(b - '1')
			case b == escape: // an arrow is ESC [ A or ESC O A
				if b, err = u.key(); err != nil || b != '[' && b != 'O' {
					continue
				}
				if b, err = u.key(); err != nil {
					return err
				}
				if b == 'A' {
					at = max(0, at-1)
				} else if b == 'B' {
					at = min(len(options)-1, at+1)
				}
			}
			fmt.Fprintf(u.out, "\x1b[%dA", len(options))
			draw()
		}
	})
	return at, err
}
