import { type Agent, ApiError, type Call, Client, type Run, type Step } from "./api.ts";
import * as format from "./format.ts";

const tokenKey = "runloop-token";
const client = new Client(() => sessionStorage.getItem(tokenKey) ?? "");

let agents: Agent[] = [];
let runs: Run[] = [];

type Child = Node | string | null | undefined | false;

/** Creates an element. Texts are always set as text, never as markup. */
function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props: Partial<HTMLElementTagNameMap[K]> = {},
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  Object.assign(el, props);
  el.append(...children.filter((c): c is Node | string => !!c || c === ""));
  return el;
}

function find(id: string): HTMLElement {
  const el = document.getElementById(id);
  if (!el) throw new Error(`#${id} is missing`);
  return el;
}

const connection = find("connection");
const agentList = find("agents");
const runList = find("runs");
const detail = find("detail");

function status(run: Run): HTMLElement {
  return h("span", { className: `status ${run.status}` }, run.status === "waiting" ? "needs approval" : run.status);
}

function time(iso: string): HTMLElement {
  const d = new Date(iso);
  const today = d.toDateString() === new Date().toDateString();
  const text = today
    ? d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : d.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  return h("time", { dateTime: iso, title: d.toLocaleString() }, text);
}

const agentName = (id: string): string => agents.find((a) => a.id === id)?.name ?? id;

// Lists

function showLists(): void {
  const here = location.hash;
  const link = (href: string, className: string, ...children: Child[]): HTMLElement => {
    const a = h("a", { href, className }, ...children);
    if (href === here) a.setAttribute("aria-current", "page");
    return h("li", {}, a);
  };
  agentList.replaceChildren(
    ...(agents.length
      ? agents.map((a) => link(`#/agent/${a.id}`, "agent", a.name))
      : [h("li", { className: "empty" }, "No agents. Start the server with --agents, or create one with the API.")]),
  );
  runList.replaceChildren(
    ...(runs.length
      ? runs.map((r) =>
          link(`#/run/${r.id}`, "run", h("span", { className: "who" }, agentName(r.agent_id)), status(r), h("span", { className: "task" }, r.input), time(r.created_at)),
        )
      : [h("li", { className: "empty" }, "No runs yet. Choose an agent and give it a task.")]),
  );
}

// Agent page

function showAgent(id: string): void {
  const agent = agents.find((a) => a.id === id);
  if (!agent) {
    showMessage("This agent does not exist.");
    return;
  }
  const problem = h("p", { className: "problem", role: "alert" });
  const task = h("textarea", { id: "task", rows: 4, required: true });
  const button = h("button", { type: "submit", className: "primary" }, "Start run");
  const form = h("form", {}, h("label", { htmlFor: "task" }, "Task"), task, h("div", { className: "actions" }, button), problem);
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    button.disabled = true;
    problem.textContent = "";
    client
      .start(agent.id, task.value)
      .then((run) => (location.hash = `#/run/${run}`))
      .catch((err: Error) => {
        button.disabled = false;
        problem.textContent = err.message;
      });
  });
  const free = new Set(agent.auto_approve);
  detail.replaceChildren(
    back(),
    h("h1", { tabIndex: -1 }, agent.name),
    agent.description ? h("p", { className: "lead" }, agent.description) : "",
    form,
    h(
      "dl",
      {},
      h("dt", {}, "Model"),
      h("dd", {}, agent.script?.length ? "Written answers, no real model" : (agent.model ?? "Default of the server")),
      h("dt", {}, "Tools"),
      h("dd", {}, ...(agent.tools.length ? agent.tools.map((t) => h("code", {}, free.has(t) ? `${t} (allowed without asking)` : t)) : ["None"])),
      h("dt", {}, "Starts by"),
      h("dd", {}, ...(agent.triggers?.length ? agent.triggers.map((t) => h("div", {}, format.trigger(t))) : ["Hand only"])),
    ),
  );
}

// Run page. New steps and calls are added at the end, so an open result stays
// open.

