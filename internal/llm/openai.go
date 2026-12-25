package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

// OpenAI talks to the chat completions API of OpenAI or of any server that
// speaks the same protocol (Ollama, vLLM, LM Studio and others).
type OpenAI struct {
	client *openai.Client
	ready  bool
	// backoff is the pause before the second attempt; it doubles every time.
	backoff time.Duration
}

const maxAttempts = 3

// NewOpenAI needs a key for api.openai.com. With another baseURL the key may
// be empty, because local servers usually do not ask for one.
func NewOpenAI(apiKey, baseURL string) *OpenAI {
	cfg := openai.DefaultConfig(apiKey)
	if baseURL != "" {
		cfg.BaseURL = baseURL
	}
	// Without a timeout: the context carries the time limit of the run.
	cfg.HTTPClient = &http.Client{}
	return &OpenAI{
		client:  openai.NewClientWithConfig(cfg),
		ready:   apiKey != "" || baseURL != "",
		backoff: time.Second,
	}
}

// Name implements Provider.
func (o *OpenAI) Name() string { return "openai" }

// Complete implements Provider. Overload and server errors are tried again,
// everything else is returned at once.
func (o *OpenAI) Complete(ctx context.Context, req Request) (Response, error) {
	if !o.ready {
		return Response{}, ErrNoKey
	}
	body := toOpenAI(req)
	pause := o.backoff
	for attempt := 1; ; attempt++ {
		resp, err := o.client.CreateChatCompletion(ctx, body)
		if err == nil {
			return fromOpenAI(req, resp)
		}
		if attempt == maxAttempts || !retryable(err) || ctx.Err() != nil {
			return Response{}, fmt.Errorf("openai: %w", err)
		}
		select {
		case <-time.After(pause):
			pause *= 2
		case <-ctx.Done():
			return Response{}, ctx.Err()
		}
	}
}

func retryable(err error) bool {
	status := 0
	var apiErr *openai.APIError
	var reqErr *openai.RequestError
	switch {
	case errors.As(err, &apiErr):
		status = apiErr.HTTPStatusCode
		// An empty account also answers 429; waiting does not help there.
		if apiErr.Type == "insufficient_quota" {
			return false
		}
	case errors.As(err, &reqErr):
		status = reqErr.HTTPStatusCode
	}
	return status == http.StatusTooManyRequests || status >= 500
}

func toOpenAI(req Request) openai.ChatCompletionRequest {
	out := openai.ChatCompletionRequest{Model: req.Model}
	for _, m := range req.Messages {
		msg := openai.ChatCompletionMessage{
			Role:       string(m.Role),
			Content:    m.Content,
			ToolCallID: m.ToolCallID,
		}
		for _, c := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, openai.ToolCall{
				ID:       c.ID,
				Type:     openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: c.Name, Arguments: c.Arguments},
			})
		}
		out.Messages = append(out.Messages, msg)
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, openai.Tool{
			Type: openai.ToolTypeFunction,
			Function: &openai.FunctionDefinition{
				Name: t.Name, Description: t.Description, Parameters: t.Schema,
			},
		})
	}
	return out
}

const maxUsage = 1 << 30 // tokens of one answer that are believed

func fromOpenAI(req Request, resp openai.ChatCompletionResponse) (Response, error) {
	if len(resp.Choices) == 0 {
		return Response{}, errors.New("openai: answer without choices")
	}
	choice := resp.Choices[0]
	if choice.Message.Refusal != "" {
		return Response{}, fmt.Errorf("openai: the model refused: %s", choice.Message.Refusal)
	}
	if choice.FinishReason == openai.FinishReasonContentFilter {
		return Response{}, errors.New("openai: the content filter of the provider cut the answer off")
	}
	msg := Message{Role: RoleAssistant, Content: choice.Message.Content}
	for i, c := range choice.Message.ToolCalls {
		id := c.ID
		if id == "" { // some compatible servers leave it out
			id = fmt.Sprintf("call_%d_%d", len(req.Messages), i)
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: id, Name: c.Function.Name, Arguments: c.Function.Arguments})
	}
	usage := Usage{Input: resp.Usage.PromptTokens, Output: resp.Usage.CompletionTokens}
	// Some servers send no numbers, some send -1. A number that no answer can
	// have would overflow the sum of the run and so its budget.
	if usage.Input < 0 || usage.Output < 0 || usage.Input > maxUsage || usage.Output > maxUsage || usage.Total() == 0 {
		usage = EstimateUsage(req, msg)
	}
	return Response{Message: msg, Usage: usage, Truncated: choice.FinishReason == openai.FinishReasonLength}, nil
}
