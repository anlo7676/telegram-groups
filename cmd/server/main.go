package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	groups "telegram-groups"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := groups.Main(ctx, os.Args[1:]); err != nil {
		slog.Error("startup failed", "reason", err)
		os.Exit(1)
	}
}
