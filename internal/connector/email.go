package connector

import (
	"context"
	"fmt"
	"net/smtp"
	"os"
	"strings"
)

// EmailConnector lets agents send email notifications via SMTP.
type EmailConnector struct {
	host     string
	port     string
	username string
	password string
	from     string
}

func NewEmailConnector() *EmailConnector {
	return &EmailConnector{
		host:     os.Getenv("SMTP_HOST"),
		port:     os.Getenv("SMTP_PORT"),
		username: os.Getenv("SMTP_USERNAME"),
		password: os.Getenv("SMTP_PASSWORD"),
		from:     os.Getenv("SMTP_FROM"),
	}
}

func (c *EmailConnector) ID() string { return "send_email" }

func (c *EmailConnector) Description() string {
	return "Send an email to one or more recipients. Use for notifications, reports, and alerts."
}

func (c *EmailConnector) InputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"to":      map[string]interface{}{"type": "string", "description": "Recipient email address(es), comma-separated"},
			"subject": map[string]interface{}{"type": "string", "description": "Email subject line"},
			"body":    map[string]interface{}{"type": "string", "description": "Email body (plain text or HTML)"},
		},
		"required": []string{"to", "subject", "body"},
	}
}

func (c *EmailConnector) Execute(ctx context.Context, input map[string]interface{}) (string, error) {
	to, _ := input["to"].(string)
	subject, _ := input["subject"].(string)
	body, _ := input["body"].(string)

	if c.host == "" {
		return "", fmt.Errorf("SMTP not configured — set SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD")
	}

	recipients := strings.Split(to, ",")
	msg := []byte(fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		c.from, to, subject, body,
	))

	addr := c.host + ":" + c.port
	auth := smtp.PlainAuth("", c.username, c.password, c.host)

	if err := smtp.SendMail(addr, auth, c.from, recipients, msg); err != nil {
		return "", fmt.Errorf("send email: %w", err)
	}

	return fmt.Sprintf("Email sent to %s — subject: %q", to, subject), nil
}
