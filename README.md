<div align="center">

# Tasklet Agent

**Autonomous AI Agent Platform — Define agents, connect tools, run 24/7**

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![TypeScript](https://img.shields.io/badge/TypeScript-5.x-3178C6?style=for-the-badge&logo=typescript&logoColor=white)](https://www.typescriptlang.org/)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg?style=for-the-badge)](LICENSE)

*A self-hosted agent runtime that lets you define autonomous AI agents, wire them to external services, and trigger them on any schedule or event — all without writing glue code.*

</div>

---

## What It Does

```
Define an agent:
  "Every morning, check our GitHub issues, summarize the critical ones,
   and post a report to #engineering in Slack."

Tasklet Agent handles the rest:
  ├── Fires the cron trigger at 9 AM
  ├── Agent thinks: "I need to call GitHub, then Slack"
  ├── Calls github connector → fetches open issues
  ├── Calls http_request connector → checks priority labels
  ├── Calls slack connector → posts formatted summary
  └── Stores the result in memory for tomorrow's context
```

No hand-coded integrations. No orchestration boilerplate. Just intent.

---

## Architecture

```
                     ┌─────────────────────────────────────────┐
                     │           Tasklet Agent Engine            │
                     │                                           │
  Triggers           │  ┌──────────┐    ┌────────────────────┐  │
  ──────────────────►│  │ Trigger  │───►│   Agent Engine     │  │
  • Cron schedule    │  │ Manager  │    │                    │  │
  • Webhook POST     │  │          │    │  ┌──────────────┐  │  │
  • Named events     │  │ cron     │    │  │ ReAct Loop   │  │  │   External Services
  • Manual API call  │  │ webhook  │    │  │              │  │  │   ─────────────────
                     │  │ event    │    │  │ Think → Act  │  │  │──► REST APIs
                     │  └──────────┘    │  │ → Observe    │  │  │──► GitHub
                     │                  │  │ → Repeat     │  │  │──► Slack
                     │  ┌──────────┐    │  └──────┬───────┘  │  │──► Browser/Web
                     │  │ Memory   │◄───┤         │          │  │──► Any Webhook
                     │  │  Store   │    │         ▼          │  │
                     │  │ (Redis)  │    │  ┌──────────────┐  │  │
                     │  └──────────┘    │  │  Connector   │  │  │
                     │                  │  │  Registry    │  │  │
                     │  ┌──────────┐    │  └──────────────┘  │  │
                     │  │ WebSocket│    └────────────────────┘  │
                     │  │  Events  │                            │
                     │  └──────────┘   REST API + Dashboard     │
                     └─────────────────────────────────────────┘
                                │              │
                             :8080           :9090
                          API + WS        Prometheus
```

---

## Features

### Agent Runtime
- **ReAct Loop** — LLM reasons through tasks iteratively: Think → Call Tool → Observe → Repeat
- **Multi-step execution** — Agents can call multiple tools in sequence or parallel to complete complex tasks
- **Memory** — Redis-backed context: agents remember past runs and build on previous results
- **Streaming** — Real-time step-by-step execution updates via WebSocket

### Trigger System
| Type | Description | Example |
|------|-------------|---------|
| `cron` | Time-based schedule | `"0 9 * * 1-5"` — every weekday at 9 AM |
| `webhook` | HTTP POST to dynamic path | `POST /webhooks/github-push` |
| `event` | Named internal events | `"deploy.completed"`, `"alert.fired"` |
| `manual` | On-demand via API | `POST /api/v1/agents/{id}/run` |

### Built-in Connectors
| Connector | What It Does |
|-----------|-------------|
| `http_request` | Call any REST API — GET/POST/PUT with auth, headers, body |
| `browser` | Browse URLs, extract page content, click, fill forms (Playwright) |
| `slack` | Send messages and notifications to Slack channels or DMs |
| `github` | Read issues/PRs, search code, post comments |
| `send_webhook` | Send outbound webhooks to notify external systems |

### Observability
- Prometheus metrics: run counts, duration histograms, connector call rates
- Structured JSON logging with correlation IDs
- Real-time WebSocket event stream for dashboards

---

## Quick Start

```bash
git clone https://github.com/kasidit-wansudon/tasklet-agent.git
cd tasklet-agent

# Configure environment
cp .env.example .env
# Edit .env → set OPENAI_API_KEY, SLACK_BOT_TOKEN, etc.

# Start everything
docker-compose -f deploy/docker/docker-compose.yml up -d
```

Services:

| Service | URL | Description |
|---------|-----|-------------|
| Agent API | http://localhost:8080 | REST API + WebSocket |
| Webhook Listener | http://localhost:8081 | Inbound webhooks |
| Dashboard | http://localhost:3000 | Real-time UI |
| Prometheus | http://localhost:9091 | Metrics |
| Grafana | http://localhost:3001 | Dashboards (admin/admin) |

---

## API

### Create an Agent

```bash
curl -X POST http://localhost:8080/api/v1/agents \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Daily GitHub Standup",
    "system_prompt": "You are an engineering assistant. Summarize GitHub issues clearly and concisely.",
    "tools": ["github", "slack"],
    "triggers": [
      {
        "type": "cron",
        "cron": "0 9 * * 1-5",
        "template": "Fetch open issues from kasidit-wansudon/tasklet-agent and post a priority summary to #standup"
      }
    ],
    "max_steps": 8,
    "model": "gpt-4o-mini"
  }'
```

### Trigger a Run Manually

```bash
curl -X POST http://localhost:8080/api/v1/agents/{agent_id}/run \
  -H "Content-Type: application/json" \
  -d '{"input": "Check if there are any critical bugs filed today"}'

# Response: {"run_id": "abc123..."}
```

### Stream Real-time Events

```javascript
const ws = new WebSocket("ws://localhost:8080/ws");
ws.onmessage = (e) => {
  const event = JSON.parse(e.data);
  // event.type: "run.created" | "run.started" | "run.step" | "run.completed" | "run.failed"
  console.log(event);
};
```

### Register a Webhook Trigger

```bash
# An agent can receive GitHub push events:
# Configure GitHub webhook → http://your-server:8081/webhooks/github-push
# The agent fires automatically on every push.
```

---

## Example Agents

<details>
<summary><b>Morning Briefing Agent</b> — fires at 9 AM, summarizes GitHub + posts to Slack</summary>

```json
{
  "name": "Morning Engineering Briefing",
  "system_prompt": "Summarize open GitHub issues by priority. Be concise. Format with bullet points.",
  "tools": ["github", "slack"],
  "triggers": [{"type": "cron", "cron": "0 9 * * 1-5"}],
  "max_steps": 6
}
```
</details>

<details>
<summary><b>Web Monitor Agent</b> — checks a URL every hour, alerts on change</summary>

```json
{
  "name": "Uptime Monitor",
  "system_prompt": "Check if the given URL is responsive. If status != 200, send a Slack alert immediately.",
  "tools": ["http_request", "slack"],
  "triggers": [{"type": "cron", "cron": "0 * * * *"}],
  "max_steps": 4
}
```
</details>

<details>
<summary><b>PR Review Agent</b> — triggered by GitHub webhook on every PR opened</summary>

```json
{
  "name": "PR Reviewer",
  "system_prompt": "Review pull requests for missing tests, undocumented exports, and breaking changes. Post feedback as a GitHub comment.",
  "tools": ["github", "http_request"],
  "triggers": [{"type": "webhook", "path": "/github-pr"}],
  "max_steps": 10
}
```
</details>

---

## Project Structure

```
tasklet-agent/
├── cmd/agent/              # Application entrypoint
├── internal/
│   ├── agent/              # Engine, CRUD, config
│   │   ├── engine.go       # Core agent runtime + ReAct dispatch
│   │   ├── crud.go         # Agent/run management
│   │   └── config.go       # Environment config
│   ├── trigger/            # Cron, webhook, event triggers
│   │   └── manager.go
│   ├── connector/          # Tool implementations
│   │   ├── registry.go     # Connector registry + OpenAI tool format
│   │   ├── http.go         # HTTP REST connector
│   │   ├── browser.go      # Playwright browser automation
│   │   ├── slack.go        # Slack messaging
│   │   ├── github_connector.go  # GitHub API
│   │   └── webhook.go      # Outbound webhooks
│   ├── executor/           # LLM ReAct loop
│   │   └── react.go
│   ├── memory/             # Redis-backed agent memory
│   │   └── store.go
│   ├── api/                # HTTP + WebSocket server
│   │   └── router.go
│   └── metrics/            # Prometheus metrics
│       └── prometheus.go
├── frontend/               # React + TypeScript dashboard
├── deploy/
│   ├── docker/             # Docker Compose stack
│   └── k8s/                # Kubernetes manifests
├── Dockerfile
├── .env.example
└── README.md
```

---

## Tech Stack

| Layer | Technology |
|-------|-----------|
| Agent Engine | Go 1.22 — zero framework, net/http |
| LLM | OpenAI GPT-4o / GPT-4o-mini (function calling) |
| Triggers | robfig/cron v3 + chi HTTP router |
| Memory | Redis 7 (go-redis v9) |
| Browser Automation | Playwright-Go |
| Real-time | WebSocket (gorilla/websocket) |
| Metrics | Prometheus + Grafana |
| Frontend | React 18 + TypeScript + Tailwind CSS |
| Infrastructure | Docker, Kubernetes, Helm |

---

## Roadmap

- [ ] Multi-LLM support (Anthropic Claude, local Ollama)
- [ ] Agent chaining — output of one agent triggers another
- [ ] Shared tool state across agent runs
- [ ] Visual agent builder UI (drag-and-drop trigger/tool wiring)
- [ ] Plugin system — add custom connectors via Go plugins
- [ ] Distributed worker fleet with NATS JetStream

---

## Author

**Kasidit Wansudon (Oak)**
- GitHub: [@kasidit-wansudon](https://github.com/kasidit-wansudon)
- Email: kasidit.wans@gmail.com

## License

MIT License — see [LICENSE](LICENSE) for details.
