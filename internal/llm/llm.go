// Package llm describes what the agent loop needs from a language model.
// The loop knows only the Provider interface, so a test can put a scripted
// model in the place of a real one.
package llm

import (
	"context"
	"errors"
)

// Role says who wrote a message.
type Role string

// The roles of a conversation.
const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall is the wish of the model to use a tool.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // JSON object, exactly as the model wrote it
}

// Message is one entry of the conversation.
type Message struct {
	Role       Role
	Content    string
	ToolCalls  []ToolCall // only for RoleAssistant
	ToolCallID string     // only for RoleTool: the call this message answers
}

// ToolSpec tells the model which tool exists and how to call it.
type ToolSpec struct {
	Name        string
	Description string
	Schema      map[string]any // JSON schema of the arguments
}

// Request is one question to the model.
type Request struct {
	Model    string
	Messages []Message
	Tools    []ToolSpec
}

// Usage counts the tokens of one request.
type Usage struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

// Total is the number that counts against the token budget of a run.
func (u Usage) Total() int { return u.Input + u.Output }

// Response is the answer of the model.
type Response struct {
	Message Message
	Usage   Usage
	// Truncated is true when the model stopped because of its length limit.
	Truncated bool
}

// Provider is a language model.
type Provider interface {
	Name() string
	Complete(ctx context.Context, req Request) (Response, error)
}

// ErrNoKey is returned when a provider is asked to work without its API key.
var ErrNoKey = errors.New("OPENAI_API_KEY is not set")

// EstimateUsage guesses the tokens (four bytes each) for servers that do not
// report them. The budget of a run must work with those servers as well.
func EstimateUsage(req Request, answer Message) Usage {
	in := 0
	for _, m := range req.Messages {
		in += messageBytes(m)
	}
	return Usage{Input: in/4 + 1, Output: messageBytes(answer)/4 + 1}
}

func messageBytes(m Message) int {
	n := len(m.Content)
	for _, c := range m.ToolCalls {
		n += len(c.Name) + len(c.Arguments)
	}
	return n
}
