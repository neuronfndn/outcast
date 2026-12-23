// Command cast runs a Cast: a single Outcast server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/neuronfndn/outcast/internal/app"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/hook"
	"github.com/neuronfndn/outcast/internal/setup"
	"github.com/neuronfndn/outcast/internal/version"
)

const usage = `Usage: cast [command] [-config file]

Commands:
  setup        Set up a Cast on this server with a few questions
  serve        Run the Cast (default)
  admin-link   Print a new one-time link for creating an admin
  update       Install the newest version, which must be signed
  restore      Go back to a backup: cast restore [-config file] <folder>
  version      Show which version this is
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cast:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	if cmd == "hook" {
		if len(args) != 1 {
			return errors.New("hook needs a name")
		}
		return hook.Run(args[0], os.Stdin, os.Stdout, os.Getenv)
	}
	if cmd == "version" {
		fmt.Println("cast", version.String())
		return nil
	}
	if cmd == "setup" {
		return runSetup(args)
	}
	if (cmd == "update" || cmd == "units") && len(args) > 0 {
		return fmt.Errorf("unexpected argument %q", args[0])
	}
	if cmd == "update" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return setup.Update(ctx, os.Stdout)
	}
	if cmd == "units" { // for update
		return setup.Units()
	}
	fs := flag.NewFlagSet("cast "+cmd, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage); fs.PrintDefaults() }
	path := fs.String("config", os.Getenv("CAST_CONFIG"), "path to the TOML config file")
	first := false
	if cmd == "admin-link" {
		fs.BoolVar(&first, "first", false, "print only the link, and nothing if there is an admin already")
	}
	fs.Parse(args)
	if cmd == "restore" && fs.NArg() != 1 {
		return errors.New("restore needs the folder of one backup")
	} else if cmd == "snapshot" && fs.NArg() != 1 { // for update
		return errors.New("snapshot needs save, back or drop")
	} else if cmd != "restore" && cmd != "snapshot" && fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cmd != "serve" && cmd != "admin-link" && cmd != "restore" && cmd != "snapshot" {
		return fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
	}
	cfg, err := config.Load(*path, os.Getenv)
	if err != nil {
		return err
	}
	log, err := newLogger(cfg)
	if err != nil {
		return err
	}
	switch cmd {
	case "admin-link":
		if first {
			link, err := app.FirstAdminLink(ctx, cfg, log)
			if link != "" {
				fmt.Println(link)
			}
			return err
		}
		link, err := app.AdminLink(ctx, cfg, log)
		if err != nil {
			return err
		}
		fmt.Printf("Open this link within an hour to create a new admin:\n\n  %s\n", link)
		return nil
	case "snapshot":
		return app.Snapshot(ctx, cfg, fs.Arg(0))
	case "restore":
		r, err := app.Restore(ctx, cfg, fs.Arg(0))
		if err != nil {
			return err
		}
		fmt.Printf("Restored the backup of %s with %d repos.\n", r.Backup.At.Format("2 January 2006, 15:04 MST"), r.Repos)
		if r.Aside != "" {
			fmt.Printf("What was there before is in %s. Delete it when all is well.\n", r.Aside)
		}
		return nil
	default:
		return serve(ctx, cfg, log)
	}
}

func serve(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	a, err := app.New(ctx, cfg, log, os.Stdout)
	if err != nil {
		return err
	}
	return a.Run(ctx)
}

// runSetup leaves Ctrl-C alone while it asks, so that it always works.
func runSetup(args []string) error {
	cfg, err := setup.Run(context.Background(), args, os.Stdin, os.Stdout)
	if err != nil || cfg == nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log, err := newLogger(cfg)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, log)
}

func newLogger(cfg *config.Config) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return nil, fmt.Errorf("log_level: %w", err)
	}
	opt := &slog.HandlerOptions{Level: lvl}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, opt)), nil
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opt)), nil
}
