import assert from "node:assert/strict";
import { test } from "node:test";
import type { Call, Run } from "../src/api.ts";
import * as format from "../src/format.ts";

test("duration", () => {
  assert.equal(format.duration(0), "0 ms");
  assert.equal(format.duration(999), "999 ms");
  assert.equal(format.duration(59_400), "59 s");
  assert.equal(format.duration(61_000), "1 min 1 s");
  assert.equal(format.duration(3_720_000), "1 h 2 min");
});

test("a run that hit a limit says which one", () => {
  const run = { stop_reason: "max_steps", error: "no answer after 3 steps" } as Run;
  assert.equal(format.ending(run), "Step limit reached: no answer after 3 steps");
});

test("a call without a result is not shown as done", () => {
  const call: Call = { tool: "slack", input: {}, output: "", duration_ms: 0 };
  assert.equal(format.callState(call, "failed"), "0 ms");
  assert.equal(format.callState({ ...call, failed: true }, "running"), "did not work");
  assert.equal(format.callState({ ...call, unfinished: true }, "running"), "working");
  assert.match(format.callState({ ...call, unfinished: true }, "failed"), /nobody knows/);
});

test("tool input keeps the line breaks of long texts", () => {
  assert.equal(format.input({ path: "a.md", content: "one\ntwo" }), "path: a.md\ncontent:\none\ntwo");
  assert.equal(format.input({ n: 3 }), "n: 3");
  assert.equal(format.input("not json"), '"not json"');
});

test("only the open states are not finished", () => {
  assert.equal(format.finished("waiting"), false);
  assert.equal(format.finished("stopped"), true);
});
