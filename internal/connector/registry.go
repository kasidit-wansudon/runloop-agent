package connector

import (
	"context"
	"fmt"
	"sync"
)

// Connector is a tool the agent can call — HTTP API, browser, Slack, etc.
type Connector interface {
	ID() string
	Description() string
	InputSchema() map[string]interface{}
	Execute(ctx context.Context, input map[string]interface{}) (string, error)
}

// Registry holds all registered connectors available to agents.
type Registry struct {
	mu         sync.RWMutex
	connectors map[string]Connector
}

func NewRegistry() *Registry {
	return &Registry{connectors: make(map[string]Connector)}
}

func (r *Registry) Register(c Connector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connectors[c.ID()] = c
}

func (r *Registry) Get(id string) (Connector, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.connectors[id]
	if !ok {
		return nil, fmt.Errorf("connector %q not found", id)
	}
	return c, nil
}

func (r *Registry) List() []Connector {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Connector, 0, len(r.connectors))
	for _, c := range r.connectors {
		out = append(out, c)
	}
	return out
}

// ToOpenAITools converts registered connectors to OpenAI function-calling format.
func (r *Registry) ToOpenAITools(ids []string) []map[string]interface{} {
	tools := []map[string]interface{}{}
	for _, id := range ids {
		c, err := r.Get(id)
		if err != nil {
			continue
		}
		tools = append(tools, map[string]interface{}{
			"type": "function",
			"function": map[string]interface{}{
				"name":        c.ID(),
				"description": c.Description(),
				"parameters":  c.InputSchema(),
			},
		})
	}
	return tools
}
