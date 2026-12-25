// The parts of the API that the dashboard uses. The names are the ones of the
// Go structs in internal/agent and internal/executor.

export type Status = "queued" | "running" | "waiting" | "completed" | "stopped" | "failed" | "cancelled";

export interface Trigger {
  type: "cron" | "webhook" | "event";
  cron?: string;
  timezone?: string;
  path?: string;
  event?: string;
}

export interface Agent {
  id: string;
  name: string;
  description?: string;
  tools: string[];
  auto_approve?: string[];
  triggers?: Trigger[];
  script?: unknown[];
  model?: string;
}

export interface Usage {
  input: number;
  output: number;
}

export interface Call {
  tool: string;
  input: unknown;
  output: string;
  failed?: boolean;
  duration_ms: number;
  unfinished?: boolean; // started, no result yet
}

export interface Step {
  index: number;
  thought?: string;
  calls?: Call[];
  usage: Usage;
  time: string;
}

export interface Run {
  id: string;
  agent_id: string;
  trigger: string;
  status: Status;
  stop_reason?: string;
  input: string;
  steps: Step[] | null; // null in lists
  output?: string;
  error?: string;
  usage: Usage;
  pending?: { id: string; tool: string; input: unknown };
  created_at: string;
  ended_at?: string;
}

export interface AgentEvent {
  type: string;
  agent_id: string;
  run_id?: string;
}

export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

/** Collects the pieces of an event stream and returns the complete events. */
export function eventReader(): (chunk: string) => AgentEvent[] {
  let rest = "";
  return (chunk) => {
    const parts = (rest + chunk).split("\n\n");
    rest = parts.pop() ?? "";
    return parts
      .filter((p) => p.startsWith("data: "))
      .map((p) => JSON.parse(p.slice("data: ".length)) as AgentEvent);
  };
}

export class Client {
  private readonly token: () => string;
  constructor(token: () => string) {
    this.token = token;
  }

  private async send(path: string, init: RequestInit = {}): Promise<Response> {
    const headers = new Headers(init.headers);
    if (this.token()) headers.set("Authorization", `Bearer ${this.token()}`);
    if (init.method === "POST") headers.set("Content-Type", "application/json");
    const answer = await fetch(`/api/v1${path}`, { ...init, headers });
    if (!answer.ok) {
      const body = (await answer.json().catch(() => ({}))) as { error?: string };
      throw new ApiError(answer.status, body.error ?? `The server answered with status ${answer.status}.`);
    }
    return answer;
  }

  private async get<T>(path: string): Promise<T> {
    return (await (await this.send(path)).json()) as T;
  }

  private post(path: string, body: unknown): Promise<Response> {
    return this.send(path, { method: "POST", body: JSON.stringify(body) });
  }

  agents(): Promise<Agent[]> {
    return this.get("/agents");
  }

  runs(): Promise<Run[]> {
    return this.get("/runs?limit=100");
  }

  run(id: string): Promise<Run> {
    return this.get(`/runs/${encodeURIComponent(id)}`);
  }

  async start(agent: string, input: string): Promise<string> {
    const answer = await this.post(`/agents/${encodeURIComponent(agent)}/run`, { input });
    return ((await answer.json()) as { run_id: string }).run_id;
  }

  async cancel(run: string): Promise<void> {
    await this.post(`/runs/${encodeURIComponent(run)}/cancel`, {});
  }

  async decide(run: string, request: string, approve: boolean): Promise<void> {
    await this.post(`/runs/${encodeURIComponent(run)}/decision`, { request_id: request, approve });
  }

  /** Calls onEvent for every event until the connection ends. */
  async listen(onOpen: () => void, onEvent: (e: AgentEvent) => void): Promise<void> {
    const answer = await this.send("/stream");
    if (!answer.body) return;
    onOpen();
    const read = eventReader();
    const reader = answer.body.pipeThrough(new TextDecoderStream()).getReader();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      read(value).forEach(onEvent);
    }
  }
}
