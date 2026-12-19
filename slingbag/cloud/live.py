"""WebSocket naar de cloud voor live-opdrachten en status (docs/protocol.md, paragraaf 7.3).

Optioneel: werkt alleen als het pakket ``websockets`` (versie 11 of nieuwer, met de synchrone
client) geïnstalleerd is. Zonder dat pakket blijft alles werken: de Pi vraagt dan elke
15 minuten naar nieuwe instellingen, en opdrachten kunnen via de telefoon (bluetooth) komen.

Eén eigen thread houdt de verbinding open: opnieuw verbinden na 1 s, 2 s, 4 s … hooguit 60 s
met willekeur; elke 25 s een ``ping``; een status bij elke toestandswijziging en anders elke
60 seconden. Opdrachten gaan door ``CloudSync.handle_command`` (zelfde controle als via
bluetooth) en worden in de gebeurtenislus van de service uitgevoerd. Status en bevestigingen gaan
als door de Pi ondertekend rapport: ``{"t":"report","report":{…}}`` (domein ``slingbag/device-report/v1``).
"""

from __future__ import annotations

import json
import logging
import random
import threading
import time
from datetime import datetime
from typing import Callable

from .client import CloudError, DeviceRevoked, NotPaired
from .protocol import local_iso

log = logging.getLogger(__name__)

SUBPROTOCOL = "slingbag.v1"
PING_S = 25
SILENCE_S = 75
STATUS_EVERY_S = 60
RECONNECT_MAX_S = 60


def _websockets_connect():
    """Geeft een verbindfunctie op basis van ``websockets.sync``, of ``None`` als die ontbreekt."""
    try:
        from websockets.exceptions import ConnectionClosed
        from websockets.sync.client import connect
    except ImportError:
        return None

    class _Conn:
        def __init__(self, ws):
            self.ws = ws

        def send(self, text: str) -> None:
            try:
                self.ws.send(text)
            except ConnectionClosed as exc:
                raise ConnectionError("WebSocket gesloten") from exc

        def recv(self, timeout: float):
            try:
                return self.ws.recv(timeout=timeout)
            except TimeoutError:
                return None
            except ConnectionClosed as exc:
                raise ConnectionError("WebSocket gesloten") from exc

        def close(self) -> None:
            try:
                self.ws.close()
            except Exception:
                pass

    def open_connection(url: str, token: str, extra_headers: dict | None = None):
        ws = connect(url, subprotocols=[SUBPROTOCOL],
                     additional_headers={**(extra_headers or {}), "Authorization": f"Bearer {token}"},
                     open_timeout=15, ping_interval=None, max_size=1024 * 1024)
        # Vanaf websockets 17.1 hoort connect() als contextmanager; __enter__ geeft in alle versies de verbinding.
        return _Conn(ws.__enter__())

    return open_connection


def reconnect_delay(attempt: int, rand: Callable[[], float] = random.random) -> float:
    return min(RECONNECT_MAX_S, 2 ** max(0, attempt - 1)) * (0.8 + 0.4 * rand())


