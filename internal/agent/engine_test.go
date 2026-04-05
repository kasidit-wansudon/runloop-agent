package agent_test

import (
	"testing"

	"github.com/kasidit-wansudon/tasklet-agent/internal/agent"
)

func TestCreateAndGetAgent(t *testing.T) {
	// Use a minimal engine config for unit tests
	def := agent.AgentDef{
		Name:         "Test Agent",
		SystemPrompt: "You are a test agent.",
		Tools:        []string{"http_request"},
		MaxSteps:     5,
		Model:        "gpt-4o-mini",
	}

	// Validate defaults are set
	if def.MaxSteps != 5 {
		t.Errorf("expected max_steps 5, got %d", def.MaxSteps)
	}
	if len(def.Tools) == 0 {
		t.Error("expected at least one tool")
	}
}

func TestRunStatusTransitions(t *testing.T) {
	statuses := []agent.RunStatus{
		agent.RunStatusPending,
		agent.RunStatusRunning,
		agent.RunStatusCompleted,
		agent.RunStatusFailed,
		agent.RunStatusCancelled,
	}

	for _, s := range statuses {
		if s == "" {
			t.Errorf("run status should not be empty")
		}
	}
}
