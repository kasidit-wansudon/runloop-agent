// Package metrics counts runs, tokens and tool calls for Prometheus.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds the numbers of one server.
type Metrics struct {
	registry *prometheus.Registry
	runs     *prometheus.CounterVec
	duration *prometheus.HistogramVec
	steps    *prometheus.HistogramVec
	tokens   *prometheus.CounterVec
	calls    *prometheus.CounterVec
	active   prometheus.Gauge
}

// New returns metrics with their own registry.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		runs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_runs_total", Help: "Finished runs.",
		}, []string{"agent", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "agent_run_duration_seconds", Help: "Time from start to end of a run, waiting for approval included.",
			Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600},
		}, []string{"agent"}),
		steps: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "agent_steps_per_run", Help: "Steps of a run.",
			Buckets: []float64{1, 2, 3, 5, 8, 13, 21, 50, 100},
		}, []string{"agent"}),
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_tokens_total", Help: "Tokens used by finished runs.",
		}, []string{"agent", "kind"}),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_tool_calls_total", Help: "Executed tool calls.",
		}, []string{"tool", "status"}),
		active: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "agent_active_runs", Help: "Runs that are working now.",
		}),
	}
	m.registry.MustRegister(m.runs, m.duration, m.steps, m.tokens, m.calls, m.active)
	return m
}

// Handler serves the numbers.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Working changes the number of runs that work now.
func (m *Metrics) Working(delta int) { m.active.Add(float64(delta)) }

// Call counts one executed tool call.
func (m *Metrics) Call(tool string, failed bool) {
	status := "ok"
	if failed {
		status = "failed"
	}
	m.calls.WithLabelValues(tool, status).Inc()
}

// Finished counts one run.
func (m *Metrics) Finished(agent, status string, took time.Duration, steps, input, output int) {
	m.runs.WithLabelValues(agent, status).Inc()
	m.duration.WithLabelValues(agent).Observe(took.Seconds())
	m.steps.WithLabelValues(agent).Observe(float64(steps))
	m.tokens.WithLabelValues(agent, "input").Add(float64(input))
	m.tokens.WithLabelValues(agent, "output").Add(float64(output))
}
