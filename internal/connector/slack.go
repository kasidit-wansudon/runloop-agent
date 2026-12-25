package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Slack posts messages.
type Slack struct {
	token  string
	base   string
	client *http.Client
}

// NewSlack needs a bot token with the scope chat:write.
func NewSlack(token string) *Slack {
	return &Slack{token: token, base: "https://slack.com/api", client: &http.Client{Timeout: 30 * time.Second}}
}

// ID implements Connector.
func (c *Slack) ID() string { return "slack" }

// Description implements Connector.
func (c *Slack) Description() string { return "Post a message to a Slack channel or to a person." }

// InputSchema implements Connector.
func (c *Slack) InputSchema() map[string]any {
	return object([]string{"channel", "text"}, map[string]any{
		"channel": property("string", "Channel such as #general, or the ID of a channel or person"),
		"text":    property("string", "Message"),
	})
}

// SideEffect implements Connector.
func (c *Slack) SideEffect(map[string]any) bool { return true }

// Ready implements Connector.
func (c *Slack) Ready() error {
	if c.token == "" {
		return errors.New("SLACK_BOT_TOKEN is not set")
	}
	return nil
}

// Execute implements Connector.
func (c *Slack) Execute(ctx context.Context, input map[string]any) (string, error) {
	if err := c.Ready(); err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]string{"channel": text(input, "channel"), "text": text(input, "text")})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&result); err != nil {
		return "", fmt.Errorf("slack answered with status %d", resp.StatusCode)
	}
	if !result.OK {
		return "", fmt.Errorf("slack: %s", result.Error)
	}
	return "Message sent to " + text(input, "channel"), nil
}
