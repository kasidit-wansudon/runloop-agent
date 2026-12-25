// Package trigger starts agents by schedule, by webhook and by named event.
package trigger

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

// Type says how an agent is started.
type Type string

// The types of triggers. Starting by hand needs no trigger.
const (
	Cron    Type = "cron"
	Webhook Type = "webhook"
	Event   Type = "event"
)

// Config is one trigger in the definition of an agent.
type Config struct {
	Type     Type   `json:"type" yaml:"type"`
	Cron     string `json:"cron,omitempty" yaml:"cron,omitempty"`         // "0 9 * * 1-5" or "@every 1h"
	Timezone string `json:"timezone,omitempty" yaml:"timezone,omitempty"` // for cron, default is the zone of the server
	Path     string `json:"path,omitempty" yaml:"path,omitempty"`         // POST /webhooks/<path>
	Event    string `json:"event,omitempty" yaml:"event,omitempty"`       // POST /api/v1/events/<event>
	// Input is the task for the agent. "{{payload}}" is replaced by the body
	// of the webhook or event. Without Input the body itself is the task.
	Input string `json:"input,omitempty" yaml:"input,omitempty"`
}

const (
	payloadMark = "{{payload}}"
	maxPayload  = 32_000 // bytes that reach the model
)

var name = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Validate checks a trigger before the agent is accepted.
func (c Config) Validate() error {
	switch c.Type {
	case Cron:
		if c.Input == "" {
			return errors.New("a cron trigger needs an input")
		}
		if strings.Contains(c.Input, payloadMark) {
			return errors.New("a cron trigger has no payload")
		}
		_, err := c.schedule()
		return err
	case Webhook:
		if !name.MatchString(c.Path) {
			return fmt.Errorf("webhook path %q: use small letters, digits, dots and dashes", c.Path)
		}
	case Event:
		if !name.MatchString(c.Event) {
			return fmt.Errorf("event %q: use small letters, digits, dots and dashes", c.Event)
		}
	default:
		return fmt.Errorf("unknown trigger type %q", c.Type)
	}
	return nil
}

func (c Config) schedule() (cron.Schedule, error) {
	spec := c.Cron
	// The cron library crashes when nothing follows such a prefix.
	if (strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=")) && !strings.Contains(spec, " ") {
		return nil, fmt.Errorf("cron %q: the five fields are missing; the time zone belongs into timezone", spec)
	}
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return nil, err
		}
		spec = "CRON_TZ=" + c.Timezone + " " + spec
	}
	s, err := cron.ParseStandard(spec)
	if err != nil {
		return nil, fmt.Errorf("cron %q: %w", c.Cron, err)
	}
	return s, nil
}

// String names the trigger in the list of runs.
func (c Config) String() string {
	switch c.Type {
	case Cron:
		return "cron " + c.Cron
	case Webhook:
		return "webhook " + c.Path
	default:
		return "event " + c.Event
	}
}

func (c Config) render(payload string) string {
	if len(payload) > maxPayload {
		payload = strings.ToValidUTF8(payload[:maxPayload], "") + "\n[cut]"
	}
	if c.Input == "" {
		return payload
	}
	return strings.ReplaceAll(c.Input, payloadMark, payload)
}

// Handler starts a run. The error says why no run was started.
type Handler func(source Config, input string) error

type listener struct {
	owner   string
	config  Config
	handler Handler
}

// Manager knows all triggers. Several agents can listen to the same webhook
// or event.
type Manager struct {
	cron *cron.Cron

	mu        sync.RWMutex
	jobs      map[string][]cron.EntryID
	listeners []listener
}

// NewManager returns a manager without triggers.
func NewManager() *Manager {
	return &Manager{cron: cron.New(), jobs: make(map[string][]cron.EntryID)}
}

// Start begins to follow the schedules.
func (m *Manager) Start() { m.cron.Start() }

// Stop ends the schedules. Runs that have started go on.
func (m *Manager) Stop() { m.cron.Stop() }

// Register adds the triggers of one owner, all of them or none.
func (m *Manager) Register(owner string, configs []Config, handler Handler) error {
	schedules := make([]cron.Schedule, len(configs))
	for i, c := range configs {
		if err := c.Validate(); err != nil {
			return err
		}
		if c.Type == Cron {
			schedules[i], _ = c.schedule() // checked by Validate
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range configs {
		if c.Type != Cron {
			m.listeners = append(m.listeners, listener{owner, c, handler})
			continue
		}
		c := c
		id := m.cron.Schedule(schedules[i], cron.FuncJob(func() { _ = handler(c, c.Input) }))
		m.jobs[owner] = append(m.jobs[owner], id)
	}
	return nil
}

// Unregister removes all triggers of an owner.
func (m *Manager) Unregister(owner string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.jobs[owner] {
		m.cron.Remove(id)
	}
	delete(m.jobs, owner)
	kept := make([]listener, 0, len(m.listeners))
	for _, l := range m.listeners {
		if l.owner != owner {
			kept = append(kept, l)
		}
	}
	m.listeners = kept
}

// Fired is what became of a webhook or event.
type Fired struct {
	Started int   // agents that have a new run
	Refused int   // agents that listen, but could not start
	Err     error // why the first of them was refused
}

// Fire starts everything that listens to this webhook path or event name.
func (m *Manager) Fire(kind Type, name, payload string) Fired {
	m.mu.RLock()
	var hit []listener
	for _, l := range m.listeners {
		if l.config.Type == kind && (l.config.Path == name && kind == Webhook || l.config.Event == name && kind == Event) {
			hit = append(hit, l)
		}
	}
	m.mu.RUnlock()
	var f Fired
	for _, l := range hit {
		if err := l.handler(l.config, l.config.render(payload)); err != nil {
			f.Refused++
			if f.Err == nil {
				f.Err = err
			}
			continue
		}
		f.Started++
	}
	return f
}
