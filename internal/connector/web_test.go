package connector

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPublicAddress(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "::1": false, "0.0.0.0": false, "::": false,
		"10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "fd00::1": false,
		"169.254.169.254": false, "fe80::1": false, // metadata service of clouds
		"100.64.0.1": false, "::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false,
		"64:ff9b::7f00:1": false, "2002:7f00:1::": false, "224.0.0.1": false, "255.255.255.255": false,
	} {
		if got := publicAddress(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicAddress(%s) = %t", addr, got)
		}
	}
}

func TestWebToolsStayOutOfPrivateNetworks(t *testing.T) {
	hits := 0
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer s.Close()
	port := s.URL[strings.LastIndex(s.URL, ":"):]
	tools := Builtin(Config{})
	for id, input := range map[string]map[string]any{
		"http_request": {"url": s.URL},
		"read_page":    {"url": "http://localhost" + port}, // a name, not an address
		"send_webhook": {"url": s.URL, "payload": map[string]any{}},
	} {
		tool, err := tools.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tool.Execute(context.Background(), input); !errors.Is(err, ErrPrivateAddress) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if hits != 0 {
		t.Errorf("%d requests arrived", hits)
	}
}

// The limits of the agent decide, so a tool must not have a shorter one.
func TestOnlyTheContextLimitsTheTime(t *testing.T) {
	web := newWebClient(true)
	for name, c := range map[string]*http.Client{"web": web, "github": NewGitHub("").client, "slack": NewSlack("").client} {
		if c.Timeout != 0 {
			t.Errorf("%s ends every call after %s", name, c.Timeout)
		}
	}
	open := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-open }))
	defer s.Close()
	defer close(open)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := (&HTTPRequest{client: web}).Execute(ctx, map[string]any{"url": s.URL}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v", err)
	}
}

func TestAllowedHosts(t *testing.T) {
	ctx := WithAllowedHosts(context.Background(), []string{"api.example.com", ".example.org"})
	for url, want := range map[string]bool{
		"https://api.example.com/x": true, "https://API.example.com./": true,
		"https://example.org": true, "https://a.b.example.org": true,
		"https://example.com": false, "https://api.example.com.evil.net": false, "https://badexample.org": false,
		"https://api.example.com@evil.net/": false, "file:///etc/passwd": false,
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := checkHost(ctx, req.URL) == nil; got != want {
			t.Errorf("%s allowed = %t", url, got)
		}
	}
}

func TestRedirectToAnotherHostIsChecked(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") }))
	defer target.Close()
	s := httptest.NewServer(http.RedirectHandler(strings.Replace(target.URL, "127.0.0.1", "localhost", 1), http.StatusFound))
	defer s.Close()
	ctx := WithAllowedHosts(context.Background(), []string{"127.0.0.1"})
	_, err := (&HTTPRequest{client: newWebClient(true)}).Execute(ctx, map[string]any{"url": s.URL})
	if err == nil || !strings.Contains(err.Error(), "allowed_hosts") {
		t.Errorf("error = %v", err)
	}
}

func TestHTTPRequest(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, r.Method+" "+r.Header.Get("X-A")+" "+string(body))
	}))
	defer s.Close()
	c := &HTTPRequest{client: newWebClient(true)}
	out, err := c.Execute(context.Background(), map[string]any{
		"url": s.URL, "method": "PUT", "body": "{}", "headers": map[string]any{"X-A": "1"},
	})
	if err != nil || !strings.HasPrefix(out, "Status: 418\n") || !strings.HasSuffix(out, "PUT 1 {}") {
		t.Errorf("out = %q, error %v", out, err)
	}
	if c.SideEffect(map[string]any{}) || !c.SideEffect(map[string]any{"method": "DELETE"}) {
		t.Error("only GET and HEAD are free of side effects")
	}
}

func TestPageText(t *testing.T) {
	for src, want := range map[string]string{
		`<!doctype html><html><head><title>News &amp; more</title><style>p{}</style></head><body><h1>Hello</h1><p>a <b>bold</b> word</p></body>`: "News & more\nHello\na bold word",
		`<script>if (a < b) { "</p>" }</script><p>1 < 2</p>`:        "1 < 2",
		`<!-- <p>hidden</p> --><p title="a > b">shown</p>`:          "shown",
		`<table><tr><td>a</td><td>b</td></tr></table>`:              "a b",
		`<head><title>T</title></head><header>Top</header>`:         "T\nTop",
		`</script>stray <SCRIPT>x</Script>end`:                      "stray end",
		`<p>unfinished <a href="x`:                                  "unfinished",
		`<head><meta charset=utf-8><header>Top</header><p>x</head>`: "",
		`a<`: "a<",
	} {
		if got := pageText(src); got != want {
			t.Errorf("pageText(%q) = %q, want %q", src, got, want)
		}
	}
}

func FuzzPageText(f *testing.F) {
	f.Add("<head><title>x</title><p>1 < 2</p><!-- c --><script>y</script>")
	f.Add("<</>'\">")
	f.Fuzz(func(_ *testing.T, s string) { pageText(s) }) // must not crash or hang
}

func TestReadPageErrors(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/image" {
			w.Header().Set("Content-Type", "image/png")
			return
		}
		http.NotFound(w, r)
	}))
	defer s.Close()
	c := &ReadPage{client: newWebClient(true)}
	for _, path := range []string{"/image", "/missing"} {
		if out, err := c.Execute(context.Background(), map[string]any{"url": s.URL + path}); err == nil {
			t.Errorf("%s: %q instead of an error", path, out)
		}
	}
}

func TestSendWebhookIsSigned(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"a":1}` || !VerifySignature("s3", body, r.Header.Get(SignatureHeader)) {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer s.Close()
	input := map[string]any{"url": s.URL, "payload": map[string]any{"a": 1}}
	if _, err := (&SendWebhook{client: newWebClient(true), secret: "s3"}).Execute(context.Background(), input); err != nil {
		t.Error(err)
	}
	if _, err := (&SendWebhook{client: newWebClient(true)}).Execute(context.Background(), input); err == nil {
		t.Error("a refused webhook must be an error")
	}
	// The example of the GitHub documentation.
	if !VerifySignature("It's a Secret to Everybody", []byte("Hello, World!"), "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17") {
		t.Error("the signature differs from the one of GitHub")
	}
}
