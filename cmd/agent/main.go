package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kasidit-wansudon/tasklet-agent/internal/agent"
	"github.com/kasidit-wansudon/tasklet-agent/internal/api"
	"github.com/kasidit-wansudon/tasklet-agent/internal/metrics"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func main() {
	// Configure structured logger
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Initialize agent engine
	engine, err := agent.NewEngine(ctx, agent.ConfigFromEnv())
	if err != nil {
		log.Fatal().Err(err).Msg("failed to initialize agent engine")
	}

	// Start trigger listeners (cron, webhooks, events)
	if err := engine.StartTriggers(ctx); err != nil {
		log.Fatal().Err(err).Msg("failed to start triggers")
	}

	// Initialize metrics server
	go metrics.ServePrometheus(":9090")

	// Initialize HTTP API + WebSocket server
	router := api.NewRouter(engine)
	server := &http.Server{
		Addr:         ":8080",
		Handler:      router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}

	// Start HTTP server
	go func() {
		log.Info().Str("addr", server.Addr).Msg("agent server started")
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal().Err(err).Msg("server error")
		}
	}()

	// Graceful shutdown on SIGINT/SIGTERM
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Info().Msg("shutting down agent...")
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	engine.Shutdown(shutdownCtx)
	server.Shutdown(shutdownCtx)
	log.Info().Msg("agent stopped")
}