interface ShownStep {
  item: HTMLElement;
  thought: HTMLElement;
  done: number; // calls with a result
}

let shown: { id: string; head: HTMLElement; list: HTMLElement; steps: ShownStep[]; foot: HTMLElement; foot_key: string } | undefined;
let request = 0;

async function showRun(id: string): Promise<void> {
  const mine = ++request;
  let run: Run;
  try {
    run = await client.run(id);
  } catch (err) {
    if (mine === request) handle(err);
    return;
  }
  if (mine !== request || location.hash !== `#/run/${id}`) return; // a newer answer is on its way
  if (shown?.id !== id) {
    shown = { id, head: h("header"), list: h("ol", { className: "steps" }), steps: [], foot: h("div", { className: "foot" }), foot_key: "" };
    shown.foot.setAttribute("aria-live", "polite");
    detail.replaceChildren(back(), shown.head, shown.list, shown.foot);
  }
  const page = shown;
  const end = run.ended_at ? Date.parse(run.ended_at) : Date.now();
  const facts = [
    run.trigger === "manual" ? "Started by hand" : `Started by ${run.trigger}`,
    `${run.usage.input + run.usage.output} tokens`,
    ...(run.ended_at ? [format.duration(end - Date.parse(run.created_at))] : []),
  ];
  page.head.replaceChildren(
    h("h1", { tabIndex: -1 }, agentName(run.agent_id), " ", status(run)),
    h("p", { className: "lead" }, run.input),
    h("p", { className: "facts" }, facts.join(", "), ", ", time(run.created_at)),
  );
  for (const [i, step] of (run.steps ?? []).entries()) {
    const at = (page.steps[i] ??= newStep(page.list));
    updateStep(at, step, run);
  }
  const key = `${run.status} ${run.pending?.id ?? ""}`;
  if (key !== page.foot_key) {
    page.foot_key = key;
    page.foot.replaceChildren(...foot(run));
  }
}

function newStep(list: HTMLElement): ShownStep {
  const thought = h("p", { className: "thought" });
  const item = h("li", {}, thought);
  list.append(item);
  return { item, thought, done: 0 };
}

function updateStep(at: ShownStep, step: Step, run: Run): void {
  const calls = step.calls ?? [];
  // The last step repeats the answer that is shown below.
  const thought = (calls.length === 0 && run.status === "completed" ? "Gave the answer" : step.thought) ?? "";
  if (at.thought.textContent !== thought) at.thought.textContent = thought;
  at.thought.hidden = !thought;
  // Only the last call can be without a result; it is drawn again every time.
  while (at.item.children.length > 1 + at.done) at.item.lastElementChild?.remove();
  at.item.append(...calls.slice(at.done).map((c) => showCall(c, run)));
  at.done = calls.filter((c) => !c.unfinished).length;
}

function showCall(call: Call, run: Run): HTMLElement {
  return h(
    "div",
    { className: call.failed ? "call failed" : "call" },
    h("div", { className: "tool" }, h("code", {}, call.tool), h("span", {}, format.callState(call, run.status))),
    h("pre", {}, format.input(call.input)),
    call.unfinished ? "" : h("details", { open: call.output.length < 400 || !!call.failed }, h("summary", {}, "Result"), h("pre", {}, call.output)),
  );
}

