"""Bluetooth LE: de telefoon als doorgeefluik naar de cloud (docs/protocol.md, paragraaf 8).

De Pi is een BLE-peripheral met één GATT-service. Dit bestand heeft drie lagen:

1. **Frames** (``encode_frames``, ``Reassembler``): elk bericht gaat in stukken met een kop van
   6 bytes (``msg_id``, ``index``, ``total``, big-endian). Volledig los te testen.
2. **GATT-logica** (``BleGatt``): wat er per karakteristiek gebeurt bij lezen en schrijven. Ook
   zonder BlueZ te testen; alles wat binnenkomt gaat door ``CloudSync``, met precies dezelfde
   controles als berichten die de Pi zelf via HTTPS ophaalt. De telefoon kan dus niets
   veranderen of verzinnen.
3. **BlueZ-adapter** (``BlessGattServer``): koppelt de logica aan het pakket ``bless`` (D-Bus).
   Optioneel en pas geïmporteerd bij het starten; zonder ``bless`` (of op de Mac) werkt de rest
   gewoon en meldt de app dat bluetooth-doorgeven niet beschikbaar is.

Lezen van ``info``, ``status`` en ``instellingenversie`` werkt net als het logboek: elke
leesactie geeft het volgende frame van het bericht; na het laatste frame begint een nieuwe
leesactie weer met een vers bericht. Meestal past zo'n bericht in één frame.

Wat de telefoon aan de cloud doorgeeft (pakketresultaat, opdrachtbevestiging en status) is door de
Pi ondertekend: ``{"device_id","kind","body","ts","signature"}`` met domein
``slingbag/device-report/v1`` (``CloudSync.report``). De telefoon stuurt het ongewijzigd door; zo kan
hij geen bevestiging of status verzinnen of aanpassen.
"""

from __future__ import annotations

import json
import logging
import queue
import struct
import sys
import threading
import time
from typing import Callable

from .. import __version__
from .canonical import CanonicalError, loads
from .protocol import PROTOCOL_VERSION, ProtocolError

log = logging.getLogger(__name__)

BASE = "a186{:04x}-36e7-4e53-939e-db90c121a38f"
SERVICE = BASE.format(1)
INFO = BASE.format(2)
STATUS = BASE.format(3)
COMMAND = BASE.format(4)
SETTINGS = BASE.format(5)
SETTINGS_VERSION = BASE.format(6)
LOG = BASE.format(7)
SETUP = BASE.format(8)
CHARACTERISTICS = (INFO, STATUS, COMMAND, SETTINGS, SETTINGS_VERSION, LOG, SETUP)

HEADER = struct.Struct(">HHH")
MAX_SETTINGS = 256 * 1024
MAX_OTHER = 16 * 1024
INCOMPLETE_S = 30
NOTIFY_GAP_S = 0.01
DEFAULT_CHUNK = 180
MAX_CHUNK = 500
MIN_CHUNK = 14


class FrameError(ValueError):
    def __init__(self, code: str, message: str, msg_id: int | None = None):
        super().__init__(message)
        self.code = code
        self.msg_id = msg_id


# --- frames ------------------------------------------------------------------------------------

def encode_frames(msg_id: int, data: bytes, chunk: int) -> list[bytes]:
    """Knipt ``data`` in frames van hooguit ``chunk`` bytes data; ook leeg of kort is één frame."""
    if not MIN_CHUNK <= chunk <= MAX_CHUNK:
        raise ValueError("ongeldige stukgrootte")
    msg_id &= 0xFFFF
    pieces = [data[i:i + chunk] for i in range(0, len(data), chunk)] or [b""]
    if len(pieces) > 0xFFFF:
        raise ValueError("bericht te groot")
    return [HEADER.pack(msg_id, index, len(pieces)) + piece for index, piece in enumerate(pieces)]


def end_frame(msg_id: int = 0) -> bytes:
    """Frame met ``total = 0``: er is geen (volgend) bericht."""
    return HEADER.pack(msg_id & 0xFFFF, 0, 0)


def decode_header(frame: bytes) -> tuple[int, int, int, bytes]:
    if len(frame) < HEADER.size:
        raise FrameError("ongeldig", "Frame korter dan de kop van 6 bytes.")
    msg_id, index, total = HEADER.unpack_from(frame)
    return msg_id, index, total, bytes(frame[HEADER.size:])


