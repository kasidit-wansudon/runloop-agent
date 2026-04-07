package connector

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPConnector lets agents call any REST API endpoint.
type HTTPConnector struct {
	client *http.Client
}

func NewHTTPConnector() *HTTPConnector {
	return &HTTPConnector{
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *HTTPConnector) ID() string { return "http_request" }

func (c *HTTPConnector) Description() string {
	return "Make an HTTP request to any URL. Use for REST APIs, webhooks, and web services."
}

func (c *HTTPConnector) InputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"url":    map[string]interface{}{"type": "string", "description": "The URL to call"},
			"method": map[string]interface{}{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE"}, "default": "GET"},
			"body":   map[string]interface{}{"type": "string", "description": "Request body (JSON string)"},
			"headers": map[string]interface{}{
				"type":                 "object",
				"additionalProperties": map[string]interface{}{"type": "string"},
				"description":          "Request headers",
			},
		},
		"required": []string{"url"},
	}
}

func (c *HTTPConnector) Execute(ctx context.Context, input map[string]interface{}) (string, error) {
	url, _ := input["url"].(string)
	method, _ := input["method"].(string)
	body, _ := input["body"].(string)

	if method == "" {
		method = "GET"
	}

	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}

	// Set headers
	if headers, ok := input["headers"].(map[string]interface{}); ok {
		for k, v := range headers {
			req.Header.Set(k, fmt.Sprintf("%v", v))
		}
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB limit
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	return fmt.Sprintf("Status: %d\nBody: %s", resp.StatusCode, string(respBody)), nil
}
