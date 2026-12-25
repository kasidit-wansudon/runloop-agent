// Package connector contains the tools an agent can use.
package connector

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Connector is a tool the agent can call.
type Connector interface {
	ID() string
	Description() string
	// InputSchema is a JSON schema. The loop checks every input against it
	// before Execute is called, see Validate.
	InputSchema() map[string]any
	// SideEffect tells whether this input changes something outside of the
	// run. Such calls need an approval unless the agent file allows the tool.
	SideEffect(input map[string]any) bool
	// Ready returns an error when the tool lacks configuration.
	Ready() error
	// Execute does the work and returns the text for the model. It must end
	// when ctx ends: that is the time limit of the call and the way to cancel
	// it. The loop does not wait for a tool that goes on, but cannot stop it.
	// Several runs can call it at the same time.
	Execute(ctx context.Context, input map[string]any) (string, error)
}

// Registry holds the tools of a server.
type Registry struct {
	mu         sync.RWMutex
	connectors map[string]Connector
}

// NewRegistry returns a registry with the given tools.
func NewRegistry(tools ...Connector) *Registry {
	r := &Registry{connectors: make(map[string]Connector)}
	for _, t := range tools {
		r.Register(t)
	}
	return r
}

// Register adds a tool. A later tool replaces an earlier one with the same ID.
func (r *Registry) Register(c Connector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connectors[c.ID()] = c
}

// Get returns one tool.
func (r *Registry) Get(id string) (Connector, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.connectors[id]
	if !ok {
		return nil, fmt.Errorf("tool %q does not exist", id)
	}
	return c, nil
}

// List returns all tools sorted by ID.
func (r *Registry) List() []Connector {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Connector, 0, len(r.connectors))
	for _, c := range r.connectors {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// Config is the configuration of the built-in tools.
type Config struct {
	Workspace     string // directory of the file tools; empty switches them off
	AllowPrivate  bool   // web tools may reach loopback and private networks
	GitHubToken   string
	SlackToken    string
	WebhookSecret string // signs outgoing webhooks
	SMTP          SMTPConfig
}

// Builtin returns a registry with every tool of this package.
func Builtin(cfg Config) *Registry {
	web := newWebClient(cfg.AllowPrivate)
	return NewRegistry(
		&Clock{},
		&ListFiles{Root: cfg.Workspace},
		&ReadFile{Root: cfg.Workspace},
		&WriteFile{Root: cfg.Workspace},
		&HTTPRequest{client: web},
		&ReadPage{client: web},
		&SendWebhook{client: web, secret: cfg.WebhookSecret},
		NewGitHub(cfg.GitHubToken),
		NewSlack(cfg.SlackToken),
		NewEmail(cfg.SMTP),
	)
}

func object(required []string, properties map[string]any) map[string]any {
	if required == nil {
		required = []string{} // null is not valid in a JSON schema
	}
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             required,
		"additionalProperties": false,
	}
}

func property(kind, description string) map[string]any {
	return map[string]any{"type": kind, "description": description}
}

func text(input map[string]any, key string) string {
	s, _ := input[key].(string)
	return s
}
