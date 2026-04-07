package agent

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kasidit-wansudon/tasklet-agent/internal/connector"
	"github.com/kasidit-wansudon/tasklet-agent/internal/executor"
	"github.com/kasidit-wansudon/tasklet-agent/internal/memory"
	"github.com/kasidit-wansudon/tasklet-agent/internal/trigger"
	"github.com/rs/zerolog/log"
)

// Engine is the core autonomous agent runtime.
// It manages agent definitions, triggers, execution, and memory.
type Engine struct {
	cfg        Config
	mu         sync.RWMutex
	agents     map[string]*AgentDef
	runs       map[string]*Run
	triggers   *trigger.Manager
	connectors *connector.Registry
	executor   *executor.Executor
	memory     *memory.Store
	eventBus   chan Event
	subscribers []chan Event
	subMu      sync.RWMutex
}

// AgentDef defines an autonomous agent — its goals, tools, triggers, and memory config.
type AgentDef struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	SystemPrompt string           `json:"system_prompt"`
	Tools       []string          `json:"tools"`       // connector IDs the agent can use
	Triggers    []trigger.Config  `json:"triggers"`    // cron/webhook/event triggers
	MaxSteps    int               `json:"max_steps"`   // max LLM→tool loop iterations
	Model       string            `json:"model"`
	CreatedAt   time.Time         `json:"created_at"`
}

