package connector

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// HTTPRequest lets an agent call a REST API. It has no access to the keys of
// the server.
type HTTPRequest struct{ client *http.Client }

// ID implements Connector.
func (c *HTTPRequest) ID() string { return "http_request" }

// Description implements Connector.
func (c *HTTPRequest) Description() string {
	return "Send an HTTP request to a public address and return status and body. Use read_page for web pages."
}

// InputSchema implements Connector.
func (c *HTTPRequest) InputSchema() map[string]any {
	return object([]string{"url"}, map[string]any{
		"url": property("string", "Address to call"),
		"method": map[string]any{
			"type": "string", "enum": []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}, "description": "Default is GET",
		},
		"body":    property("string", "Request body, usually JSON"),
		"headers": property("object", "Request headers, name to value"),
	})
}

// SideEffect implements Connector: only GET and HEAD are free of effects.
func (c *HTTPRequest) SideEffect(input map[string]any) bool {
	m := method(input)
	return m != http.MethodGet && m != http.MethodHead
}

// Ready implements Connector.
func (c *HTTPRequest) Ready() error { return nil }

// Execute implements Connector.
func (c *HTTPRequest) Execute(ctx context.Context, input map[string]any) (string, error) {
	body := text(input, "body")
	req, err := http.NewRequestWithContext(ctx, method(input), text(input, "url"), strings.NewReader(body))
	if err != nil {
		return "", err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	headers, _ := input["headers"].(map[string]any)
	for k, v := range headers {
		req.Header.Set(k, fmt.Sprint(v))
	}
	resp, answer, err := send(c.client, req)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Status: %d\nContent-Type: %s\n\n%s", resp.StatusCode, resp.Header.Get("Content-Type"), answer), nil
}

func method(input map[string]any) string {
	if m := text(input, "method"); m != "" {
		return m
	}
	return http.MethodGet
}
