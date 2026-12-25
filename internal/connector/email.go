package connector

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"time"
)

// SMTPConfig is the mail server of the email tool.
type SMTPConfig struct {
	Host, Port, Username, Password, From string
}

// Email sends plain text mail. Port 465 uses TLS from the start; on other
// ports the connection is upgraded with STARTTLS when the server offers it.
// Without TLS the password is not sent.
type Email struct{ cfg SMTPConfig }

// NewEmail returns the tool.
func NewEmail(cfg SMTPConfig) *Email {
	if cfg.Port == "" {
		cfg.Port = "587"
	}
	if cfg.From == "" {
		cfg.From = cfg.Username
	}
	return &Email{cfg: cfg}
}

// ID implements Connector.
func (c *Email) ID() string { return "send_email" }

// Description implements Connector.
func (c *Email) Description() string { return "Send a plain text email." }

// InputSchema implements Connector.
func (c *Email) InputSchema() map[string]any {
	return object([]string{"to", "subject", "body"}, map[string]any{
		"to":      property("string", "One or more addresses, separated by commas"),
		"subject": property("string", "Subject"),
		"body":    property("string", "Plain text"),
	})
}

// SideEffect implements Connector.
func (c *Email) SideEffect(map[string]any) bool { return true }

// Ready implements Connector.
func (c *Email) Ready() error {
	if c.cfg.Host == "" || c.cfg.From == "" {
		return errors.New("SMTP_HOST and SMTP_FROM are not set")
	}
	return nil
}

// Execute implements Connector.
func (c *Email) Execute(ctx context.Context, input map[string]any) (string, error) {
	if err := c.Ready(); err != nil {
		return "", err
	}
	to, err := mail.ParseAddressList(text(input, "to"))
	if err != nil {
		return "", fmt.Errorf("recipients: %w", err)
	}
	from, err := mail.ParseAddress(c.cfg.From)
	if err != nil {
		return "", fmt.Errorf("SMTP_FROM: %w", err)
	}
	client, err := c.connect(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = client.Close() }()
	if err := client.Mail(from.Address); err != nil {
		return "", err
	}
	for _, a := range to {
		if err := client.Rcpt(a.Address); err != nil {
			return "", err
		}
	}
	w, err := client.Data()
	if err != nil {
		return "", err
	}
	if _, err := w.Write(message(from, to, text(input, "subject"), text(input, "body"))); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	_ = client.Quit() // the server has the mail already
	return fmt.Sprintf("Email sent to %d recipients", len(to)), nil
}

func (c *Email) connect(ctx context.Context) (*smtp.Client, error) {
	addr := net.JoinHostPort(c.cfg.Host, c.cfg.Port)
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(time.Minute)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	tlsConfig := &tls.Config{ServerName: c.cfg.Host, MinVersion: tls.VersionTLS12}
	if c.cfg.Port == "465" {
		conn = tls.Client(conn, tlsConfig)
	}
	client, err := smtp.NewClient(conn, c.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(tlsConfig); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	if c.cfg.Username != "" {
		// PlainAuth refuses to send the password without TLS.
		if err := client.Auth(smtp.PlainAuth("", c.cfg.Username, c.cfg.Password, c.cfg.Host)); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	return client, nil
}

// message builds the mail. Addresses were parsed, the subject is encoded and
// the body is base64, so the model cannot add header lines of its own.
func message(from *mail.Address, to []*mail.Address, subject, body string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", from)
	for i, a := range to {
		if i == 0 {
			fmt.Fprintf(&b, "To: %s", a)
		} else {
			fmt.Fprintf(&b, ",\r\n %s", a)
		}
	}
	fmt.Fprintf(&b, "\r\nSubject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded + "\r\n")
	return b.Bytes()
}
