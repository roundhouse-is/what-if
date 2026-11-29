package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/roundhouse-is/what-if/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	code := cli.Execute(ctx)
	if code != 0 {
		os.Exit(code)
	}
}
