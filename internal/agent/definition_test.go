package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
)

func TestExamplesAreValid(t *testing.T) {
	files, err := filepath.Glob("../../examples/agents/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	more, err := filepath.Glob("../../examples/*.yaml")
	if err != nil || len(files) == 0 || len(more) == 0 {
		t.Fatal("no examples found", err)
	}
	for _, f := range append(files, more...) {
		d, err := ParseFile(f)
		if err == nil {
			err = d.Validate(connector.Builtin(connector.Config{}))
		}
		if err != nil {
			t.Error(err)
		}
	}
}

func TestParseFile(t *testing.T) {
	for name, c := range map[string]struct{ text, says string }{
		"my-agent":   {"tools: [current_time]\n", ""},
		"typo":       {"limits: {max_step: 3}\n", "max_step"},
		"empty":      {"", "empty"},
		"tool":       {"tools: [shell]\n", `"shell" does not exist`},
		"twice":      {"tools: [github, github]\n", "twice"},
		"approve":    {"tools: [github]\nauto_approve: [slack]\n", "not a tool of this agent"},
		"host":       {"allowed_hosts: [https://example.com]\n", "plain host name"},
		"limit":      {"limits: {max_steps: 101}\n", "max_steps"},
		"negative":   {"limits: {max_tokens: -1}\n", "max_tokens"},
		"remember":   {"remember: 50\n", "remember"},
		"trigger":    {"triggers: [{type: cron, cron: x, input: y}]\n", "trigger 1"},
		"Upper Case": {"name: x\n", "small letters"},
	} {
		file := filepath.Join(t.TempDir(), name+".yaml")
		if err := os.WriteFile(file, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := ParseFile(file)
		if err == nil {
			err = d.Validate(connector.Builtin(connector.Config{}))
		}
		if c.says == "" {
			if err != nil || d.ID != name || !d.FromFile {
				t.Errorf("%s: %+v, %v", name, d, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
