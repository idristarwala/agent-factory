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
