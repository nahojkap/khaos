// Command khaos manages khaos nodes, and what they need, on this host or others.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/nahojkap/khaos/internal/cli"
	"github.com/nahojkap/khaos/internal/ui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.New(ui.New(os.Stdout, os.Stderr)).Main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
