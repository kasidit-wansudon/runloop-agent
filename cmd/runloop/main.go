// Command runloop runs autonomous agents: once from the command line, or as a
// server with schedules, webhooks, an API and a dashboard.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"text/tabwriter"
	_ "time/tzdata" // the container image has no time zones

	"github.com/rs/zerolog"

	"github.com/kasidit-wansudon/runloop-agent/internal/agent"
	"github.com/kasidit-wansudon/runloop-agent/internal/connector"
	"github.com/kasidit-wansudon/runloop-agent/internal/llm"
)

const usage = `runloop runs autonomous agents.

  runloop run [flags] <agent.yaml> <task>   run an agent once and print its answer
  runloop serve [flags]                     start triggers, API and dashboard
  runloop validate <agent.yaml>...          check agent files
  runloop tools                             list the tools and what they miss
  runloop version

"runloop run -h" and "runloop serve -h" show the flags.
Keys and tokens come from the environment, see .env.example.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := app{env: os.Getenv, in: os.Stdin, out: os.Stdout, err: os.Stderr}
	code := a.main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// app has everything the commands take from outside, so tests can replace it.
type app struct {
	env      func(string) string
	in       io.Reader
	out, err io.Writer
}

// errUsage was printed already by the flag package.
var errUsage = errors.New("usage")

func (a app) main(ctx context.Context, args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(a.err, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "run":
		err = a.run(ctx, args[1:])
	case "serve":
		err = a.serve(ctx, args[1:])
	case "validate":
		err = a.validate(args[1:])
	case "tools":
		err = a.tools()
	case "version":
		_, err = fmt.Fprintln(a.out, version())
	case "help", "-h", "--help":
		_, err = fmt.Fprint(a.out, usage)
	default:
		_, _ = fmt.Fprintf(a.err, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	default:
		_, _ = fmt.Fprintln(a.err, "runloop:", err)
		return 1
	}
}

func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	return info.Main.Version
}

func (a app) validate(files []string) error {
	if len(files) == 0 {
		return errors.New("validate needs at least one file")
	}
	tools := a.registry("workspace", false)
	bad := 0
	for _, name := range files {
		d, err := agent.ParseFile(name)
		if err == nil {
			err = d.Validate(tools)
		}
		if err != nil {
			bad++
			_, _ = fmt.Fprintf(a.err, "%s: %v\n", name, err)
			continue
		}
		_, _ = fmt.Fprintf(a.out, "%s: ok\n", name)
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d files are not valid", bad, len(files))
	}
	return nil
}

func (a app) tools() error {
	w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
	for _, t := range a.registry(a.env("WORKSPACE"), false).List() {
		state := "ready"
		if err := t.Ready(); err != nil {
			state = err.Error()
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", t.ID(), state, t.Description())
	}
	return w.Flush()
}

func (a app) registry(workspace string, allowPrivate bool) *connector.Registry {
	return connector.Builtin(connector.Config{
		Workspace:     workspace,
		AllowPrivate:  allowPrivate,
		GitHubToken:   a.env("GITHUB_TOKEN"),
		SlackToken:    a.env("SLACK_BOT_TOKEN"),
		WebhookSecret: a.env("WEBHOOK_SECRET"),
		SMTP: connector.SMTPConfig{
			Host:     a.env("SMTP_HOST"),
			Port:     a.env("SMTP_PORT"),
			Username: a.env("SMTP_USERNAME"),
			Password: a.env("SMTP_PASSWORD"),
			From:     a.env("SMTP_FROM"),
		},
	})
}

func (a app) model() llm.Provider {
	return llm.NewOpenAI(a.env("OPENAI_API_KEY"), a.env("OPENAI_BASE_URL"))
}

func (a app) logger(level zerolog.Level) zerolog.Logger {
	var out = a.err
	if a.env("LOG_FORMAT") != "json" {
		out = zerolog.ConsoleWriter{Out: a.err, TimeFormat: "15:04:05", NoColor: true}
	}
	return zerolog.New(out).Level(level).With().Timestamp().Logger()
}

func (a app) or(name, fallback string) string {
	if v := a.env(name); v != "" {
		return v
	}
	return fallback
}

// parse reads flags; the flag package prints what is wrong.
func parse(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		return errUsage
	}
	return err
}
