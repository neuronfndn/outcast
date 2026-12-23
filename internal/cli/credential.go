package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// credential answers Git, as described in gitcredentials(7).
func (p *program) credential(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("this command is for Git")
	}
	in := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(p.in, 1<<20))
	for sc.Scan() && sc.Text() != "" {
		k, v, _ := strings.Cut(sc.Text(), "=")
		in[k] = v
	}
	if err := sc.Err(); err != nil {
		return err
	}
	base, err := address(in["protocol"] + "://" + in["host"])
	if err != nil {
		return nil // not a Cast, so nothing to say
	}
	c, ok, err := p.store.find(base)
	if err != nil {
		return err
	}
	switch args[0] {
	case "get":
		if !ok {
			return nil
		}
		x, err := p.access(ctx, c)
		if x.Access == "" || errors.Is(err, errSignedOut) {
			// Without quit, Git would ask for a password that does not exist.
			fmt.Fprintln(p.out, "quit=1")
			if errors.Is(err, errSignedOut) {
				err = fmt.Errorf("this machine is signed out of %s. Sign in with: outcast login %s", short(base), short(base))
			}
			return err
		}
		// A name in the address stays: it may be a bot of whoever signed in.
		fmt.Fprintf(p.out, "username=%s\npassword=%s\npassword_expiry_utc=%d\n", clean(cmp.Or(in["username"], c.Username)), x.Access, x.Expires.Unix())
		p.startAuto(c)
	case "erase":
		// The Cast refused this token, so the next command needs a new one.
		if !ok || in["password"] == "" {
			return nil
		}
		unlock, err := p.store.lock()
		if err != nil {
			return err
		}
		defer unlock()
		if x, err := p.store.secrets(c); err == nil && x.Access == in["password"] {
			x.Access = ""
			return p.store.save(c, x)
		}
	}
	return nil
}
