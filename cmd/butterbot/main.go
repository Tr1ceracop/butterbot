package main

import (
	"context"
	"os"
	"os/signal"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := app.Run(ctx); err != nil {
		os.Exit(app.ExitCode(err))
	}
}
