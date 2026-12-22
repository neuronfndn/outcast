// Command outcast runs a Cast: a single Outcast server.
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
)

const usage = `Usage: outcast [command] [-config file]

Commands:
  serve        Run the Cast (default)
  admin-link   Print a new one-time link for creating an admin
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "outcast:", err)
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
		return hook.Run(args[0], os.Stdin, os.Getenv)
	}
	fs := flag.NewFlagSet("outcast "+cmd, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage); fs.PrintDefaults() }
	path := fs.String("config", os.Getenv("OUTCAST_CONFIG"), "path to the TOML config file")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cmd != "serve" && cmd != "admin-link" {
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
		link, err := app.AdminLink(ctx, cfg, log)
		if err != nil {
			return err
		}
		fmt.Printf("Open this link within an hour to create a new admin:\n\n  %s\n", link)
		return nil
	default:
		a, err := app.New(ctx, cfg, log, os.Stdout)
		if err != nil {
			return err
		}
		return a.Run(ctx)
	}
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
