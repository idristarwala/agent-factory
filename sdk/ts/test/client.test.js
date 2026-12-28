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
  } finally {
    server.close();
  }
});
