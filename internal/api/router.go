// Package api serves the REST API, the webhooks, the event stream and the
// dashboard.
package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/agent"
	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/metrics"
	"github.com/kasidit-wansudon/runloop-agent/internal/trigger"
)

const maxRequest = 1 << 20 // bytes

// Config of the server.
type Config struct {
	Engine  *agent.Engine
	Tools   *connector.Registry
	Metrics *metrics.Metrics
	Log     zerolog.Logger
	// Token protects everything except /health, the webhooks and the files
	// of the dashboard. Without it only requests from this computer are
	// answered.
	Token string
	// WebhookSecret checks the signature of webhooks. It is required as soon
	// as there is a Token.
	WebhookSecret string
	Dashboard     http.Handler
}

type server struct{ Config }

// NewRouter returns the handler of the server.
func NewRouter(cfg Config) http.Handler {
	s := &server{cfg}
	r := chi.NewRouter()
	r.Use(s.recoverer, securityHeaders)
	if cfg.Token == "" {
		r.Use(onlyLocal)
	}

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		s.reply(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.Post("/webhooks/{path}", s.webhook)
	r.Group(func(r chi.Router) {
		r.Use(s.authenticate)
		r.Handle("/metrics", cfg.Metrics.Handler())
		r.Route("/api/v1", func(r chi.Router) {
			r.Get("/agents", s.listAgents)
			r.Post("/agents", s.createAgent)
			r.Get("/agents/{id}", s.getAgent)
			r.Delete("/agents/{id}", s.deleteAgent)
			r.Post("/agents/{id}/run", s.startRun)
			r.Get("/runs", s.listRuns)
			r.Get("/runs/{id}", s.getRun)
			r.Post("/runs/{id}/cancel", s.cancelRun)
			r.Post("/runs/{id}/decision", s.decide)
			r.Get("/connectors", s.listTools)
			r.Post("/events/{name}", s.fireEvent)
			r.Get("/stream", s.stream)
		})
	})
	if cfg.Dashboard != nil {
		r.Handle("/*", cfg.Dashboard)
	}
	return r
}

func (s *server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				s.Log.Error().Interface("panic", p).Str("path", r.URL.Path).Msg("request failed")
				s.fail(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// onlyLocal refuses names that do not mean this computer. Without this check
// a web page could point its own name to 127.0.0.1 and use the API.
func onlyLocal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !IsLoopback(strings.Trim(host, "[]")) {
			http.Error(w, "without API_TOKEN only localhost is answered", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// IsLoopback tells whether a host name means this computer.
func IsLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (s *server) authenticate(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte("Bearer " + s.Token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Token != "" {
			got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
			if subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				s.fail(w, http.StatusUnauthorized, "API token is missing or wrong")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.Log.Debug().Err(err).Msg("answer not delivered")
	}
}

func (s *server) fail(w http.ResponseWriter, status int, message string) {
	s.reply(w, status, map[string]string{"error": message})
}

// failWith chooses the status for an error of the engine.
func (s *server) failWith(w http.ResponseWriter, err error) {
	status := http.StatusUnprocessableEntity
	switch {
	case errors.Is(err, agent.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, agent.ErrExists), errors.Is(err, agent.ErrFromFile), errors.Is(err, agent.ErrNoRequest):
		status = http.StatusConflict
	case errors.Is(err, agent.ErrQueueFull):
		status = http.StatusTooManyRequests
	case errors.Is(err, agent.ErrStopped):
		status = http.StatusServiceUnavailable
	}
	s.fail(w, status, err.Error())
}

// decode reads a JSON body. The content type is required, because a browser
// does not let other web sites send it without asking first.
func (s *server) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
		s.fail(w, http.StatusUnsupportedMediaType, "send Content-Type: application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		s.fail(w, http.StatusBadRequest, "body: "+err.Error())
		return false
	}
	return true
}

func (s *server) listAgents(w http.ResponseWriter, _ *http.Request) {
	s.reply(w, http.StatusOK, s.Engine.ListAgents())
}

func (s *server) createAgent(w http.ResponseWriter, r *http.Request) {
	var d agent.Definition
	if !s.decode(w, r, &d) {
		return
	}
	d.FromFile = false
	created, err := s.Engine.CreateAgent(d)
	if err != nil {
		s.failWith(w, err)
		return
	}
	s.reply(w, http.StatusCreated, created)
}

func (s *server) getAgent(w http.ResponseWriter, r *http.Request) {
	d, err := s.Engine.GetAgent(chi.URLParam(r, "id"))
	if err != nil {
		s.failWith(w, err)
		return
	}
	s.reply(w, http.StatusOK, d)
}

func (s *server) deleteAgent(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.DeleteAgent(chi.URLParam(r, "id")); err != nil {
		s.failWith(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) startRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Input string `json:"input"`
	}
	if !s.decode(w, r, &body) {
		return
	}
	run, err := s.Engine.Dispatch(chi.URLParam(r, "id"), body.Input, "manual")
	if err != nil {
		s.failWith(w, err)
		return
	}
	s.reply(w, http.StatusAccepted, map[string]string{"run_id": run.ID})
}

func (s *server) listRuns(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			s.fail(w, http.StatusBadRequest, "limit must be between 1 and 500")
			return
		}
		limit = n
	}
	runs := s.Engine.ListRuns(r.URL.Query().Get("agent"), limit)
	for i := range runs {
		runs[i].Steps = nil // the list stays small, one run has its steps
	}
	s.reply(w, http.StatusOK, runs)
}

func (s *server) getRun(w http.ResponseWriter, r *http.Request) {
	run, err := s.Engine.GetRun(chi.URLParam(r, "id"))
	if err != nil {
		s.failWith(w, err)
		return
	}
	s.reply(w, http.StatusOK, run)
}

func (s *server) cancelRun(w http.ResponseWriter, r *http.Request) {
	if !s.decode(w, r, &struct{}{}) {
		return
	}
	if err := s.Engine.Cancel(chi.URLParam(r, "id")); err != nil {
		s.failWith(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) decide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Request string `json:"request_id"`
		Approve *bool  `json:"approve"`
	}
	if !s.decode(w, r, &body) {
		return
	}
	if body.Approve == nil {
		s.fail(w, http.StatusBadRequest, "approve must be true or false")
		return
	}
	if err := s.Engine.Decide(chi.URLParam(r, "id"), body.Request, *body.Approve); err != nil {
		s.failWith(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) listTools(w http.ResponseWriter, _ *http.Request) {
	type tool struct {
		ID          string         `json:"id"`
		Description string         `json:"description"`
		Schema      map[string]any `json:"schema"`
		Ready       bool           `json:"ready"`
		Problem     string         `json:"problem,omitempty"`
	}
	out := []tool{}
	for _, c := range s.Tools.List() {
		t := tool{ID: c.ID(), Description: c.Description(), Schema: c.InputSchema(), Ready: true}
		if err := c.Ready(); err != nil {
			t.Ready, t.Problem = false, err.Error()
		}
		out = append(out, t)
	}
	s.reply(w, http.StatusOK, out)
}

func (s *server) fireEvent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Payload string `json:"payload"`
	}
	if !s.decode(w, r, &body) {
		return
	}
	name := chi.URLParam(r, "name")
	s.fired(w, s.Engine.Fire(trigger.Event, name, orDefault(body.Payload, "The event "+name+" happened.")))
}

// fired answers a webhook or an event. The sender hears of an error only when
// no run was started: sending again would start the others a second time.
func (s *server) fired(w http.ResponseWriter, f trigger.Fired) {
	if f.Started == 0 && f.Err != nil {
		s.failWith(w, f.Err)
		return
	}
	answer := map[string]any{"agents": f.Started}
	if f.Err != nil {
		answer["refused"], answer["error"] = f.Refused, f.Err.Error()
	}
	s.reply(w, http.StatusAccepted, answer)
}

// webhook starts agents for a POST from another system. The sender proves
// itself with a signature like the one of GitHub.
func (s *server) webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		s.fail(w, http.StatusRequestEntityTooLarge, "the body is too large or was cut off")
		return
	}
	if s.WebhookSecret == "" {
		if s.Token != "" {
			s.fail(w, http.StatusForbidden, "webhooks need WEBHOOK_SECRET on a server with API_TOKEN")
			return
		}
		// A web page can post to localhost, but the browser tells on it.
		if r.Header.Get("Origin") != "" {
			s.fail(w, http.StatusForbidden, "webhooks are not accepted from web pages")
			return
		}
	} else if !connector.VerifySignature(s.WebhookSecret, body, r.Header.Get(connector.SignatureHeader)) {
		s.fail(w, http.StatusUnauthorized, "signature is missing or wrong")
		return
	}
	path := chi.URLParam(r, "path")
	f := s.Engine.Fire(trigger.Webhook, path, orDefault(string(body), "The webhook "+path+" was called."))
	if f.Started+f.Refused == 0 {
		s.fail(w, http.StatusNotFound, "no agent listens to this webhook")
		return
	}
	s.fired(w, f)
}

// stream sends all events as server-sent events.
func (s *server) stream(w http.ResponseWriter, r *http.Request) {
	events, end := s.Engine.Subscribe()
	defer end()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would hold them back
	out := http.NewResponseController(w)
	write := func(format string, args ...any) bool {
		_ = out.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return out.Flush() == nil
	}
	if !write(": connected\n\n") {
		return
	}
	alive := time.NewTicker(20 * time.Second)
	defer alive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-alive.C:
			if !write(": alive\n\n") {
				return
			}
		case ev, ok := <-events:
			if !ok {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil || !write("data: %s\n\n", data) {
				return
			}
		}
	}
}

func orDefault(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
