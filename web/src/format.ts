import type { Call, Run, Status, Trigger } from "./api.ts";

export const finished = (s: Status): boolean => !["queued", "running", "waiting"].includes(s);

const reasons: Record<string, string> = {
  max_steps: "Step limit reached",
  token_budget: "Token limit reached",
  timeout: "Time limit reached",
  repeated_call: "Stopped, the agent was going in circles",
  cancelled: "Cancelled",
  error: "Failed",
};

/** One line that says how a run ended when it has no answer. */
export function ending(run: Run): string {
  const reason = reasons[run.stop_reason ?? ""] ?? "Ended";
  return run.error ? `${reason}: ${run.error}` : reason;
}

export function duration(ms: number): string {
  if (ms < 1000) return `${Math.max(0, Math.round(ms))} ms`;
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min ${s % 60} s`;
  return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`;
}

/** What to say next to the name of a tool. */
export function callState(call: Call, run: Status): string {
  if (call.failed) return "did not work";
  if (!call.unfinished) return duration(call.duration_ms);
  return finished(run) ? "started, nobody knows whether it worked" : "working";
}

export function trigger(t: Trigger): string {
  switch (t.type) {
    case "cron":
      return `Schedule ${t.cron}${t.timezone ? ` (${t.timezone})` : ""}`;
    case "webhook":
      return `Webhook /webhooks/${t.path}`;
    case "event":
      return `Event ${t.event}`;
  }
}

/** Tool input for people: long texts keep their line breaks. */
export function input(value: unknown): string {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return JSON.stringify(value);
  return Object.entries(value)
    .map(([k, v]) => {
      const text = typeof v === "string" ? v : JSON.stringify(v);
      return text.includes("\n") ? `${k}:\n${text}` : `${k}: ${text}`;
    })
    .join("\n");
}
