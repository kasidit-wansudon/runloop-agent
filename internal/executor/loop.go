// Package executor runs the agent loop: ask the model, run the tools it asks
// for, give it the results, repeat until there is an answer or a limit is hit.
package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/llm"
)

// StopReason says why a run ended.
type StopReason string

// The reasons. Only StopAnswer means that the task has an answer.
const (
	StopAnswer      StopReason = "answer"
	StopMaxSteps    StopReason = "max_steps"
	StopTokenBudget StopReason = "token_budget"
	StopTimeout     StopReason = "timeout"
	StopRepeated    StopReason = "repeated_call"
	StopCancelled   StopReason = "cancelled"
	StopError       StopReason = "error"
)

// Limits end a run that does not end by itself. Zero values are replaced by
// the defaults.
type Limits struct {
	MaxSteps    int           // questions to the model
	MaxTokens   int           // input and output of all steps together
	Timeout     time.Duration // working time, waiting for approval not counted
	ToolTimeout time.Duration // one tool call
	MaxOutput   int           // bytes of one tool result that the model sees
}

// DefaultLimits are the values for everything that is not set.
var DefaultLimits = Limits{
	MaxSteps:    10,
	MaxTokens:   100_000,
	Timeout:     5 * time.Minute,
	ToolTimeout: 30 * time.Second,
	MaxOutput:   16_000,
}

const (
	maxCallsPerStep = 8
	// maxSameResult ends a run when the same call returned the same result
	// this many times. Polling something that changes is still possible.
	maxSameResult = 3
)

func (l Limits) withDefaults() Limits {
	if l.MaxSteps <= 0 {
		l.MaxSteps = DefaultLimits.MaxSteps
	}
	if l.MaxTokens <= 0 {
		l.MaxTokens = DefaultLimits.MaxTokens
	}
	if l.Timeout <= 0 {
		l.Timeout = DefaultLimits.Timeout
	}
	if l.ToolTimeout <= 0 {
		l.ToolTimeout = DefaultLimits.ToolTimeout
	}
	if l.MaxOutput <= 0 {
		l.MaxOutput = DefaultLimits.MaxOutput
	}
	return l
}

// Call is one tool call and what came back.
type Call struct {
	Tool       string          `json:"tool"`
	Input      json.RawMessage `json:"input"`
	Output     string          `json:"output"`
	Failed     bool            `json:"failed,omitempty"`
	DurationMS int64           `json:"duration_ms"`
	// Unfinished means that the tool was started and there is no result yet.
	// In a run that has ended nobody knows what the call did.
	Unfinished bool `json:"unfinished,omitempty"`
}

// Step is one answer of the model together with the calls it asked for.
type Step struct {
	Index   int       `json:"index"`
	Thought string    `json:"thought,omitempty"`
	Calls   []Call    `json:"calls,omitempty"`
	Usage   llm.Usage `json:"usage"`
	Time    time.Time `json:"time"`
}

// Approval is a tool call that a person has to decide on.
type Approval struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// Params describes one run.
type Params struct {
	SystemPrompt string
	Notes        string // results of earlier runs
	Input        string
	Model        string
	Tools        []string // the only tools this run may use
	AutoApprove  []string // tools that may have side effects without asking
	AllowedHosts []string
	Limits       Limits

	// Approve decides about calls with side effects. Without it they are
	// refused.
	Approve func(context.Context, Approval) (bool, error)
	// OnStep is called when the model has answered, and again whenever a tool
	// call of this step has started or ended. The step then replaces the one
	// with the same index.
	OnStep func(Step)
	// OnCall is called after every tool call.
	OnCall func(tool string, failed bool)
}

// Result is the end of a run.
type Result struct {
	Output string
	Stop   StopReason
	Err    error // details for every reason except StopAnswer
	Usage  llm.Usage
}

// Run executes the loop.
func Run(ctx context.Context, model llm.Provider, registry *connector.Registry, p Params) Result {
	r := &run{
		Params:   p,
		model:    model,
		registry: registry,
		limits:   p.Limits.withDefaults(),
		seen:     make(map[string]sameResult),
	}
	r.deadline = time.Now().Add(r.limits.Timeout)
	out, err := r.loop(connector.WithAllowedHosts(ctx, p.AllowedHosts))
	res := Result{Output: out, Stop: StopAnswer, Err: err, Usage: r.usage}
	if err != nil {
		res.Stop = StopError
		var stop *stopError
		if errors.As(err, &stop) {
			res.Stop = stop.reason
		}
	}
	return res
}

type stopError struct {
	reason StopReason
	text   string
}

func (e *stopError) Error() string { return e.text }

func stopf(reason StopReason, format string, args ...any) error {
	return &stopError{reason, fmt.Sprintf(format, args...)}
}

