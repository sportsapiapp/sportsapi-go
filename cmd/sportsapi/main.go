// Command sportsapi is the SportsAPI command line: one subcommand per API operation, plus
// login, logout, config and watch (the WebSocket stream). `sportsapi --help` lists them.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/sportsapiapp/sportsapi-go/v2/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.NewApp().Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
