package executor

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kasidit-wansudon/tasklet-agent/internal/connector"
	openai "github.com/sashabaranov/go-openai"
	"github.com/rs/zerolog/log"
)

// Executor runs the ReAct (Reasoning + Acting) loop:
// LLM thinks → calls a tool → observes result → repeats until done.
type Executor struct {
	ai  *openai.Client
	reg *connector.Registry
}

type RunParams struct {
	AgentID      string
	SystemPrompt string
	Input        string
	MemoryCtx    string
	Tools        []string
	MaxSteps     int
	Model        string
	OnStep       func(Step)
}

type Step struct {
	Thought     string
	Action      string
	ActionInput string
	Observation string
}

func New(apiKey string, reg *connector.Registry) *Executor {
	return &Executor{
		ai:  openai.NewClient(apiKey),
		reg: reg,
	}
}

// RunReActLoop runs the agent until it produces a final answer or hits MaxSteps.
func (e *Executor) RunReActLoop(ctx context.Context, params RunParams) (string, []Step, error) {
	if params.MaxSteps <= 0 {
		params.MaxSteps = 10
	}
	if params.Model == "" {
		params.Model = openai.GPT4oMini
	}

	// Build tools list from registry
	tools := e.reg.ToOpenAITools(params.Tools)

	// Build initial messages
	messages := []openai.ChatCompletionMessage{
		{
			Role: openai.ChatMessageRoleSystem,
			Content: buildSystemPrompt(params.SystemPrompt, params.MemoryCtx),
		},
		{
			Role:    openai.ChatMessageRoleUser,
			Content: params.Input,
		},
	}

	var steps []Step

	for i := 0; i < params.MaxSteps; i++ {
		// Convert tools to OpenAI format
		oaiTools := make([]openai.Tool, len(tools))
		for j, t := range tools {
			b, _ := json.Marshal(t["function"])
			var fn openai.FunctionDefinition
			json.Unmarshal(b, &fn)
			oaiTools[j] = openai.Tool{Type: openai.ToolTypeFunction, Function: &fn}
		}

		req := openai.ChatCompletionRequest{
			Model:    params.Model,
			Messages: messages,
			Tools:    oaiTools,
		}

		resp, err := e.ai.CreateChatCompletion(ctx, req)
		if err != nil {
			return "", steps, fmt.Errorf("llm call failed: %w", err)
		}

		msg := resp.Choices[0].Message
		messages = append(messages, msg)

		// No tool call → final answer
		if len(msg.ToolCalls) == 0 {
			log.Debug().Int("steps", i+1).Msg("agent reached final answer")
			return msg.Content, steps, nil
		}

		// Execute each tool call
		for _, tc := range msg.ToolCalls {
			var toolInput map[string]interface{}
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &toolInput); err != nil {
				toolInput = map[string]interface{}{"raw": tc.Function.Arguments}
			}

			log.Debug().Str("tool", tc.Function.Name).Msg("agent calling tool")

			// Execute via connector registry
			conn, err := e.reg.Get(tc.Function.Name)
			var observation string
			if err != nil {
				observation = fmt.Sprintf("Error: connector %q not available", tc.Function.Name)
			} else {
				result, execErr := conn.Execute(ctx, toolInput)
				if execErr != nil {
					observation = fmt.Sprintf("Error: %s", execErr.Error())
				} else {
					observation = result
				}
			}

			step := Step{
				Thought:     msg.Content,
				Action:      tc.Function.Name,
				ActionInput: tc.Function.Arguments,
				Observation: observation,
			}
			steps = append(steps, step)

			if params.OnStep != nil {
				params.OnStep(step)
			}

			// Add tool result to conversation
			messages = append(messages, openai.ChatCompletionMessage{
				Role:       openai.ChatMessageRoleToolCall,
				Content:    observation,
				ToolCallID: tc.ID,
			})
		}
	}

	return "Max steps reached without final answer.", steps, nil
}

func buildSystemPrompt(base, memoryCtx string) string {
	if memoryCtx == "" {
		return base
	}
	return fmt.Sprintf("%s\n\n## Relevant Memory\n%s", base, memoryCtx)
}
