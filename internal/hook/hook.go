// Package hook connects Git hooks to the running server. Git starts a small
// shell script, which starts "outcast hook <name>", which asks the server over
// a Unix socket.
package hook

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const (
	EnvBinary = "OUTCAST_BIN"
	EnvSocket = "OUTCAST_HOOK_SOCKET"
	EnvToken  = "OUTCAST_HOOK_TOKEN"

	Pre  = "pre-receive"
	Post = "post-receive"

	MaxRequest = 8 << 20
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
}

type Response struct {
	Error string
}

// Run is the client side: "outcast hook <name>".
func Run(name string, stdin io.Reader, getenv func(string) string) error {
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
	if res.Error != "" {
		return errors.New(res.Error)
	}
	return nil
}
