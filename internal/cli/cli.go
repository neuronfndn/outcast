// Package cli is the outcast program, which people run on their own machines.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/neuronfndn/outcast/internal/version"
)

const usage = `Usage: outcast <command>

Commands:
  login <address>    Sign this machine in to a Cast, such as cast.example.com
  logout [address]   Sign it out again
  status             Show where this machine is signed in
  push               Push this branch and open a push request for it
  outport            Take everything you have on a Cast with you, in one file
  skill              Teach coding agents how to use Outcast
  version            Show which version this is

"outcast <command> -h" shows the options of a command. Git itself works as
always: after a login, clone, pull and push need no password.
`

type program struct {
	in       io.Reader
	out, err io.Writer
	store    *store
}

// quiet is a failure that was already explained.
type quiet int

func (quiet) Error() string { return "" }

// Main runs one command and returns the exit code.
func Main(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	err := run(ctx, args, in, out, errOut)
	var q quiet
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, &q):
		return int(q)
	case ctx.Err() != nil:
		fmt.Fprintln(errOut, "outcast: stopped")
	default:
		fmt.Fprintln(errOut, "outcast:", err)
	}
	return 1
}

func run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	cmd := "help"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}
	if cmd == "version" || cmd == "--version" {
		fmt.Fprintln(out, "outcast", version.String())
		return nil
	}
	cmds := map[string]func(*program, context.Context, []string) error{
		"login": (*program).login, "logout": (*program).logout, "status": (*program).status, "push": (*program).push, "outport": (*program).outport, "skill": (*program).skill,
		"credential": (*program).credential, // for Git
	}
	f := cmds[cmd]
	if f == nil {
		return fmt.Errorf("there is no command %q\n\n%s", cmd, usage)
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	if cmd != "credential" && cmd != "skill" { // Git waits for the first
		renewSkill()
	}
	return f(&program{in: in, out: out, err: errOut, store: st}, ctx, args)
}

// flags makes a flag set whose help shows how to call the command.
func (p *program) flags(name, call, about string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(p.err)
	fs.Usage = func() {
		fmt.Fprintf(p.err, "Usage: outcast %s\n\n%s\n\n", call, about)
		fs.PrintDefaults()
	}
	return fs
}

// parse also takes flags that come after other arguments. What follows "--" is
// returned separately.
func parse(fs *flag.FlagSet, args []string) (plain, rest []string, err error) {
	for i, a := range args {
		if a == "--" {
			args, rest = args[:i], args[i+1:]
			break
		}
	}
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, nil, err
			}
			return nil, nil, quiet(2)
		}
		if fs.NArg() == 0 {
			return plain, rest, nil
		}
		plain, args = append(plain, fs.Arg(0)), fs.Args()[1:]
	}
}

// clean makes text from a server safe to print.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s[:min(len(s), 300)])
}

func (p *program) status(ctx context.Context, args []string) error {
	fs := p.flags("status", "status", "Shows where this machine is signed in.")
	if _, _, err := parse(fs, args); err != nil {
		return err
	}
	casts, err := p.store.list()
	if err != nil {
		return err
	}
	if len(casts) == 0 {
		fmt.Fprintln(p.out, "This machine is not signed in anywhere. Start with: outcast login <address>")
		return nil
	}
	bad := false
	for _, c := range casts {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		me, err := p.whoami(ctx, c)
		cancel()
		if err != nil {
			bad = true
			fmt.Fprintf(p.out, "%s: %v\n", short(c.URL), err)
			continue
		}
		what := "read and push"
		if me.Scope == scopeRead {
			what = "read only"
		}
		fmt.Fprintf(p.out, "%s: signed in as %s on “%s”, %s\n", short(c.URL), clean(me.Username), clean(me.Machine), what)
	}
	if bad {
		return quiet(1)
	}
	return nil
}

// git runs Git and returns what it prints, without the final newline.
func git(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	return strings.TrimRight(string(out), "\r\n"), err
}
