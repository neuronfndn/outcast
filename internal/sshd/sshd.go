// Package sshd serves Git over SSH. It offers nothing else: no shell, no
// terminal, no forwarding.
package sshd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/ratelimit"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	handshakeTime = 20 * time.Second
	idleTime      = 2 * time.Minute // a connection that has not asked for anything
	writeTime     = 2 * time.Minute // a client that stopped reading
	pingEvery     = 30 * time.Second
	maxMissed     = 4 // unanswered pings before the client counts as gone
	maxConns      = 1000
	maxPerConn    = 8 // sessions at once on one connection
)

type Server struct {
	accounts *account.Service
	repos    *repo.Manager
	log      *slog.Logger
	allow    func(net.Addr) bool
	limit    *ratelimit.Limiter
	cfg      *ssh.ServerConfig
	slots    chan struct{}
}

// KeyFile is the name of the host key in the data directory.
const KeyFile = "ssh_host_ed25519_key"

// New loads or creates the host key in dir. limit applies to Git commands per
// user and is shared with HTTP.
func New(dir string, acc *account.Service, repos *repo.Manager, log *slog.Logger, limit *ratelimit.Limiter) (*Server, error) {
	key, err := hostKey(filepath.Join(dir, KeyFile))
	if err != nil {
		return nil, fmt.Errorf("SSH host key: %w", err)
	}
	conns := ratelimit.New(100, 200*time.Millisecond) // per address, before any crypto
	allow := func(a net.Addr) bool { return conns.Allow(ratelimit.NetKey(a)) }
	s := &Server{accounts: acc, repos: repos, log: log, allow: allow, limit: limit, slots: make(chan struct{}, maxConns)}
	s.cfg = &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-Outcast",
		MaxAuthTries:  10,
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if _, err := acc.UserForKey(context.Background(), k, false); err != nil {
				return nil, errors.New("unknown key")
			}
			return &ssh.Permissions{Extensions: map[string]string{"key": string(k.Marshal())}}, nil
		},
	}
	s.cfg.AddHostKey(key)
	return s, nil
}

func hostKey(path string) (ssh.Signer, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(priv, "outcast")
		if err != nil {
			return nil, err
		}
		b = pem.EncodeToMemory(block)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(b)
}

// Serve accepts connections until ln closes, then waits for running ones,
// which end when ctx does.
func (s *Server) Serve(ctx context.Context, ln net.Listener) {
	var conns sync.WaitGroup
	defer conns.Wait()
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		} else if err != nil {
			s.log.Error("ssh accept", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if !s.allow(c.RemoteAddr()) {
			c.Close()
			continue
		}
		select {
		case s.slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		conns.Go(func() {
			defer func() { <-s.slots }()
			s.serve(ctx, c)
		})
	}
}

// conn drops clients that stop reading.
type conn struct{ net.Conn }

func (c conn) Write(b []byte) (int, error) {
	c.SetWriteDeadline(time.Now().Add(writeTime))
	return c.Conn.Write(b)
}

func (s *Server) serve(ctx context.Context, raw net.Conn) {
	defer raw.Close()
	raw.SetReadDeadline(time.Now().Add(handshakeTime))
	sc, chans, reqs, err := ssh.NewServerConn(conn{raw}, s.cfg)
	if err != nil {
		s.log.Debug("ssh handshake", "err", err)
		return
	}
	defer sc.Close()
	raw.SetReadDeadline(time.Time{})
	go ssh.DiscardRequests(reqs)

	key, err := ssh.ParsePublicKey([]byte(sc.Permissions.Extensions["key"]))
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ctx, func() { sc.Close() })()

	// Room for every start and end, so sessions never block on it.
	busy := make(chan int, 2*maxPerConn)
	go watch(ctx, cancel, sc, busy)

	var sessions sync.WaitGroup
	slots := make(chan struct{}, maxPerConn)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "only Git is available here")
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			nc.Reject(ssh.ResourceShortage, "too many sessions")
			continue
		}
		ch, reqs, err := nc.Accept()
		if err != nil {
			<-slots
			continue
		}
		sessions.Go(func() {
			defer func() { <-slots }()
			select {
			case busy <- 1:
			case <-ctx.Done():
			}
			s.session(ctx, sc.User(), key, ch, reqs)
			select {
			case busy <- -1:
			case <-ctx.Done():
			}
		})
	}
	cancel() // the client is gone: stop its Git processes
	sessions.Wait()
}