type sameResult struct {
	output string
	times  int
}

type run struct {
	Params
	model    llm.Provider
	registry *connector.Registry
	limits   Limits
	deadline time.Time
	usage    llm.Usage
	seen     map[string]sameResult
}

func (r *run) loop(ctx context.Context) (string, error) {
	messages := make([]llm.Message, 0, 2+2*r.limits.MaxSteps)
	if r.SystemPrompt != "" {
		messages = append(messages, llm.Message{Role: llm.RoleSystem, Content: r.SystemPrompt})
	}
	question := r.Input
	if r.Notes != "" {
		// Old answers can contain text from web pages, so they do not belong
		// into the system prompt.
		question = "Results of earlier runs, for information only:\n" + r.Notes + "\n\nTask:\n" + r.Input
	}
	messages = append(messages, llm.Message{Role: llm.RoleUser, Content: question})
	specs, err := r.specs()
	if err != nil {
		return "", err
	}

	for index := 1; index <= r.limits.MaxSteps; index++ {
		if err := r.expired(ctx); err != nil {
			return "", err
		}
		callCtx, cancel := context.WithDeadline(ctx, r.deadline)
		resp, err := r.model.Complete(callCtx, llm.Request{Model: r.Model, Messages: messages, Tools: specs})
		cancel()
		if err != nil {
			if stop := r.expired(ctx); stop != nil {
				return "", stop
			}
			return "", err
		}
		r.usage.Input += resp.Usage.Input
		r.usage.Output += resp.Usage.Output
		answer := resp.Message
		messages = append(messages, answer)
		step := Step{Index: index, Thought: answer.Content, Usage: resp.Usage, Time: time.Now().UTC()}

		if len(answer.ToolCalls) == 0 {
			r.report(step)
			if resp.Truncated {
				return "", errors.New("the answer of the model was cut off at its length limit")
			}
			if strings.TrimSpace(answer.Content) == "" {
				return "", errors.New("the model returned an empty answer")
			}
			return answer.Content, nil
		}
		r.report(step)
		if r.usage.Total() >= r.limits.MaxTokens {
			return "", stopf(StopTokenBudget, "used %d tokens, the limit is %d", r.usage.Total(), r.limits.MaxTokens)
		}

		var stop error
		for i, tc := range answer.ToolCalls {
			var call Call
			if i < maxCallsPerStep {
				call, stop = r.call(ctx, tc, func(started Call) {
					now := step
					now.Calls = append(step.Calls[:i:i], started) // a copy, step goes on without it
					r.report(now)
				})
			} else {
				call = failed(tc, fmt.Sprintf("not executed: at most %d calls in one step", maxCallsPerStep))
			}
			step.Calls = append(step.Calls, call)
			if i < maxCallsPerStep || i == len(answer.ToolCalls)-1 {
				r.report(step)
			}
			if stop != nil {
				break
			}
			content := call.Output
			if call.Failed {
				content = "Error: " + content
			}
			messages = append(messages, llm.Message{Role: llm.RoleTool, ToolCallID: tc.ID, Content: content})
		}
		if stop != nil {
			return "", stop
		}
	}
	return "", stopf(StopMaxSteps, "no answer after %d steps", r.limits.MaxSteps)
}

func (r *run) specs() ([]llm.ToolSpec, error) {
	out := make([]llm.ToolSpec, 0, len(r.Tools))
	for _, id := range r.Tools {
		c, err := r.registry.Get(id)
		if err != nil {
			return nil, err
		}
		if err := c.Ready(); err != nil {
			return nil, fmt.Errorf("tool %s: %w", id, err)
		}
		out = append(out, llm.ToolSpec{Name: c.ID(), Description: c.Description(), Schema: c.InputSchema()})
	}
	return out, nil
}

// expired returns the reason when the run must not go on.
func (r *run) expired(ctx context.Context) error {
	if ctx.Err() != nil {
		return stopf(StopCancelled, "%v", context.Cause(ctx))
	}
	if !time.Now().Before(r.deadline) {
		return stopf(StopTimeout, "not finished after %s", r.limits.Timeout)
	}
	return nil
}

func (r *run) report(s Step) {
	if r.OnStep != nil {
		r.OnStep(s)
	}
}

