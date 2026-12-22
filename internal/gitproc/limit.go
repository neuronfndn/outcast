package gitproc

import (
	"container/list"
	"context"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/fail"
)

// Class separates work that packs or walks objects from cheap requests, so
// that listing refs stays quick while clones are queued.
type Class int

const (
	Heavy Class = iota
	Light
	Background // maintenance: takes a heavy slot, but only when nobody waits
)

// Limits are read again for every process, so admins can change them live.
type Limits struct {
	Procs, PerRepo, Queue int
	Wait, Run             time.Duration
}

const lightFactor = 4 // light processes allowed per heavy one

type Stats struct{ Heavy, Light, Waiting int }

type waiter struct {
	repo  string
	class Class
	ready chan struct{}
}

type limiter struct {
	mu      sync.Mutex
	limits  func() Limits
	heavy   int
	light   int
	perRepo map[string]int // heavy only
	waiting *list.List     // of *waiter, oldest first
}

func newLimiter(limits func() Limits) *limiter {
	return &limiter{limits: limits, perRepo: map[string]int{}, waiting: list.New()}
}

func (l *limiter) stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Stats{l.heavy, l.light, l.waiting.Len()}
}

func (l *limiter) fits(w *waiter, lim Limits) bool {
	if w.class == Light {
		return l.light < lim.Procs*lightFactor
	}
	return l.heavy < lim.Procs && l.perRepo[w.repo] < lim.PerRepo
}

func (l *limiter) take(w *waiter) {
	if w.class == Light {
		l.light++
		return
	}
	l.heavy++
	l.perRepo[w.repo]++
}

// acquire waits for a slot. It fails with fail.ErrBusy when the queue is full or
// the wait is too long. Call the returned function when the process is gone.
func (l *limiter) acquire(ctx context.Context, repo string, class Class) (release func(), err error) {
	lim := l.limits()
	w := &waiter{repo, class, make(chan struct{})}
	l.mu.Lock()
	if l.fits(w, lim) && (class != Background || l.waiting.Len() == 0) && !l.sameWaiting(w) {
		l.take(w)
		l.mu.Unlock()
		return l.releaser(w), nil
	}
	if l.waiting.Len() >= lim.Queue {
		l.mu.Unlock()
		return nil, fail.ErrBusy
	}
	el := l.waiting.PushBack(w)
	l.mu.Unlock()

	t := time.NewTimer(lim.Wait)
	defer t.Stop()
	select {
	case <-w.ready:
		return l.releaser(w), nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-t.C:
		err = fail.ErrBusy
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-w.ready: // granted while giving up
		l.put(w)
	default:
		l.waiting.Remove(el)
	}
	return nil, err
}

// sameWaiting keeps newcomers from overtaking queued requests of their kind.
func (l *limiter) sameWaiting(w *waiter) bool {
	for e := l.waiting.Front(); e != nil; e = e.Next() {
		o := e.Value.(*waiter)
		if (o.class == Light) == (w.class == Light) && o.repo == w.repo {
			return true
		}
	}
	return false
}

func (l *limiter) releaser(w *waiter) func() {
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.put(w)
	})
}

// put frees a slot and starts whoever fits now, oldest first and background
// work last. A repo at its own limit does not hold up other repos.
func (l *limiter) put(w *waiter) {
	if w.class == Light {
		l.light--
	} else {
		l.heavy--
		if l.perRepo[w.repo]--; l.perRepo[w.repo] == 0 {
			delete(l.perRepo, w.repo)
		}
	}
	lim := l.limits()
	for _, background := range []bool{false, true} {
		for e := l.waiting.Front(); e != nil; {
			next, o := e.Next(), e.Value.(*waiter)
			if (o.class == Background) == background && l.fits(o, lim) {
				l.take(o)
				l.waiting.Remove(e)
				close(o.ready)
			}
			e = next
		}
	}
}
