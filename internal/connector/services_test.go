package connector

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestSchemasAreUsable(t *testing.T) {
	for _, tool := range Builtin(Config{}).List() {
		data, err := json.Marshal(tool.InputSchema())
		if err != nil {
			t.Fatal(err)
		}
		// OpenAI refuses "required": null.
		if strings.Contains(string(data), "null") {
			t.Errorf("%s: %s", tool.ID(), data)
		}
	}
}

func TestValidate(t *testing.T) {
	schema := NewGitHub("").InputSchema()
	base := `"action":"get_issue","owner":"o","repo":"r"`
	for input, says := range map[string]string{
		`{` + base + `,"number":3}`:            "",
		`{` + base + `,"number":3.5}`:          "integer",
		`{` + base + `,"number":"3"}`:          "integer",
		`{"owner":"o","repo":"r"}`:             `"action" is missing`,
		`{"action":"x","owner":"","repo":"r"}`: "one of",
		`{` + base + `,"extra":1}`:             "not an argument",
	} {
		var in map[string]any
		if err := json.Unmarshal([]byte(input), &in); err != nil {
			t.Fatal(err)
		}
		err := Validate(schema, in)
		if says == "" && err != nil || says != "" && (err == nil || !strings.Contains(err.Error(), says)) {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestClock(t *testing.T) {
	c := &Clock{Now: func() time.Time { return time.Date(2026, 1, 1, 20, 0, 0, 0, time.UTC) }}
	out, err := c.Execute(context.Background(), map[string]any{"timezone": "Asia/Bangkok"})
	if err != nil || out != "Friday, 2026-01-02 03:00:00 +07" {
		t.Errorf("%q, %v", out, err)
	}
	if _, err := c.Execute(context.Background(), map[string]any{"timezone": "Moon"}); err == nil {
		t.Error("unknown zone accepted")
	}
}

func github(t *testing.T, token string, h http.HandlerFunc) *GitHub {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	g := NewGitHub(token)
	g.base = s.URL
	return g
}

func TestGitHub(t *testing.T) {
	ctx := context.Background()
	in := func(action string, more ...any) map[string]any {
		m := map[string]any{"action": action, "owner": "o", "repo": "r"}
		for i := 0; i < len(more); i += 2 {
			m[more[i].(string)] = more[i+1]
		}
		return m
	}
	g := github(t, "", func(w http.ResponseWriter, r *http.Request) {
		if _, sent := r.Header["Authorization"]; sent {
			t.Error("an empty token was sent")
		}
		switch r.URL.Path {
		case "/repos/o/r/issues":
			_, _ = io.WriteString(w, `[{"number":1,"title":"Broken","user":{"login":"ann"},"labels":[{"name":"bug"}]},{"number":2,"title":"A pull request","pull_request":{}}]`)
		case "/search/code":
			if q := r.URL.Query().Get("q"); q != "a&b=c repo:o/r" {
				t.Errorf("query = %q", q)
			}
			_, _ = io.WriteString(w, `{"total_count":1,"items":[{"path":"main.go"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Not Found"}`)
		}
	})
	if out, err := g.Execute(ctx, in("list_issues")); err != nil || !strings.HasPrefix(out, "#1 Broken [bug] by ann") || strings.Contains(out, "#2") {
		t.Errorf("list_issues: %q, %v", out, err)
	}
	if out, err := g.Execute(ctx, in("search_code", "query", "a&b=c")); err != nil || out != "1 results\nmain.go" {
		t.Errorf("search_code: %q, %v", out, err)
	}
	for name, input := range map[string]map[string]any{
		"a missing repository is an error": in("get_repo"),
		"an issue needs a number":          in("get_issue"),
		"writing needs a token":            in("comment", "number", 1.0, "body", "x"),
		"a comment needs text":             in("comment", "number", 1.0),
		"no path tricks":                   {"action": "get_repo", "owner": "o", "repo": ".."},
		"no path tricks 2":                 {"action": "get_repo", "owner": "o/r", "repo": "x"},
	} {
		if out, err := g.Execute(ctx, input); err == nil {
			t.Errorf("%s: %q", name, out)
		}
	}
	for action, want := range map[string]bool{"list_issues": false, "get_pr": false, "create_issue": true, "comment": true} {
		if g.SideEffect(in(action)) != want {
			t.Errorf("SideEffect(%s) must be %t", action, want)
		}
	}
}

// The list of issues also contains pull requests, often more than issues.
func TestGitHubListsAreCompleteOrSaySo(t *testing.T) {
	pull, issue := `{"number":1,"title":"pull","pull_request":{}}`, `{"number":7,"title":"issue"}`
	many := func(item string, n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + "]"
	}
	for name, c := range map[string]struct {
		pages  []string // the last one is repeated
		action string
		issues int
		says   string
		asked  int
	}{
		"issue on page 2":  {[]string{many(pull, 100), many(issue, 1)}, "list_issues", 1, "", 2},
		"exactly 50":       {[]string{many(issue, 50)}, "list_issues", 50, "", 1},
		"51":               {[]string{many(issue, 51)}, "list_issues", 50, "only the newest 50 are listed", 1},
		"51 pull requests": {[]string{many(issue, 51)}, "list_prs", 50, "only the newest 50 are listed", 1},
		"no end":           {[]string{many(pull, 100)}, "list_issues", 0, "only the newest 500 issues and pull requests were searched", 5},
		"nothing":          {[]string{many(pull, 100), "[]"}, "list_issues", 0, "Nothing is open.", 2},
	} {
		asked := 0
		g := github(t, "", func(w http.ResponseWriter, r *http.Request) {
			if q := r.URL.Query(); q.Get("page") != fmt.Sprint(asked+1) || q.Get("state") != "open" {
				t.Errorf("%s: query %s", name, r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, c.pages[min(asked, len(c.pages)-1)])
			asked++
		})
		out, err := g.Execute(context.Background(), map[string]any{"action": c.action, "owner": "o", "repo": "r"})
		if err != nil || strings.Count(out, "#7 issue") != c.issues || !strings.Contains(out, c.says) || c.says == "" && strings.Contains(out, "only") || asked != c.asked {
			t.Errorf("%s: %d requests, %q, %v", name, asked, out, err)
		}
	}
}

func TestGitHubComment(t *testing.T) {
	g := github(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/issues/7/comments" || string(body) != `{"body":"hello"}` || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s %s", r.Method, r.URL.Path, body)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"html_url":"https://github.com/o/r/issues/7#c"}`)
	})
	out, err := g.Execute(context.Background(), map[string]any{"action": "comment", "owner": "o", "repo": "r", "number": 7.0, "body": "hello"})
	if err != nil || out != "Created https://github.com/o/r/issues/7#c" {
		t.Errorf("%q, %v", out, err)
	}
}

func TestSlack(t *testing.T) {
	answer := `{"ok":true}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat.postMessage" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("request %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, answer)
	}))
	defer s.Close()
	c := NewSlack("tok")
	c.base = s.URL
	input := map[string]any{"channel": "#a", "text": "hi"}
	if _, err := c.Execute(context.Background(), input); err != nil {
		t.Error(err)
	}
	answer = `{"ok":false,"error":"channel_not_found"}` // Slack sends this with status 200
	if _, err := c.Execute(context.Background(), input); err == nil || !strings.Contains(err.Error(), "channel_not_found") {
		t.Errorf("error = %v", err)
	}
	if NewSlack("").Ready() == nil {
		t.Error("ready without a token")
	}
}

