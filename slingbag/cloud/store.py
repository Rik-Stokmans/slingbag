"""Lokale opslag van de cloudkoppeling.

* ``<data>/cloud.json``: de koppeling zelf (``device_id``, ``org_id``, ``client_id``, ``api_base``,
  vertrouwde cloudsleutels uit het koppelantwoord). Geen geheimen; de privésleutel staat apart.
* ``<data>/cloud/sync.sqlite3``: de outbox met gebeurtenissen (elk met een eigen ``seq``), de
  syncstatus (toegepaste instellingenversie, cursor, laatste fout), de opdrachten die al zijn
  uitgevoerd, gebeurtenissen die de cloud blijvend weigert (quarantaine) en, alleen als de
  organisatie dat voor de cliënt heeft aangezet, gesprekstranscripties die nog naar de cloud moeten.
  SQLite overleeft stroomuitval zonder half geschreven bestanden.

De outbox vult zich alleen terwijl de Pi gekoppeld is: gebeurtenissen van vóór het koppelen gaan
niet mee, en elk nieuw ``device_id`` begint weer bij ``seq`` 1 (docs/protocol.md, paragraaf 6).
"""

from __future__ import annotations

import json
import os
import secrets
import sqlite3
import threading
import time
from pathlib import Path

from .canonical import canonical

