package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ScriptedCall is a tool call written down in advance.
type ScriptedCall struct {
	Tool  string         `json:"tool" yaml:"tool"`
	Input map[string]any `json:"input" yaml:"input"`
}

// ScriptedTurn is one answer of the scripted model. A turn without calls is a
// final answer. "{{last_result}}" in Say or in a text input is replaced by the
// result of the latest tool call.
type ScriptedTurn struct {
	Say   string         `json:"say,omitempty" yaml:"say,omitempty"`
	Calls []ScriptedCall `json:"calls,omitempty" yaml:"calls,omitempty"`
}

// Scripted is a model that does not think: it replays its turns. Tests use it
// to drive the loop, and the examples use it to run without an API key.
//
// It keeps no state. The turn follows from the number of answers that are in
// the conversation already, so one Scripted can serve many runs at once.
type Scripted struct {
	Turns []ScriptedTurn
}

const lastResult = "{{last_result}}"

// ErrScriptEnded is returned when the loop asks for more turns than written.
var ErrScriptEnded = errors.New("scripted model: no turn left")

// Name implements Provider.
func (s *Scripted) Name() string { return "scripted" }

// Complete implements Provider.
func (s *Scripted) Complete(ctx context.Context, req Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	turn, last := 0, ""
	for _, m := range req.Messages {
		switch m.Role {
		case RoleAssistant:
			turn++
		case RoleTool:
			last = m.Content
		}
	}
	if turn >= len(s.Turns) {
		return Response{}, ErrScriptEnded
	}
	t := s.Turns[turn]
	msg := Message{Role: RoleAssistant, Content: strings.ReplaceAll(t.Say, lastResult, last)}
	for i, c := range t.Calls {
		args, err := json.Marshal(fill(c.Input, last))
		if err != nil {
			return Response{}, fmt.Errorf("scripted model: turn %d: %w", turn+1, err)
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{
			ID: fmt.Sprintf("call_%d_%d", turn+1, i+1), Name: c.Tool, Arguments: string(args),
		})
	}
	return Response{Message: msg, Usage: EstimateUsage(req, msg)}, nil
}

func fill(input map[string]any, last string) map[string]any {
	out := make(map[string]any, len(input))
	for k, v := range input {
		if text, ok := v.(string); ok {
			v = strings.ReplaceAll(text, lastResult, last)
		}
		out[k] = v
	}
	return out
}
