package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/agent"
	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/metrics"
	"github.com/kasidit-wansudon/runloop-agent/internal/web"
)

const clock = `{"id":"clock","tools":["current_time"],"script":[{"calls":[{"tool":"current_time","input":{}}]},{"say":"{{last_result}}"}],
	"triggers":[{"type":"webhook","path":"push"},{"type":"event","event":"deploy"}]}`

type fixture struct {
	t      *testing.T
	engine *agent.Engine
	router http.Handler
	token  string
}

func start(t *testing.T, token, secret string) *fixture {
	t.Helper()
	return startWith(t, token, secret, agent.Options{})
}

func startWith(t *testing.T, token, secret string, o agent.Options) *fixture {
	t.Helper()
	tools := connector.Builtin(connector.Config{Workspace: t.TempDir()})
	numbers := metrics.New()
	o.Tools, o.Metrics, o.Log = tools, numbers, zerolog.Nop()
	engine, err := agent.NewEngine(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return &fixture{t: t, engine: engine, token: token, router: NewRouter(Config{
		Engine: engine, Tools: tools, Metrics: numbers, Log: zerolog.Nop(), Token: token, WebhookSecret: secret, Dashboard: web.Handler(),
	})}
}

// do sends a request; headers are pairs of name and value.
func (f *fixture) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	if f.token != "" {
		r.Header.Set("Authorization", "Bearer "+f.token)
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			r.Host = headers[i+1]
		}
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}

func (f *fixture) want(status int, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	f.t.Helper()
	if w.Code != status {
		f.t.Fatalf("status %d instead of %d: %s", w.Code, status, w.Body)
	}
	return w
}

func TestAgentAndRun(t *testing.T) {
	f := start(t, "", "")
	f.want(201, f.do("POST", "/api/v1/agents", clock))
	f.want(409, f.do("POST", "/api/v1/agents", clock))
	f.want(422, f.do("POST", "/api/v1/agents", `{"id":"x","tools":["shell"]}`))
	f.want(400, f.do("POST", "/api/v1/agents", `{"id":"x","max_step":3}`))
	f.want(404, f.do("GET", "/api/v1/agents/nobody", ""))
	f.want(404, f.do("POST", "/api/v1/agents/nobody/run", `{"input":"go"}`))
	f.want(422, f.do("POST", "/api/v1/agents/clock/run", `{"input":""}`))

	var started struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(f.want(202, f.do("POST", "/api/v1/agents/clock/run", `{"input":"go"}`)).Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	// The request is over; the run goes on without it.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if run, err := f.engine.Wait(ctx, started.RunID); err != nil || run.Status != agent.StatusCompleted {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if body := f.want(200, f.do("GET", "/api/v1/runs/"+started.RunID, "")).Body.String(); !strings.Contains(body, `"tool":"current_time"`) {
		t.Errorf("run = %s", body)
	}
	if body := f.want(200, f.do("GET", "/api/v1/runs?agent=clock", "")).Body.String(); !strings.Contains(body, `"steps":null`) {
		t.Errorf("runs = %s", body)
	}
	f.want(400, f.do("GET", "/api/v1/runs?limit=0", ""))
	f.want(204, f.do("POST", "/api/v1/runs/"+started.RunID+"/cancel", `{}`))
	f.want(409, f.do("POST", "/api/v1/runs/"+started.RunID+"/decision", `{"request_id":"x","approve":true}`))
	f.want(400, f.do("POST", "/api/v1/runs/"+started.RunID+"/decision", `{"request_id":"x"}`))
	if body := f.want(200, f.do("GET", "/metrics", "")).Body.String(); !strings.Contains(body, `agent_runs_total{agent="clock",status="completed"} 1`) {
		t.Errorf("metrics = %s", body)
	}
	if body := f.want(200, f.do("GET", "/api/v1/connectors", "")).Body.String(); !strings.Contains(body, "SLACK_BOT_TOKEN is not set") {
		t.Errorf("tools = %s", body)
	}
	f.want(204, f.do("DELETE", "/api/v1/agents/clock", ""))
}

func TestToken(t *testing.T) {
	f := start(t, "right", "")
	for _, path := range []string{"/api/v1/agents", "/api/v1/stream", "/metrics"} {
		for _, header := range []string{"", "Bearer wrong", "Bearer ", "right"} {
			f.want(401, f.do("GET", path, "", "Authorization", header))
		}
	}
	f.want(200, f.do("GET", "/api/v1/agents", "", "Host", "agents.example.com"))
	f.want(200, f.do("GET", "/health", "", "Authorization", ""))
	f.want(200, f.do("GET", "/", "", "Authorization", ""))
}

func TestWithoutTokenOnlyThisComputer(t *testing.T) {
	f := start(t, "", "")
	for host, status := range map[string]int{
		"localhost:8080": 200, "127.0.0.1": 200, "[::1]:8080": 200,
		"evil.example.com": 403, "localhost.evil.com:8080": 403, "192.168.1.5:8080": 403, "": 403,
	} {
		if w := f.do("GET", "/api/v1/agents", "", "Host", host); w.Code != status {
			t.Errorf("host %q: status %d", host, w.Code)
		}
	}
	// What a form on another web site can send without a question.
	f.want(415, f.do("POST", "/api/v1/agents", clock, "Content-Type", "text/plain"))
	if h := f.do("GET", "/api/v1/agents", "", "Origin", "https://evil.example.com").Header(); h.Get("Access-Control-Allow-Origin") != "" {
		t.Error("other web sites may read the API")
	}
}

