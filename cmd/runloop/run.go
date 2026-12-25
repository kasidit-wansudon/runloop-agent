package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/agent"
	"github.com/kasidit-wansudon/runloop-agent/internal/executor"
)

// run executes one agent. The progress goes to stderr and the answer to
// stdout, so the answer can be piped into another program.
func (a app) run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("runloop run", flag.ContinueOnError)
	fs.SetOutput(a.err)
	workspace := fs.String("workspace", a.env("WORKSPACE"), "directory of the file tools")
	model := fs.String("model", a.env("OPENAI_MODEL"), "model, when the agent does not name one")
	yes := fs.Bool("yes", false, "approve every call with side effects")
	asJSON := fs.Bool("json", false, "print the complete run as JSON")
	private := fs.Bool("allow-private-network", a.env("ALLOW_PRIVATE_NETWORK") == "true", "let web tools reach private addresses")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(a.err, "runloop run [flags] <agent.yaml> <task>")
		fs.PrintDefaults()
	}
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		fs.Usage()
		return errUsage
	}
	for _, word := range fs.Args()[1:] {
		name, _, _ := strings.Cut(strings.TrimLeft(word, "-"), "=")
		if strings.HasPrefix(word, "-") && fs.Lookup(name) != nil {
			_, _ = fmt.Fprintf(a.err, "%s must stand before the agent file; if it belongs to the task, put the task in quotes\n", word)
			return errUsage
		}
	}
	definition, err := agent.ParseFile(fs.Arg(0))
	if err != nil {
		return err
	}
	engine, err := agent.NewEngine(agent.Options{
		Tools:        a.registry(*workspace, *private),
		Model:        a.model(),
		DefaultModel: *model,
		Log:          a.logger(zerolog.WarnLevel),
	})
	if err != nil {
		return err
	}
	definition, err = engine.CreateAgent(definition)
	if err != nil {
		return err
	}

	events, end := engine.Subscribe()
	defer end()
	run, err := engine.Dispatch(definition.ID, strings.Join(fs.Args()[1:], " "), "command line")
	if err != nil {
		return err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = engine.Cancel(run.ID) })
	defer stopCancel()

	answers := bufio.NewReader(a.in)
	var shown progress
	for ev := range events {
		if run, err = engine.GetRun(run.ID); err != nil {
			return err
		}
		a.printNew(run.Steps, &shown)
		if p := run.Pending; p != nil && ev.Type == "run.waiting" {
			approve := *yes || a.ask(ctx, answers, fmt.Sprintf("%s wants to call %s\n%s", definition.Name, p.Tool, arguments(p.Input)))
			if err := engine.Decide(run.ID, p.ID, approve); err != nil && !errors.Is(err, agent.ErrNoRequest) {
				return err
			}
		}
		if run.Status.Finished() {
			break
		}
	}

	if *asJSON {
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(run); err != nil {
			return err
		}
	} else if run.Status == agent.StatusCompleted {
		if _, err := fmt.Fprintln(a.out, run.Output); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(a.err, "%s after %d steps, %d tokens, %s\n", run.Status, len(run.Steps), run.Usage.Total(),
		run.EndedAt.Sub(run.CreatedAt).Round(time.Millisecond))
	if run.Status != agent.StatusCompleted {
		return fmt.Errorf("%s: %s", run.StopReason, run.Error)
	}
	return nil
}

// progress says how many steps, and calls of the step after them, are printed.
type progress struct{ steps, calls int }

// printNew prints the calls that have ended since the last time. A step
// without calls is the answer, which is printed at the end.
func (a app) printNew(steps []executor.Step, p *progress) {
	for ; p.steps < len(steps); p.steps, p.calls = p.steps+1, 0 {
		step := steps[p.steps]
		for ; p.calls < len(step.Calls); p.calls++ {
			c := step.Calls[p.calls]
			if c.Unfinished {
				return
			}
			if p.calls == 0 {
				_, _ = fmt.Fprintf(a.err, "step %d  %s\n", step.Index, short(step.Thought, 200))
			}
			mark := "->"
			if c.Failed {
				mark = "!!"
			}
			_, _ = fmt.Fprintf(a.err, "  %s %s\n  %s %s\n", c.Tool, short(string(c.Input), 200), mark, short(c.Output, 200))
		}
		if p.steps == len(steps)-1 {
			return // more calls can follow
		}
	}
}

// ask reads y or n. Everything else, also the end of the input, means no.
func (a app) ask(ctx context.Context, in *bufio.Reader, question string) bool {
	_, _ = fmt.Fprintf(a.err, "%sAllow it? [y/N] ", question)
	line := make(chan string, 1)
	go func() {
		s, _ := in.ReadString('\n')
		line <- s
	}()
	select {
	case s := <-line:
		s = strings.ToLower(strings.TrimSpace(s))
		return s == "y" || s == "yes"
	case <-ctx.Done():
		return false
	}
}

// arguments shows the input of a call, one line for each argument. The model
// chooses the order and the texts, so every name and every short value stays
// visible, and a cut is mentioned.
func arguments(input json.RawMessage) string {
	const limit = 600
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return "  " + short(string(input), limit) + "\n"
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	var out strings.Builder
	for _, name := range names {
		value := []rune(string(fields[name]))
		rest := ""
		if n := len(value) - limit; n > 0 {
			value, rest = value[:limit], fmt.Sprintf(" ... %d more characters", n)
		}
		fmt.Fprintf(&out, "  %s: %s%s\n", clean(name), clean(string(value)), rest)
	}
	return out.String()
}

// short returns one line of at most limit characters.
func short(s string, limit int) string {
	runes := []rune(clean(strings.Join(strings.Fields(s), " ")))
	if len(runes) > limit {
		return string(runes[:limit]) + "..."
	}
	return string(runes)
}

// clean replaces control characters, because a tool result must not move the
// cursor of the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r >= 0x7f && r < 0xa0 {
			return '?'
		}
		return r
	}, s)
}
