import test from "node:test";
import assert from "node:assert/strict";
import worker from "./index.mjs";

test("forward raw MIME, reject permanent failures and propagate transient failures", async (t) => {
  const env = { GATEWAY_URL: "https://gateway.example.org", WORKER_KEY: "fixture" };
  const rejected = [];
  const message = {
    from: "alice+test@example.net", to: "a-agent@example.org", raw: new Uint8Array([0, 255]),
    setReject: (reason) => rejected.push(reason),
  };
  let status = 204;
  t.mock.method(globalThis, "fetch", async (url, options) => {
    assert.equal(url.searchParams.get("to"), message.to);
    assert.equal(url.searchParams.get("from"), message.from);
    assert.equal(options.body, message.raw);
    assert.equal(options.headers.Authorization, "Bearer fixture");
    return { status };
  });
  await worker.email(message, env);
  status = 503;
  await assert.rejects(worker.email(message, env), /503/);
  assert.deepEqual(rejected, []);
  for (status of [404, 413, 422]) await worker.email(message, env);
  assert.deepEqual(rejected, ["Unknown recipient", "Invalid message", "Invalid message"]);
  await assert.rejects(worker.email(message, { GATEWAY_URL: "http://invalid.test" }), /HTTPS/);
});
