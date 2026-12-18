// Command arbitrage finds profitable trades between the Alliance, Horde and
// neutral auction houses of WoW Forever.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	c := &cli.CLI{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Build:  cli.BuildServices,
		Now:    time.Now,
	}
	code := c.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
