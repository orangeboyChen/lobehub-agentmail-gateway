package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/config"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/gateway"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := config.Load(os.Getenv)
	if err == nil {
		err = gateway.Run(ctx, c)
	}
	if err != nil {
		log.Fatal(err)
	}
}
