package agent

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// CreateAgent registers a new agent definition.
func (e *Engine) CreateAgent(def AgentDef) AgentDef {
	if def.ID == "" {
		def.ID = uuid.New().String()
	}
	def.CreatedAt = time.Now()
	if def.MaxSteps == 0 {
		def.MaxSteps = 10
	}
	if def.Model == "" {
		def.Model = "gpt-4o-mini"
	}

	e.mu.Lock()
	e.agents[def.ID] = &def
	e.mu.Unlock()

	e.publish(Event{Type: "agent.created", Payload: def})
	return def
}

func (e *Engine) GetAgent(id string) (*AgentDef, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	ag, ok := e.agents[id]
	if !ok {
		return nil, fmt.Errorf("agent %q not found", id)
	}
	return ag, nil
}

func (e *Engine) ListAgents() []*AgentDef {
	e.mu.RLock()
	defer e.mu.RUnlock()
	list := make([]*AgentDef, 0, len(e.agents))
	for _, ag := range e.agents {
		list = append(list, ag)
	}
	return list
}

func (e *Engine) DeleteAgent(id string) {
	e.mu.Lock()
	delete(e.agents, id)
	e.mu.Unlock()
}

func (e *Engine) GetRun(id string) (*Run, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	run, ok := e.runs[id]
	if !ok {
		return nil, fmt.Errorf("run %q not found", id)
	}
	return run, nil
}

func (e *Engine) ListRuns() []*Run {
	e.mu.RLock()
	defer e.mu.RUnlock()
	list := make([]*Run, 0, len(e.runs))
	for _, r := range e.runs {
		list = append(list, r)
	}
	return list
}

// ListConnectors returns available connector definitions.
func (e *Engine) ListConnectors() []map[string]interface{} {
	conns := e.connectors.List()
	result := make([]map[string]interface{}, 0, len(conns))
	for _, c := range conns {
		result = append(result, map[string]interface{}{
			"id":          c.ID(),
			"description": c.Description(),
			"schema":      c.InputSchema(),
		})
	}
	return result
}
