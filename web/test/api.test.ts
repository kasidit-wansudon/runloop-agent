import assert from "node:assert/strict";
import { test } from "node:test";
import { Client, eventReader } from "../src/api.ts";

test("events are complete even when the stream is cut anywhere", () => {
  const stream = ': connected\n\ndata: {"type":"run.step","agent_id":"a","run_id":"1"}\n\n: alive\n\ndata: {"type":"run.ended","agent_id":"a","run_id":"1"}\n\n';
  for (let cut = 0; cut <= stream.length; cut++) {
    const read = eventReader();
    const events = [...read(stream.slice(0, cut)), ...read(stream.slice(cut))];
    assert.deepEqual(events.map((e) => e.type), ["run.step", "run.ended"], `cut at ${cut}`);
  }
});

test("the client sends the token and shows the message of the server", async (t) => {
  let seen: Request | undefined;
  t.mock.method(globalThis, "fetch", async (url: string, init: RequestInit) => {
    seen = new Request(new URL(url, "http://localhost"), init);
    return new Response('{"error":"this request is not open"}', { status: 409 });
  });
  await assert.rejects(new Client(() => "secret").decide("r1", "q1", true), /this request is not open/);
  assert.equal(seen?.url, "http://localhost/api/v1/runs/r1/decision");
  assert.equal(seen?.headers.get("Authorization"), "Bearer secret");
  assert.deepEqual(await seen?.json(), { request_id: "q1", approve: true });
});
