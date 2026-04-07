package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/websocket"
	"github.com/kasidit-wansudon/tasklet-agent/internal/agent"
	"github.com/rs/zerolog/log"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

func NewRouter(eng *agent.Engine) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)

	// Agent management
	r.Post("/api/v1/agents", handleCreateAgent(eng))
	r.Get("/api/v1/agents", handleListAgents(eng))
	r.Get("/api/v1/agents/{id}", handleGetAgent(eng))
	r.Delete("/api/v1/agents/{id}", handleDeleteAgent(eng))

	// Run management
	r.Post("/api/v1/agents/{id}/run", handleTriggerRun(eng))
	r.Get("/api/v1/runs", handleListRuns(eng))
	r.Get("/api/v1/runs/{runID}", handleGetRun(eng))

	// Connectors
	r.Get("/api/v1/connectors", handleListConnectors(eng))

	// WebSocket — real-time agent events
	r.Get("/ws", handleWebSocket(eng))

	// Health
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{
			"status": "ok",
			"time":   time.Now().Format(time.RFC3339),
		})
	})

	return r
}

// handleWebSocket upgrades HTTP to WebSocket and streams all agent events.
func handleWebSocket(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Error().Err(err).Msg("websocket upgrade failed")
			return
		}
		defer conn.Close()

		events := eng.Subscribe()
		for ev := range events {
			if err := conn.WriteJSON(ev); err != nil {
				log.Debug().Err(err).Msg("websocket write error — client disconnected")
				return
			}
		}
	}
}

func handleCreateAgent(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var def agent.AgentDef
		if err := json.NewDecoder(r.Body).Decode(&def); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		created := eng.CreateAgent(def)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(created)
	}
}

func handleListAgents(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(eng.ListAgents())
	}
}

func handleGetAgent(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		ag, err := eng.GetAgent(id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(ag)
	}
}

func handleDeleteAgent(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		eng.DeleteAgent(id)
		w.WriteHeader(http.StatusNoContent)
	}
}

func handleTriggerRun(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		agentID := chi.URLParam(r, "id")
		var body struct {
			Input string `json:"input"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		runID := eng.DispatchRun(r.Context(), agentID, body.Input)
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]string{"run_id": runID})
	}
}

func handleListRuns(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(eng.ListRuns())
	}
}

func handleGetRun(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		runID := chi.URLParam(r, "runID")
		run, err := eng.GetRun(runID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(run)
	}
}

func handleListConnectors(eng *agent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(eng.ListConnectors())
	}
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
