package events

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

type rec struct {
	mu   sync.Mutex
	name string
	fail int
	got  []string
	ch   chan struct{}
}

func (r *rec) Name() string { return r.name }
func (r *rec) Handle(_ context.Context, e Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail > 0 {
		r.fail--
		return errors.New("boom")
	}
	r.got = append(r.got, e.Type)
	r.ch <- struct{}{}
	return nil
}

func TestDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	emit := func(typ string, fail error) {
		err := d.Tx(ctx, func(q *dbq.Queries) error {
			if err := Emit(ctx, q, typ, "", "", map[string]int{"a": 1}); err != nil {
				return err
			}
			return fail
		})
		if !errors.Is(err, fail) {
			t.Fatal(err)
		}
	}
	emit("one", nil)
	emit("rolled-back", errors.New("no"))

	a := &rec{name: "a", fail: 1, ch: make(chan struct{}, 10)}
	c := &rec{name: "c", ch: make(chan struct{}, 10)}
	b := NewBus(d, slog.New(slog.DiscardHandler), a, c)
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	wait := func(r *rec) {
		t.Helper()
		select {
		case <-r.ch:
		case <-time.After(15 * time.Second):
			t.Fatalf("%s: no delivery", r.name)
		}
	}
	wait(c)
	wait(a) // succeeds on the retry
	emit("two", nil)
	b.Wake()
	wait(a)
	wait(c)
	// Everything handled is acknowledged.
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, err := d.Read().CountDeliveries(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n.Total == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d deliveries left", n.Total)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	for _, r := range []*rec{a, c} {
		if len(r.got) != 2 || r.got[0] != "one" || r.got[1] != "two" {
			t.Errorf("%s got %v", r.name, r.got)
		}
	}
}