func TestWebhook(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		f := start(t, "", "")
		f.want(201, f.do("POST", "/api/v1/agents", clock))
		f.want(202, f.do("POST", "/webhooks/push", "hello", "Content-Type", "text/plain"))
		if run := f.engine.ListRuns("clock", 0)[0]; run.Input != "hello" {
			t.Errorf("input = %q", run.Input)
		}
		f.want(404, f.do("POST", "/webhooks/other", "hello"))
		f.want(403, f.do("POST", "/webhooks/push", "hello", "Origin", "https://evil.example.com"))
		f.want(413, f.do("POST", "/webhooks/push", strings.Repeat("x", maxRequest+1)))
	})
	t.Run("signed", func(t *testing.T) {
		f := start(t, "tok", "s3")
		f.want(201, f.do("POST", "/api/v1/agents", clock))
		f.want(202, f.do("POST", "/webhooks/push", "hello", "Authorization", "", connector.SignatureHeader, connector.Sign("s3", []byte("hello"))))
		f.want(401, f.do("POST", "/webhooks/push", "hello!", connector.SignatureHeader, connector.Sign("s3", []byte("hello"))))
		f.want(401, f.do("POST", "/webhooks/push", "hello"))
	})
	t.Run("token without secret", func(t *testing.T) {
		f := start(t, "tok", "")
		f.want(201, f.do("POST", "/api/v1/agents", clock))
		f.want(403, f.do("POST", "/webhooks/push", "hello"))
	})
}

func TestEvent(t *testing.T) {
	f := start(t, "", "")
	f.want(201, f.do("POST", "/api/v1/agents", clock))
	if body := f.want(202, f.do("POST", "/api/v1/events/deploy", `{"payload":"v2"}`)).Body.String(); body != "{\"agents\":1}\n" {
		t.Errorf("body = %s", body)
	}
	if run := f.engine.ListRuns("clock", 0)[0]; run.Input != "v2" || run.Trigger != "event deploy" {
		t.Errorf("run = %+v", run)
	}
}

// Every 202 stands for a run, otherwise the sender believes that a lost
// webhook has arrived.
func TestFullQueueIsReported(t *testing.T) {
	f := startWith(t, "", "", agent.Options{MaxConcurrent: 1, MaxQueued: 1, MaxWaiting: 1})
	f.want(201, f.do("POST", "/api/v1/agents", clock))
	f.want(201, f.do("POST", "/api/v1/agents", `{"id":"writer","tools":["write_file"],"triggers":[{"type":"webhook","path":"write"},{"type":"event","event":"write"},{"type":"event","event":"deploy"}],
		"script":[{"calls":[{"tool":"write_file","input":{"path":"a","content":"x"}}]},{"say":"done"}]}`))
	f.want(202, f.do("POST", "/webhooks/write", "go"))
	for end := time.Now().Add(5 * time.Second); f.engine.ListRuns("writer", 0)[0].Status != agent.StatusWaiting; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the run does not ask")
		}
	}
	for _, path := range []string{"/webhooks/write", "/api/v1/events/write"} {
		if body := f.want(429, f.do("POST", path, `{"payload":"go"}`)).Body.String(); !strings.Contains(body, "need an approval first") {
			t.Errorf("%s: %s", path, body)
		}
	}
	// The other agent with this event can start.
	if body := f.want(202, f.do("POST", "/api/v1/events/deploy", `{"payload":"go"}`)).Body.String(); !strings.Contains(body, `"agents":1`) || !strings.Contains(body, `"refused":1`) {
		t.Errorf("body = %s", body)
	}
	if n := len(f.engine.ListRuns("", 0)); n != 2 {
		t.Errorf("%d runs for two accepted requests", n)
	}
	if err := f.engine.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.want(503, f.do("POST", "/webhooks/push", "go"))
}

func TestStream(t *testing.T) {
	f := start(t, "", "")
	s := httptest.NewServer(f.router)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"/api/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	lines := bufio.NewScanner(resp.Body)
	if !lines.Scan() || lines.Text() != ": connected" {
		t.Fatalf("first line = %q", lines.Text())
	}
	f.want(201, f.do("POST", "/api/v1/agents", clock))
	for lines.Scan() {
		if lines.Text() == `data: {"type":"agent.created","agent_id":"clock"}` {
			return
		}
	}
	t.Error("the event did not arrive:", lines.Err())
}

func TestDashboard(t *testing.T) {
	f := start(t, "", "")
	w := f.want(200, f.do("GET", "/", ""))
	if !strings.Contains(w.Body.String(), "app.js") || !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("%v %s", w.Header(), w.Body)
	}
	f.want(200, f.do("GET", "/app.js", ""))
}
