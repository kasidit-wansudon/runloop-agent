package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/executor"
	"github.com/kasidit-wansudon/runloop-agent/internal/llm"
	"github.com/kasidit-wansudon/runloop-agent/internal/store"
	"github.com/kasidit-wansudon/runloop-agent/internal/trigger"
)

type modelFunc func(context.Context, llm.Request) (llm.Response, error)

func (f modelFunc) Name() string { return "test" }
func (f modelFunc) Complete(ctx context.Context, r llm.Request) (llm.Response, error) {
	return f(ctx, r)
}

// blocked is a model that answers when the channel is closed.
func blocked(open <-chan struct{}) llm.Provider {
	return modelFunc(func(ctx context.Context, _ llm.Request) (llm.Response, error) {
		select {
		case <-open:
			return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
	})
}

func newEngine(t *testing.T, o Options) *Engine {
	t.Helper()
	o.Log = zerolog.Nop()
	o.DefaultModel = "test"
	if o.Tools == nil {
		o.Tools = connector.Builtin(connector.Config{Workspace: t.TempDir()})
	}
	e, err := NewEngine(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := e.Shutdown(ctx); err != nil {
			t.Error("shutdown:", err)
		}
	})
	return e
}

func create(t *testing.T, e *Engine, d Definition) {
	t.Helper()
	if _, err := e.CreateAgent(d); err != nil {
		t.Fatal(err)
	}
}

func dispatch(t *testing.T, e *Engine, id string) string {
	t.Helper()
	run, err := e.Dispatch(id, "go", "test")
	if err != nil {
		t.Fatal(err)
	}
	return run.ID
}

func wait(t *testing.T, e *Engine, id string) Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	run, err := e.Wait(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited in vain for: " + what)
		}
	}
}

func hasStatus(e *Engine, id string, s Status) func() bool {
	return func() bool { r, _ := e.GetRun(id); return r.Status == s }
}

var say = []llm.ScriptedTurn{
	{Say: "looking", Calls: []llm.ScriptedCall{{Tool: "current_time"}}},
	{Say: "It is {{last_result}}"},
}

var write = []llm.ScriptedTurn{
	{Calls: []llm.ScriptedCall{{Tool: "write_file", Input: map[string]any{"path": "a", "content": "x"}}}},
	{Calls: []llm.ScriptedCall{{Tool: "write_file", Input: map[string]any{"path": "b", "content": "x"}}}},
	{Say: "{{last_result}}"},
}

func TestRunIsRecordedOnce(t *testing.T) {
	e := newEngine(t, Options{})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say})
	run := wait(t, e, dispatch(t, e, "clock"))
	if run.Status != StatusCompleted || !strings.HasPrefix(run.Output, "It is ") || run.EndedAt == nil {
		t.Fatalf("run = %+v", run)
	}
	if len(run.Steps) != 2 {
		t.Errorf("%d steps, want 2", len(run.Steps))
	}
	if run.Usage.Total() == 0 || run.Usage.Total() != run.Steps[0].Usage.Total()+run.Steps[1].Usage.Total() {
		t.Errorf("usage = %+v", run.Usage)
	}
}

func TestLimitIsNotSuccess(t *testing.T) {
	e := newEngine(t, Options{})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say, Limits: Limits{MaxSteps: 1}})
	run := wait(t, e, dispatch(t, e, "clock"))
	if run.Status != StatusStopped || run.StopReason != executor.StopMaxSteps || run.Error == "" {
		t.Errorf("run = %+v", run)
	}
}

func TestDispatchErrors(t *testing.T) {
	open := make(chan struct{})
	defer close(open)
	e := newEngine(t, Options{Model: blocked(open), MaxConcurrent: 1, MaxQueued: 1})
	create(t, e, Definition{ID: "a"})
	if _, err := e.Dispatch("nobody", "go", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown agent: %v", err)
	}
	if _, err := e.Dispatch("a", " \n", ""); err == nil {
		t.Error("empty input accepted")
	}
	first, second := dispatch(t, e, "a"), dispatch(t, e, "a")
	if _, err := e.Dispatch("a", "go", ""); !errors.Is(err, ErrQueueFull) {
		t.Errorf("third run: %v", err)
	}
	until(t, "one running, one queued", func() bool {
		return hasStatus(e, first, StatusRunning)() != hasStatus(e, second, StatusRunning)()
	})
}

