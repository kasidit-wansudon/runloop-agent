# Runloop Agent

Runs autonomous AI agents on your own machine: an agent gets a task, asks a
language model what to do, runs the tools the model asks for, and repeats that
until there is an answer or a limit is reached. One Go binary with a command
line, schedules, webhooks, an HTTP API and a dashboard in TypeScript.

![The dashboard shows every step of a run: what the agent said, which tool it called and what came back](docs/dashboard.png)

**State:** a working project by one developer, not used in production as far as
I know. The first version (April 2026) did not compile; it was rebuilt in
December 2026. The API may still change.

## Try it without an API key

Needs Go 1.22 or newer.

```bash
git clone https://github.com/kasidit-wansudon/runloop-agent.git
cd runloop-agent
make example   # reads a log file and writes examples/workspace/report.md
make serve     # dashboard on http://127.0.0.1:8080
```

The two agents in `examples/agents` replay **written answers** instead of
asking a model, so their text is always the same. The loop, the tools, the
limits and the approvals are real. `ask-first` shows how a run waits until you
allow a call.

## With a model

```bash
export OPENAI_API_KEY=...  OPENAI_MODEL=<a model that can call tools>
go build -o bin/runloop ./cmd/runloop
./bin/runloop run examples/github-briefing.yaml \
  "Which issues of golang/go about modules are new?"
```

Any server with the chat completions protocol works through `OPENAI_BASE_URL`,
for example Ollama with `http://localhost:11434/v1`. All settings are in
[.env.example](.env.example); the program reads the environment, so load the
file with `set -a; . ./.env; set +a`.

Flags stand before the file: `runloop run --workspace ./notes agent.yaml "..."`.
`runloop run` prints progress to stderr and only the answer to stdout. It ends
with code 0 when there is an answer and 1 when there is none.

## An agent

```yaml
name: GitHub briefing
system_prompt: You prepare a morning briefing for an engineering team ...
model: some-model            # default: OPENAI_MODEL
tools: [github, slack]       # nothing else is offered to the model or accepted from it
auto_approve: [slack]        # may act without asking
allowed_hosts: []            # for the web tools; empty means every public host
remember: 3                  # earlier answers the agent gets to see
triggers:
  - { type: cron, cron: "0 9 * * 1-5", timezone: Asia/Bangkok, input: Brief me. }
  - { type: webhook, path: github-push, input: "Review this push: {{payload}}" }
  - { type: event, event: deploy.completed }
limits: { max_steps: 12, max_tokens: 60000, timeout_seconds: 300, tool_timeout_seconds: 30 }
```

`runloop validate file.yaml` finds mistakes; unknown names are errors.

| Tool | What it does | Needs |
|---|---|---|
| `current_time` | date and time in a time zone | |
| `list_files`, `read_file`, `write_file` | files in the workspace directory, nothing outside of it | `WORKSPACE` |
| `http_request` | call an HTTP API | |
| `read_page` | text of a web page, without running JavaScript | |
| `github` | read repositories, issues, pull requests; search code; open issues; comment | `GITHUB_TOKEN` for writing, private repositories and code search |
| `slack` | post a message | `SLACK_BOT_TOKEN` |
| `send_email` | plain text mail | `SMTP_*` |
| `send_webhook` | POST JSON, signed with `WEBHOOK_SECRET` | |

There is no shell tool, on purpose. A new tool is one type with six methods,
see `Connector` in [internal/connector/registry.go](internal/connector/registry.go),
and gets its place in `Builtin` in the same file. Its `Execute` has to end when
its context ends; a tool that does not is given up after the time limit, but
nobody can stop what it still does.

## What keeps an agent in check

- **Limits:** steps, tokens, time for the run and for each tool, size of tool
  results. Waiting for an approval does not count as time. A run also ends when
  the same call returns the same result three times. Such a run is `stopped`,
  never `completed`.
- **Approval:** a call that changes something (writing, posting, any HTTP
  method except GET and HEAD) waits for a person unless the tool is in
  `auto_approve`. After 24 hours without an answer it counts as refused.
- **Network:** web tools cannot reach localhost, private networks or cloud
  metadata addresses, also not through redirects or DNS.
  `--allow-private-network` switches this off.
- **Server:** listens on this computer only. Another address needs
  `API_TOKEN`, and webhooks then need `WEBHOOK_SECRET` (the
  `X-Hub-Signature-256` header that GitHub sends).

What this does not solve: text from a web page or an issue can talk a model
into something. Tools without side effects can still carry data out, for
example in the address of a GET request. Give an agent only the tools it needs
and set `allowed_hosts`.

## API

Send `Authorization: Bearer <API_TOKEN>` if a token is set, and
`Content-Type: application/json` with every POST.

| Request | |
|---|---|
| `GET /api/v1/agents`, `POST`, `GET /{id}`, `DELETE /{id}` | agents, same fields as in YAML |
| `POST /api/v1/agents/{id}/run` with `{"input": "..."}` | returns a `run_id` at once |
| `GET /api/v1/runs?agent=&limit=`, `GET /api/v1/runs/{id}` | runs that wait for an approval, then the newest; only the single run has its steps |
| `POST /api/v1/runs/{id}/decision` with `{"request_id": "...", "approve": true}` | answer to the `pending` request of a run |
| `POST /api/v1/runs/{id}/cancel` with `{}` | |
| `POST /api/v1/events/{name}` with `{"payload": "..."}` | starts agents with this event trigger |
| `POST /webhooks/{path}` | starts agents with this webhook trigger |
| `GET /api/v1/stream` | server-sent events for every change |
| `GET /api/v1/connectors`, `GET /metrics`, `GET /health` | tools, Prometheus, liveness |

Four runs work at once (`serve --concurrent`) and 100 more can wait for their
turn. An agent with 100 runs that wait for an approval gets no new ones. A run,
webhook or event that cannot start gets status 429 and has to be sent again.
When only some of the agents that listen could start, the answer is 202 with
the numbers of `agents` that started and that were `refused`.

Agents made with the API and the last 500 runs are JSON files in `DATA_DIR`,
readable only for the user of the server. They contain everything the tools
returned.

## Code

```
cmd/runloop          command line and server start
internal/executor    the loop and its limits
internal/llm         model interface, OpenAI protocol, scripted model
internal/connector   tools
internal/agent       agents, runs, queue, approvals
internal/trigger     cron, webhooks, events
internal/store       JSON files
internal/api         HTTP API
internal/web/static  built dashboard, part of the binary
web                  dashboard source (TypeScript, no framework)
```

```bash
make test    # go vet and all tests with the race detector, no network needed
make lint    # golangci-lint
make web     # test and rebuild the dashboard, needs Node 22.18 or newer
```

`docker compose up --build` starts the server with the examples; put an
`API_TOKEN` into `.env` first. The workspace is empty there, so try
`ask-first`. The container files were checked but not yet built.

## Not there

- One server process for one `DATA_DIR`. Runs that were working or waiting when
  it stops do not continue: after a normal stop they are `cancelled`, after a
  crash `failed`. Their steps show which calls were made; a call that is
  `unfinished` was started and nobody knows its result.
- One token for everybody, no users or roles.
- No browser control, no plugins at runtime, no agents that start each other.
- Tool calls of one step run one after the other.
- No other model protocol than chat completions, and no streamed answers.

## License

MIT, see [LICENSE](LICENSE). By [Kasidit Wansudon](https://github.com/kasidit-wansudon).