// mailServer takes one mail and returns the recipients and the text.
func mailServer(t *testing.T) (host, port string, result <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		in, log, data := bufio.NewReader(conn), "", false
		_, _ = fmt.Fprint(conn, "220 test\r\n")
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			if data {
				if line == ".\r\n" {
					data = false
					got <- log
					_, _ = fmt.Fprint(conn, "250 ok\r\n")
					continue
				}
				log += line
				continue
			}
			switch {
			case strings.HasPrefix(line, "RCPT"):
				log += line
			case strings.HasPrefix(line, "DATA"):
				data = true
				_, _ = fmt.Fprint(conn, "354 go\r\n")
				continue
			}
			_, _ = fmt.Fprint(conn, "250 ok\r\n")
		}
	}()
	host, port, _ = net.SplitHostPort(l.Addr().String())
	return host, port, got
}

func TestEmail(t *testing.T) {
	host, port, result := mailServer(t)
	c := NewEmail(SMTPConfig{Host: host, Port: port, From: "Agent <agent@example.com>"})
	_, err := c.Execute(context.Background(), map[string]any{
		"to": "ann@example.com, Bob <bob@example.com>", "subject": "สวัสดี\r\nBcc: evil@example.com", "body": "line\r\n.\r\nรายงาน",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := <-result
	head, text, _ := strings.Cut(got, "From:")
	if head != "RCPT TO:<ann@example.com>\r\nRCPT TO:<bob@example.com>\r\n" {
		t.Errorf("recipients: %q", head)
	}
	m, err := mail.ReadMessage(strings.NewReader("From:" + text))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Bcc") != "" {
		t.Error("the subject added a header")
	}
	body, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
	if string(body) != "line\r\n.\r\nรายงาน" {
		t.Errorf("body = %q", body)
	}
}

func TestEmailErrors(t *testing.T) {
	if NewEmail(SMTPConfig{}).Ready() == nil {
		t.Error("ready without a server")
	}
	c := NewEmail(SMTPConfig{Host: "127.0.0.1", Port: "1", From: "a@example.com"})
	if _, err := c.Execute(context.Background(), map[string]any{"to": "nobody", "subject": "s", "body": "b"}); err == nil || !strings.Contains(err.Error(), "recipients") {
		t.Errorf("error = %v", err)
	}
}