class Reassembler:
    """Plakt frames per bericht aan elkaar (8.3). Eén bericht tegelijk per karakteristiek."""

    def __init__(self, max_size: int, clock: Callable[[], float] = time.monotonic):
        self.max_size = max_size
        self.clock = clock
        self._reset()

    def _reset(self) -> None:
        self._msg_id: int | None = None
        self._total = 0
        self._parts: list[bytes] = []
        self._size = 0
        self._started = 0.0

    def feed(self, frame: bytes) -> tuple[int, bytes] | None:
        """Geeft ``(msg_id, data)`` zodra een bericht compleet is, anders ``None``. Gooit ``FrameError``."""
        msg_id, index, total, data = decode_header(frame)
        if self._msg_id is not None and self.clock() - self._started > INCOMPLETE_S:
            self._reset()  # onvolledig bericht vervalt na 30 seconden
        if total == 0:
            self._reset()
            return None
        if index >= total:
            self._reset()
            raise FrameError("ongeldig", "Index groter dan het aantal frames.", msg_id)
        if self._msg_id is not None and (msg_id != self._msg_id or index != len(self._parts)
                                         or total != self._total):
            self._reset()  # nieuw msg_id of onverwachte index: het oude bericht vervalt
        if self._msg_id is None:
            if index != 0:
                raise FrameError("ongeldig", "Bericht begint niet bij frame 0.", msg_id)
            self._msg_id, self._total, self._started = msg_id, total, self.clock()
        self._size += len(data)
        if self._size > self.max_size:
            self._reset()
            raise FrameError("te_groot", f"Bericht groter dan {self.max_size // 1024} KiB.", msg_id)
        self._parts.append(data)
        if len(self._parts) < self._total:
            return None
        message = b"".join(self._parts)
        self._reset()
        return msg_id, message


class _ReadCursor:
    """Geeft bij elke leesactie het volgende frame van een bericht."""

    def __init__(self, build: Callable[[], bytes] | None, repeat: bool):
        self.build = build      # maakt een vers bericht (info, status) of None (logboek)
        self.repeat = repeat
        self.frames: list[bytes] = []
        self.msg_id = 0

    def load(self, msg_id: int, frames: list[bytes]) -> None:
        self.msg_id, self.frames = msg_id, list(frames)

    def read(self, next_id: Callable[[], int], chunk: int) -> bytes:
        if not self.frames:
            if not self.repeat or self.build is None:
                return end_frame(self.msg_id)
            self.msg_id = next_id()
            self.frames = encode_frames(self.msg_id, self.build(), chunk)
        return self.frames.pop(0)


