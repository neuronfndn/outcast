// Package app wires a Cast together and runs it.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/admin"
	"github.com/neuronfndn/outcast/internal/advisory"
	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/casts"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/home"
	"github.com/neuronfndn/outcast/internal/httpd"
	"github.com/neuronfndn/outcast/internal/inbox"
	"github.com/neuronfndn/outcast/internal/mail"
	"github.com/neuronfndn/outcast/internal/org"
	"github.com/neuronfndn/outcast/internal/outport"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/ratelimit"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/repo/local"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/sshd"
	"github.com/neuronfndn/outcast/internal/tangled"
	"github.com/neuronfndn/outcast/internal/webhook"
)

const shutdownGrace = 20 * time.Second

type App struct {
	cfg      *config.Config
	log      *slog.Logger
	console  io.Writer
	lock     *os.File
	git      gitproc.Version
	db       *db.DB
	bus      *events.Bus
	mail     *mail.Mailer
	accounts *account.Service
	admin    *admin.Service
	http     *http.Server
	ln       net.Listener
	store    *local.Store
	repos    *repo.Manager
	pulls    *pull.Service
	ssh      *sshd.Server
	sshLn    net.Listener
	pods     *outport.Service
	inbox    *inbox.Service
	hooks    *webhook.Service
	casts    *casts.Service
	tangled  *tangled.Service
	atproto  *atproto.Service
	offered  bool // a setup link was printed; used only by offerSetup
}

// AdminLink issues a new setup link, for when every admin is locked out. It
// works while the server is running.
func AdminLink(ctx context.Context, cfg *config.Config, log *slog.Logger) (string, error) {
	return adminLink(ctx, cfg, log, false)
}

// FirstAdminLink is AdminLink for a Cast that just started. It returns nothing
// if there is an admin.
func FirstAdminLink(ctx context.Context, cfg *config.Config, log *slog.Logger) (string, error) {
	return adminLink(ctx, cfg, log, true)
}

