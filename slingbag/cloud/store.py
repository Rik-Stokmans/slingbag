"""Lokale opslag van de cloudkoppeling.

* ``<data>/cloud.json``: de koppeling zelf (``device_id``, ``org_id``, ``client_id``, ``api_base``,
  vertrouwde cloudsleutels uit het koppelantwoord). Geen geheimen; de privésleutel staat apart.
* ``<data>/cloud/sync.sqlite3``: de outbox met gebeurtenissen (elk met een eigen ``seq``), de
  syncstatus (toegepaste instellingenversie, cursor, laatste fout) en de opdrachten die al zijn
  uitgevoerd. SQLite overleeft stroomuitval zonder half geschreven bestanden.

De outbox vult zich alleen terwijl de Pi gekoppeld is: gebeurtenissen van vóór het koppelen gaan
niet mee, en elk nieuw ``device_id`` begint weer bij ``seq`` 1 (docs/protocol.md, paragraaf 6).
"""

from __future__ import annotations

import json
import os
import sqlite3
import threading
import time
from pathlib import Path

from .canonical import canonical

COMMAND_MEMORY_S = 30 * 60  # zo lang onthoudt de Pi een uitgevoerde opdracht (herhaling)


def _atomic_json(path: Path, data) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(".tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as handle:
        json.dump(data, handle, ensure_ascii=False, indent=2)
        handle.flush()
        os.fsync(handle.fileno())
    os.replace(tmp, path)


class CloudStore:
    def __init__(self, data_dir: Path):
        self.data_dir = Path(data_dir)
        self.pairing_path = self.data_dir / "cloud.json"
        self.db_path = self.data_dir / "cloud" / "sync.sqlite3"
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self._lock = threading.RLock()
        self._db = sqlite3.connect(self.db_path, check_same_thread=False, isolation_level=None)
        self._db.execute("PRAGMA journal_mode=WAL")
        self._db.execute("PRAGMA synchronous=NORMAL")
        self._db.executescript("""
            CREATE TABLE IF NOT EXISTS outbox (
                seq INTEGER PRIMARY KEY, device_id TEXT NOT NULL, event TEXT NOT NULL, meta TEXT);
            CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value TEXT NOT NULL);
            CREATE TABLE IF NOT EXISTS seen_commands (
                cmd_id TEXT PRIMARY KEY, seen_at REAL NOT NULL, ack TEXT NOT NULL);
            -- Hoogste seq per device_id, ook na ontkoppelen: een seq wordt nooit hergebruikt.
            CREATE TABLE IF NOT EXISTS seq_marks (device_id TEXT PRIMARY KEY, next_seq INTEGER NOT NULL);
        """)
        self._pairing = self._read_pairing()

    def close(self) -> None:
        with self._lock:
            self._db.close()

    # --- koppeling -----------------------------------------------------------------------

    def _read_pairing(self) -> dict | None:
        try:
            data = json.loads(self.pairing_path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return None
        return data if isinstance(data, dict) and data.get("device_id") else None

    def pairing(self) -> dict | None:
        with self._lock:
            return dict(self._pairing) if self._pairing else None

    def device_id(self) -> str | None:
        with self._lock:
            return self._pairing.get("device_id") if self._pairing else None

    def set_pairing(self, pairing: dict) -> None:
        """Nieuwe koppeling: outbox en syncstatus beginnen opnieuw (eigen reeks per apparaat)."""
        with self._lock:
            self._reset_sync()
            _atomic_json(self.pairing_path, pairing)
            self._pairing = dict(pairing)
            row = self._db.execute("SELECT next_seq FROM seq_marks WHERE device_id = ?",
                                   (pairing["device_id"],)).fetchone()
            if row:
                self.set("next_seq", row[0])

    def update_pairing(self, **changes) -> None:
        with self._lock:
            if not self._pairing:
                return
            self._pairing.update(changes)
            _atomic_json(self.pairing_path, self._pairing)

    def clear_pairing(self) -> None:
        with self._lock:
            self._reset_sync()
            self.pairing_path.unlink(missing_ok=True)
            self._pairing = None

    def _reset_sync(self) -> None:
        device_id = self.device_id()
        self._db.execute("BEGIN IMMEDIATE")
        try:
            if device_id:
                row = self._db.execute("SELECT value FROM kv WHERE key = 'next_seq'").fetchone()
                self._db.execute("INSERT OR REPLACE INTO seq_marks(device_id, next_seq) VALUES(?, ?)",
                                 (device_id, json.loads(row[0]) if row else 1))
            self._db.execute("DELETE FROM outbox")
            self._db.execute("DELETE FROM kv")
            self._db.execute("DELETE FROM seen_commands")
            self._db.execute("COMMIT")
        except Exception:
            self._db.execute("ROLLBACK")
            raise

    # --- sleutel-waarde (syncstatus) ------------------------------------------------------

    def get(self, key: str, default=None):
        with self._lock:
            row = self._db.execute("SELECT value FROM kv WHERE key = ?", (key,)).fetchone()
        return json.loads(row[0]) if row else default

    def set(self, key: str, value) -> None:
        with self._lock:
            self._db.execute("INSERT INTO kv(key, value) VALUES(?, ?) "
                             "ON CONFLICT(key) DO UPDATE SET value = excluded.value",
                             (key, json.dumps(value, ensure_ascii=False)))

    # --- outbox ------------------------------------------------------------------------

    def add_event(self, event: dict, meta: dict | None = None) -> int | None:
        """Zet een gebeurtenis (zonder ``seq``) in de outbox en geeft het nieuwe ``seq``.

        Niet gekoppeld: niets bewaren (``None``).
        """
        with self._lock:
            device_id = self.device_id()
            if not device_id:
                return None
            self._db.execute("BEGIN IMMEDIATE")
            try:
                row = self._db.execute("SELECT value FROM kv WHERE key = 'next_seq'").fetchone()
                seq = json.loads(row[0]) if row else 1
                stored = {**event, "seq": seq}
                self._db.execute("INSERT INTO outbox(seq, device_id, event, meta) VALUES(?, ?, ?, ?)",
                                 (seq, device_id, json.dumps(stored, ensure_ascii=False),
                                  json.dumps(meta) if meta else None))
                self._db.execute("INSERT INTO kv(key, value) VALUES('next_seq', ?) "
                                 "ON CONFLICT(key) DO UPDATE SET value = excluded.value", (json.dumps(seq + 1),))
                self._db.execute("COMMIT")
            except Exception:
                self._db.execute("ROLLBACK")
                raise
            return seq

    def last_seq(self) -> int:
        return int(self.get("next_seq", 1)) - 1

    def pending_count(self) -> int:
        with self._lock:
            return self._db.execute("SELECT COUNT(*) FROM outbox").fetchone()[0]

    def pending(self, after_seq: int = 0, limit: int = 500, max_bytes: int | None = None) -> list[dict]:
        """Gebeurtenissen met ``seq > after_seq`` in volgorde, hooguit ``limit`` en ``max_bytes``."""
        with self._lock:
            rows = self._db.execute("SELECT event FROM outbox WHERE seq > ? ORDER BY seq LIMIT ?",
                                    (int(after_seq), int(limit))).fetchall()
        events, size = [], 0
        for (raw,) in rows:
            event = json.loads(raw)
            if max_bytes is not None:
                size += len(canonical(event)) + 1
                if size > max_bytes and events:
                    break
            events.append(event)
        return events

    def ack(self, ack_seq: int) -> list[dict]:
        """Haalt alles t/m ``ack_seq`` uit de outbox en geeft de bijbehorende meta-gegevens terug."""
        ack_seq = min(int(ack_seq), self.last_seq())
        with self._lock:
            if ack_seq <= int(self.get("ack_seq", 0)):
                return []
            self._db.execute("BEGIN IMMEDIATE")
            try:
                metas = [json.loads(m) for (m,) in self._db.execute(
                    "SELECT meta FROM outbox WHERE seq <= ? AND meta IS NOT NULL ORDER BY seq", (ack_seq,))]
                self._db.execute("DELETE FROM outbox WHERE seq <= ?", (ack_seq,))
                self._db.execute("INSERT INTO kv(key, value) VALUES('ack_seq', ?) "
                                 "ON CONFLICT(key) DO UPDATE SET value = excluded.value", (json.dumps(ack_seq),))
                self._db.execute("COMMIT")
            except Exception:
                self._db.execute("ROLLBACK")
                raise
            return metas

    # --- uitgevoerde opdrachten (herhaling) ----------------------------------------------------

    def seen_command(self, cmd_id: str, now: float | None = None) -> dict | None:
        now = time.time() if now is None else now
        with self._lock:
            self._db.execute("DELETE FROM seen_commands WHERE seen_at < ?", (now - COMMAND_MEMORY_S,))
            row = self._db.execute("SELECT ack FROM seen_commands WHERE cmd_id = ?", (cmd_id,)).fetchone()
        return json.loads(row[0]) if row else None

    def remember_command(self, cmd_id: str, ack: dict, now: float | None = None) -> None:
        now = time.time() if now is None else now
        with self._lock:
            self._db.execute("INSERT OR REPLACE INTO seen_commands(cmd_id, seen_at, ack) VALUES(?, ?, ?)",
                             (cmd_id, now, json.dumps(ack, ensure_ascii=False)))