// call runs one tool call. The error is only set when the run has to end;
// everything else goes back to the model, which can then try another way.
// begin is told of the call right before the tool starts to work.
func (r *run) call(ctx context.Context, tc llm.ToolCall, begin func(Call)) (Call, error) {
	if !contains(r.Tools, tc.Name) {
		return failed(tc, fmt.Sprintf("tool %q is not available to this agent", tc.Name)), nil
	}
	tool, err := r.registry.Get(tc.Name)
	if err != nil {
		return failed(tc, err.Error()), nil
	}
	input := map[string]any{}
	if strings.TrimSpace(tc.Arguments) != "" {
		if err := json.Unmarshal([]byte(tc.Arguments), &input); err != nil || input == nil {
			return failed(tc, "the arguments are not a JSON object"), nil
		}
	}
	if err := connector.Validate(tool.InputSchema(), input); err != nil {
		return failed(tc, err.Error()), nil
	}
	effect, err := sideEffect(tool, input)
	if err != nil {
		return failed(tc, "not executed: "+err.Error()), nil
	}
	if effect && !contains(r.AutoApprove, tc.Name) {
		approved, err := r.ask(ctx, tc)
		if stop := r.expired(ctx); stop != nil {
			return failed(tc, "not executed: "+stop.Error()), stop
		}
		if err != nil {
			return failed(tc, "not executed: "+err.Error()), nil
		}
		if !approved {
			return failed(tc, "not executed: a person refused this call"), nil
		}
	}

	canonical, err := json.Marshal(input) // sorts the keys
	if err != nil {
		return failed(tc, err.Error()), nil
	}

	begin(Call{Tool: tc.Name, Input: rawInput(tc), Unfinished: true})
	start := time.Now()
	output, err := r.execute(ctx, tool, input) // from now on the input belongs to the tool
	call := Call{Tool: tc.Name, Input: rawInput(tc), Output: cut(output, r.limits.MaxOutput), DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		call.Output, call.Failed = cut(err.Error(), r.limits.MaxOutput), true
	}
	if r.OnCall != nil {
		r.OnCall(tc.Name, call.Failed)
	}
	if stop := r.expired(ctx); stop != nil {
		return call, stop
	}

	key := tc.Name + string(canonical)
	same := r.seen[key]
	if same.output != call.Output {
		same = sameResult{output: call.Output}
	}
	same.times++
	r.seen[key] = same
	if same.times >= maxSameResult {
		return call, stopf(StopRepeated, "%s returned the same result %d times", tc.Name, same.times)
	}
	return call, nil
}

// sideEffect asks the tool. A mistake in a tool must not end the server.
func sideEffect(tool connector.Connector, input map[string]any) (yes bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the tool crashed: %v", p)
		}
	}()
	return tool.SideEffect(input), nil
}

// ask waits for a person. The waiting time does not count against the timeout.
func (r *run) ask(ctx context.Context, tc llm.ToolCall) (bool, error) {
	if r.Approve == nil {
		return false, errors.New("this call needs an approval and nobody can give it")
	}
	start := time.Now()
	defer func() { r.deadline = r.deadline.Add(time.Since(start)) }()
	return r.Approve(ctx, Approval{Tool: tc.Name, Input: rawInput(tc)})
}

// toolGrace is the time a tool gets to notice that its context has ended, so
// that its own result is recorded.
const toolGrace = 500 * time.Millisecond

// execute runs the tool in its own goroutine. A tool that ignores its context
// is left behind; it must not hold the run, its slot and the server.
func (r *run) execute(ctx context.Context, tool connector.Connector, input map[string]any) (string, error) {
	end := time.Now().Add(r.limits.ToolTimeout)
	if r.deadline.Before(end) {
		end = r.deadline
	}
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		var res result
		defer func() {
			if p := recover(); p != nil {
				res = result{err: fmt.Errorf("the tool crashed: %v", p)}
			}
			done <- res
		}()
		res.out, res.err = tool.Execute(ctx, input)
	}()
	var res result
	select {
	case res = <-done:
	case <-ctx.Done():
		select {
		case res = <-done:
		case <-time.After(toolGrace):
			res.err = errors.New("it does not react and may still be working")
		}
	}
	if res.err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.err = fmt.Errorf("the tool did not finish in time: %w", res.err)
	}
	return res.out, res.err
}

func failed(tc llm.ToolCall, reason string) Call {
	return Call{Tool: tc.Name, Input: rawInput(tc), Output: reason, Failed: true}
}

// rawInput returns the arguments as valid JSON, whatever the model wrote.
func rawInput(tc llm.ToolCall) json.RawMessage {
	if strings.TrimSpace(tc.Arguments) == "" {
		return json.RawMessage(`{}`)
	}
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(tc.Arguments)) == nil {
		return compact.Bytes()
	}
	quoted, err := json.Marshal(tc.Arguments)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return quoted
}

// cut shortens a result without breaking a character.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return strings.ToValidUTF8(s, "\uFFFD")
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return strings.ToValidUTF8(s[:limit], "\uFFFD") + fmt.Sprintf("\n[cut, %d more bytes]", len(s)-limit)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
