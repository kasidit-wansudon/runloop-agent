// Package agent keeps the agents of a server and executes their runs.
package agent

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/executor"
	"github.com/kasidit-wansudon/runloop-agent/internal/llm"
	"github.com/kasidit-wansudon/runloop-agent/internal/trigger"
)

// Definition describes an agent. It is written as a YAML file or sent to the
// API as JSON; both use the same names.
type Definition struct {
	ID           string `json:"id" yaml:"id"`
	Name         string `json:"name" yaml:"name"`
	Description  string `json:"description,omitempty" yaml:"description,omitempty"`
	SystemPrompt string `json:"system_prompt" yaml:"system_prompt"`
	// Model of the provider. Empty means the default model of the server.
	Model string `json:"model,omitempty" yaml:"model,omitempty"`
	// Tools the agent may use. Nothing else is offered or accepted.
	Tools []string `json:"tools" yaml:"tools"`
	// AutoApprove names tools that may cause side effects without asking.
	AutoApprove []string `json:"auto_approve,omitempty" yaml:"auto_approve,omitempty"`
	// AllowedHosts limits http_request, read_page and send_webhook.
	AllowedHosts []string         `json:"allowed_hosts,omitempty" yaml:"allowed_hosts,omitempty"`
	Triggers     []trigger.Config `json:"triggers,omitempty" yaml:"triggers,omitempty"`
	Limits       Limits           `json:"limits" yaml:"limits,omitempty"`
	// Remember is the number of earlier answers the agent gets to see.
	Remember int `json:"remember,omitempty" yaml:"remember,omitempty"`
	// Script replaces the model by written answers, for examples and tests.
	Script []llm.ScriptedTurn `json:"script,omitempty" yaml:"script,omitempty"`

	// FromFile is true for agents of the agents directory. The API cannot
	// change them.
	FromFile  bool      `json:"from_file" yaml:"-"`
	CreatedAt time.Time `json:"created_at" yaml:"-"`
}

// Limits of a run. Zero means the default.
type Limits struct {
	MaxSteps           int `json:"max_steps,omitempty" yaml:"max_steps,omitempty"`
	MaxTokens          int `json:"max_tokens,omitempty" yaml:"max_tokens,omitempty"`
	TimeoutSeconds     int `json:"timeout_seconds,omitempty" yaml:"timeout_seconds,omitempty"`
	ToolTimeoutSeconds int `json:"tool_timeout_seconds,omitempty" yaml:"tool_timeout_seconds,omitempty"`
}

func (l Limits) forRun() executor.Limits {
	return executor.Limits{
		MaxSteps:    l.MaxSteps,
		MaxTokens:   l.MaxTokens,
		Timeout:     time.Duration(l.TimeoutSeconds) * time.Second,
		ToolTimeout: time.Duration(l.ToolTimeoutSeconds) * time.Second,
	}
}

const (
	maxSteps    = 100
	maxSeconds  = 24 * 60 * 60
	maxRemember = 20
)

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Validate checks everything that can be checked without a run.
func (d *Definition) Validate(tools *connector.Registry) error {
	if !validID.MatchString(d.ID) {
		return fmt.Errorf("id %q: use up to 64 small letters, digits, _ and -", d.ID)
	}
	seen := make(map[string]bool, len(d.Tools))
	for _, id := range d.Tools {
		if _, err := tools.Get(id); err != nil {
			return err
		}
		if seen[id] {
			return fmt.Errorf("tool %q is listed twice", id)
		}
		seen[id] = true
	}
	for _, id := range d.AutoApprove {
		if !seen[id] {
			return fmt.Errorf("auto_approve: %q is not a tool of this agent", id)
		}
	}
	for _, h := range d.AllowedHosts {
		if h == "" || strings.ContainsAny(h, "/:* ") {
			return fmt.Errorf("allowed_hosts: %q must be a plain host name; .example.com permits all subdomains", h)
		}
	}
	for _, l := range []struct {
		name       string
		value, max int
	}{
		{"max_steps", d.Limits.MaxSteps, maxSteps},
		{"max_tokens", d.Limits.MaxTokens, 1 << 30},
		{"timeout_seconds", d.Limits.TimeoutSeconds, maxSeconds},
		{"tool_timeout_seconds", d.Limits.ToolTimeoutSeconds, maxSeconds},
		{"remember", d.Remember, maxRemember},
	} {
		if l.value < 0 || l.value > l.max {
			return fmt.Errorf("%s must be between 0 and %d", l.name, l.max)
		}
	}
	for i, t := range d.Triggers {
		if err := t.Validate(); err != nil {
			return fmt.Errorf("trigger %d: %w", i+1, err)
		}
	}
	return nil
}

// ParseFile reads an agent from a YAML file. Unknown names are an error, so
// that a typing mistake does not silently switch off a limit.
func ParseFile(name string) (Definition, error) {
	var d Definition
	data, err := os.ReadFile(name)
	if err != nil {
		return d, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		if errors.Is(err, io.EOF) {
			err = errors.New("the file is empty")
		}
		return d, fmt.Errorf("%s: %w", name, err)
	}
	if d.ID == "" {
		base := filepath.Base(name)
		d.ID = strings.TrimSuffix(base, filepath.Ext(base))
	}
	d.FromFile = true
	return d, nil
}

// ParseDir reads all *.yaml and *.yml files of a directory.
func ParseDir(dir string) ([]Definition, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Definition
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if e.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		d, err := ParseFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
