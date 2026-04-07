package trigger

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/robfig/cron/v3"
	"github.com/rs/zerolog/log"
)

// TriggerType defines how an agent is activated.
type TriggerType string

const (
	TriggerCron    TriggerType = "cron"
	TriggerWebhook TriggerType = "webhook"
	TriggerEvent   TriggerType = "event"
	TriggerManual  TriggerType = "manual"
)

// Config defines a trigger for an agent.
type Config struct {
	Type     TriggerType       `json:"type" yaml:"type"`
	Cron     string            `json:"cron,omitempty" yaml:"cron,omitempty"`         // e.g. "0 9 * * 1-5"
	Path     string            `json:"path,omitempty" yaml:"path,omitempty"`         // webhook path
	Event    string            `json:"event,omitempty" yaml:"event,omitempty"`       // event pattern
	Template string            `json:"template,omitempty" yaml:"template,omitempty"` // input template
	Metadata map[string]string `json:"metadata,omitempty" yaml:"metadata,omitempty"`
}

// Handler is called when a trigger fires, with the generated input payload.
type Handler func(input string)

// Manager registers and runs all trigger types.
type Manager struct {
	mu       sync.RWMutex
	cron     *cron.Cron
	webhooks map[string]Handler // path → handler
	events   map[string]Handler // event pattern → handler
	server   *http.Server
}

func NewManager() *Manager {
	return &Manager{
		cron:     cron.New(cron.WithSeconds()),
		webhooks: make(map[string]Handler),
		events:   make(map[string]Handler),
	}
}

// Register attaches a trigger config to a handler callback.
func (m *Manager) Register(cfg Config, handler Handler) error {
	switch cfg.Type {
	case TriggerCron:
		return m.registerCron(cfg, handler)
	case TriggerWebhook:
		return m.registerWebhook(cfg, handler)
	case TriggerEvent:
		return m.registerEvent(cfg, handler)
	default:
		return fmt.Errorf("unknown trigger type: %s", cfg.Type)
	}
}

func (m *Manager) registerCron(cfg Config, handler Handler) error {
	_, err := m.cron.AddFunc(cfg.Cron, func() {
		input := cfg.Template
		if input == "" {
			input = fmt.Sprintf("Scheduled trigger fired at %s", time.Now().Format(time.RFC3339))
		}
		log.Info().Str("cron", cfg.Cron).Msg("cron trigger fired")
		handler(input)
	})
	return err
}

func (m *Manager) registerWebhook(cfg Config, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.webhooks[cfg.Path] = handler
	log.Info().Str("path", cfg.Path).Msg("webhook trigger registered")
	return nil
}

func (m *Manager) registerEvent(cfg Config, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events[cfg.Event] = handler
	return nil
}

// Start activates all registered triggers.
func (m *Manager) Start(ctx context.Context) error {
	m.cron.Start()
	go m.startWebhookServer(ctx)
	log.Info().Msg("trigger manager started")
	return nil
}

// startWebhookServer listens for incoming webhook events on :8081.
func (m *Manager) startWebhookServer(ctx context.Context) {
	r := chi.NewRouter()

	// Dynamic webhook routing
	r.Post("/webhooks/{path}", func(w http.ResponseWriter, req *http.Request) {
		path := "/" + chi.URLParam(req, "path")
		m.mu.RLock()
		handler, ok := m.webhooks[path]
		m.mu.RUnlock()

		if !ok {
			http.Error(w, "webhook not registered", http.StatusNotFound)
			return
		}

		// Pass raw body as agent input
		buf := make([]byte, req.ContentLength)
		req.Body.Read(buf)
		input := string(buf)
		if input == "" {
			input = fmt.Sprintf("Webhook received at %s from %s", path, req.RemoteAddr)
		}

		log.Info().Str("path", path).Msg("webhook trigger fired")
		go handler(input)
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"status":"accepted"}`))
	})

	// Health check
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"ok"}`))
	})

	m.server = &http.Server{Addr: ":8081", Handler: r}
	if err := m.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error().Err(err).Msg("webhook server error")
	}
}

// EmitEvent fires a named event trigger.
func (m *Manager) EmitEvent(eventName, payload string) {
	m.mu.RLock()
	handler, ok := m.events[eventName]
	m.mu.RUnlock()

	if ok {
		log.Info().Str("event", eventName).Msg("event trigger fired")
		go handler(payload)
	}
}

func (m *Manager) Stop() {
	m.cron.Stop()
	if m.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.server.Shutdown(ctx)
	}
}
