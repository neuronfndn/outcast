package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
)

const (
	workers     = 8
	perOwner    = 2 // of these
	sendTimeout = 10 * time.Second
	lease       = 60 // seconds; a send that a crash interrupted starts again then
	pollEvery   = 5 * time.Second
	giveUp      = 3 * 24 * time.Hour // of a webhook that never works
	leastTries  = 10
)

// waits are the pauses between tries of one delivery.
var waits = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// Run sends what is due until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	var mu sync.Mutex
	busy, all := map[string]int{}, 0
	for {
		if s.settings.Get().Webhooks {
			due, err := s.db.Read().DueDeliveries(ctx, ptr(time.Now().Unix()))
			if err != nil && ctx.Err() == nil {
				s.log.Error("webhooks", "err", err)
			}
			for _, d := range due {
				mu.Lock()
				ok := all < workers && busy[d.OwnerID] < perOwner
				if ok {
					all++
					busy[d.OwnerID]++
				}
				mu.Unlock()
				if !ok {
					continue
				}
				// Before the next look, so that no other worker takes it, too.
				err := s.db.Tx(ctx, func(q *dbq.Queries) error {
					return q.HoldWebhook(ctx, dbq.HoldWebhookParams{HoldUntil: time.Now().Unix() + lease, ID: d.WebhookID})
				})
				wg.Go(func() {
					if err == nil {
						err = s.send(ctx, d.ID)
					}
					if err != nil && ctx.Err() == nil {
						s.log.Error("webhook", "delivery", d.ID, "err", err)
					}
					mu.Lock()
					all--
					if busy[d.OwnerID]--; busy[d.OwnerID] == 0 {
						delete(busy, d.OwnerID)
					}
					mu.Unlock()
					if err == nil {
						s.Wake()
					}
				})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

func ptr[T any](v T) *T { return &v }

func (s *Service) send(ctx context.Context, did string) error {
	d, err := s.db.Read().DeliveryToSend(ctx, did)
	if err != nil {
		return err
	}
	status, note := s.post(ctx, d)
	if ctx.Err() != nil {
		return nil // shutting down: this one goes out again after the restart
	}
	now := time.Now()
	done := dbq.FinishSendParams{Status: int64(status), Note: note, SentAt: ptr(now.Unix()), ID: did}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if note == "" {
			if err := q.WebhookWorked(ctx, d.WebhookID); err != nil {
				return err
			}
			return q.FinishSend(ctx, done)
		}
		if int(d.Attempts) < len(waits) && status != http.StatusGone {
			wait := waits[d.Attempts]
			done.NextAt = ptr(now.Add(wait + rand.N(wait/5+1)).Unix())
		}
		// Whatever else waits for this address does not need to find out by
		// itself that nobody is there.
		failed := dbq.WebhookFailedParams{Now: ptr(now.Unix()), HoldUntil: now.Add(min(time.Second<<min(d.Failures, 12), 10*time.Minute)).Unix(), ID: d.WebhookID}
		if status == http.StatusGone || d.Failures+1 >= leastTries && d.FailingSince != nil && now.Sub(time.Unix(*d.FailingSince, 0)) > giveUp {
			failed.PausedAt = ptr(now.Unix())
		}
		if err := q.WebhookFailed(ctx, failed); err != nil {
			return err
		}
		return q.FinishSend(ctx, done)
	})
}

// post returns an empty note if it arrived. What came back is not kept, so that
// nobody can use a Cast to read pages it can reach and they cannot.
func (s *Service) post(ctx context.Context, d dbq.DeliveryToSendRow) (status int, note string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Url, strings.NewReader(d.Body))
	if err != nil {
		return 0, "The address does not work."
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "outcast")
	req.Header.Set("Webhook-Id", d.ID)
	req.Header.Set("Webhook-Timestamp", at)
	req.Header.Set("Webhook-Signature", Sign(d.Secret, d.ID, at, d.Body))
	res, err := s.client.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return 0, fmt.Sprintf("No answer within %d seconds.", int(sendTimeout.Seconds()))
		}
		return 0, "Could not connect. The address has to be on the public internet, with a valid certificate."
	}
	defer res.Body.Close()
	io.CopyN(io.Discard, res.Body, 4<<10)
	switch c := res.StatusCode; {
	case c >= 200 && c < 300:
		return c, ""
	case c >= 300 && c < 400:
		return c, fmt.Sprintf("It answered %d, which leads elsewhere. Enter the final address.", c)
	default:
		return c, fmt.Sprintf("It answered %d.", c)
	}
}

// Sign makes the signature that receivers check, as standardwebhooks.com says.
func Sign(secret, id, at, body string) string {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, secretMark))
	if err != nil {
		key = []byte(secret)
	}
	m := hmac.New(sha256.New, key)
	io.WriteString(m, id+"."+at+"."+body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}