// Run represents a single autonomous execution of an agent.
type Run struct {
	ID        string     `json:"id"`
	AgentID   string     `json:"agent_id"`
	Status    RunStatus  `json:"status"`
	Input     string     `json:"input"`
	Steps     []Step     `json:"steps"`
	Output    string     `json:"output"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	Error     string     `json:"error,omitempty"`
}

type RunStatus string
const (
	RunStatusPending   RunStatus = "pending"
	RunStatusRunning   RunStatus = "running"
	RunStatusCompleted RunStatus = "completed"
	RunStatusFailed    RunStatus = "failed"
	RunStatusCancelled RunStatus = "cancelled"
)

// Step is one iteration of the agent reasoning+action loop.
type Step struct {
	Index     int       `json:"index"`
	Thought   string    `json:"thought"`   // LLM reasoning
	Action    string    `json:"action"`    // tool call name
	ActionInput string  `json:"action_input"`
	Observation string  `json:"observation"` // tool result
	Timestamp time.Time `json:"timestamp"`
}

// Event is a real-time update broadcast to WebSocket subscribers.
type Event struct {
	Type    string      `json:"type"`
	RunID   string      `json:"run_id"`
	Payload interface{} `json:"payload"`
}

func NewEngine(ctx context.Context, cfg Config) (*Engine, error) {
	reg := connector.NewRegistry()
	// Register built-in connectors
	reg.Register(connector.NewHTTPConnector())
	reg.Register(connector.NewWebhookConnector())
	reg.Register(connector.NewBrowserConnector())
	reg.Register(connector.NewSlackConnector())
	reg.Register(connector.NewGitHubConnector())

	mem, err := memory.NewStore(cfg.RedisAddr)
	if err != nil {
		return nil, fmt.Errorf("memory store: %w", err)
	}

	exec := executor.New(cfg.OpenAIKey, reg)

	e := &Engine{
		cfg:        cfg,
		agents:     make(map[string]*AgentDef),
		runs:       make(map[string]*Run),
		triggers:   trigger.NewManager(),
		connectors: reg,
		executor:   exec,
		memory:     mem,
		eventBus:   make(chan Event, 256),
	}

	// Fan-out events to all WebSocket subscribers
	go e.fanOutEvents(ctx)

	return e, nil
}

// StartTriggers activates all trigger listeners for registered agents.
func (e *Engine) StartTriggers(ctx context.Context) error {
	e.mu.RLock()
	defer e.mu.RUnlock()

	for _, ag := range e.agents {
		for _, tc := range ag.Triggers {
			agentID := ag.ID
			tc := tc
			if err := e.triggers.Register(tc, func(input string) {
				e.DispatchRun(ctx, agentID, input)
			}); err != nil {
				return fmt.Errorf("register trigger for agent %s: %w", agentID, err)
			}
		}
	}
	return e.triggers.Start(ctx)
}

// DispatchRun creates and runs an agent execution asynchronously.
func (e *Engine) DispatchRun(ctx context.Context, agentID, input string) string {
	run := &Run{
		ID:        uuid.New().String(),
		AgentID:   agentID,
		Status:    RunStatusPending,
		Input:     input,
		Steps:     []Step{},
		StartedAt: time.Now(),
	}

	e.mu.Lock()
	e.runs[run.ID] = run
	e.mu.Unlock()

	e.publish(Event{Type: "run.created", RunID: run.ID, Payload: run})

	go e.executeRun(ctx, run)
	return run.ID
}

// executeRun runs the agent ReAct loop: think → act → observe → repeat.
func (e *Engine) executeRun(ctx context.Context, run *Run) {
	e.mu.Lock()
	run.Status = RunStatusRunning
	e.mu.Unlock()
	e.publish(Event{Type: "run.started", RunID: run.ID, Payload: run})

	e.mu.RLock()
	ag := e.agents[run.AgentID]
	e.mu.RUnlock()

	if ag == nil {
		e.failRun(run, "agent not found")
		return
	}

	// Retrieve agent memory context
	memCtx, _ := e.memory.Retrieve(ctx, ag.ID, run.Input)

	// Delegate to executor — runs the LLM reasoning loop
	output, steps, err := e.executor.RunReActLoop(ctx, executor.RunParams{
		AgentID:      ag.ID,
		SystemPrompt: ag.SystemPrompt,
		Input:        run.Input,
		MemoryCtx:    memCtx,
		Tools:        ag.Tools,
		MaxSteps:     ag.MaxSteps,
		Model:        ag.Model,
		OnStep: func(step executor.Step) {
			s := Step{
				Index:       len(run.Steps),
				Thought:     step.Thought,
				Action:      step.Action,
				ActionInput: step.ActionInput,
				Observation: step.Observation,
				Timestamp:   time.Now(),
			}
			e.mu.Lock()
			run.Steps = append(run.Steps, s)
			e.mu.Unlock()
			e.publish(Event{Type: "run.step", RunID: run.ID, Payload: s})
		},
	})

	if err != nil {
		e.failRun(run, err.Error())
		return
	}

	// Store result in memory for future context
	e.memory.Store(ctx, ag.ID, run.Input, output)

	now := time.Now()
	e.mu.Lock()
	run.Status = RunStatusCompleted
	run.Output = output
	run.Steps = append(run.Steps, steps...)
	run.EndedAt = &now
	e.mu.Unlock()

	log.Info().Str("run_id", run.ID).Str("agent", ag.Name).Msg("run completed")
	e.publish(Event{Type: "run.completed", RunID: run.ID, Payload: run})
}

func (e *Engine) failRun(run *Run, errMsg string) {
	now := time.Now()
	e.mu.Lock()
	run.Status = RunStatusFailed
	run.Error = errMsg
	run.EndedAt = &now
	e.mu.Unlock()
	e.publish(Event{Type: "run.failed", RunID: run.ID, Payload: run})
	log.Error().Str("run_id", run.ID).Str("error", errMsg).Msg("run failed")
}

// Subscribe returns a channel that receives real-time agent events.
func (e *Engine) Subscribe() chan Event {
	ch := make(chan Event, 64)
	e.subMu.Lock()
	e.subscribers = append(e.subscribers, ch)
	e.subMu.Unlock()
	return ch
}

func (e *Engine) publish(ev Event) {
	select {
	case e.eventBus <- ev:
	default:
		log.Warn().Str("type", ev.Type).Msg("event bus full, dropping event")
	}
}

func (e *Engine) fanOutEvents(ctx context.Context) {
	for {
		select {
		case ev := <-e.eventBus:
			e.subMu.RLock()
			for _, ch := range e.subscribers {
				select {
				case ch <- ev:
				default:
				}
			}
			e.subMu.RUnlock()
		case <-ctx.Done():
			return
		}
	}
}

func (e *Engine) Shutdown(ctx context.Context) {
	e.triggers.Stop()
	e.memory.Close()
}
