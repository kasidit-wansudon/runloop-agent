package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/agent"
	"github.com/kasidit-wansudon/runloop-agent/internal/api"
	"github.com/kasidit-wansudon/runloop-agent/internal/metrics"
	"github.com/kasidit-wansudon/runloop-agent/internal/store"
	"github.com/kasidit-wansudon/runloop-agent/internal/web"
)

func (a app) serve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("runloop serve", flag.ContinueOnError)
	fs.SetOutput(a.err)
	addr := fs.String("addr", a.or("ADDR", "127.0.0.1:8080"), "address to listen on")
	agents := fs.String("agents", a.env("AGENTS_DIR"), "directory with agent files")
	data := fs.String("data", a.or("DATA_DIR", "data"), "directory for agents made with the API and for runs")
	workspace := fs.String("workspace", a.or("WORKSPACE", "workspace"), "directory of the file tools")
	model := fs.String("model", a.env("OPENAI_MODEL"), "model for agents that do not name one")
	concurrent := fs.Int("concurrent", 4, "runs that work at the same time")
	private := fs.Bool("allow-private-network", a.env("ALLOW_PRIVATE_NETWORK") == "true", "let web tools reach private addresses")
	if err := parse(fs, args); err != nil {
		return err
	}

	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(a.err, "serve takes only flags, but got %q; the directory of the agents belongs behind --agents\n", fs.Arg(0))
		return errUsage
	}

	token := a.env("API_TOKEN")
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return err
	}
	if token == "" && !api.IsLoopback(host) {
		return fmt.Errorf("%s can be reached from other computers: set API_TOKEN first", *addr)
	}

	// First of all: when another server has this address, it also uses these
	// records, and loading them marks its runs as failed.
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }() // for the errors below, the server closes it as well

	log := a.logger(zerolog.InfoLevel)
	if err := os.MkdirAll(*workspace, 0o755); err != nil {
		return err
	}
	records, err := store.Open(*data)
	if err != nil {
		return err
	}
	tools := a.registry(*workspace, *private)
	numbers := metrics.New()
	engine, err := agent.NewEngine(agent.Options{
		Tools: tools, Model: a.model(), DefaultModel: *model, Store: records,
		Metrics: numbers, Log: log, MaxConcurrent: *concurrent,
	})
	if err != nil {
		return err
	}
	if *agents != "" {
		list, err := agent.ParseDir(*agents)
		if err != nil {
			return err
		}
		for _, d := range list {
			if _, err := engine.CreateAgent(d); err != nil {
				return err
			}
		}
	}

	server := &http.Server{
		Handler: api.NewRouter(api.Config{
			Engine: engine, Tools: tools, Metrics: numbers, Log: log,
			Token: token, WebhookSecret: a.env("WEBHOOK_SECRET"), Dashboard: web.Handler(),
		}),
		// There is no write timeout, because the event stream stays open.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	engine.Start()
	log.Info().Str("address", "http://"+listener.Addr().String()).Int("agents", len(engine.ListAgents())).Msg("runloop is ready")

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	log.Info().Msg("stopping")
	limit, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// The engine first: it ends the event streams the server would wait for.
	return errors.Join(engine.Shutdown(limit), server.Shutdown(limit))
}
