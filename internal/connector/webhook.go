package connector

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
)

// SendWebhook posts JSON to another system.
type SendWebhook struct {
	client *http.Client
	secret string
}

// ID implements Connector.
func (c *SendWebhook) ID() string { return "send_webhook" }

// Description implements Connector.
func (c *SendWebhook) Description() string {
	return "Send a JSON object with POST to notify another system."
}

// InputSchema implements Connector.
func (c *SendWebhook) InputSchema() map[string]any {
	return object([]string{"url", "payload"}, map[string]any{
		"url":     property("string", "Address of the receiver"),
		"payload": property("object", "JSON object to send"),
	})
}

// SideEffect implements Connector.
func (c *SendWebhook) SideEffect(map[string]any) bool { return true }

// Ready implements Connector.
func (c *SendWebhook) Ready() error { return nil }

// Execute implements Connector.
func (c *SendWebhook) Execute(ctx context.Context, input map[string]any) (string, error) {
	body, err := json.Marshal(input["payload"])
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, text(input, "url"), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.secret != "" {
		req.Header.Set(SignatureHeader, Sign(c.secret, body))
	}
	resp, _, err := send(c.client, req)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("the receiver answered with status %d", resp.StatusCode)
	}
	return fmt.Sprintf("Delivered, status %d", resp.StatusCode), nil
}

// SignatureHeader carries the signature of a webhook, in the form GitHub uses.
const SignatureHeader = "X-Hub-Signature-256"

// Sign returns the signature of a webhook body.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature tells whether a webhook body was signed with the secret.
func VerifySignature(secret string, body []byte, signature string) bool {
	return hmac.Equal([]byte(Sign(secret, body)), []byte(signature))
}
