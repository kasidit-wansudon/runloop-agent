package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	RunsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "agent_runs_total",
		Help: "Total number of agent runs by status",
	}, []string{"agent_id", "status"})

	RunDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "agent_run_duration_seconds",
		Help:    "Agent run duration in seconds",
		Buckets: prometheus.DefBuckets,
	}, []string{"agent_id"})

	StepsPerRun = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "agent_steps_per_run",
		Help:    "Number of ReAct steps per run",
		Buckets: []float64{1, 2, 3, 5, 8, 13, 21},
	}, []string{"agent_id"})

	ActiveRuns = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "agent_active_runs",
		Help: "Currently running agent executions",
	})

	ConnectorCalls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "agent_connector_calls_total",
		Help: "Total connector/tool calls by agents",
	}, []string{"connector", "status"})
)

// ServePrometheus starts the metrics endpoint.
func ServePrometheus(addr string) {
	http.Handle("/metrics", promhttp.Handler())
	http.ListenAndServe(addr, nil)
}