func TestApproval(t *testing.T) {
	e := newEngine(t, Options{MaxConcurrent: 1})
	create(t, e, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say})
	id := dispatch(t, e, "writer")
	until(t, "first request", hasStatus(e, id, StatusWaiting))
	run, _ := e.GetRun(id)
	first := run.Pending.ID
	if run.Pending.Tool != "write_file" || !strings.Contains(string(run.Pending.Input), `"path":"a"`) {
		t.Errorf("pending = %+v", run.Pending)
	}

	// A waiting run must not block the only slot.
	if other := wait(t, e, dispatch(t, e, "clock")); other.Status != StatusCompleted {
		t.Errorf("other run = %s", other.Status)
	}

	if err := e.Decide(id, first, true); err != nil {
		t.Fatal(err)
	}
	until(t, "second request", func() bool { r, _ := e.GetRun(id); return r.Pending != nil && r.Pending.ID != first })
	if err := e.Decide(id, first, true); !errors.Is(err, ErrNoRequest) {
		t.Errorf("a second click on the first request approved the next one: %v", err)
	}
	run, _ = e.GetRun(id)
	if err := e.Decide(id, run.Pending.ID, false); err != nil {
		t.Fatal(err)
	}
	run = wait(t, e, id)
	if run.Status != StatusCompleted || run.Steps[0].Calls[0].Failed || !run.Steps[1].Calls[0].Failed || run.Pending != nil {
		t.Errorf("run = %+v", run)
	}
}

func TestOpenRequestsDoNotBlockOtherAgents(t *testing.T) {
	e := newEngine(t, Options{MaxConcurrent: 1, MaxQueued: 1, MaxWaiting: 3})
	create(t, e, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say})
	var waiting string
	for i := 0; i < 3; i++ {
		waiting = dispatch(t, e, "writer")
		until(t, "request", hasStatus(e, waiting, StatusWaiting))
	}
	if run := wait(t, e, dispatch(t, e, "clock")); run.Status != StatusCompleted {
		t.Errorf("run = %+v", run)
	}
	// The agent itself has a limit, or its open runs would fill the memory.
	if _, err := e.Dispatch("writer", "go", ""); !errors.Is(err, ErrQueueFull) || !strings.Contains(err.Error(), "need an approval") {
		t.Errorf("fourth run: %v", err)
	}
	if err := e.Cancel(waiting); err != nil {
		t.Fatal(err)
	}
	wait(t, e, waiting)
	dispatch(t, e, "writer")
}

// The answer to a request counts at once, also when all slots are taken.
func TestDecisionWhileAllSlotsAreTaken(t *testing.T) {
	for name, limit := range map[string]time.Duration{"answered": time.Hour, "expired": 500 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			open := make(chan struct{})
			e := newEngine(t, Options{Model: blocked(open), MaxConcurrent: 1, ApprovalTimeout: limit})
			create(t, e, Definition{ID: "slow"})
			create(t, e, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
			id := dispatch(t, e, "writer")
			until(t, "request", hasStatus(e, id, StatusWaiting))
			run, _ := e.GetRun(id)
			request := run.Pending.ID
			until(t, "other run", hasStatus(e, dispatch(t, e, "slow"), StatusRunning))
			if limit == time.Hour {
				if err := e.Decide(id, request, true); err != nil {
					t.Fatal(err)
				}
				if run, _ = e.GetRun(id); run.Status != StatusQueued || run.Pending != nil {
					t.Errorf("after the answer: %s, %+v", run.Status, run.Pending)
				}
			} else {
				until(t, "end of the request", hasStatus(e, id, StatusQueued))
			}
			if err := e.Decide(id, request, true); !errors.Is(err, ErrNoRequest) {
				t.Errorf("second answer: %v", err)
			}
			close(open)
			until(t, "next step", func() bool { r, _ := e.GetRun(id); return len(r.Steps) > 1 })
			if run, _ = e.GetRun(id); run.Steps[0].Calls[0].Failed != (name == "expired") {
				t.Errorf("call = %+v", run.Steps[0].Calls[0])
			}
		})
	}
}

