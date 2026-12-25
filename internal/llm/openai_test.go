package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// server answers with the given bodies, one after the other.
func server(t *testing.T, answers ...string) (*OpenAI, *[]map[string]any) {
	t.Helper()
	var seen []map[string]any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("request to %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		answer := answers[min(len(seen), len(answers)-1)]
		seen = append(seen, body)
		status, text, found := strings.Cut(answer, " ")
		w.Header().Set("Content-Type", "application/json")
		if found && len(status) == 3 {
			w.WriteHeader(map[string]int{"400": 400, "401": 401, "429": 429, "500": 500}[status])
			answer = text
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(s.Close)
	o := NewOpenAI("test-key", s.URL+"/v1")
	o.backoff = time.Millisecond
	return o, &seen
}

const answerOK = `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`

func TestOpenAIConversation(t *testing.T) {
	o, seen := server(t, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"look","arguments":"{\"q\":\"x\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":9,"completion_tokens":4}}`)
	got, err := o.Complete(context.Background(), Request{
		Model: "some-model",
		Messages: []Message{
			{Role: RoleUser, Content: "go"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c0", Name: "look", Arguments: "{}"}}},
			{Role: RoleTool, ToolCallID: "c0", Content: "result"},
		},
		Tools: []ToolSpec{{Name: "look", Description: "d", Schema: map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Message.ToolCalls) != 1 || got.Message.ToolCalls[0] != (ToolCall{"c1", "look", `{"q":"x"}`}) || got.Usage != (Usage{9, 4}) {
		t.Errorf("answer = %+v", got)
	}
	sent, _ := json.Marshal((*seen)[0])
	for _, part := range []string{
		`"model":"some-model"`,
		`"role":"tool","tool_call_id":"c0"`,
		`"tool_calls":[{"function":{"arguments":"{}","name":"look"},"id":"c0","type":"function"}]`,
		`"parameters":{"type":"object"}`,
	} {
		if !strings.Contains(string(sent), part) {
			t.Errorf("%s is missing in %s", part, sent)
		}
	}
}

func TestOpenAIRetry(t *testing.T) {
	busy := `{"error":{"message":"slow down","type":"rate_limit"}}`
	for name, c := range map[string]struct {
		answers  []string
		requests int
		ok       bool
	}{
		"overload passes":       {[]string{"429 " + busy, "500 " + busy, answerOK}, 3, true},
		"gives up":              {[]string{"429 " + busy}, maxAttempts, false},
		"wrong key":             {[]string{"401 " + busy}, 1, false},
		"bad request":           {[]string{"400 " + busy}, 1, false},
		"no money left":         {[]string{`429 {"error":{"message":"x","type":"insufficient_quota"}}`}, 1, false},
		"answer without choice": {[]string{`{"choices":[]}`}, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			o, seen := server(t, c.answers...)
			_, err := o.Complete(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "go"}}})
			if (err == nil) != c.ok || len(*seen) != c.requests {
				t.Errorf("%d requests, error %v", len(*seen), err)
			}
		})
	}
}

func TestOpenAIDetails(t *testing.T) {
	o, _ := server(t, `{"choices":[{"message":{"role":"assistant","content":"The three rea"},"finish_reason":"length"}]}`)
	got, err := o.Complete(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "go"}}})
	if err != nil || !got.Truncated {
		t.Errorf("truncated = %t, error %v", got.Truncated, err)
	}
	if got.Usage.Total() == 0 {
		t.Error("tokens must be estimated when the server does not report them")
	}
	if _, err := NewOpenAI("", "").Complete(context.Background(), Request{}); !errors.Is(err, ErrNoKey) {
		t.Errorf("without key: %v", err)
	}
}

func TestOpenAIUsageIsPlausible(t *testing.T) {
	for _, usage := range []string{`{"prompt_tokens":-1,"completion_tokens":0}`, `{"prompt_tokens":5,"completion_tokens":-9}`,
		`{"prompt_tokens":9223372036854775807,"completion_tokens":1}`, `{"prompt_tokens":5,"completion_tokens":9223372036854775807}`} {
		o, _ := server(t, `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":`+usage+`}`)
		got, err := o.Complete(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "go"}}})
		if err != nil || got.Usage.Input <= 0 || got.Usage.Output <= 0 || got.Usage.Input > 100 || got.Usage.Output > 100 {
			t.Errorf("%s: usage %+v, %v", usage, got.Usage, err)
		}
	}
}

func TestOpenAIContentFilterIsNoAnswer(t *testing.T) {
	o, seen := server(t, `{"choices":[{"message":{"role":"assistant","content":"The three reasons are: 1."},"finish_reason":"content_filter"}]}`)
	got, err := o.Complete(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "go"}}})
	if err == nil || !strings.Contains(err.Error(), "content filter") || len(*seen) != 1 {
		t.Errorf("%d requests, answer %+v, %v", len(*seen), got, err)
	}
}

// A slow local model may need more than any fixed time; the run has a limit.
func TestOpenAIHasNoTimeoutOfItsOwn(t *testing.T) {
	client := reflect.ValueOf(NewOpenAI("k", "").client).Elem().FieldByName("config").FieldByName("HTTPClient").Elem().Elem()
	if limit := client.FieldByName("Timeout").Int(); limit != 0 {
		t.Errorf("every answer is cut off after %s", time.Duration(limit))
	}
}

func TestScripted(t *testing.T) {
	s := &Scripted{Turns: []ScriptedTurn{
		{Calls: []ScriptedCall{{Tool: "a", Input: map[string]any{"q": "<{{last_result}}>", "n": 3}}}},
		{Say: "end"},
	}}
	first, err := s.Complete(context.Background(), Request{Messages: []Message{{Role: RoleTool, Content: `say "hi"`}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := first.Message.ToolCalls[0].Arguments; got != `{"n":3,"q":"\u003csay \"hi\"\u003e"}` {
		t.Errorf("arguments = %s", got)
	}
	if _, err := s.Complete(context.Background(), Request{Messages: []Message{first.Message, first.Message}}); !errors.Is(err, ErrScriptEnded) {
		t.Errorf("after the end: %v", err)
	}
}
