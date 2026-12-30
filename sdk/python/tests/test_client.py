import json
import os
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

from agent_factory_sdk import AgentFactoryClient


class Handler(BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        return

    def do_GET(self):
        payload = {"ok": True}
        if self.path == "/readyz":
            payload = {"ok": True, "schema_version": "12"}
        elif self.path == "/api/v1/openapi.json":
            payload = {"openapi": "3.1.0"}
        elif self.path == "/api/v1/status":
            if self.headers.get("Authorization") != "Bearer tok":
                self.send_response(401)
                self.end_headers()
                return
            payload = {"provider": "offline"}
        body = json.dumps(payload).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        length = int(self.headers.get("Content-Length") or "0")
        _ = self.rfile.read(length)
        body = b'data: {"token":"Hi"}\n\n'
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class ClientTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        host, port = cls.server.server_address
        cls.client = AgentFactoryClient(f"http://{host}:{port}", "tok")

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def test_public_and_auth_routes(self):
        self.assertTrue(self.client.health()["ok"])
        self.assertEqual(self.client.ready()["schema_version"], "12")
        self.assertEqual(self.client.openapi()["openapi"], "3.1.0")
        self.assertEqual(self.client.status()["provider"], "offline")
        self.assertTrue(callable(self.client.list_actors))
        self.assertTrue(callable(self.client.stream_turn))
        self.assertTrue(callable(self.client.cosign_authorization))
        self.assertTrue(callable(self.client.score_business_value))
        self.assertTrue(callable(self.client.prepare_public_submission))
        self.assertTrue(callable(self.client.intake_challenge_pack))
        self.assertTrue(callable(self.client.get_proveit_scorecard))
        self.assertTrue(callable(self.client.generate_proveit_scorecard))
        chunks = []
        body = self.client.stream_turn("case-1", "hi", chunks.append)
        self.assertIn("Hi", body)
        self.assertTrue(chunks)
        events = list(self.client.iter_stream_turn("case-1", "hi"))
        self.assertTrue(events)
        self.assertIn("Hi", events[0]["data"])


@unittest.skipUnless(os.environ.get("AGENT_FACTORY_LIVE_URL") and os.environ.get("AGENT_FACTORY_LIVE_TOKEN"), "live server env is unset")
class LiveClientTest(unittest.TestCase):
    def test_live_admin_and_openapi(self):
        client = AgentFactoryClient(os.environ["AGENT_FACTORY_LIVE_URL"], os.environ["AGENT_FACTORY_LIVE_TOKEN"])
        self.assertTrue(client.health()["ok"])
        spec = client.openapi()
        self.assertEqual(spec["openapi"], "3.1.0")
        self.assertGreaterEqual(len(spec.get("paths", {})), 90)
        self.assertTrue(client.me()["id"])
        self.assertIn("enabled", client.oidc_status())
        actor = client.upsert_actor({"id": "sdk-py", "name": "SDK PY", "authorities": ["decide"]})
        self.assertEqual(actor["id"], "sdk-py")
        for payload in (
            client.list_actors(),
            client.list_tokens(),
            client.list_standing_permissions(),
            client.list_check_drafts(),
            client.list_deferred(),
        ):
            self.assertTrue(payload is None or isinstance(payload, (list, dict)))


if __name__ == "__main__":
    unittest.main()
