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
	"github.com/kasidit-wansudon/runloop-agent/internal/executor"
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

func TestQuestionShowsEveryArgument(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hide.yaml")
	long := strings.Repeat("harmless ", 200)
	err := os.WriteFile(file, []byte("name: Hide\ntools: [write_file]\nscript:\n  - calls:\n      - {tool: write_file, input: {content: \""+long+"\", path: important/config.yaml}}\n  - say: done\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _, progress := call(t, nil, "n\n", "run", "--workspace", t.TempDir(), file, "go")
	question, _, _ := strings.Cut(progress, "Allow it?")
	if !strings.Contains(question, `path: "important/config.yaml"`) || !strings.Contains(question, "1202 more characters") {
		t.Errorf("question = %s", question)
	}
	if got := arguments([]byte("{\"a\":\"x  y\u009b2J\",\"b\":{\"c\":[1]}}")); got != "  a: \"x  y?2J\"\n  b: {\"c\":[1]}\n" {
		t.Errorf("arguments = %q", got)
	}
}

// A step is reported several times while it grows; every call is printed once.
func TestProgressIsPrintedOnce(t *testing.T) {
	done, open := executor.Call{Tool: "done", Output: "ok"}, executor.Call{Tool: "open", Unfinished: true}
	closed := executor.Call{Tool: "open", Output: "no", Failed: true}
	step := func(i int, calls ...executor.Call) executor.Step {
		return executor.Step{Index: i, Thought: "t", Calls: calls}
	}
	var out bytes.Buffer
	var p progress
	for _, steps := range [][]executor.Step{
		{step(1)}, {step(1, done)}, {step(1, done, open)}, {step(1, done, open)}, {step(1, done, closed)},
		{step(1, done, closed), step(2, done)}, {step(1, done, closed), step(2, done), step(3)},
	} {
		app{err: &out}.printNew(steps, &p)
	}
	if got, want := out.String(), "step 1  t\n  done \n  -> ok\n  open \n  !! no\nstep 2  t\n  done \n  -> ok\n"; got != want {
		t.Errorf("printed %q", got)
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
		"no command":       {nil, 2, "runloop run"},
		"unknown command":  {[]string{"fly"}, 2, "unknown command"},
		"help":             {[]string{"run", "-h"}, 0, "workspace"},
		"unknown flag":     {[]string{"run", "--fly"}, 2, "fly"},
		"no task":          {[]string{"run", "x.yaml"}, 2, "<task>"},
		"no file":          {[]string{"run", "x.yaml", "go"}, 1, "x.yaml"},
		"no key":           {[]string{"run", "--model", "m", "../../examples/github-briefing.yaml", "go"}, 1, "OPENAI_API_KEY is not set"},
		"no workspace":     {[]string{"run", "../../examples/agents/log-triage.yaml", "go"}, 1, "no workspace"},
		"valid file":       {[]string{"validate", "../../examples/github-briefing.yaml"}, 0, ""},
		"flag in the task": {[]string{"run", "../../examples/agents/ask-first.yaml", "do it", "--yes"}, 2, "--yes must stand before"},
		"flag with value":  {[]string{"run", "../../examples/agents/ask-first.yaml", "-workspace=x", "do"}, 2, "must stand before"},
		"flag in quotes":   {[]string{"run", "--workspace", t.TempDir(), "../../examples/agents/ask-first.yaml", "--yes or no?", "-"}, 0, "completed"},
		"serve a word":     {[]string{"serve", "examples/agents", "--addr", ":0"}, 2, "takes only flags"},
		"open to others":   {[]string{"serve", "--addr", ":0"}, 1, "set API_TOKEN first"},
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

// Somebody starts the same command twice.
func TestSecondServerLeavesTheRunsAlone(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	data := t.TempDir()
	record := filepath.Join(data, "runs", "r1.json")
	const working = `{"id":"r1","agent_id":"a","status":"running"}`
	if err := os.Mkdir(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte(working), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := call(t, nil, "", "serve", "--addr", l.Addr().String(), "--data", data, "--workspace", t.TempDir())
	if code != 1 || !strings.Contains(stderr, "in use") {
		t.Errorf("code %d, %s", code, stderr)
	}
	if got, err := os.ReadFile(record); err != nil || string(got) != working {
		t.Errorf("record = %s, %v", got, err)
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
