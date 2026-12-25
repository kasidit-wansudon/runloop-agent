package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kasidit-wansudon/runloop-agent/internal/agent"
)

func call(t *testing.T, env map[string]string, in string, args ...string) (code int, out, err string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	a := app{env: func(k string) string { return env[k] }, in: strings.NewReader(in), out: &stdout, err: &stderr}
	code = a.main(context.Background(), args)
	return code, stdout.String(), stderr.String()
}

// workspace is a copy, so that the test does not write into the examples.
func workspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log, err := os.ReadFile("../../examples/workspace/shop.log")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "shop.log"), log, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExampleRunsWithoutKey(t *testing.T) {
	dir := workspace(t)
	code, out, progress := call(t, nil, "", "run", "--workspace", dir, "../../examples/agents/log-triage.yaml", "Check", "the", "log")
	if code != 0 || !strings.HasPrefix(out, "Two problems") {
		t.Fatalf("code %d, out %q, progress %s", code, out, progress)
	}
	if !strings.Contains(progress, "payment service timeout") {
		t.Errorf("the log was not read: %s", progress)
	}
	report, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil || !strings.Contains(string(report), "the disk is full") {
		t.Errorf("report = %q, %v", report, err)
	}
}

func TestApprovalInTheTerminal(t *testing.T) {
	for _, c := range []struct {
		in, flag string
		writes   bool
	}{{"y\n", "--yes=false", true}, {"n\n", "--yes=false", false}, {"", "--yes=false", false}, {"", "--yes", true}} {
		dir := t.TempDir()
		code, out, progress := call(t, nil, c.in, "run", c.flag, "--workspace", dir, "../../examples/agents/ask-first.yaml", "note")
		_, err := os.Stat(filepath.Join(dir, "notes.md"))
		if code != 0 || (err == nil) != c.writes {
			t.Errorf("input %q %s: code %d, file %v, out %q, progress %s", c.in, c.flag, code, err, out, progress)
		}
	}
}

func TestRunAsJSON(t *testing.T) {
	code, out, _ := call(t, nil, "", "run", "--json", "--workspace", t.TempDir(), "../../examples/agents/ask-first.yaml", "note")
	var run agent.Run
	if err := json.Unmarshal([]byte(out), &run); err != nil || code != 0 || len(run.Steps) != 3 {
		t.Errorf("code %d, %v, %s", code, err, out)
	}
}

func TestExitCodes(t *testing.T) {
	for name, c := range map[string]struct {
		args []string
		code int
		says string
	}{
		"no command":      {nil, 2, "runloop run"},
		"unknown command": {[]string{"fly"}, 2, "unknown command"},
		"help":            {[]string{"run", "-h"}, 0, "workspace"},
		"unknown flag":    {[]string{"run", "--fly"}, 2, "fly"},
		"no task":         {[]string{"run", "x.yaml"}, 2, "<task>"},
		"no file":         {[]string{"run", "x.yaml", "go"}, 1, "x.yaml"},
		"no key":          {[]string{"run", "--model", "m", "../../examples/github-briefing.yaml", "go"}, 1, "OPENAI_API_KEY is not set"},
		"no workspace":    {[]string{"run", "../../examples/agents/log-triage.yaml", "go"}, 1, "no workspace"},
		"valid file":      {[]string{"validate", "../../examples/github-briefing.yaml"}, 0, ""},
		"open to others":  {[]string{"serve", "--addr", ":0"}, 1, "set API_TOKEN first"},
	} {
		if code, _, stderr := call(t, nil, "", c.args...); code != c.code || !strings.Contains(stderr, c.says) {
			t.Errorf("%s: code %d, %s", name, code, stderr)
		}
	}
}

func TestShortCannotMoveTheCursor(t *testing.T) {
	if got := short("a\x1b[2Jb\nc", 10); got != "a?[2Jb c" {
		t.Errorf("short = %q", got)
	}
}

func TestServe(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0") // finds a free port
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := app{env: func(string) string { return "" }, in: strings.NewReader(""), out: io.Discard, err: io.Discard}
	ended := make(chan int, 1)
	go func() {
		ended <- a.main(ctx, []string{"serve", "--addr", addr, "--agents", "../../examples/agents", "--data", filepath.Join(t.TempDir(), "data"), "--workspace", workspace(t)})
	}()

	var body []byte
	for end := time.Now().Add(5 * time.Second); body == nil && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if resp, err := http.Get("http://" + addr + "/api/v1/agents"); err == nil {
			body, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
	}
	if !strings.Contains(string(body), `"id":"log-triage"`) {
		t.Fatalf("agents = %s", body)
	}
	// An open stream must not hold up the end of the server.
	stream, err := http.Get("http://" + addr + "/api/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Body.Close() }()
	cancel()
	select {
	case code := <-ended:
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server does not stop")
	}
}
