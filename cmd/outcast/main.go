// Command outcast is for people who use a Cast: it signs their machine in, so
// that Git works, and opens push requests. The server is the command cast.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/neuronfndn/outcast/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(cli.Main(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