func adminLink(ctx context.Context, cfg *config.Config, log *slog.Logger, first bool) (string, error) {
	d, err := openDB(ctx, cfg)
	if err != nil {
		return "", err
	}
	defer d.Close()
	st, err := settings.Load(ctx, d)
	if err != nil {
		return "", err
	}
	acc, err := account.New(d, cfg, st, mail.New(cfg, log), log)
	if err != nil {
		return "", err
	}
	if first {
		if need, err := acc.NeedsAdmin(ctx); err != nil || !need {
			return "", err
		}
		// A new link voids the others, so let the server make its own first.
		for range 50 {
			if ok, err := acc.HasSetupLink(ctx); err != nil {
				return "", err
			} else if ok {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return acc.SetupLink(ctx)
}

func openDB(ctx context.Context, cfg *config.Config) (*db.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	return db.Open(ctx, filepath.Join(cfg.DataDir, "cast.db"))
}

// New opens the database and binds listeners, so setup errors surface early.
// Setup links are printed to console.
func New(ctx context.Context, cfg *config.Config, log *slog.Logger, console io.Writer) (_ *App, err error) {
	gitPath, v, err := gitproc.Find(ctx)
	if err != nil {
		return nil, err
	}
	log.Info("found git", "path", gitPath, "version", v.String())

	a := &App{cfg: cfg, log: log, console: console, git: v}
	defer func() {
		if err != nil {
			a.close()
		}
	}()
	if a.lock, err = lock(cfg); err != nil {
		return nil, err
	}
	if a.db, err = openDB(ctx, cfg); err != nil {
		return nil, err
	}
	st, err := settings.Load(ctx, a.db)
	if err != nil {
		return nil, err
	}
	a.mail = mail.New(cfg, log)
	if a.accounts, err = account.New(a.db, cfg, st, a.mail, log); err != nil {
		return nil, err
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	gitLimits := func() gitproc.Limits {
		v := st.Get()
		return gitproc.Limits{
			Procs: int(v.GitProcs), PerRepo: int(v.GitProcsPerRepo), Queue: int(v.GitQueue),
			Wait: time.Duration(v.GitQueueSeconds) * time.Second, Run: time.Duration(v.GitRunSeconds) * time.Second,
		}
	}
	if a.store, err = local.Open(cfg.DataDir, gitPath, binary, cfg.FederationNetworks(), gitLimits, log); err != nil {
		return nil, err
	}
	a.repos = repo.New(a.db, a.store, st, a.accounts, log, func() { a.bus.Wake() })
	a.pulls = pull.New(a.db, a.repos, a.store, st, cfg, log, func() { a.bus.Wake() })
	a.repos.OnOptions(a.pulls.FromPush)
	profiles := profile.New(a.db, a.store)
	a.inbox = inbox.New(a.db, a.pulls, a.mail, cfg.PublicURL)
	advisories := advisory.New(a.db, a.repos, a.pulls)
	releases := release.New(a.db, a.store, a.repos, a.space, func() { a.bus.Wake() })
	a.hooks = webhook.New(a.db, a.pulls, releases, st, log, cfg.PublicURL, cfg.WebhookNetworks())
	gitLimit := ratelimit.New(600, 50*time.Millisecond)
	if a.ssh, err = sshd.New(cfg.DataDir, a.accounts, a.repos, log, gitLimit); err != nil {
		return nil, err
	}
	pods, err := outport.New(ctx, a.db, a.store, a.repos, a.pulls, profiles, a.accounts, st, log, cfg.PublicURL, filepath.Join(cfg.DataDir, "pods"), a.space)
	if err != nil {
		return nil, err
	}
	a.pods = pods
	a.casts = casts.New(a.db, st, log, cfg.URL(), cfg.FederationNetworks(), pods.Sign, a.repos, a.pulls)
	a.casts.OnNews(a.inbox.MailFar)
	a.atproto, err = atproto.New(a.db, log, cfg.URL(), cfg.FederationNetworks(), filepath.Join(cfg.DataDir, atproto.KeyFile), func(ctx context.Context, data []byte) (string, []byte, error) {
		p, err := profiles.Shrink(ctx, data)
		return p.Type, p.Data, err
	})
	if err != nil {
		return nil, err
	}
	a.tangled = tangled.New(a.db, st, log, a.atproto, cfg.FederationNetworks(), a.repos, a.pulls)
	a.tangled.OnNews(a.inbox.MailFar)
	a.bus = events.NewBus(a.db, log, a.repos.Deleter(), a.pulls.Follower(), profiles.Follower(), a.inbox.Follower(), a.hooks.Follower(), a.casts.Follower(), a.tangled.Follower(), advisories.Follower(a.store, cfg.Host(), a.inbox.Alert))
	a.admin = admin.New(a.db, a.accounts, st, log, cfg.BackupDir, filepath.Join(cfg.DataDir, admin.KeyFile), a.store.Backup, a.space, cfg.Updates, a.bus.Wake)
	web, err := httpd.New(httpd.Deps{Log: log, Config: cfg, Accounts: a.accounts, Admin: a.admin, Settings: st, Repos: a.repos, Pulls: a.pulls, Advisories: advisories, Browse: browse.New(a.store), Profiles: profiles, Orgs: org.New(a.db, a.accounts, st), Home: home.New(a.db, a.accounts), Outport: pods, Inbox: a.inbox, Releases: releases, Webhooks: a.hooks, Casts: a.casts, Atproto: a.atproto, Tangled: a.tangled, GitLimit: gitLimit, Health: a.health})
	if err != nil {
		return nil, err
	}
	a.http = &http.Server{
		Handler:           web.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	if a.ln, err = net.Listen("tcp", cfg.HTTPAddr); err != nil {
		return nil, fmt.Errorf("http_addr: %w", err)
	}
	if a.sshLn, err = net.Listen("tcp", cfg.SSHAddr); err != nil {
		return nil, fmt.Errorf("ssh_addr: %w", err)
	}
	return a, nil
}

func (a *App) HTTPAddr() net.Addr { return a.ln.Addr() }

func (a *App) close() {
	if a.ln != nil {
		a.ln.Close()
	}
	if a.sshLn != nil {
		a.sshLn.Close()
	}
	if a.store != nil {
		a.store.Close()
	}
	if a.db != nil {
		a.db.Close()
	}
	if a.lock != nil {
		a.lock.Close()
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
	work.Go(func() { a.mail.Run(workCtx) })
	work.Go(func() { a.every(workCtx, 5*time.Second, "setup link", a.offerSetup) })
	work.Go(func() { a.every(workCtx, 10*time.Minute, "prune", a.accounts.Prune) })
	work.Go(func() { a.admin.RunBackups(workCtx) })
	work.Go(func() { a.admin.RunUpdates(workCtx) })
	work.Go(func() { a.every(workCtx, time.Hour, "prune reports", a.admin.Prune) })

	work.Go(func() { a.every(workCtx, time.Minute, "reconcile", a.repos.Reconcile) })
	work.Go(func() { a.every(workCtx, time.Minute, "index pull requests", a.pulls.Reconcile) })

	work.Go(func() { a.repos.RunMaintenance(workCtx) })
	work.Go(func() { a.repos.RunFills(workCtx) })
	work.Go(func() { a.hooks.Run(workCtx) })
	work.Go(func() { a.casts.Run(workCtx) })
	work.Go(func() { a.every(workCtx, time.Hour, "check connected accounts", a.atproto.Recheck) })
	work.Go(func() { a.every(workCtx, time.Minute, "copy marks from Tangled", a.tangled.Sync) })
	work.Go(func() { a.every(workCtx, 5*time.Minute, "read news of Tangled", a.tangled.Refresh) })
	work.Go(func() { a.tangled.Run(workCtx) })
	work.Go(func() { a.every(workCtx, time.Minute, "look for news in push requests on Tangled", a.tangled.Watch) })
	work.Go(func() { a.every(workCtx, time.Hour, "prune webhooks", a.hooks.Prune) })
	work.Go(func() { a.every(workCtx, time.Hour, "prune checks", a.pulls.PruneChecks) })
	work.Go(func() { a.every(workCtx, 24*time.Hour, "prune viewed files", a.pulls.PruneViewed) })
	work.Go(func() { a.every(workCtx, time.Hour, "prune inboxes", a.inbox.Prune) })
	work.Go(func() { a.every(workCtx, time.Hour, "sweep", a.store.Sweep) })
	work.Go(func() { a.every(workCtx, time.Hour, "sweep pods", a.pods.Sweep) })

	failed := make(chan error, 2)
	go func() { failed <- a.serveHTTP() }()
	sshCtx, stopSSH := context.WithCancel(context.WithoutCancel(ctx))
	defer stopSSH()
	sshDone := make(chan struct{})
	go func() { defer close(sshDone); a.ssh.Serve(sshCtx, a.sshLn) }()
	if a.cfg.Local() {
		a.log.Info("this Cast is only reachable at localhost; set public_url to its https address before creating accounts elsewhere, because passkeys are tied to the domain")
	}
	a.log.Info("Cast is running", "url", a.cfg.PublicURL, "http", a.ln.Addr().String(), "ssh", a.sshLn.Addr().String())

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
	a.sshLn.Close()
	select {
	case <-sshDone:
	case <-stopCtx.Done():
	}
	stopSSH()
	<-sshDone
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

// every runs fn now and then at each interval until ctx ends.
func (a *App) every(ctx context.Context, d time.Duration, name string, fn func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("background task failed", "task", name, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// offerSetup prints a setup link while nobody can administer the Cast, and a
// new one when it expires unused.
func (a *App) offerSetup(ctx context.Context) error {
	need, err := a.accounts.NeedsAdmin(ctx)
	if err != nil || !need || a.offered && a.linkValid(ctx) {
		return err
	}
	link, err := a.accounts.SetupLink(ctx)
	if err != nil {
		return err
	}
	a.offered = true
	fmt.Fprintf(a.console, "\nThis Cast has no admin yet. Open this link within an hour to create one:\n\n  %s\n\n", link)
	return nil
}

func (a *App) linkValid(ctx context.Context) bool {
	ok, err := a.accounts.HasSetupLink(ctx)
	return err != nil || ok
}
