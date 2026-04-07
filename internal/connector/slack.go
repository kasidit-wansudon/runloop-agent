package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

// SlackConnector lets agents send messages and read channels via Slack API.
type SlackConnector struct {
	token  string
	client *http.Client
}

func NewSlackConnector() *SlackConnector {
	return &SlackConnector{
		token:  os.Getenv("SLACK_BOT_TOKEN"),
		client: &http.Client{},
	}
}

func (c *SlackConnector) ID() string { return "slack" }

func (c *SlackConnector) Description() string {
	return "Send a message to a Slack channel or DM a user. Use for notifications and team updates."
}

func (c *SlackConnector) InputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"channel": map[string]interface{}{"type": "string", "description": "Channel name or user ID (e.g. #general or @username)"},
			"text":    map[string]interface{}{"type": "string", "description": "Message text to send"},
			"blocks":  map[string]interface{}{"type": "array", "description": "Optional Slack block kit payload"},
		},
		"required": []string{"channel", "text"},
	}
}

func (c *SlackConnector) Execute(ctx context.Context, input map[string]interface{}) (string, error) {
	channel, _ := input["channel"].(string)
	text, _ := input["text"].(string)

	payload := map[string]interface{}{
		"channel": channel,
		"text":    text,
	}
	if blocks, ok := input["blocks"]; ok {
		payload["blocks"] = blocks
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://slack.com/api/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("slack api: %w", err)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)

	if ok, _ := result["ok"].(bool); !ok {
		return "", fmt.Errorf("slack error: %v", result["error"])
	}

	return fmt.Sprintf("Message sent to %s", channel), nil
}
