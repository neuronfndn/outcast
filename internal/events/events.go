// Package events implements the outbox: state changes record an event in their
// own transaction, and workers deliver each event at least once.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

const (
	maxAttempts = 15
	pollEvery   = 5 * time.Second
	keepFor     = 30 * 24 * time.Hour
)

type Event struct {
	ID      int64
	Type    string
	RepoID  string
	ActorID string
	Payload json.RawMessage
}

// Consumer handles events in order. An event may arrive more than once, so
// Handle must be idempotent.
type Consumer interface {
	Name() string
	Handle(ctx context.Context, e Event) error
}

// Emit records an event. Call it in the transaction that makes the change.
func Emit(ctx context.Context, q *dbq.Queries, typ, repoID, actorID string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = q.InsertEvent(ctx, dbq.InsertEventParams{
		Type: typ, RepoID: ptr(repoID), ActorID: ptr(actorID), Payload: string(b), CreatedAt: time.Now().Unix(),
	})
	return err
}

func ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

type Bus struct {
	db        *db.DB
	log       *slog.Logger
	consumers []Consumer
	wake      []chan struct{}
}

func NewBus(d *db.DB, log *slog.Logger, consumers ...Consumer) *Bus {
	b := &Bus{db: d, log: log, consumers: consumers}
	for range consumers {
		b.wake = append(b.wake, make(chan struct{}, 1))
	}
	return b
}

// Wake makes workers look for new events now. Missing a call only adds delay.
func (b *Bus) Wake() {
	for _, c := range b.wake {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// Run delivers events until ctx ends, then waits for running handlers.
func (b *Bus) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for i, c := range b.consumers {
		wg.Go(func() { b.work(ctx, c, b.wake[i]) })
	}
	wg.Go(func() { b.prune(ctx) })
	wg.Wait()
}

func (b *Bus) work(ctx context.Context, c Consumer, wake <-chan struct{}) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		err := b.db.Tx(ctx, func(q *dbq.Queries) error { return q.EnsureCursor(ctx, c.Name()) })
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		b.log.Error("event worker start", "consumer", c.Name(), "err", err)
		<-t.C
	}
	for {
		for {
			more, err := b.step(ctx, c)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				b.log.Error("event worker", "consumer", c.Name(), "err", err)
			}
			if err != nil || !more {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-t.C:
		}
	}
}

// step delivers at most one event and reports whether there may be more.
func (b *Bus) step(ctx context.Context, c Consumer) (bool, error) {
	name := c.Name()
	fresh, err := b.db.Read().HasNewEvents(ctx, name)
	if err != nil {
		return false, err
	}
	if fresh {
		err := b.db.Tx(ctx, func(q *dbq.Queries) error {
			if err := q.FanOut(ctx, name); err != nil {
				return err
			}
			return q.AdvanceCursor(ctx, name)
		})
		if err != nil {
			return false, err
		}
	}
	d, err := b.db.Read().DueDelivery(ctx, dbq.DueDeliveryParams{Consumer: name, NextAt: time.Now().Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	herr := handle(ctx, c, Event{
		ID: d.Event.ID, Type: d.Event.Type, RepoID: deref(d.Event.RepoID), ActorID: deref(d.Event.ActorID),
		Payload: json.RawMessage(d.Event.Payload),
	})
	if ctx.Err() != nil {
		return false, nil // shutting down: deliver again next time
	}
	return true, b.db.Tx(ctx, func(q *dbq.Queries) error {
		if herr == nil {
			return q.FinishDelivery(ctx, dbq.FinishDeliveryParams{Consumer: name, EventID: d.Event.ID})
		}
		var dead int64
		if d.Attempts+1 >= maxAttempts {
			dead = 1
		}
		b.log.Warn("event handler failed", "consumer", name, "event", d.Event.ID, "type", d.Event.Type, "dead", dead == 1, "err", herr)
		return q.FailDelivery(ctx, dbq.FailDeliveryParams{
			NextAt: time.Now().Add(backoff(d.Attempts)).Unix(), Dead: dead, LastError: herr.Error(), Consumer: name, EventID: d.Event.ID,
		})
	})
}

func handle(ctx context.Context, c Consumer, e Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return c.Handle(ctx, e)
}

func backoff(attempts int64) time.Duration {
	return min(time.Second<<min(attempts, 12), time.Hour)
}

func (b *Bus) prune(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		err := b.db.Tx(ctx, func(q *dbq.Queries) error { return q.PruneEvents(ctx, time.Now().Add(-keepFor).Unix()) })
		if err != nil && ctx.Err() == nil {
			b.log.Error("prune events", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
