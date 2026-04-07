package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// WebhookConnector lets agents send outbound webhooks to external services.
type WebhookConnector struct {
	client *http.Client
}

func NewWebhookConnector() *WebhookConnector {
	return &WebhookConnector{client: &http.Client{Timeout: 10 * time.Second}}
}

func (c *WebhookConnector) ID() string { return "send_webhook" }

func (c *WebhookConnector) Description() string {
	return "Send an outbound webhook POST request to notify an external system."
}

func (c *WebhookConnector) InputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"url":     map[string]interface{}{"type": "string"},
			"payload": map[string]interface{}{"type": "object", "description": "JSON payload to send"},
			"secret":  map[string]interface{}{"type": "string", "description": "Optional HMAC secret for signature"},
		},
		"required": []string{"url", "payload"},
	}
}

func (c *WebhookConnector) Execute(ctx context.Context, input map[string]interface{}) (string, error) {
	url, _ := input["url"].(string)
	payload := input["payload"]

	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Agent-Timestamp", fmt.Sprintf("%d", time.Now().Unix()))

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("send webhook: %w", err)
	}
	defer resp.Body.Close()

	return fmt.Sprintf("Webhook sent to %s — status %d", url, resp.StatusCode), nil
}
