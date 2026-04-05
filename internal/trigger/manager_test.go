package trigger_test

import (
	"context"
	"testing"
	"time"

	"github.com/kasidit-wansudon/tasklet-agent/internal/trigger"
)

func TestCronTrigger(t *testing.T) {
	m := trigger.NewManager()

	fired := make(chan string, 1)
	err := m.Register(trigger.Config{
		Type:     trigger.TriggerCron,
		Cron:     "* * * * * *", // every second
		Template: "test input",
	}, func(input string) {
		fired <- input
	})
	if err != nil {
		t.Fatalf("register cron: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	m.Start(ctx)
	defer m.Stop()

	select {
	case input := <-fired:
		if input != "test input" {
			t.Errorf("expected 'test input', got %q", input)
		}
	case <-ctx.Done():
		t.Fatal("cron trigger did not fire within timeout")
	}
}

func TestEventTrigger(t *testing.T) {
	m := trigger.NewManager()

	fired := make(chan string, 1)
	m.Register(trigger.Config{
		Type:  trigger.TriggerEvent,
		Event: "test.event",
	}, func(input string) {
		fired <- input
	})

	ctx := context.Background()
	m.Start(ctx)
	defer m.Stop()

	m.EmitEvent("test.event", "hello from event")

	select {
	case got := <-fired:
		if got != "hello from event" {
			t.Errorf("expected 'hello from event', got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("event trigger did not fire")
	}
}