function foot(run: Run): HTMLElement[] {
  const problem = h("p", { className: "problem", role: "alert" });
  const act = (label: string, className: string, action: () => Promise<void>): HTMLButtonElement => {
    const b = h("button", { type: "button", className }, label);
    b.addEventListener("click", () => {
      b.disabled = true;
      problem.textContent = "";
      action().catch((err: Error) => {
        b.disabled = false;
        problem.textContent = err.message;
      });
    });
    return b;
  };
  const cancel = act("Cancel run", "", () => client.cancel(run.id));
  if (run.pending) {
    const p = run.pending;
    return [
      h(
        "section",
        { className: "approval" },
        h("h2", {}, "Allow this call?"),
        h("p", {}, "The agent wants to use ", h("code", {}, p.tool), ". This changes something outside of the run."),
        h("pre", {}, format.input(p.input)),
        h(
          "div",
          { className: "actions" },
          act("Allow", "primary", () => client.decide(run.id, p.id, true)),
          act("Refuse", "", () => client.decide(run.id, p.id, false)),
          cancel,
        ),
        problem,
      ),
    ];
  }
  if (!format.finished(run.status)) {
    return [h("div", { className: "actions" }, h("span", { className: "working" }, run.status === "queued" ? "Waiting for its turn" : "Working"), cancel), problem];
  }
  if (run.status === "completed") {
    return [h("section", { className: "answer" }, h("h2", {}, "Answer"), h("div", { className: "text" }, run.output ?? ""))];
  }
  return [h("section", { className: "answer bad" }, h("h2", {}, "No answer"), h("p", {}, format.ending(run)))];
}

// Pages

function back(): HTMLElement {
  return h("a", { href: "#/", className: "back" }, "All agents and runs");
}

function showMessage(text: string): void {
  shown = undefined;
  detail.replaceChildren(back(), h("p", { className: "empty" }, text));
}

function route(focus: boolean): void {
  const [, kind, id] = location.hash.split("/");
  document.body.classList.toggle("has-detail", !!id);
  showLists();
  if (kind === "run" && id) {
    const other = shown?.id !== id;
    void showRun(id).then(() => {
      if (focus && other) detail.querySelector("h1")?.focus();
    });
    return;
  }
  request++;
  shown = undefined;
  if (kind === "agent" && id) {
    showAgent(id);
    if (focus) detail.querySelector("h1")?.focus();
  } else {
    showMessage("Choose an agent to give it a task, or a run to see what happened.");
  }
}

function askForToken(message: string): void {
  const field = h("input", { id: "token", type: "password", autocomplete: "off", required: true });
  const form = h(
    "form",
    {},
    h("h1", {}, "API token"),
    h("p", {}, "This server is protected. Enter the value of API_TOKEN. It is kept until you close this tab."),
    h("label", { htmlFor: "token" }, "Token"),
    field,
    h("div", { className: "actions" }, h("button", { type: "submit", className: "primary" }, "Open")),
    h("p", { className: "problem", role: "alert" }, message),
  );
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    sessionStorage.setItem(tokenKey, field.value);
    void start();
  });
  shown = undefined;
  document.body.classList.add("has-detail");
  detail.replaceChildren(form);
  field.focus();
}

function handle(err: unknown): void {
  if (err instanceof ApiError && err.status === 401) {
    const tried = !!sessionStorage.getItem(tokenKey);
    sessionStorage.removeItem(tokenKey);
    askForToken(tried ? "This token is not correct." : "");
  } else {
    showMessage(err instanceof Error ? err.message : String(err));
  }
}

async function load(): Promise<void> {
  [agents, runs] = await Promise.all([client.agents(), client.runs()]);
}

let timer = 0;
/** Several events often arrive together; one refresh is enough for them. */
function refresh(): void {
  window.clearTimeout(timer);
  timer = window.setTimeout(() => {
    load().then(() => {
      showLists();
      const [, kind, id] = location.hash.split("/");
      if (kind === "run" && id) void showRun(id);
    }, () => undefined); // the stream notices when the server is gone
  }, 80);
}

let generation = 0;

/** Loads everything and follows the events; connects again when it is lost. */
async function start(): Promise<void> {
  const mine = ++generation;
  let first = true;
  while (mine === generation) {
    try {
      await client.listen(() => {
        connection.textContent = "Live";
        connection.className = "live";
        // Load after the stream is open, so that nothing falls in between.
        const draw = first ? () => route(false) : refresh;
        first = false;
        load().then(draw, handle);
      }, refresh);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        handle(err);
        return;
      }
    }
    connection.textContent = "No connection, trying again";
    connection.className = "lost";
    await new Promise((resolve) => window.setTimeout(resolve, 3000));
  }
}

window.addEventListener("hashchange", () => route(true));
void start();
