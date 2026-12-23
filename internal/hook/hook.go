// Package hook connects Git hooks to the running server. Git starts a small
// shell script, which starts "cast hook <name>", which asks the server over
// a Unix socket.
package hook

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	EnvBinary = "CAST_BIN"
	EnvSocket = "CAST_HOOK_SOCKET"
	EnvToken  = "CAST_HOOK_TOKEN"

	Pre  = "pre-receive"
	Post = "post-receive"

	MaxRequest = 8 << 20
	MaxOptions = 1000 // long descriptions take one for each line
)

// Script is the body of each hook file.
func Script(name string) string {
	return "#!/bin/sh\nexec \"$" + EnvBinary + "\" hook " + name + "\n"
}

type Update struct{ Old, New, Ref string }

type Request struct {
	Hook       string
	Token      string
	Quarantine string
	Updates    []Update
	Options    []string // from git push -o
}

type Response struct {
	Error string
	Note  string // for the person who pushes
}

// Run is the client side: "cast hook <name>".
func Run(name string, stdin io.Reader, out io.Writer, getenv func(string) string) error {
	if name != Pre && name != Post {
		return fmt.Errorf("unknown hook %q", name)
	}
	req := Request{Hook: name, Token: getenv(EnvToken), Quarantine: getenv("GIT_QUARANTINE_PATH")}
	if req.Token == "" || getenv(EnvSocket) == "" {
		return errors.New("this command is only for Git hooks started by the server")
	}
	sc := bufio.NewScanner(io.LimitReader(stdin, MaxRequest))
	for sc.Scan() {
		f := strings.SplitN(sc.Text(), " ", 3)
		if len(f) != 3 {
			return errors.New("unexpected input from git")
		}
		req.Updates = append(req.Updates, Update{f[0], f[1], f[2]})
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if n, _ := strconv.Atoi(getenv("GIT_PUSH_OPTION_COUNT")); n > MaxOptions {
		return fmt.Errorf("a push can have up to %d options", MaxOptions)
	} else {
		for i := range n {
			req.Options = append(req.Options, getenv("GIT_PUSH_OPTION_"+strconv.Itoa(i)))
		}
	}
	conn, err := net.DialTimeout("unix", getenv(EnvSocket), 10*time.Second)
	if err != nil {
		return errors.New("the server is not reachable")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Minute))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return errors.New("the server is not reachable")
	}
	var res Response
	if err := json.NewDecoder(conn).Decode(&res); err != nil {
		return errors.New("the server did not answer")
	}
	if res.Note != "" {
		fmt.Fprintln(out, res.Note)
	}
	if res.Error != "" {
		return errors.New(res.Error)
	}
	return nil
}