// watch closes connections that are idle or whose client stopped answering.
// Waiting in the Git queue is neither: the client still answers pings.
func watch(ctx context.Context, cancel func(), sc *ssh.ServerConn, busy <-chan int) {
	idle := time.NewTimer(idleTime)
	defer idle.Stop()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	pong := make(chan error, 1)
	running, missed := 0, 0
	for {
		select {
		case <-ctx.Done():
			return
		case d := <-busy:
			if running += d; running == 0 {
				idle.Reset(idleTime)
			} else {
				idle.Stop()
			}
		case <-idle.C:
			cancel()
		case err := <-pong:
			if missed = 0; err != nil {
				cancel()
			}
		case <-ping.C:
			if missed++; missed == 1 {
				go func() {
					_, _, err := sc.SendRequest("keepalive@openssh.com", true, nil)
					pong <- err
				}()
			} else if missed > maxMissed {
				cancel()
			}
		}
	}
}

func (s *Server) session(ctx context.Context, username string, key ssh.PublicKey, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	protocol := ""
	start := time.NewTimer(idleTime)
	defer start.Stop()
	for {
		var req *ssh.Request
		select {
		case <-ctx.Done():
			return
		case <-start.C:
			return
		case r, ok := <-reqs:
			if !ok {
				return
			}
			req = r
		}
		switch req.Type {
		case "env":
			var kv struct{ Name, Value string }
			ok := ssh.Unmarshal(req.Payload, &kv) == nil && kv.Name == "GIT_PROTOCOL"
			if ok {
				protocol = kv.Value // the store checks it
			}
			req.Reply(ok, nil)
		case "shell":
			req.Reply(true, nil)
			io.WriteString(ch.Stderr(), "Your key works. This server only does Git, so there is no shell.\r\n")
			exit(ch, 0)
			return
		case "exec":
			var cmd struct{ Line string }
			if ssh.Unmarshal(req.Payload, &cmd) != nil {
				req.Reply(false, nil)
				return
			}
			req.Reply(true, nil)
			go ssh.DiscardRequests(reqs)
			exit(ch, s.exec(ctx, username, key, cmd.Line, protocol, ch))
			return
		default:
			req.Reply(false, nil)
		}
	}
}

func exit(ch ssh.Channel, code uint32) {
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
}

// parseCommand accepts exactly what git clients send: a service name and one
// path, optionally quoted. It is not a shell parser and never needs to be.
func parseCommand(line string) (svc repo.Service, owner, name string, ok bool) {
	cmd, arg, found := strings.Cut(line, " ")
	if !found {
		return "", "", "", false
	}
	if svc, ok = repo.ParseService(cmd); !ok {
		return "", "", "", false
	}
	if len(arg) >= 2 && arg[0] == '\'' && arg[len(arg)-1] == '\'' {
		arg = arg[1 : len(arg)-1]
	}
	owner, name, found = strings.Cut(strings.TrimPrefix(arg, "/"), "/")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
	if !found || owner == "" || name == "" || owner[0] == '-' || strings.ContainsAny(owner+name, "/'\"\\ \x00\r\n") {
		return "", "", "", false
	}
	return svc, owner, name, true
}

func (s *Server) exec(ctx context.Context, username string, key ssh.PublicKey, line, protocol string, ch ssh.Channel) uint32 {
	start := time.Now()
	svc, owner, name, ok := parseCommand(line)
	if !ok {
		io.WriteString(ch.Stderr(), "outcast: only git clone, fetch and push are supported\n")
		return 1
	}
	err := func() error {
		// Look the key up per command: it may have been removed since login.
		u, err := s.accounts.UserForKey(ctx, key, true)
		if err != nil {
			return err
		}
		if !s.limit.Allow(u.ID) {
			return fail.ErrBusy
		}
		if u, err = s.accounts.ActAs(ctx, u, username); err != nil {
			return err
		}
		a := repo.Actor{UserID: u.ID, Username: u.Username}
		r, err := s.repos.Find(ctx, a, owner, name, svc.Need())
		if err != nil {
			return err
		}
		return s.repos.Serve(ctx, a, r, svc, repo.Stream{In: ch, Out: ch, Protocol: protocol})
	}()
	s.log.Info("ssh", "service", string(svc), "ok", err == nil, "ms", time.Since(start).Milliseconds())
	if err == nil {
		return 0
	}
	msg := "something went wrong"
	var inv fail.Invalid
	switch {
	case errors.As(err, &inv):
		msg = inv.Error()
	case errors.Is(err, fail.ErrNotFound):
		msg = "repo not found"
	case errors.Is(err, fail.ErrForbidden):
		msg = "you do not have write access to this repo"
	case errors.Is(err, fail.ErrBusy):
		msg = "the server is busy, try again soon"
	default:
		if ctx.Err() == nil {
			s.log.Warn("git over ssh", "service", string(svc), "err", err)
		}
	}
	fmt.Fprintf(ch.Stderr(), "outcast: %s\n", msg)
	return 1
}
