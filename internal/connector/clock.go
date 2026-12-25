package connector

import (
	"context"
	"time"
)

// Clock tells the time. A model does not know it.
type Clock struct{ Now func() time.Time }

// ID implements Connector.
func (c *Clock) ID() string { return "current_time" }

// Description implements Connector.
func (c *Clock) Description() string { return "Return the current date and time." }

// InputSchema implements Connector.
func (c *Clock) InputSchema() map[string]any {
	return object(nil, map[string]any{
		"timezone": property("string", "IANA name such as Asia/Bangkok, default UTC"),
	})
}

// SideEffect implements Connector.
func (c *Clock) SideEffect(map[string]any) bool { return false }

// Ready implements Connector.
func (c *Clock) Ready() error { return nil }

// Execute implements Connector.
func (c *Clock) Execute(_ context.Context, input map[string]any) (string, error) {
	zone, err := time.LoadLocation(text(input, "timezone"))
	if err != nil {
		return "", err
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	return now().In(zone).Format("Monday, 2006-01-02 15:04:05 MST"), nil
}