def _json(message: dict) -> bytes:
    return json.dumps(message, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


# --- GATT-logica ---------------------------------------------------------------------------

class BleGatt:
    """Wat er per karakteristiek gebeurt, los van BlueZ.

    ``notify`` krijgt elk frame voor een notify op ``status``. Verwerken gebeurt in een eigen
    werkthread, zodat de bluetoothstack nooit wacht op het toepassen van instellingen of het
    uitvoeren van een opdracht.
    """

    def __init__(self, sync, notify: Callable[[bytes], None] | None = None, max_chunk: int = DEFAULT_CHUNK,
                 clock: Callable[[], float] = time.monotonic, sleep: Callable[[float], None] = time.sleep,
                 threaded: bool = True):
        self.sync = sync
        self.notify = notify or (lambda frame: None)
        self.max_chunk = max(MIN_CHUNK, min(MAX_CHUNK, int(max_chunk)))
        self.clock = clock
        self.sleep = sleep
        self.threaded = threaded
        self._msg_id = 0
        self._id_lock = threading.Lock()
        self._notify_lock = threading.Lock()
        self._inbox = {uuid: Reassembler(MAX_SETTINGS if uuid == SETTINGS else MAX_OTHER, clock)
                       for uuid in (COMMAND, SETTINGS, LOG, SETUP)}
        self._reads = {
            INFO: _ReadCursor(lambda: _json(self.info()), True),
            STATUS: _ReadCursor(lambda: _json(self.sync.report("status", self.sync.status_message())), True),
            SETTINGS_VERSION: _ReadCursor(lambda: _json(self.settings_version()), True),
            LOG: _ReadCursor(None, False),
        }
        self._jobs: queue.Queue = queue.Queue()
        self._worker: threading.Thread | None = None
        self._last_signature = None
        self._last_status = 0.0
        self.server = None  # BlessGattServer, als die draait
        self.message = "Niet gestart."

    # --- algemeen --------------------------------------------------------------------------

    def next_id(self) -> int:
        with self._id_lock:
            self._msg_id = (self._msg_id + 1) & 0xFFFF
            return self._msg_id

    def describe(self) -> dict:
        active = bool(self.server and self.server.running)
        return {"beschikbaar": True, "actief": active, "naam": self.sync.identity.ble_name,
                "melding": self.message}

    def close(self) -> None:
        if self.server:
            self.server.stop()
        self._jobs.put(None)

    def info(self) -> dict:
        return {"protocol": PROTOCOL_VERSION, "device_id": self.sync.store.device_id(),
                "gekoppeld": self.sync.paired(), "koppelmodus": self.sync.pairing_mode(),
                "max_chunk": self.max_chunk, "software": __version__}

    def settings_version(self) -> dict:
        return {"device_id": self.sync.store.device_id(), "version": self.sync.applied_version()}

    def notify_json(self, message: dict) -> None:
        """Stuurt een bericht als notify op ``status``, in frames met minstens 10 ms ertussen."""
        frames = encode_frames(self.next_id(), _json(message), self.max_chunk)
        with self._notify_lock:
            for index, frame in enumerate(frames):
                if index:
                    self.sleep(NOTIFY_GAP_S)
                try:
                    self.notify(frame)
                except Exception:
                    log.exception("Bluetooth-notify mislukt")
                    return

    def _error(self, code: str, message: str, msg_id: int | None) -> None:
        self.notify_json({"t": "fout", "msg_id": msg_id, "code": code, "message": message[:300]})

    # --- lezen ------------------------------------------------------------------------------

    def read(self, uuid: str) -> bytes:
        cursor = self._reads.get(uuid.lower())
        if cursor is None:
            return end_frame()
        try:
            return cursor.read(self.next_id, self.max_chunk)
        except Exception:
            log.exception("Bluetooth: lezen van %s mislukt", uuid)
            return end_frame()

    # --- schrijven ----------------------------------------------------------------------------

    def write(self, uuid: str, frame: bytes) -> None:
        uuid = uuid.lower()
        assembler = self._inbox.get(uuid)
        if assembler is None:
            return
        try:
            complete = assembler.feed(bytes(frame))
        except FrameError as exc:
            self._error(exc.code, str(exc), exc.msg_id)
            return
        if complete is None:
            return
        msg_id, data = complete
        try:
            message = loads(data)
        except CanonicalError:
            self._error("ongeldig", "Het bericht is geen geldige JSON.", msg_id)
            return
        self._submit(uuid, msg_id, message)

    def _submit(self, uuid: str, msg_id: int, message) -> None:
        if not self.threaded:
            self._dispatch(uuid, msg_id, message)
            return
        if self._worker is None:
            self._worker = threading.Thread(target=self._work, name="bluetooth-verwerken", daemon=True)
            self._worker.start()
        self._jobs.put((uuid, msg_id, message))

    def _work(self) -> None:
        while True:
            job = self._jobs.get()
            if job is None:
                return
            self._dispatch(*job)

    def _dispatch(self, uuid: str, msg_id: int, message) -> None:
        try:
            if uuid == COMMAND:
                self.notify_json(self.sync.command_report(message, self.sync.handle_command(message, "bluetooth")))
            elif uuid == SETTINGS:
                result = self.sync.apply_package(message, "bluetooth")
                body = {k: v for k, v in result.items() if k != "ack"}
                # Alleen een pakket dat echt van de cloud kwam krijgt een ondertekende bevestiging.
                self.notify_json(self.sync.report("settings_result", body) if result.get("ack") else body)
            elif uuid == LOG:
                self._log_request(msg_id, message)
            elif uuid == SETUP:
                self._setup(message)
        except ProtocolError as exc:
            self._error(exc.code if exc.code in ("te_groot", "ongeldig", "niet_toegestaan", "verlopen")
                        else "ongeldig", str(exc), msg_id)
        except Exception as exc:
            log.exception("Bluetooth: verwerken mislukt")
            self._error("ongeldig", f"Verwerken mislukt ({type(exc).__name__}).", msg_id)

    def _log_request(self, msg_id: int, message) -> None:
        if not isinstance(message, dict):
            raise ProtocolError("Logboekverzoek is geen object.")
        batch = self.sync.relay_batch(message.get("after_seq"), message.get("max", 200), message.get("relay_token"),
                                      message.get("ack"))
        reply_id = self.next_id()
        self._reads[LOG].load(reply_id, encode_frames(reply_id, _json(batch), self.max_chunk))

    def _setup(self, message) -> None:
        if not isinstance(message, dict):
            raise ProtocolError("Setupbericht is geen object.")
        if message.get("t") == "claim_result":
            self.sync.handle_claim_result(message, notify=self.notify_json)
        else:
            self.sync.handle_setup(message, notify=self.notify_json, relay=True)

    # --- status bij verandering -------------------------------------------------------------

    def tick(self) -> bool:
        """Roep regelmatig aan: notify ``status`` bij een toestandswijziging, anders elke 60 s."""
        signature = self.sync.quick_signature()
        now = self.clock()
        if signature == self._last_signature and now - self._last_status < 60:
            return False
        self._last_signature, self._last_status = signature, now
        self.notify_json(self.sync.report("status", self.sync.status_message()))
        return True


# --- BlueZ via bless --------------------------------------------------------------------------

def bless_available() -> tuple[bool, str]:
    if not sys.platform.startswith("linux"):
        return False, "Bluetooth-doorgeven werkt alleen op de Raspberry Pi (Linux met BlueZ)."
    try:
        import bless  # noqa: F401
    except ImportError:
        return False, "Het pakket bless ontbreekt; doorgeven via de telefoon (bluetooth) staat uit."
    return True, ""


class BlessGattServer:
    """Draait de GATT-server met ``bless`` in een eigen asyncio-lus. Alleen op de Pi getest."""

    def __init__(self, gatt: BleGatt, name: str):
        self.gatt = gatt
        self.name = name
        self.running = False
        self._stop = threading.Event()
        self._outbox: queue.Queue = queue.Queue()
        self._ticking = threading.Lock()
        self._thread = threading.Thread(target=self._run, name="bluetooth-gatt", daemon=True)

    def start(self) -> None:
        self.gatt.server = self
        self.gatt.notify = self._outbox.put
        self._thread.start()

    def stop(self) -> None:
        self._stop.set()

    def _run(self) -> None:
        import asyncio
        try:
            asyncio.run(self._main())
        except Exception as exc:
            self.gatt.message = f"Bluetooth-server gestopt ({type(exc).__name__}: {exc})."[:200]
            log.warning("Bluetooth-GATT-server gestopt: %s", exc)
        finally:
            self.running = False

    async def _main(self) -> None:
        import asyncio
        from bless import BlessServer, GATTAttributePermissions, GATTCharacteristicProperties

        props, perms = GATTCharacteristicProperties, GATTAttributePermissions
        encrypted_read = getattr(perms, "read_encryption_required", perms.readable)
        encrypted_write = getattr(perms, "write_encryption_required", perms.writeable)
        layout = {
            INFO: (props.read, perms.readable),
            STATUS: (props.read | props.notify, perms.readable),
            COMMAND: (props.write, encrypted_write),
            SETTINGS: (props.write, encrypted_write),
            SETTINGS_VERSION: (props.read, perms.readable),
            LOG: (props.read | props.write, encrypted_read | encrypted_write),
            SETUP: (props.write, encrypted_write),
        }
        server = BlessServer(name=self.name, loop=asyncio.get_running_loop())
        server.read_request_func = lambda characteristic, **_: bytearray(self.gatt.read(str(characteristic.uuid)))
        server.write_request_func = lambda characteristic, value, **_: self.gatt.write(str(characteristic.uuid),
                                                                                         bytes(value))
        await server.add_new_service(SERVICE)
        for uuid, (prop, perm) in layout.items():
            await server.add_new_characteristic(SERVICE, uuid, prop, None, perm)
        await server.start()
        self.running = True
        self.gatt.message = f"Actief als {self.name}."
        log.info("Bluetooth-GATT-server actief als %s", self.name)
        last_tick = 0.0
        try:
            while not self._stop.is_set():
                try:
                    frame = self._outbox.get_nowait()
                except queue.Empty:
                    await asyncio.sleep(0.05)
                else:
                    server.get_characteristic(STATUS).value = bytearray(frame)
                    server.update_value(SERVICE, STATUS)
                    await asyncio.sleep(NOTIFY_GAP_S)
                if time.monotonic() - last_tick >= 1:
                    last_tick = time.monotonic()
                    # Status opbouwen kan even duren; niet in de lus van bluetooth zelf.
                    threading.Thread(target=self._safe_tick, daemon=True).start()
        finally:
            await server.stop()

    def _safe_tick(self) -> None:
        if not self._ticking.acquire(blocking=False):
            return  # de vorige status is nog bezig
        try:
            self.gatt.tick()
        except Exception:
            log.exception("Bluetooth-status mislukt")
        finally:
            self._ticking.release()
