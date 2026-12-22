package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/config"
)

func TestServeAndShutdown(t *testing.T) {
	dir := t.TempDir()
	for range 2 { // the second start reuses the migrated database
		cfg, err := config.Load("", func(k string) string {
			return map[string]string{"OUTCAST_DATA_DIR": dir, "OUTCAST_HTTP_ADDR": "127.0.0.1:0", "OUTCAST_SSH_ADDR": "127.0.0.1:0"}[k]
		})
		if err != nil {
			t.Fatal(err)
		}
		a, err := New(t.Context(), cfg, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx) }()
		res, err := http.Get("http://" + a.HTTPAddr().String() + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if string(b) != "ok\n" {
			t.Fatalf("healthz: %q", b)
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("did not shut down")
		}
	}
}
