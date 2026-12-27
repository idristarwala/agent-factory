"""Durable SQLite store. Strict-consistency points are transactions."""

from __future__ import annotations

import json
import sqlite3
import threading
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

from agent_factory.canonical import canonical_json
from agent_factory.redact import redact

SCHEMA = """
CREATE TABLE IF NOT EXISTS records (
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    body TEXT NOT NULL,
    PRIMARY KEY (kind, id)
);
CREATE TABLE IF NOT EXISTS events (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    at TEXT NOT NULL,
    kind TEXT NOT NULL,
    body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS open_members (
    domain_id TEXT NOT NULL,
    case_kind TEXT NOT NULL,
    member_id TEXT NOT NULL,
    case_id TEXT NOT NULL,
    PRIMARY KEY (domain_id, case_kind, member_id)
);
CREATE TABLE IF NOT EXISTS decisions_by_proposal (
    proposal_id TEXT PRIMARY KEY,
    decision_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS budget (
    domain_id TEXT PRIMARY KEY,
    spent_limit REAL NOT NULL,
    reserved REAL NOT NULL,
    committed REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS reservations (
    id TEXT PRIMARY KEY,
    domain_id TEXT NOT NULL,
    amount REAL NOT NULL,
    status TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS idempotency (
    key TEXT PRIMARY KEY,
    result TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS personal (
    id TEXT PRIMARY KEY,
    payload TEXT,
    removed INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
"""


class Store:
    def __init__(self, path: str | Path) -> None:
        self.path = str(path)
        self._lock = threading.RLock()
        self._conn = sqlite3.connect(self.path, check_same_thread=False, isolation_level=None)
        self._conn.row_factory = sqlite3.Row
        self._conn.execute("PRAGMA journal_mode=WAL")
        self._conn.execute("PRAGMA foreign_keys=ON")
        self._conn.execute("PRAGMA busy_timeout=5000")
        self._conn.executescript(SCHEMA)

    def close(self) -> None:
        with self._lock:
            self._conn.close()

    @contextmanager
    def tx(self) -> Iterator[sqlite3.Connection]:
        with self._lock:
            self._conn.execute("BEGIN IMMEDIATE")
            try:
                yield self._conn
                self._conn.execute("COMMIT")
            except Exception:
                self._conn.execute("ROLLBACK")
                raise

    def put(self, kind: str, record_id: str, body: dict[str, Any]) -> None:
        with self.tx() as conn:
            conn.execute(
                "INSERT OR REPLACE INTO records(kind, id, body) VALUES (?, ?, ?)",
                (kind, record_id, canonical_json(body)),
            )

    def put_tx(
        self,
        conn: sqlite3.Connection,
        kind: str,
        record_id: str,
        body: dict[str, Any],
    ) -> None:
        conn.execute(
            "INSERT OR REPLACE INTO records(kind, id, body) VALUES (?, ?, ?)",
            (kind, record_id, canonical_json(body)),
        )

    def get(self, kind: str, record_id: str) -> dict[str, Any] | None:
        with self._lock:
            row = self._conn.execute(
                "SELECT body FROM records WHERE kind = ? AND id = ?",
                (kind, record_id),
            ).fetchone()
        if row is None:
            return None
        loaded = json.loads(row["body"])
        if not isinstance(loaded, dict):
            raise TypeError("stored record is not an object")
        return loaded

    def all_records(self, kind: str) -> list[dict[str, Any]]:
        with self._lock:
            rows = self._conn.execute(
                "SELECT body FROM records WHERE kind = ? ORDER BY id",
                (kind,),
            ).fetchall()
        records: list[dict[str, Any]] = []
        for row in rows:
            loaded = json.loads(row["body"])
            if isinstance(loaded, dict):
                records.append(loaded)
        return records

    def append_event(self, at: str, kind: str, body: dict[str, Any]) -> None:
        safe = redact(body)
        with self.tx() as conn:
            conn.execute(
                "INSERT INTO events(at, kind, body) VALUES (?, ?, ?)",
                (at, kind, canonical_json(safe)),
            )

    def events(self) -> list[dict[str, Any]]:
        with self._lock:
            rows = self._conn.execute(
                "SELECT seq, at, kind, body FROM events ORDER BY seq"
            ).fetchall()
        return [
            {
                "seq": row["seq"],
                "at": row["at"],
                "kind": row["kind"],
                "body": json.loads(row["body"]),
            }
            for row in rows
        ]

    def remember(self, key: str, result: dict[str, Any]) -> dict[str, Any] | None:
        with self.tx() as conn:
            row = conn.execute(
                "SELECT result FROM idempotency WHERE key = ?", (key,)
            ).fetchone()
            if row is not None:
                loaded = json.loads(row["result"])
                if not isinstance(loaded, dict):
                    raise TypeError("stored result is not an object")
                return loaded
            conn.execute(
                "INSERT INTO idempotency(key, result) VALUES (?, ?)",
                (key, canonical_json(result)),
            )
            return None

    def recall(self, key: str) -> dict[str, Any] | None:
        with self._lock:
            row = self._conn.execute(
                "SELECT result FROM idempotency WHERE key = ?", (key,)
            ).fetchone()
        if row is None:
            return None
        loaded = json.loads(row["result"])
        if not isinstance(loaded, dict):
            raise TypeError("stored result is not an object")
        return loaded