class LiveChannel:
    def __init__(self, sync, connect: Callable | None = None, monotonic: Callable[[], float] = time.monotonic):
        self.sync = sync
        self.connect = connect if connect is not None else _websockets_connect()
        self.monotonic = monotonic
        self._conn = None
        self._conn_lock = threading.Lock()
        self._send_lock = threading.Lock()
        self._stopping = threading.Event()
        self._wake = threading.Event()
        self._connected = False
        self._message = "Nog niet verbonden."
        self._thread: threading.Thread | None = None
        self._last_signature = None
        self._last_status = 0.0

    def available(self) -> bool:
        return self.connect is not None

    def connected(self) -> bool:
        return self._connected

    def describe(self) -> dict:
        if not self.available():
            return {"beschikbaar": False, "verbonden": False,
                    "melding": "Het pakket websockets ontbreekt; instellingen komen elke 15 minuten binnen."}
        return {"beschikbaar": True, "verbonden": self._connected, "melding": self._message}

    def start(self) -> None:
        if self.available() and self._thread is None:
            self._thread = threading.Thread(target=self._run, name="cloud-websocket", daemon=True)
            self._thread.start()

    def close(self) -> None:
        self._stopping.set()
        self._wake.set()
        self._drop()

    def reconnect(self) -> None:
        """Na koppelen of ontkoppelen: huidige verbinding sluiten en (eventueel) opnieuw beginnen."""
        self._drop()
        self._wake.set()

    def _drop(self) -> None:
        with self._conn_lock:
            conn, self._conn = self._conn, None
        self._connected = False
        if conn:
            conn.close()

    # --- verbinding ------------------------------------------------------------------------

    def _run(self) -> None:
        attempt = 0
        while not self._stopping.is_set():
            if not (self.sync.enabled() and self.sync.paired() and not self.sync.revoked()):
                self._message = "Niet gekoppeld."
                self._wake.wait(30)
                self._wake.clear()
                continue
            try:
                self.session()
                attempt = 0
            except DeviceRevoked as exc:
                self.sync.store.set("ingetrokken", True)
                self._message = str(exc)
            except NotPaired as exc:
                self._message = str(exc)
            except (CloudError, ConnectionError, OSError, ValueError) as exc:
                self._message = f"Verbinding verbroken ({exc})."
                log.info("WebSocket: %s", exc)
            except Exception as exc:  # bijvoorbeeld een handshakefout van websockets
                self._message = f"Verbinding mislukt ({type(exc).__name__})."
                log.info("WebSocket mislukt: %s", exc)
            self._drop()
            if self._stopping.is_set():
                break
            attempt += 1
            self._wake.wait(reconnect_delay(attempt))
            self._wake.clear()

    def session(self) -> None:
        """Eén verbinding, tot die wegvalt. Gooit een uitzondering als de verbinding stopt."""
        token = self.sync.client.token()
        url = self.sync.client.websocket_url()
        extra = self.sync.client.access_headers("https://" + url[len("wss://"):]) if url.startswith("wss://") else {}
        conn = self.connect(url, token, extra_headers=extra) if extra else self.connect(url, token)
        with self._conn_lock:
            self._conn = conn
        self._connected = True
        self._message = "Verbonden."
        self.send_status(force=True)
        last_heard = last_ping = self.monotonic()
        while not self._stopping.is_set():
            with self._conn_lock:
                if self._conn is not conn:
                    return  # reconnect() is aangeroepen
            raw = conn.recv(1.0)
            now = self.monotonic()
            if raw is not None:
                last_heard = now
                self.handle(raw)
            if now - last_heard > SILENCE_S:
                raise ConnectionError("Geen bericht van de cloud in 75 seconden")
            if now - last_ping >= PING_S:
                self._send({"t": "ping", "ts": local_iso(datetime.now())})
                last_ping = now
            self.send_status()

    def _send(self, message: dict) -> None:
        with self._conn_lock:
            conn = self._conn
        if conn is None:
            raise ConnectionError("Geen verbinding")
        with self._send_lock:
            conn.send(json.dumps(message, ensure_ascii=False, separators=(",", ":")))

    # --- berichten ---------------------------------------------------------------------------

    def handle(self, raw) -> None:
        try:
            message = json.loads(raw)
        except (TypeError, ValueError):
            log.info("WebSocket: onleesbaar bericht genegeerd")
            return
        if not isinstance(message, dict):
            return
        kind = message.get("t")
        if kind == "command":
            ack = self.sync.handle_command(message.get("command"), "websocket")
            self._send({"t": "report", "report": self.sync.report("command_ack", ack)})
            self.send_status()
        elif kind == "settings_available":
            version = message.get("version")
            if not isinstance(version, int) or version > self.sync.applied_version():
                self.sync.sync_now()
        elif kind == "ping":
            self._send({"t": "pong", "ts": local_iso(datetime.now())})
        # pong en onbekende typen: niets te doen (ontvangers negeren onbekende velden en typen)

    def send_status(self, force: bool = False) -> bool:
        """Status bij een toestandswijziging, en anders elke 60 seconden."""
        signature = self.sync.quick_signature()
        now = self.monotonic()
        if not force and signature == self._last_signature and now - self._last_status < STATUS_EVERY_S:
            return False
        self._send({"t": "report", "report": self.sync.report("status", self.sync.status_message())})
        self._last_signature, self._last_status = signature, now
        return True
