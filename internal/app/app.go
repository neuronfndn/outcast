// Package app wires a Cast together and runs it.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/httpd"
)

const shutdownGrace = 20 * time.Second

type App struct {
	cfg  *config.Config
	log  *slog.Logger
	db   *db.DB
	bus  *events.Bus
	http *http.Server
	ln   net.Listener
}

func openDB(ctx context.Context, cfg *config.Config) (*db.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	return db.Open(ctx, filepath.Join(cfg.DataDir, "outcast.db"))
}

// New opens the database and binds listeners, so setup errors surface early.
func New(ctx context.Context, cfg *config.Config, log *slog.Logger) (_ *App, err error) {
	gitPath, v, err := gitproc.Find(ctx)
	if err != nil {
		return nil, err
	}
	log.Info("found git", "path", gitPath, "version", v.String())

	a := &App{cfg: cfg, log: log}
	defer func() {
		if err != nil {
			a.close()
		}
	}()
	if a.db, err = openDB(ctx, cfg); err != nil {
		return nil, err
	}
	a.bus = events.NewBus(a.db, log)
	a.http = &http.Server{
		Handler:           httpd.New(httpd.Deps{Log: log}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	if a.ln, err = net.Listen("tcp", cfg.HTTPAddr); err != nil {
		return nil, fmt.Errorf("http_addr: %w", err)
	}
	return a, nil
}

func (a *App) HTTPAddr() net.Addr { return a.ln.Addr() }

func (a *App) close() {
	if a.ln != nil {
		a.ln.Close()
	}
	if a.db != nil {
		a.db.Close()
	}
}

// Run serves until ctx ends, then drains: listeners first, workers next, the
// database last.
func (a *App) Run(ctx context.Context) error {
	defer a.close()
	workCtx, stopWork := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWork()
	var work sync.WaitGroup
	work.Go(func() { a.bus.Run(workCtx) })

	failed := make(chan error, 2)
	go func() { failed <- a.serveHTTP() }()
	a.log.Info("Cast is running", "url", a.cfg.PublicURL, "http", a.ln.Addr().String())

	var err error
	select {
	case <-ctx.Done():
		a.log.Info("shutting down")
	case err = <-failed:
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if serr := a.http.Shutdown(stopCtx); serr != nil {
		a.log.Warn("closing busy connections", "err", serr)
		a.http.Close()
	}
	stopWork()
	work.Wait()
	return err
}

func (a *App) serveHTTP() error {
	var err error
	if a.cfg.TLS.Autocert {
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			Email:      a.cfg.TLS.Email,
			HostPolicy: autocert.HostWhitelist(a.cfg.Host()),
			Cache:      autocert.DirCache(filepath.Join(a.cfg.DataDir, "certs")),
		}
		a.http.TLSConfig = m.TLSConfig() // answers TLS-ALPN-01, so only 443 is needed
		err = a.http.ServeTLS(a.ln, "", "")
	} else {
		err = a.http.Serve(a.ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