func TestApprovalTimeout(t *testing.T) {
	e := newEngine(t, Options{ApprovalTimeout: 10 * time.Millisecond})
	create(t, e, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
	if run := wait(t, e, dispatch(t, e, "writer")); !strings.Contains(run.Output, "nobody answered") {
		t.Errorf("output = %q", run.Output)
	}
}

func TestCancel(t *testing.T) {
	e := newEngine(t, Options{Model: blocked(nil), MaxConcurrent: 2})
	create(t, e, Definition{ID: "slow"})
	create(t, e, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
	running, waiting := dispatch(t, e, "slow"), dispatch(t, e, "writer")
	until(t, "running", hasStatus(e, running, StatusRunning))
	until(t, "waiting", hasStatus(e, waiting, StatusWaiting))
	// Fill the slot that the waiting run gave back.
	other := dispatch(t, e, "slow")
	until(t, "other running", hasStatus(e, other, StatusRunning))
	queued := dispatch(t, e, "slow")
	for _, id := range []string{queued, waiting, running} {
		if err := e.Cancel(id); err != nil {
			t.Fatal(err)
		}
		if run := wait(t, e, id); run.Status != StatusCancelled || run.Error != errByUser.Error() || run.Pending != nil {
			t.Errorf("run = %+v", run)
		}
	}
	if err := e.Cancel(running); err != nil {
		t.Errorf("cancel of a finished run: %v", err)
	}
	if err := e.Cancel("nothing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancel of an unknown run: %v", err)
	}
}

func TestDeleteAgent(t *testing.T) {
	e := newEngine(t, Options{Model: blocked(nil)})
	hook := []trigger.Config{{Type: trigger.Webhook, Path: "x"}}
	create(t, e, Definition{ID: "a", Triggers: hook})
	create(t, e, Definition{ID: "file", FromFile: true})
	if e.Fire(trigger.Webhook, "x", "go").Started != 1 {
		t.Fatal("the trigger of a new agent does not work")
	}
	run := e.ListRuns("a", 0)[0]
	if run.Trigger != "webhook x" || run.Input != "go" {
		t.Errorf("run = %+v", run)
	}
	if err := e.DeleteAgent("a"); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, e, run.ID); got.Status != StatusCancelled {
		t.Errorf("the run of a deleted agent is %s", got.Status)
	}
	if e.Fire(trigger.Webhook, "x", "go").Started != 0 {
		t.Error("the trigger of a deleted agent still works")
	}
	if err := e.DeleteAgent("file"); !errors.Is(err, ErrFromFile) {
		t.Errorf("agent from a file: %v", err)
	}
	if _, err := e.CreateAgent(Definition{ID: "file"}); !errors.Is(err, ErrExists) {
		t.Errorf("second agent with the same id: %v", err)
	}
}

func TestScheduleDoesNotPileUp(t *testing.T) {
	e := newEngine(t, Options{Model: blocked(nil)})
	create(t, e, Definition{ID: "a"})
	cron := trigger.Config{Type: trigger.Cron, Cron: "* * * * *"}
	_ = e.fired("a", cron, "go")
	_ = e.fired("a", cron, "go")
	if n := len(e.ListRuns("a", 0)); n != 1 {
		t.Errorf("%d runs at the same time", n)
	}
}

func TestRestart(t *testing.T) {
	dir, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := newEngine(t, Options{Store: dir})
	create(t, first, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say, Triggers: []trigger.Config{{Type: trigger.Event, Event: "x"}}})
	create(t, first, Definition{ID: "file", FromFile: true})
	done := wait(t, first, dispatch(t, first, "clock"))
	create(t, first, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
	stopped := dispatch(t, first, "writer")
	until(t, "request", hasStatus(first, stopped, StatusWaiting))
	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Dispatch("clock", "go", ""); !errors.Is(err, ErrStopped) {
		t.Errorf("run on a stopped engine: %v", err)
	}
	// As after a crash: the file still says that the run is working.
	lost := Run{ID: "lost", AgentID: "clock", Status: StatusWaiting, Pending: &Pending{ID: "q"}, CreatedAt: time.Now()}
	if err := dir.Save(kindRun, lost.ID, lost); err != nil {
		t.Fatal(err)
	}

	second := newEngine(t, Options{Store: dir})
	if got, err := second.GetRun(done.ID); err != nil || got.Output != done.Output || len(got.Steps) != 2 {
		t.Errorf("finished run = %+v, %v", got, err)
	}
	if got, err := second.GetRun("lost"); err != nil || got.Status != StatusFailed || got.Pending != nil || got.EndedAt == nil {
		t.Errorf("lost run = %+v, %v", got, err)
	}
	if got, err := second.GetRun(stopped); err != nil || got.Status != StatusCancelled || got.Error != ErrStopped.Error() {
		t.Errorf("run at a normal stop = %+v, %v", got, err)
	}
	if _, err := second.GetAgent("file"); !errors.Is(err, ErrNotFound) {
		t.Error("an agent from a file was saved, a deleted file would come back")
	}
	if second.Fire(trigger.Event, "x", "go").Started != 1 {
		t.Error("the trigger is gone after the restart")
	}
}

// While a step is not finished, and after a crash in it, the record has to
// show what was done already, or somebody does it a second time.
func TestCallsAreRecordedAtOnce(t *testing.T) {
	path := t.TempDir()
	dir, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	open := make(chan struct{})
	tools := connector.Builtin(connector.Config{Workspace: t.TempDir()})
	tools.Register(&slowTool{open})
	first := newEngine(t, Options{Store: dir, Tools: tools})
	t.Cleanup(func() { close(open) }) // before the shutdown
	create(t, first, Definition{ID: "a", Tools: []string{"write_file", "slow"}, AutoApprove: []string{"slow"}, Script: []llm.ScriptedTurn{
		{Say: "both", Calls: []llm.ScriptedCall{{Tool: "slow"}, {Tool: "write_file", Input: map[string]any{"path": "a", "content": "x"}}, {Tool: "slow"}}},
		{Say: "done"},
	}})
	id := dispatch(t, first, "a")
	open <- struct{}{} // ends the first call
	until(t, "request", hasStatus(first, id, StatusWaiting))
	run, _ := first.GetRun(id)
	if len(run.Steps) != 1 || len(run.Steps[0].Calls) != 1 || run.Steps[0].Calls[0].Output != "sent" || run.Usage.Total() == 0 {
		t.Errorf("the person who decides sees %+v", run.Steps)
	}
	if err := first.Decide(id, run.Pending.ID, true); err != nil {
		t.Fatal(err)
	}
	until(t, "third call", func() bool { r, _ := first.GetRun(id); return len(r.Steps[0].Calls) == 3 })
	usage := run.Usage

	// What a server finds that starts after a crash.
	crash, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	until(t, "saved record", func() bool {
		var saved Run
		if err := dir.Load(kindRun, func(data []byte) error { return json.Unmarshal(data, &saved) }); err != nil {
			t.Fatal(err)
		}
		if err := crash.Save(kindRun, saved.ID, saved); err != nil {
			t.Fatal(err)
		}
		return len(saved.Steps[0].Calls) == 3
	})
	second := newEngine(t, Options{Store: crash})
	run, err = second.GetRun(id)
	if err != nil || run.Status != StatusFailed || run.Usage != usage {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if calls := run.Steps[0].Calls; calls[0].Unfinished || calls[1].Unfinished || !calls[2].Unfinished {
		t.Errorf("calls = %+v", calls)
	}
}

// slowTool ends one call for every value in the channel.
type slowTool struct{ open chan struct{} }

func (*slowTool) ID() string                     { return "slow" }
func (*slowTool) Description() string            { return "" }
func (*slowTool) InputSchema() map[string]any    { return map[string]any{"type": "object"} }
func (*slowTool) SideEffect(map[string]any) bool { return true }
func (*slowTool) Ready() error                   { return nil }
func (s *slowTool) Execute(ctx context.Context, _ map[string]any) (string, error) {
	select {
	case <-s.open:
		return "sent", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestOldRunsAreForgotten(t *testing.T) {
	dir, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, Options{Store: dir, KeepRuns: 2})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say})
	var last string
	for i := 0; i < 5; i++ {
		last = dispatch(t, e, "clock")
		wait(t, e, last)
	}
	until(t, "two runs", func() bool { return len(e.ListRuns("", 0)) == 2 })
	if e.ListRuns("", 1)[0].ID != last {
		t.Error("the newest run was forgotten")
	}
	until(t, "two files", func() bool {
		files := 0
		if err := dir.Load(kindRun, func([]byte) error { files++; return nil }); err != nil {
			t.Fatal(err)
		}
		return files == 2
	})
}

func TestOpenRequestsAreListedFirst(t *testing.T) {
	e := newEngine(t, Options{})
	create(t, e, Definition{ID: "writer", Tools: []string{"write_file"}, Script: write})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say})
	waiting := dispatch(t, e, "writer")
	until(t, "request", hasStatus(e, waiting, StatusWaiting))
	var last string
	for i := 0; i < 3; i++ {
		last = dispatch(t, e, "clock")
		wait(t, e, last)
	}
	if runs := e.ListRuns("", 2); runs[0].ID != waiting || runs[1].ID != last {
		t.Errorf("runs = %+v", runs)
	}
}

func TestRemember(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	n := 0
	model := modelFunc(func(_ context.Context, r llm.Request) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		asked = append(asked, r.Messages[len(r.Messages)-1].Content)
		return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "answer " + string(rune('0'+n))}}, nil
	})
	e := newEngine(t, Options{Model: model})
	create(t, e, Definition{ID: "a", Remember: 2})
	for i := 0; i < 4; i++ {
		wait(t, e, dispatch(t, e, "a"))
	}
	if asked[0] != "go" {
		t.Errorf("first question = %q", asked[0])
	}
	last := asked[3]
	two, three := strings.Index(last, "answer 2"), strings.Index(last, "answer 3")
	if strings.Contains(last, "answer 1") || two < 0 || three < two {
		t.Errorf("fourth question = %q", last)
	}
}

func TestMissingConfigurationIsExplained(t *testing.T) {
	e := newEngine(t, Options{Model: llm.NewOpenAI("", "")})
	create(t, e, Definition{ID: "a"})
	create(t, e, Definition{ID: "b", Tools: []string{"slack"}})
	if run := wait(t, e, dispatch(t, e, "a")); run.Status != StatusFailed || !strings.Contains(run.Error, "OPENAI_API_KEY") {
		t.Errorf("run = %+v", run)
	}
	if run := wait(t, e, dispatch(t, e, "b")); !strings.Contains(run.Error, "SLACK_BOT_TOKEN") {
		t.Errorf("run = %+v", run)
	}
}

func TestSubscribers(t *testing.T) {
	e := newEngine(t, Options{})
	create(t, e, Definition{ID: "clock", Tools: []string{"current_time"}, Script: say})
	events, end := e.Subscribe()
	_, forget := e.Subscribe() // never read: must not stop anybody
	defer forget()
	id := dispatch(t, e, "clock")
	var got []string
	for ev := range events {
		if ev.Run != id || ev.Agent != "clock" {
			t.Errorf("event = %+v", ev)
		}
		got = append(got, ev.Type)
		if ev.Type == "run.ended" {
			break
		}
	}
	if s := strings.Join(got, " "); s != "run.queued run.running run.step run.step run.step run.step run.ended" {
		t.Errorf("events = %s", s)
	}
	end()
	end() // twice is allowed
	if _, ok := <-events; ok {
		t.Error("the channel is open after the end")
	}
}
