import json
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


if __name__ == "__main__":
    unittest.main()
