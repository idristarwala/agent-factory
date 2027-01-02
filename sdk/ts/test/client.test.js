import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";
import { AgentFactoryClient } from "../dist/index.js";

function startServer() {
  const server = http.createServer((req, res) => {
    let payload = { ok: true };
    if (req.url === "/readyz") payload = { ok: true, schema_version: "12" };
    if (req.url === "/api/v1/openapi.json") payload = { openapi: "3.1.0" };
    if (req.url === "/api/v1/status") {
      if (req.headers.authorization !== "Bearer tok") {
        res.writeHead(401);
        res.end();
        return;
      }
      payload = { provider: "offline" };
    }
    if (req.method === "POST" && String(req.url).includes("/turns")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.end('data: {"token":"Hi"}\n\n');
      return;
    }
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(payload));
  });
  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => resolve(server));
  });
}

test("typed client reads public contracts", async () => {
  const server = await startServer();
  const { port } = server.address();
  const client = new AgentFactoryClient(`http://127.0.0.1:${port}`, "tok");
  try {
    assert.equal((await client.health()).ok, true);
    assert.equal((await client.ready()).schema_version, "12");
    assert.equal((await client.openapi()).openapi, "3.1.0");
    assert.equal((await client.status()).provider, "offline");
    assert.equal(typeof client.listActors, "function");
    assert.equal(typeof client.streamTurn, "function");
    assert.equal(typeof client.cosignAuthorization, "function");
    assert.equal(typeof client.scoreBusinessValue, "function");
    assert.equal(typeof client.preparePublicSubmission, "function");
    assert.equal(typeof client.intakeChallengePack, "function");
    assert.equal(typeof client.getProveItScorecard, "function");
    assert.equal(typeof client.generateProveItScorecard, "function");
    const chunks = [];
    const body = await client.streamTurn("case-1", "hi", (chunk) => chunks.push(chunk));
    assert.match(body, /Hi/);
    assert.ok(chunks.length > 0);
    const events = [];
    for await (const event of client.iterateStreamTurn("case-1", "hi")) {
      events.push(event);
    }
    assert.ok(events.length > 0);
    assert.match(events[0].data, /Hi/);
  } finally {
    server.close();
  }
});

test("typed client talks to a live Agent Factory server", async (t) => {
  const base = process.env.AGENT_FACTORY_LIVE_URL;
  const token = process.env.AGENT_FACTORY_LIVE_TOKEN;
  if (!base || !token) {
    t.skip("live server env is unset");
    return;
  }
  const client = new AgentFactoryClient(base, token);
  assert.equal((await client.health()).ok, true);
  const spec = await client.openapi();
  assert.equal(spec.openapi, "3.1.0");
  assert.ok(Object.keys(spec.paths ?? {}).length >= 90);
  assert.equal((await client.me()).id !== undefined, true);
  assert.equal(typeof (await client.oidcStatus()).enabled, "boolean");
  const actor = await client.upsertActor({ id: "sdk-ts", name: "SDK TS", authorities: ["decide"] });
  assert.equal(actor.id, "sdk-ts");
  const actors = await client.listActors();
  assert.ok(actors === null || Array.isArray(actors) || typeof actors === "object");
  const tokens = await client.listTokens();
  assert.ok(tokens === null || Array.isArray(tokens) || typeof tokens === "object");
  const standing = await client.listStandingPermissions();
  assert.ok(standing === null || Array.isArray(standing) || typeof standing === "object");
  const drafts = await client.listCheckDrafts();
  assert.ok(drafts === null || Array.isArray(drafts) || typeof drafts === "object");
  const deferred = await client.listDeferred();
  assert.ok(deferred === null || Array.isArray(deferred) || typeof deferred === "object");
});

test("discovery calls use the documented routes", async () => {
  const calls = [];
  const server = http.createServer((req, res) => {
    let body = "";
    req.on("data", (chunk) => (body += chunk));
    req.on("end", () => {
      calls.push([req.method, req.url, body ? JSON.parse(body) : null]);
      res.setHeader("Content-Type", "application/json");
      res.end("{}");
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new AgentFactoryClient(`http://127.0.0.1:${server.address().port}`, "tok");
  try {
    await client.investigationTree("run/1");
    await client.investigationTraces("run-1");
    await client.listPatternsByImpact("a b");
    await client.listDataRequests("shop");
    await client.listExperiments("shop");
    await client.recordExperiment({ id: "t" });
    await client.listRollouts("shop");
    await client.proposeRollout({ name: "price" });
    await client.startRollout("c-1");
    await client.observeRollout("c-1", [{ margin: 1 }]);
    await client.stopRollout("c-1", "too costly");
  } finally {
    server.close();
  }
  assert.deepEqual(calls, [
    ["GET", "/api/v1/investigations/run%2F1/tree", null],
    ["GET", "/api/v1/investigations/run-1/traces", null],
    ["GET", "/api/v1/patterns?domain_id=a%20b&sort=impact", null],
    ["GET", "/api/v1/data-requests?domain_id=shop", null],
    ["GET", "/api/v1/outcomes/experiments?domain_id=shop", null],
    ["POST", "/api/v1/outcomes/experiments", { id: "t" }],
    ["GET", "/api/v1/rollouts?domain_id=shop", null],
    ["POST", "/api/v1/rollouts", { name: "price" }],
    ["POST", "/api/v1/rollouts/c-1/start", {}],
    ["POST", "/api/v1/rollouts/c-1/observe", { rows: [{ margin: 1 }] }],
    ["POST", "/api/v1/rollouts/c-1/stop", { reason: "too costly" }],
  ]);
});
