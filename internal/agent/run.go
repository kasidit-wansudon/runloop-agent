package agent

import (
	"time"

	"github.com/kasidit-wansudon/runloop-agent/internal/executor"
	"github.com/kasidit-wansudon/runloop-agent/internal/llm"
)

// Status is the state of a run.
type Status string

// The states. Only completed means that there is an answer; stopped means
// that a limit ended the run.
const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusWaiting   Status = "waiting" // for an approval
	StatusCompleted Status = "completed"
	StatusStopped   Status = "stopped"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

// Finished tells whether the run is over.
func (s Status) Finished() bool {
	return s != StatusQueued && s != StatusRunning && s != StatusWaiting
}

// Run is one execution of an agent.
type Run struct {
	ID         string              `json:"id"`
	AgentID    string              `json:"agent_id"`
	Trigger    string              `json:"trigger"`
	Status     Status              `json:"status"`
	StopReason executor.StopReason `json:"stop_reason,omitempty"`
	Input      string              `json:"input"`
	Steps      []executor.Step     `json:"steps"`
	Output     string              `json:"output,omitempty"`
	Error      string              `json:"error,omitempty"`
	Usage      llm.Usage           `json:"usage"`
	// Pending is the call that waits for an approval.
	Pending   *Pending   `json:"pending,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// Pending is an open request for an approval.
type Pending struct {
	ID string `json:"id"`
	executor.Approval
}

// record adds a step, or replaces the last one by its newer state. The old
// steps are copied then, because snapshots share them.
func (r *Run) record(s executor.Step) {
	if last := len(r.Steps) - 1; last >= 0 && r.Steps[last].Index == s.Index {
		r.Steps = append(r.Steps[:last:last], s)
		return
	}
	r.Steps = append(r.Steps, s)
	r.Usage.Input += s.Usage.Input
	r.Usage.Output += s.Usage.Output
}

// snapshot returns a copy that the loop does not change any more. Steps are
// never edited in place, so the copy can share them.
func (r *Run) snapshot() Run {
	c := *r
	c.Steps = r.Steps[:len(r.Steps):len(r.Steps)]
	return c
}

// Event tells subscribers that something changed. For a run it carries no
// steps, because a run can be long; read the run to get them.
type Event struct {
	Type  string `json:"type"` // agent.created, agent.deleted, run.<status>, run.step
	Agent string `json:"agent_id"`
	Run   string `json:"run_id,omitempty"`
}
