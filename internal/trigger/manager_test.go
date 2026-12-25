package trigger

import (
	"strings"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	for name, c := range map[string]struct {
		config Config
		ok     bool
	}{
		"five fields":       {Config{Type: Cron, Cron: "0 9 * * 1-5", Input: "x"}, true},
		"interval":          {Config{Type: Cron, Cron: "@every 10m", Input: "x"}, true},
		"zone":              {Config{Type: Cron, Cron: "0 9 * * *", Timezone: "Asia/Bangkok", Input: "x"}, true},
		"unknown zone":      {Config{Type: Cron, Cron: "0 9 * * *", Timezone: "Moon", Input: "x"}, false},
		"bad cron":          {Config{Type: Cron, Cron: "often", Input: "x"}, false},
		"cron without task": {Config{Type: Cron, Cron: "0 9 * * *"}, false},
		"cron with payload": {Config{Type: Cron, Cron: "0 9 * * *", Input: "{{payload}}"}, false},
		"webhook":           {Config{Type: Webhook, Path: "github-push"}, true},
		"webhook path":      {Config{Type: Webhook, Path: "a/b"}, false},
		"event":             {Config{Type: Event, Event: "deploy.completed"}, true},
		"event without":     {Config{Type: Event}, false},
		"unknown type":      {Config{Type: "moon"}, false},
	} {
		if err := c.config.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestScheduleFollowsTheTimezone(t *testing.T) {
	s, err := Config{Type: Cron, Cron: "0 9 * * *", Timezone: "Asia/Bangkok"}.schedule()
	if err != nil {
		t.Fatal(err)
	}
	next := s.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)).UTC()
	if want := time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Errorf("next = %s, want %s", next, want)
	}
}

func TestCronFiresUntilUnregistered(t *testing.T) {
	m := NewManager()
	m.Start()
	defer m.Stop()
	fired := make(chan string, 10)
	c := Config{Type: Cron, Cron: "@every 1s", Input: "work"}
	if err := m.Register("a", []Config{c}, func(_ Config, in string) { fired <- in }); err != nil {
		t.Fatal(err)
	}
	select {
	case in := <-fired:
		if in != "work" {
			t.Errorf("input = %q", in)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the schedule did not fire")
	}
	m.Unregister("a")
	if n := len(m.cron.Entries()); n != 0 {
		t.Errorf("%d schedules are left", n)
	}
}

func TestFire(t *testing.T) {
	m := NewManager()
	var got []string
	listen := func(owner string, c Config) {
		if err := m.Register(owner, []Config{c}, func(_ Config, in string) { got = append(got, owner+":"+in) }); err != nil {
			t.Fatal(err)
		}
	}
	listen("a", Config{Type: Webhook, Path: "push"})
	listen("b", Config{Type: Webhook, Path: "push", Input: "Look at this: {{payload}}"})
	listen("c", Config{Type: Event, Event: "push"})

	if n := m.Fire(Webhook, "push", "data"); n != 2 || strings.Join(got, "|") != "a:data|b:Look at this: data" {
		t.Errorf("%d agents, %v", n, got)
	}
	m.Unregister("a")
	got = nil
	if n := m.Fire(Webhook, "push", "data"); n != 1 {
		t.Errorf("%d agents after one was removed, %v", n, got)
	}
	if n := m.Fire(Event, "other", "data") + m.Fire(Event, "", "data"); n != 0 {
		t.Errorf("%d agents for unknown events", n)
	}
	got = nil
	m.Fire(Event, "push", strings.Repeat("x", 2*maxPayload))
	if len(got[0]) > maxPayload+20 {
		t.Errorf("a payload of %d bytes reached the agent", len(got[0]))
	}
}

func TestRegisterAllOrNone(t *testing.T) {
	m := NewManager()
	err := m.Register("a", []Config{{Type: Event, Event: "x"}, {Type: Cron, Cron: "bad", Input: "x"}}, func(Config, string) {})
	if err == nil || m.Fire(Event, "x", "") != 0 {
		t.Errorf("error %v, but the first trigger is active", err)
	}
}
