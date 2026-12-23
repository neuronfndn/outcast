package gitproc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	killGrace = 5 * time.Second
	niceness  = 10
)

// Runner starts git processes within limits.
type Runner struct {
	git string
	env []string // the whole environment: nothing is inherited
	lim *limiter
	log *slog.Logger
}

func NewRunner(git string, env []string, limits func() Limits, log *slog.Logger) *Runner {
	return &Runner{git: git, env: env, lim: newLimiter(limits), log: log}
}

func (r *Runner) Stats() Stats { return r.lim.stats() }

type Cmd struct {
	Repo   string // for the per-repo limit
	Class  Class
	Dir    string
	Args   []string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
}

// ExitError is a git process that ran and failed.
type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("git exited with %d: %s", e.Code, strings.TrimSpace(e.Stderr))
}

// Run runs git and waits until its whole process group is gone. When ctx ends
// the group gets SIGTERM, so git can remove its lock files, then SIGKILL.
func (r *Runner) Run(ctx context.Context, c Cmd) error {
	release, err := r.lim.acquire(ctx, c.Repo, c.Class)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.lim.limits().Run)
	defer cancel()

	cmd := exec.Command(r.git, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = append(append([]string{}, r.env...), c.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = killGrace // stop waiting for output once git has exited
	stderr := &tail{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = c.Stdout, stderr
	var in io.WriteCloser
	if c.Stdin != nil {
		if in, err = cmd.StdinPipe(); err != nil {
			return err
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if c.Class == Heavy || c.Class == Background {
		// Clones may take all of a small server, but pages go first.
		if err := syscall.Setpriority(syscall.PRIO_PGRP, cmd.Process.Pid, niceness); err != nil && !errors.Is(err, syscall.ESRCH) {
			r.log.Debug("lower the priority of git", "err", err)
		}
	}
	if in != nil {
		// Not waited for: a network client may keep its side open for longer.
		go func() { io.Copy(in, c.Stdin); in.Close() }()
	}
	exited := make(chan struct{})
	killed := make(chan struct{})
	go func() {
		defer close(killed)
		select {
		case <-exited:
			return
		case <-ctx.Done():
		}
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		t := time.NewTimer(killGrace)
		defer t.Stop()
		select {
		case <-exited:
		case <-t.C:
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}()
	err = cmd.Wait()
	close(exited)
	<-killed
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // helpers that outlived git

	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &ExitError{Code: ee.ExitCode(), Stderr: stderr.String()}
	}
	return err
}

// Output runs git and returns what it prints, up to max bytes.
func (r *Runner) Output(ctx context.Context, max int, c Cmd) ([]byte, error) {
	out := &capped{max: max}
	c.Stdout = out
	if err := r.Run(ctx, c); err != nil {
		if out.over {
			return nil, ErrTooLarge
		}
		return nil, err
	}
	return out.b.Bytes(), nil
}

var ErrTooLarge = errors.New("git output is too large")

type capped struct {
	b    bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.b.Len()+len(p) > c.max {
		c.over = true
		return 0, ErrTooLarge
	}
	return c.b.Write(p)
}

// tail keeps the end of a stream.
type tail struct {
	b   []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte{}, t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }
