package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/executor"
	"github.com/kasidit-wansudon/runloop-agent/internal/llm"
	"github.com/kasidit-wansudon/runloop-agent/internal/metrics"
	"github.com/kasidit-wansudon/runloop-agent/internal/store"
	"github.com/kasidit-wansudon/runloop-agent/internal/trigger"
)

// Errors the API has to tell apart.
var (
	ErrNotFound  = errors.New("not found")
	ErrExists    = errors.New("an agent with this id exists already")
	ErrFromFile  = errors.New("this agent comes from a file, change the file instead")
	ErrQueueFull = errors.New("too many runs are waiting")
	ErrNoRequest = errors.New("this request is not open")
	ErrStopped   = errors.New("the server is stopping")

	errByUser = errors.New("stopped by a person")
)

// Options configure an engine. Zero values are replaced by defaults.
type Options struct {
	Tools        *connector.Registry
	Model        llm.Provider // for agents without a script
	DefaultModel string
	Store        *store.Dir
	Metrics      *metrics.Metrics
	Log          zerolog.Logger

	MaxConcurrent   int           // runs that work at the same time, default 4
	MaxQueued       int           // runs that wait for their turn, default 100
	MaxWaiting      int           // an agent with so many runs that wait for an approval gets no new ones, default 100
	KeepRuns        int           // finished runs that are kept, default 500
	ApprovalTimeout time.Duration // after that an unanswered request counts as refused, default 24h
}

// Engine keeps agents and executes their runs.
type Engine struct {
	opts     Options
	triggers *trigger.Manager
	slots    chan struct{}
	root     context.Context
	stop     context.CancelCauseFunc
	working  sync.WaitGroup

	mu          sync.RWMutex
	agents      map[string]Definition
	runs        map[string]*Run
	live        map[string]*live
	subscribers map[chan Event]struct{}
	closed      bool
}

// live is what a run needs only while it works.
type live struct {
	cancel  context.CancelCauseFunc
	done    chan struct{}
	request *request // open question to a person, guarded by Engine.mu
	hasSlot bool     // only used by the goroutine of the run
}

type request struct {
	id     string
	answer chan bool
}

// NewEngine loads what the store has. Runs that were working when the server
// went down are marked as failed.
func NewEngine(opts Options) (*Engine, error) {
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = 4
	}
	if opts.MaxQueued <= 0 {
		opts.MaxQueued = 100
	}
	if opts.MaxWaiting <= 0 {
		opts.MaxWaiting = 100
	}
	if opts.KeepRuns <= 0 {
		opts.KeepRuns = 500
	}
	if opts.ApprovalTimeout <= 0 {
		opts.ApprovalTimeout = 24 * time.Hour
	}
	if opts.Metrics == nil {
		opts.Metrics = metrics.New()
	}
	if opts.Store == nil {
		opts.Store = &store.Dir{}
	}
	root, stop := context.WithCancelCause(context.Background())
	e := &Engine{
		opts:        opts,
		triggers:    trigger.NewManager(),
		slots:       make(chan struct{}, opts.MaxConcurrent),
		root:        root,
		stop:        stop,
		agents:      make(map[string]Definition),
		runs:        make(map[string]*Run),
		live:        make(map[string]*live),
		subscribers: make(map[chan Event]struct{}),
	}
	if err := e.load(); err != nil {
		stop(err)
		return nil, err
	}
	return e, nil
}

const (
	kindAgent = "agents"
	kindRun   = "runs"
)

func (e *Engine) load() error {
	err := e.opts.Store.Load(kindAgent, func(data []byte) error {
		var d Definition
		if err := json.Unmarshal(data, &d); err != nil {
			return err
		}
		return e.add(d, false)
	})
	if err != nil {
		return err
	}
	return e.opts.Store.Load(kindRun, func(data []byte) error {
		var r Run
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		if !r.Status.Finished() {
			now := time.Now()
			r.Status, r.StopReason = StatusFailed, executor.StopError
			r.Error, r.Pending, r.EndedAt = "the server stopped during this run", nil, &now
			if err := e.opts.Store.Save(kindRun, r.ID, r); err != nil {
				return err
			}
		}
		e.runs[r.ID] = &r
		return nil
	})
}

// Start begins to follow the schedules of the agents.
func (e *Engine) Start() { e.triggers.Start() }

// Shutdown cancels all runs and waits until they have ended.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.triggers.Stop()
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	e.stop(ErrStopped)
	done := make(chan struct{})
	go func() { e.working.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.subscribers {
		close(ch)
	}
	e.subscribers = make(map[chan Event]struct{})
	return nil
}

// CreateAgent adds an agent and starts to listen to its triggers.
func (e *Engine) CreateAgent(d Definition) (Definition, error) {
	if d.ID == "" {
		d.ID = uuid.NewString()
	}
	d.CreatedAt = time.Now().UTC()
	if err := e.add(d, true); err != nil {
		return Definition{}, err
	}
	e.publish(Event{Type: "agent.created", Agent: d.ID})
	return e.GetAgent(d.ID)
}

func (e *Engine) add(d Definition, save bool) error {
	if d.Name == "" {
		d.Name = d.ID
	}
	if d.Tools == nil {
		d.Tools = []string{}
	}
	if err := d.Validate(e.opts.Tools); err != nil {
		return fmt.Errorf("agent %s: %w", d.ID, err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.agents[d.ID]; ok {
		return fmt.Errorf("agent %s: %w", d.ID, ErrExists)
	}
	if save && !d.FromFile {
		if err := e.opts.Store.Save(kindAgent, d.ID, d); err != nil {
			return err
		}
	}
	id := d.ID
	err := e.triggers.Register(id, d.Triggers, func(source trigger.Config, input string) error { return e.fired(id, source, input) })
	if err != nil {
		return err
	}
	e.agents[id] = d
	return nil
}

// fired starts a run for a trigger.
func (e *Engine) fired(agentID string, source trigger.Config, input string) error {
	log := e.opts.Log.With().Str("agent", agentID).Stringer("trigger", source).Logger()
	if source.Type == trigger.Cron && e.busy(agentID) {
		log.Warn().Msg("schedule skipped, the run before is not finished")
		return nil
	}
	_, err := e.Dispatch(agentID, input, source.String())
	if err != nil {
		log.Error().Err(err).Msg("trigger could not start a run")
	}
	return err
}

func (e *Engine) busy(agentID string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for id := range e.live {
		if e.runs[id].AgentID == agentID {
			return true
		}
	}
	return false
}

// GetAgent returns one agent.
func (e *Engine) GetAgent(id string) (Definition, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	d, ok := e.agents[id]
	if !ok {
		return Definition{}, fmt.Errorf("agent %q: %w", id, ErrNotFound)
	}
	return d, nil
}

// ListAgents returns all agents sorted by name.
func (e *Engine) ListAgents() []Definition {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Definition, 0, len(e.agents))
	for _, d := range e.agents {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// DeleteAgent removes an agent with its triggers and cancels its runs. The
// finished runs stay in the list.
func (e *Engine) DeleteAgent(id string) error {
	d, err := e.GetAgent(id)
	if err != nil {
		return err
	}
	if d.FromFile {
		return ErrFromFile
	}
	if err := e.opts.Store.Delete(kindAgent, id); err != nil {
		return err
	}
	e.triggers.Unregister(id)
	e.mu.Lock()
	delete(e.agents, id)
	for runID, l := range e.live {
		if e.runs[runID].AgentID == id {
			l.cancel(errors.New("the agent was deleted"))
		}
	}
	e.mu.Unlock()
	e.publish(Event{Type: "agent.deleted", Agent: id})
	return nil
}

// Fire starts every agent that listens to this webhook or event.
func (e *Engine) Fire(kind trigger.Type, name, payload string) trigger.Fired {
	return e.triggers.Fire(kind, name, payload)
}

// Dispatch starts a run and returns at once. The run belongs to the engine,
// not to the request that asked for it.
func (e *Engine) Dispatch(agentID, input, source string) (Run, error) {
	if strings.TrimSpace(input) == "" {
		return Run{}, errors.New("the input is empty")
	}
	e.mu.Lock()
	d, ok := e.agents[agentID]
	active, waiting := e.count(agentID)
	switch {
	case e.closed:
		e.mu.Unlock()
		return Run{}, ErrStopped
	case !ok:
		e.mu.Unlock()
		return Run{}, fmt.Errorf("agent %q: %w", agentID, ErrNotFound)
	case active >= e.opts.MaxConcurrent+e.opts.MaxQueued:
		e.mu.Unlock()
		return Run{}, ErrQueueFull
	case waiting >= e.opts.MaxWaiting:
		e.mu.Unlock()
		return Run{}, fmt.Errorf("%w: %d runs of this agent need an approval first", ErrQueueFull, waiting)
	}
	run := &Run{
		ID:        uuid.NewString(),
		AgentID:   agentID,
		Trigger:   source,
		Status:    StatusQueued,
		Input:     input,
		Steps:     []executor.Step{},
		CreatedAt: time.Now().UTC(),
	}
	ctx, cancel := context.WithCancelCause(e.root)
	l := &live{cancel: cancel, done: make(chan struct{})}
	e.runs[run.ID] = run
	e.live[run.ID] = l
	first := run.snapshot()
	e.working.Add(1)
	e.mu.Unlock()

	e.record(first, "run.queued")
	go func() {
		defer e.working.Done()
		defer cancel(nil)
		defer close(l.done)
		e.execute(ctx, d, run, l)
	}()
	return first, nil
}

// count returns how many runs of all agents work or wait for their turn, and
// how many runs of this agent wait for a person. They have separate limits,
// so that forgotten requests do not block other agents. Engine.mu is held.
func (e *Engine) count(agentID string) (active, waiting int) {
	for id := range e.live {
		switch r := e.runs[id]; {
		case r.Status != StatusWaiting:
			active++
		case r.AgentID == agentID:
			waiting++
		}
	}
	return active, waiting
}

// update changes a run and tells everybody. Only the goroutine of the run
// calls it, so the changes of one run reach the store in their order.
func (e *Engine) update(run *Run, event string, change func(*Run)) {
	e.mu.Lock()
	change(run)
	now := run.snapshot()
	e.mu.Unlock()
	if event == "" {
		event = "run." + string(now.Status)
	}
	e.record(now, event)
}

func (e *Engine) record(run Run, event string) {
	if err := e.opts.Store.Save(kindRun, run.ID, run); err != nil {
		e.opts.Log.Error().Err(err).Str("run", run.ID).Msg("run could not be saved")
	}
	e.publish(Event{Type: event, Agent: run.AgentID, Run: run.ID})
}

func (e *Engine) execute(ctx context.Context, d Definition, run *Run, l *live) {
	log := e.opts.Log.With().Str("agent", d.ID).Str("run", run.ID).Logger()
	var result executor.Result
	if e.takeSlot(ctx, l) {
		now := time.Now().UTC()
		e.update(run, "", func(r *Run) { r.Status, r.StartedAt = StatusRunning, &now })
		log.Info().Str("trigger", run.Trigger).Msg("run started")
		result = executor.Run(ctx, e.provider(d), e.opts.Tools, executor.Params{
			SystemPrompt: d.SystemPrompt,
			Notes:        e.notes(d),
			Input:        run.Input,
			Model:        firstOf(d.Model, e.opts.DefaultModel),
			Tools:        d.Tools,
			AutoApprove:  d.AutoApprove,
			AllowedHosts: d.AllowedHosts,
			Limits:       d.Limits.forRun(),
			Approve: func(ctx context.Context, a executor.Approval) (bool, error) {
				return e.waitForPerson(ctx, run, l, a)
			},
			OnStep: func(s executor.Step) {
				e.update(run, "run.step", func(r *Run) { r.record(s) })
			},
			OnCall: e.opts.Metrics.Call,
		})
		e.freeSlot(l)
	} else {
		result = executor.Result{Stop: executor.StopCancelled, Err: context.Cause(ctx)}
	}
	e.finish(run, result)
	log.Info().Str("status", string(run.Status)).Str("reason", string(result.Stop)).AnErr("error", result.Err).
		Int("steps", len(run.Steps)).Int("tokens", result.Usage.Total()).Msg("run ended")
}

func (e *Engine) finish(run *Run, result executor.Result) {
	e.update(run, "run.ended", func(r *Run) {
		now := time.Now().UTC()
		r.EndedAt, r.StopReason, r.Output, r.Pending = &now, result.Stop, result.Output, nil
		switch result.Stop {
		case executor.StopAnswer:
			r.Status = StatusCompleted
		case executor.StopError:
			r.Status = StatusFailed
		case executor.StopCancelled:
			r.Status = StatusCancelled
		default:
			r.Status = StatusStopped
		}
		if result.Err != nil {
			r.Error = result.Err.Error()
		}
		delete(e.live, r.ID)
	})
	e.opts.Metrics.Finished(run.AgentID, string(run.Status), run.EndedAt.Sub(run.CreatedAt), len(run.Steps), run.Usage.Input, run.Usage.Output)
	e.prune()
}

func (e *Engine) provider(d Definition) llm.Provider {
	if len(d.Script) > 0 {
		return &llm.Scripted{Turns: d.Script}
	}
	if firstOf(d.Model, e.opts.DefaultModel) == "" {
		return broken{errors.New("no model: set OPENAI_MODEL or the model of the agent")}
	}
	if e.opts.Model == nil {
		return broken{llm.ErrNoKey}
	}
	return e.opts.Model
}

// broken lets a run fail with a clear message.
type broken struct{ err error }

func (b broken) Name() string { return "none" }

func (b broken) Complete(context.Context, llm.Request) (llm.Response, error) {
	return llm.Response{}, b.err
}

func (e *Engine) takeSlot(ctx context.Context, l *live) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case e.slots <- struct{}{}:
		l.hasSlot = true
		e.opts.Metrics.Working(1)
		return true
	case <-ctx.Done():
		return false
	}
}

func (e *Engine) freeSlot(l *live) {
	if !l.hasSlot {
		return
	}
	l.hasSlot = false
	<-e.slots
	e.opts.Metrics.Working(-1)
}

// waitForPerson gives the slot back while it waits, so that forgotten
// requests do not block other agents.
func (e *Engine) waitForPerson(ctx context.Context, run *Run, l *live, a executor.Approval) (bool, error) {
	req := &request{id: uuid.NewString(), answer: make(chan bool, 1)}
	e.update(run, "", func(r *Run) {
		l.request = req
		r.Status, r.Pending = StatusWaiting, &Pending{ID: req.id, Approval: a}
	})
	e.freeSlot(l)
	timeout := time.NewTimer(e.opts.ApprovalTimeout)
	defer timeout.Stop()
	var approved bool
	var err error
	select {
	case approved = <-req.answer:
	case <-timeout.C:
		err = fmt.Errorf("nobody answered within %s", e.opts.ApprovalTimeout)
	case <-ctx.Done():
		return false, context.Cause(ctx)
	}
	// The request is closed before the run waits for a slot, which can take
	// long: nobody shall see or answer it any more.
	e.update(run, "", func(r *Run) {
		l.request = nil
		r.Status, r.Pending = StatusQueued, nil
	})
	if err != nil {
		select {
		case approved = <-req.answer: // it came in the last moment
			err = nil
		default:
		}
	}
	if !e.takeSlot(ctx, l) {
		return false, context.Cause(ctx)
	}
	e.update(run, "", func(r *Run) { r.Status = StatusRunning })
	return approved, err
}

// Decide answers the open request of a run. The caller names the request, so
// that a second click never approves a call that nobody has seen.
func (e *Engine) Decide(runID, requestID string, approve bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	run, ok := e.runs[runID]
	if !ok {
		return fmt.Errorf("run %q: %w", runID, ErrNotFound)
	}
	l := e.live[runID]
	if l == nil || l.request == nil || l.request.id != requestID {
		return ErrNoRequest
	}
	l.request.answer <- approve // has room for one answer
	l.request = nil
	run.Status, run.Pending = StatusQueued, nil // the goroutine of the run saves it
	return nil
}

// Cancel ends a run.
func (e *Engine) Cancel(runID string) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if _, ok := e.runs[runID]; !ok {
		return fmt.Errorf("run %q: %w", runID, ErrNotFound)
	}
	if l := e.live[runID]; l != nil {
		l.cancel(errByUser)
	}
	return nil
}

// Wait blocks until the run has ended.
func (e *Engine) Wait(ctx context.Context, runID string) (Run, error) {
	e.mu.RLock()
	l := e.live[runID]
	e.mu.RUnlock()
	if l != nil {
		select {
		case <-l.done:
		case <-ctx.Done():
			return Run{}, ctx.Err()
		}
	}
	return e.GetRun(runID)
}

// GetRun returns one run with all steps.
func (e *Engine) GetRun(id string) (Run, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	r, ok := e.runs[id]
	if !ok {
		return Run{}, fmt.Errorf("run %q: %w", id, ErrNotFound)
	}
	return r.snapshot(), nil
}

// ListRuns returns the runs that wait for a person and then all others, the
// newest first. An empty agentID means all.
func (e *Engine) ListRuns(agentID string, limit int) []Run {
	e.mu.RLock()
	out := make([]Run, 0, len(e.runs))
	for _, r := range e.runs {
		if agentID == "" || r.AgentID == agentID {
			out = append(out, r.snapshot())
		}
	}
	e.mu.RUnlock()
	waitingFirst(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func waitingFirst(runs []Run) {
	sort.Slice(runs, func(i, j int) bool {
		if a, b := runs[i].Status == StatusWaiting, runs[j].Status == StatusWaiting; a != b {
			return a
		}
		if !runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].CreatedAt.After(runs[j].CreatedAt)
		}
		return runs[i].ID < runs[j].ID
	})
}

// prune forgets the oldest finished runs.
func (e *Engine) prune() {
	finished := 0
	for _, r := range e.ListRuns("", 0) {
		if !r.Status.Finished() {
			continue
		}
		if finished++; finished <= e.opts.KeepRuns {
			continue
		}
		e.mu.Lock()
		delete(e.runs, r.ID)
		e.mu.Unlock()
		if err := e.opts.Store.Delete(kindRun, r.ID); err != nil {
			e.opts.Log.Error().Err(err).Str("run", r.ID).Msg("old run could not be deleted")
		}
	}
}

const maxNote = 2000 // bytes of one earlier answer

// notes returns the latest answers of the agent, the oldest first.
func (e *Engine) notes(d Definition) string {
	if d.Remember == 0 {
		return ""
	}
	var notes []string
	for _, r := range e.ListRuns(d.ID, 0) {
		if r.Status != StatusCompleted {
			continue
		}
		answer := r.Output
		if len(answer) > maxNote {
			answer = strings.ToValidUTF8(answer[:maxNote], "") + " [cut]"
		}
		notes = append([]string{r.EndedAt.Format("2006-01-02 15:04 MST") + ": " + answer}, notes...)
		if len(notes) == d.Remember {
			break
		}
	}
	return strings.Join(notes, "\n")
}

// Subscribe returns a channel with all events from now on, and a function
// that ends the subscription. A subscriber that does not keep up loses events.
func (e *Engine) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 256)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		close(ch)
		return ch, func() {}
	}
	e.subscribers[ch] = struct{}{}
	return ch, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, ok := e.subscribers[ch]; ok {
			delete(e.subscribers, ch)
			close(ch)
		}
	}
}

func (e *Engine) publish(ev Event) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for ch := range e.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
