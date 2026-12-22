package gitproc

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/fail"
)

func limits(procs, perRepo, queue int) func() Limits {
	return func() Limits { return Limits{procs, perRepo, queue, 10 * time.Second, 10 * time.Second} }
}

// sh stands in for git, so tests can control what the process does.
func sh(l func() Limits) *Runner {
	return NewRunner("/bin/sh", []string{"PATH=/bin:/usr/bin"}, l, slog.New(slog.DiscardHandler))
}

func TestCancelKillsGroup(t *testing.T) {
	r := sh(limits(4, 4, 4))
	f := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- r.Run(ctx, Cmd{Args: []string{"-c", `sleep 100 & echo $! > "$1.tmp"; mv "$1.tmp" "$1"; wait`, "sh", f}})
	}()
	var pid int
	for range 500 {
		if b, err := os.ReadFile(f); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("child never started")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	for range 200 {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			if s := r.Stats(); s != (Stats{}) {
				t.Fatalf("slots leaked: %+v", s)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("grandchild survived")
}

func TestStdinHeldOpen(t *testing.T) {
	pr, pw, _ := os.Pipe()
	defer pw.Close()
	start := time.Now()
	if err := sh(limits(1, 1, 1)).Run(t.Context(), Cmd{Args: []string{"-c", "exit 0"}, Stdin: pr}); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("waited for the client to close its side")
	}
}

func TestExitErrorAndCap(t *testing.T) {
	r := sh(limits(1, 1, 1))
	var ee *ExitError
	if err := r.Run(t.Context(), Cmd{Args: []string{"-c", "echo no >&2; exit 3"}}); !errors.As(err, &ee) || ee.Code != 3 || ee.Stderr != "no\n" {
		t.Errorf("got %v", err)
	}
	if _, err := r.Output(t.Context(), 10, Cmd{Args: []string{"-c", "echo 12345678901234567890; exit 1"}}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("got %v", err)
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(limits(3, 2, 100))
	var cur, peak atomic.Int32
	var repoCur [3]atomic.Int32
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			repo := i % 3
			rel, err := l.acquire(t.Context(), strconv.Itoa(repo), Heavy)
			if err != nil {
				t.Error(err)
				return
			}
			n := cur.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			if repoCur[repo].Add(1) > 2 {
				t.Error("per-repo limit exceeded")
			}
			time.Sleep(time.Millisecond)
			repoCur[repo].Add(-1)
			cur.Add(-1)
			rel()
			rel() // releasing twice is harmless
		})
	}
	wg.Wait()
	if peak.Load() > 3 {
		t.Errorf("peak %d", peak.Load())
	}
	if s := l.stats(); s != (Stats{}) || len(l.perRepo) != 0 {
		t.Errorf("leaked: %+v", s)
	}
}

func TestLimiterQueueAndPriority(t *testing.T) {
	l := newLimiter(limits(1, 1, 2))
	hold, _ := l.acquire(t.Context(), "a", Heavy)
	if rel, err := l.acquire(t.Context(), "a", Light); err != nil {
		t.Error("light work waited for heavy work")
	} else {
		rel()
	}
	order := make(chan string, 2)
	start := func(name string, c Class) {
		go func() {
			rel, err := l.acquire(t.Context(), name, c)
			if err != nil {
				t.Error(err)
				return
			}
			order <- name
			rel()
		}()
	}
	waitFor := func(n int) {
		for l.stats().Waiting != n {
			time.Sleep(time.Millisecond)
		}
	}
	start("maintenance", Background)
	waitFor(1)
	start("clone", Heavy)
	waitFor(2)
	if _, err := l.acquire(t.Context(), "b", Heavy); !errors.Is(err, fail.ErrBusy) {
		t.Errorf("full queue: %v", err)
	}
	hold()
	if a, b := <-order, <-order; a != "clone" || b != "maintenance" {
		t.Errorf("order %s, %s", a, b)
	}

	// Giving up leaves the queue.
	hold, _ = l.acquire(t.Context(), "a", Heavy)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := l.acquire(ctx, "a", Heavy); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	hold()
	if s := l.stats(); s != (Stats{}) {
		t.Errorf("leaked: %+v", s)
	}
}