COMMAND_MEMORY_S = 30 * 60   # zo lang onthoudt de Pi een uitgevoerde opdracht minstens (herhaling)
COMMAND_MARGIN_S = 10 * 60   # en daarnaast tot de looptijd van het token plus deze marge
TRANSCRIPT_MAX_AGE_S = 7 * 24 * 3600  # transcripties die zo lang niet weg konden, vervallen
TRANSCRIPT_MAX = 50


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
            -- Uitgevoerde opdrachten. keep_until is een tijdstip op de monotone klok van deze run
            -- (run); na een herstart kan die niet worden vergeleken en begint de bewaartijd opnieuw.
            DROP TABLE IF EXISTS seen_commands;
            CREATE TABLE IF NOT EXISTS opdrachten (
                cmd_id TEXT PRIMARY KEY, ack TEXT NOT NULL, issued_at REAL NOT NULL, expires_at REAL NOT NULL,
                keep_until REAL NOT NULL, run TEXT NOT NULL);
            CREATE TABLE IF NOT EXISTS quarantaine (
                seq INTEGER PRIMARY KEY, event TEXT NOT NULL, reden TEXT NOT NULL, tijd REAL NOT NULL);
            CREATE TABLE IF NOT EXISTS transcripten (
                conversation_id TEXT PRIMARY KEY, body TEXT NOT NULL, aangemaakt REAL NOT NULL);
            -- Hoogste seq per device_id, ook na ontkoppelen: een seq wordt nooit hergebruikt.
            CREATE TABLE IF NOT EXISTS seq_marks (device_id TEXT PRIMARY KEY, next_seq INTEGER NOT NULL);
        """)
        self._pairing = self._read_pairing()
        self.run_id = secrets.token_hex(8)
        self._closed = False

    def close(self) -> None:
        with self._lock:
            self._closed = True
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
            # De sync begint opnieuw, maar wat over de levensloop van de slingbag gaat blijft staan:
            # wanneer hij voor het eerst startte en of hij ooit gekoppeld was (eerste venster koppelmodus).
            self._db.execute("DELETE FROM kv WHERE key NOT IN ('eerste_start', 'ooit_gekoppeld')")
            self._db.execute("DELETE FROM opdrachten")
            self._db.execute("DELETE FROM quarantaine")
            self._db.execute("DELETE FROM transcripten")
            self._db.execute("COMMIT")
        except Exception:
            self._db.execute("ROLLBACK")
            raise

    # --- sleutel-waarde (syncstatus) ------------------------------------------------------

    def get(self, key: str, default=None):
        with self._lock:
            if self._closed:  # bij het afsluiten kan een achtergrondthread nog iets vragen
                return default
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

    def quarantine(self, seq: int, reason: str, placeholder: dict, now: float | None = None) -> bool:
        """Zet een gebeurtenis die de cloud blijvend weigert apart en vult haar plek in de outbox.

        De cloud bevestigt alleen een reeks zonder gaten (``ack_seq``); daarom komt op dezelfde ``seq``
        een korte vervangende gebeurtenis zonder inhoud. Het origineel blijft lokaal in de quarantaine.
        """
        now = time.time() if now is None else now
        with self._lock:
            row = self._db.execute("SELECT event FROM outbox WHERE seq = ?", (int(seq),)).fetchone()
            if row is None:
                return False
            self._db.execute("BEGIN IMMEDIATE")
            try:
                self._db.execute("INSERT OR REPLACE INTO quarantaine(seq, event, reden, tijd) VALUES(?, ?, ?, ?)",
                                 (int(seq), row[0], reason[:300], now))
                self._db.execute("UPDATE outbox SET event = ?, meta = NULL WHERE seq = ?",
                                 (json.dumps({**placeholder, "seq": int(seq)}, ensure_ascii=False), int(seq)))
                self._db.execute("COMMIT")
            except Exception:
                self._db.execute("ROLLBACK")
                raise
            return True

    def quarantined(self) -> list[dict]:
        with self._lock:
            rows = self._db.execute("SELECT seq, event, reden, tijd FROM quarantaine ORDER BY seq").fetchall()
        return [{"seq": seq, "event": json.loads(event), "reden": reason, "tijd": at} for seq, event, reason, at in rows]

    # --- uitgevoerde opdrachten (herhaling) ----------------------------------------------------
    #
    # Zonder gesynchroniseerde klok (de Pi 3B heeft geen klokbatterij) is de wandklok onbetrouwbaar.
    # Daarom telt de bewaartijd op de monotone klok: een cmd_id blijft bewaard tot de looptijd van het
    # token plus een marge voorbij is, en minstens 30 minuten. Wat vervalt, schuift de grens
    # ``opdrachten_vergeten_tot`` op (hoogste issued_at van vergeten opdrachten).

    def _purge_commands(self, mono: float) -> None:
        stale = self._db.execute("SELECT cmd_id, issued_at, expires_at FROM opdrachten WHERE run != ?",
                                 (self.run_id,)).fetchall()
        for cmd_id, issued, expires in stale:
            # Uit een vorige run: de verstreken tijd is onbekend, dus opnieuw de volledige bewaartijd.
            self._db.execute("UPDATE opdrachten SET keep_until = ?, run = ? WHERE cmd_id = ?",
                             (mono + command_keep_s(issued, expires, None), self.run_id, cmd_id))
        gone = self._db.execute("SELECT MAX(issued_at) FROM opdrachten WHERE keep_until < ?", (mono,)).fetchone()[0]
        if gone is not None:
            self._db.execute("DELETE FROM opdrachten WHERE keep_until < ?", (mono,))
            if gone > float(self.get("opdrachten_vergeten_tot", 0)):
                self.set("opdrachten_vergeten_tot", gone)

    def seen_command(self, cmd_id: str, mono: float | None = None) -> dict | None:
        mono = time.monotonic() if mono is None else mono
        with self._lock:
            self._purge_commands(mono)
            row = self._db.execute("SELECT ack FROM opdrachten WHERE cmd_id = ?", (cmd_id,)).fetchone()
        return json.loads(row[0]) if row else None

    def remember_command(self, cmd_id: str, ack: dict, issued: float, expires: float, keep_s: float,
                         mono: float | None = None) -> None:
        mono = time.monotonic() if mono is None else mono
        with self._lock:
            self._db.execute("INSERT OR REPLACE INTO opdrachten(cmd_id, ack, issued_at, expires_at, keep_until, run) "
                             "VALUES(?, ?, ?, ?, ?, ?)",
                             (cmd_id, json.dumps(ack, ensure_ascii=False), float(issued), float(expires),
                              mono + keep_s, self.run_id))

    def command_floor(self, mono: float | None = None) -> tuple[float | None, float]:
        """(oudste issued_at die nog bewaard wordt, hoogste issued_at die al vergeten is)."""
        mono = time.monotonic() if mono is None else mono
        with self._lock:
            self._purge_commands(mono)
            oldest = self._db.execute("SELECT MIN(issued_at) FROM opdrachten").fetchone()[0]
        return oldest, float(self.get("opdrachten_vergeten_tot", 0))

    # --- transcripties (alleen met toestemming per cliënt) -------------------------------------

    def add_transcript(self, conversation_id: str, body: dict, now: float | None = None) -> bool:
        now = time.time() if now is None else now
        with self._lock:
            if not self.device_id():
                return False
            self._db.execute("INSERT OR REPLACE INTO transcripten(conversation_id, body, aangemaakt) VALUES(?, ?, ?)",
                             (conversation_id, json.dumps(body, ensure_ascii=False), now))
            # Nooit meer dan een handvol bewaren: de oudste vervallen.
            self._db.execute("DELETE FROM transcripten WHERE conversation_id NOT IN (SELECT conversation_id FROM "
                             "transcripten ORDER BY aangemaakt DESC LIMIT ?)", (TRANSCRIPT_MAX,))
            return True

    def transcripts(self, now: float | None = None) -> list[dict]:
        """Wachtende transcripties (oudste eerst); te oude vervallen eerst."""
        now = time.time() if now is None else now
        with self._lock:
            self._db.execute("DELETE FROM transcripten WHERE aangemaakt < ?", (now - TRANSCRIPT_MAX_AGE_S,))
            rows = self._db.execute("SELECT body FROM transcripten ORDER BY aangemaakt").fetchall()
        return [json.loads(body) for (body,) in rows]

    def drop_transcript(self, conversation_id: str) -> None:
        with self._lock:
            self._db.execute("DELETE FROM transcripten WHERE conversation_id = ?", (conversation_id,))

    def clear_transcripts(self) -> None:
        with self._lock:
            self._db.execute("DELETE FROM transcripten")

    def transcript_count(self) -> int:
        with self._lock:
            return self._db.execute("SELECT COUNT(*) FROM transcripten").fetchone()[0]


def command_keep_s(issued: float, expires: float, now: float | None) -> float:
    """Hoe lang (op de monotone klok) een uitgevoerde opdracht bewaard blijft.

    Met een betrouwbare klok (``now``) tot ``expires_at`` plus de marge; zonder (``None``) de hele
    looptijd van het token plus de marge. Altijd minstens ``COMMAND_MEMORY_S``.
    """
    remaining = (expires - now) if now is not None else (expires - issued)
    return max(float(COMMAND_MEMORY_S), max(0.0, remaining) + COMMAND_MARGIN_S)
