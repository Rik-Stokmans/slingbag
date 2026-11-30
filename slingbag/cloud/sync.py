"""Cloudkoppeling van de slingbag: koppelen, instellingen, gebeurtenissen en opdrachten.

``CloudSync`` is het ene punt waar alle routes samenkomen. Rechtstreeks over HTTPS (de eigen
syncthread en de WebSocket) en via de telefoon over Bluetooth gebruiken dezelfde functies:

* ``apply_package``: een instellingenpakket controleren en toepassen (paragraaf 5.2);
* ``handle_command``: een opdrachttoken controleren en uitvoeren (paragraaf 7.1);
* ``relay_batch``: een ondertekende gebeurtenissenbatch voor de telefoon (paragraaf 8.5);
* ``handle_setup``: wifi en koppelcode bij de eerste installatie (paragraaf 8.5 en 8.7).

De telefoon is daarbij alleen een doorgeefluik: wat hij aanlevert gaat door precies dezelfde
controles als wat de Pi zelf van de cloud haalt.

De syncthread werkt offline-first: alles wat moet worden verstuurd staat eerst in de outbox
(SQLite) en gaat mee zodra er verbinding is, met oplopende wachttijd na een fout. De
gebeurtenislus van de service wacht nooit op het netwerk: opdrachten worden met
``service.call`` in die lus uitgevoerd, vanuit de thread van de WebSocket of Bluetooth.
"""

from __future__ import annotations

import logging
import random
import shutil
import subprocess
import threading
import time
from datetime import datetime
from pathlib import Path
from typing import Callable

from .. import __version__
from ..config import ConfigError, validate
from . import ed25519
from .client import CloudClient, CloudError, CloudHTTPError, CloudOffline, DeviceRevoked, NotPaired
from .identity import DeviceIdentity, TrustStore
from .protocol import (MAX_BATCH_BYTES, MAX_BATCH_EVENTS, ProtocolError, check_claim_result, event_batch,
                       local_iso, local_iso_from_text, logbook_event, merge_payload, pairing_claim, parse_utc,
                       status_message, summary_event, verify_command, verify_package, verify_relay_token)
from .store import CloudStore

log = logging.getLogger(__name__)

SETTINGS_POLL_S = 15 * 60       # zonder WebSocket: elke 15 minuten naar nieuwe instellingen vragen
EVENT_DEBOUNCE_S = 3            # gebeurtenissen kort verzamelen, zodat niet elke knopdruk een verzoek is
BACKOFF_MAX_S = 5 * 60
PAIRING_MODE_S = 10 * 60
RELAY_MAX_BYTES = 16 * 1024     # logboek via bluetooth: hooguit 16 KiB per batch
IDLE_WAIT_S = 30


def backoff_delay(failures: int, rand: Callable[[], float] = random.random) -> float:
    """2 s, 4 s, 8 s ... hooguit 5 minuten, met 20 % willekeur (paragraaf 6.2)."""
    base = min(BACKOFF_MAX_S, 2 ** max(1, failures))
    return base * (0.8 + 0.4 * rand())


def ntp_synchronised() -> bool:
    """Is de systeemklok via NTP gelijkgezet? Zonder ``timedatectl`` (bijvoorbeeld de Mac): ja."""
    if not shutil.which("timedatectl"):
        return True
    try:
        out = subprocess.run(["timedatectl", "show", "-p", "NTPSynchronized", "--value"],
                             capture_output=True, text=True, timeout=3).stdout
    except (OSError, subprocess.TimeoutExpired):
        return False
    return out.strip() == "yes"


class WifiManager:
    """Verbindt met een wifinetwerk via NetworkManager (``nmcli``). Het wachtwoord komt nooit in een log."""

    def __init__(self, runner: Callable | None = None):
        self.runner = runner or subprocess.run

    def available(self) -> bool:
        return shutil.which("nmcli") is not None

    def connect(self, ssid: str, password: str | None) -> tuple[bool, str]:
        if not isinstance(ssid, str) or not 1 <= len(ssid.encode("utf-8")) <= 32:
            return False, "Ongeldige netwerknaam."
        if password is not None and (not isinstance(password, str) or not 8 <= len(password) <= 63):
            return False, "Een wifiwachtwoord heeft 8 tot 63 tekens."
        if self.runner is subprocess.run and not self.available():
            return False, "NetworkManager (nmcli) ontbreekt op deze slingbag."
        cmd = ["nmcli", "--wait", "40", "device", "wifi", "connect", ssid]
        if password:
            cmd += ["password", password]
        try:
            result = self.runner(cmd, capture_output=True, text=True, timeout=60)
        except (OSError, subprocess.TimeoutExpired):
            return False, "Verbinden met de wifi duurde te lang."
        if result.returncode == 0:
            return True, f"Verbonden met {ssid}."
        return False, "Verbinden met de wifi is niet gelukt. Controleer de naam en het wachtwoord."


class CloudSync:
    def __init__(self, service, data_dir: Path, settings: Callable[[], dict], transport=None,
                 clock: Callable[[], float] = time.time, clock_synced: Callable[[], bool] = ntp_synchronised,
                 wifi: WifiManager | None = None, release_keys: Path | None = None):
        self.service = service
        self.settings = settings  # geeft config["cloud"]
        self.clock = clock
        self.clock_synced = clock_synced
        self.wifi = wifi or WifiManager()
        self.store = CloudStore(data_dir)
        self.identity = DeviceIdentity(Path(data_dir) / "geheim" / "apparaat.key")
        kwargs = {"release_path": release_keys} if release_keys else {}
        self.trust = TrustStore(extra=lambda: self.settings().get("extra_sleutels") or [], **kwargs)
        self.client = CloudClient(self.identity, self.trust, self.store.pairing, transport, clock, __version__)
        self.live = None   # LiveChannel, gezet door de service als websockets beschikbaar is
        self.ble = None    # BleGatt, gezet door de service als bluetooth beschikbaar is
        self._wake = threading.Event()
        self._stopping = threading.Event()
        self._force_settings = True
        self._events_waiting = False
        self._failures = 0
        self._apply_lock = threading.Lock()
        self._command_lock = threading.Lock()
        self._summary_lock = threading.Lock()
        self._pairing_until = 0.0
        self._pending_relay_claim = False
        self._setup_state: dict = {"t": "setup", "stage": None, "message": ""}
        self._setup_busy = threading.Lock()
        self._thread: threading.Thread | None = None

    # --- levenscyclus ---------------------------------------------------------------------

    def start(self) -> None:
        if self._thread is None:
            self._thread = threading.Thread(target=self._run, name="cloudsync", daemon=True)
            self._thread.start()

    def close(self) -> None:
        self._stopping.set()
        self._wake.set()
        if self.live:
            self.live.close()
        if self.ble:
            self.ble.close()
        if self._thread:
            self._thread.join(timeout=5)
        self.store.close()

    def enabled(self) -> bool:
        return bool(self.settings().get("actief", True))

    def paired(self) -> bool:
        return self.store.device_id() is not None

    def revoked(self) -> bool:
        return bool(self.store.get("ingetrokken", False))

    def sync_now(self) -> None:
        """Meteen instellingen ophalen en gebeurtenissen versturen (knop in de app, ``settings_available``)."""
        self._force_settings = True
        self._failures = 0
        self._wake.set()

    # --- syncthread ------------------------------------------------------------------------

    def _run(self) -> None:
        while not self._stopping.is_set():
            delay = IDLE_WAIT_S
            if self.enabled() and self.paired() and not self.revoked():
                try:
                    delay = self.cycle()
                    self._failures = 0
                except NotPaired:
                    pass
                except DeviceRevoked as exc:
                    self.store.set("ingetrokken", True)
                    self._set_error(str(exc))
                    log.warning("De cloud weigert deze slingbag: %s", exc)
                except (CloudError, ProtocolError, OSError) as exc:
                    self._failures += 1
                    delay = backoff_delay(self._failures)
                    self._set_error(str(exc))
                    log.info("Synchroniseren mislukt (%s); opnieuw over %.0f s.", exc, delay)
            self._sleep(delay)

    def _sleep(self, delay: float) -> None:
        """Wacht tot de volgende ronde. Een nieuwe gebeurtenis maakt wakker, behalve tijdens het
        terugvallen na een fout (dan telt de oplopende wachttijd); ``sync_now`` maakt altijd wakker."""
        deadline = time.monotonic() + delay
        while not self._stopping.is_set():
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return
            woke = self._wake.wait(remaining)
            self._wake.clear()
            if woke and (self._force_settings or self._failures == 0):
                break
        if self._events_waiting and not self._force_settings:
            # Even wachten, zodat een reeks knopdrukken samen in één batch gaat.
            self._stopping.wait(EVENT_DEBOUNCE_S)

    def cycle(self) -> float:
        """Eén ronde: instellingen (als het tijd is), samenvattingen en gebeurtenissen. Geeft de wachttijd."""
        now = self.clock()
        due = now - float(self.store.get("instellingen_gevraagd_om", 0)) >= SETTINGS_POLL_S
        self._send_pending_ack()
        if self._force_settings or due:
            self._force_settings = False
            self.fetch_settings()
        self.collect_summaries()
        self.push_events()
        self._contact_ok()
        # Nog meer in de outbox dan in één ronde past: meteen verder.
        return 1.0 if self.store.pending(int(self.store.get("ack_seq", 0)), 1) else SETTINGS_POLL_S

    def _contact_ok(self) -> None:
        self.store.set("laatste_sync", local_iso(datetime.now()))
        self.store.set("laatste_fout", None)

    def _set_error(self, message: str) -> None:
        self.store.set("laatste_fout", {"melding": message[:300], "tijd": local_iso(datetime.now())})

    # --- koppelen -------------------------------------------------------------------------------

    def api_base(self) -> str:
        pairing = self.store.pairing()
        if pairing:
            return pairing["api_base"]
        configured = (self.settings().get("api_adres") or "").rstrip("/")
        return configured or (self.trust.api_bases[0] if self.trust.api_bases else "")

    def _allowed_bases(self) -> list[str]:
        configured = (self.settings().get("api_adres") or "").rstrip("/")
        return [*self.trust.api_bases, *([configured] if configured else [])]

    def pairing_mode(self) -> bool:
        return not self.paired() or self.clock() < self._pairing_until

    def start_pairing_mode(self) -> None:
        """Koppelmodus voor 10 minuten (knopgebaar geel + blauw of de knop in de app)."""
        self._pairing_until = self.clock() + PAIRING_MODE_S
        self._log_event("koppelmodus", "10 minuten")

    def claim_message(self, code: str) -> dict:
        return pairing_claim(self.identity, code, __version__)

    def pair(self, code: str, api_base: str | None = None) -> dict:
        """Koppelt rechtstreeks met een koppelcode. Gooit ``ProtocolError`` of ``CloudError``."""
        base = (api_base or self.api_base()).rstrip("/")
        if not base.startswith(("https://", "http://")):
            raise ProtocolError("Stel eerst het adres van de cloud in (Cloud, Ontwikkelen).")
        claim = self.claim_message(code)
        result = self.client.claim(base, claim)
        return self._finish_pairing(result, base)

    def pair_from_result(self, result) -> dict:
        """Koppelantwoord dat de telefoon heeft doorgegeven (``claim_result`` via bluetooth)."""
        if not self._pending_relay_claim or not self.pairing_mode():
            raise ProtocolError("Er loopt geen koppelverzoek via de telefoon.", "niet_toegestaan")
        base = self.api_base()
        pairing = self._finish_pairing(result, base)
        self._pending_relay_claim = False
        return pairing

    def _finish_pairing(self, result, base: str) -> dict:
        allowed = [*self._allowed_bases(), base]
        checked = check_claim_result(result, self.trust, allowed, base)
        pairing = {**checked, "gekoppeld_op": local_iso(datetime.now())}
        self.client.forget_token()
        self.store.set_pairing(pairing)
        self._pairing_until = 0.0
        self._log_event("cloud_gekoppeld", f"apparaat {checked['device_id'][:8]}")
        self.sync_now()
        if self.live:
            self.live.reconnect()
        return pairing

    def unpair(self) -> None:
        """Ontkoppelt lokaal. Gebeurtenissen die nog niet verstuurd zijn, vervallen."""
        if not self.paired():
            return
        self._log_event("cloud_ontkoppeld", "")
        self.client.forget_token()
        self.store.clear_pairing()
        if self.live:
            self.live.reconnect()

    # --- instellingen (paragraaf 5) --------------------------------------------------------------

    def applied_version(self) -> int:
        return int(self.store.get("settings_version", 0))

    def fetch_settings(self) -> dict | None:
        self.store.set("instellingen_gevraagd_om", self.clock())
        package = self.client.get_settings(self.applied_version())
        if package is None:
            return None
        if package.get("version") == self.store.get("geweigerde_versie"):
            return None  # al eerder geweigerd en gemeld
        result = self.apply_package(package, "https")
        if result.get("ack"):
            # Eerst onthouden: valt de verbinding weg vóór de melding, dan gaat die de volgende ronde mee.
            self.store.set("melding_wachtend", {k: result[k] for k in ("version", "result", "errors")})
            self._send_pending_ack()
        return result

    def _send_pending_ack(self) -> None:
        pending = self.store.get("melding_wachtend")
        if pending:
            self.client.ack_settings(pending["version"], pending["result"], pending.get("errors"))
            self.store.set("melding_wachtend", None)

    def apply_package(self, package, via: str) -> dict:
        """Controleert en past een pakket toe, ongeacht de route. Geeft ``settings_result``.

        ``ack`` is waar als het pakket echt van de cloud kwam (geldige handtekening, eigen apparaat):
        alleen dan heeft een melding naar de cloud zin.
        """
        with self._apply_lock:
            device_id = self.store.device_id()
            version = package.get("version") if isinstance(package, dict) else None
            if not device_id:
                return {"t": "settings_result", "version": version, "result": "geweigerd",
                        "errors": ["De slingbag is niet gekoppeld."], "ack": False}
            try:
                payload = verify_package(package, self.trust, device_id, self.applied_version())
            except ProtocolError as exc:
                log.warning("Instellingenpakket via %s geweigerd: %s", via, exc)
                # Alleen melden als het pakket echt van de cloud kwam en een bruikbare, nieuwe versie heeft;
                # een vervalst pakket of een herhaling krijgt geen melding.
                ack = (exc.code == "ongeldig" and isinstance(version, int) and not isinstance(version, bool)
                       and version > self.applied_version())
                if ack:
                    self.store.set("geweigerde_versie", version)
                return {"t": "settings_result", "version": version, "result": "geweigerd",
                        "errors": [str(exc)], "ack": ack}
            ignored: list[str] = []

            def change(config: dict) -> None:
                merged, skipped = merge_payload(config, payload)
                ignored.extend(skipped)
                config.clear()
                config.update(merged)

            try:
                self.service.config_store.update(change)
            except ConfigError as exc:
                self.store.set("geweigerde_versie", version)
                self._log_event("cloud_instellingen", f"versie {version} geweigerd via {via}")
                return {"t": "settings_result", "version": version, "result": "geweigerd",
                        "errors": exc.errors[:20], "ack": True}
            self.store.set("settings_version", version)
            self.store.set("settings_toegepast_op", local_iso(datetime.now()))
            self._seen_issued(parse_utc(package["issued_at"]))
            if ignored:
                log.warning("Lokale instellingen in het pakket genegeerd: %s", ", ".join(ignored))
            self._log_event("cloud_instellingen", f"versie {version} toegepast via {via}")
        # Buiten de lock: speaker, volume, lampje en spraak bijwerken zoals na opslaan in de app.
        self.service.config_saved()
        return {"t": "settings_result", "version": version, "result": "toegepast", "errors": [], "ack": True}

    def _seen_issued(self, issued: float) -> None:
        if issued > float(self.store.get("nieuwste_issued_at", 0)):
            self.store.set("nieuwste_issued_at", issued)

    # --- gebeurtenissen (paragraaf 6) ------------------------------------------------------------

    def on_log(self, when, session, event, state, activity="", step="", detail="") -> None:
        """Luistert naar het logboek: elke regel gaat (gekoppeld) ook in de outbox."""
        if not self.paired():
            return
        try:
            self.store.add_event(logbook_event(when, session, event, state, activity, step, detail))
            if event == "samenvatting_bewaard":
                self.collect_summaries()
        except Exception:  # het logboek mag nooit falen door de cloud
            log.exception("Gebeurtenis niet in de outbox gezet")
            return
        self._events_waiting = True
        self._wake.set()

    def _log_event(self, event: str, detail: str) -> None:
        """Iets van de cloudkoppeling in het lokale logboek (en daarmee ook in de outbox)."""
        try:
            self.service.logbook.write(datetime.now(), "", event, self.service.controller.state, detail=detail)
        except Exception:
            log.exception("Logboek schrijven mislukt")

    def collect_summaries(self) -> int:
        """Zet nieuwe gesprekssamenvattingen als ``gesprek_samenvatting`` in de outbox (6.4).

        Samenvattingen van vóór het koppelen gaan niet mee. ``gesynchroniseerd`` in de
        samenvatting wordt pas waar als de cloud de gebeurtenis heeft bevestigd.
        """
        pairing = self.store.pairing()
        if not pairing:
            return 0
        with self._summary_lock:
            queued = set(self.store.get("samenvattingen_in_outbox", []))
            since = datetime.fromisoformat(local_iso_from_text(pairing.get("gekoppeld_op", ""))).timestamp()
            help_cfg = self.service.config_store.get()["hulpknop"]
            names = (help_cfg["gebruiker"].get("naam", ""), help_cfg["begeleider"].get("naam", ""))
            added = 0
            for item in self.service.memory.summaries():
                if item.get("gesynchroniseerd") or item.get("id") in queued:
                    continue
                begin = datetime.fromisoformat(local_iso_from_text(item.get("begin", ""))).timestamp()
                if begin < since:
                    continue
                if self.store.add_event(summary_event(item, *names), meta={"samenvatting": item["id"]}):
                    queued.add(item["id"])
                    added += 1
            if added:
                self.store.set("samenvattingen_in_outbox", sorted(queued)[-500:])
        return added

    def _acknowledged(self, ack_seq: int) -> None:
        metas = self.store.ack(ack_seq)
        ids = [m["samenvatting"] for m in metas if isinstance(m, dict) and m.get("samenvatting")]
        if ids:
            self.service.memory.mark_synced(ids)
            with self._summary_lock:
                queued = set(self.store.get("samenvattingen_in_outbox", [])) - set(ids)
                self.store.set("samenvattingen_in_outbox", sorted(queued))

    def push_events(self, max_batches: int = 10) -> int:
        """Verstuurt de outbox in batches (hooguit 500 of 256 KiB). Geeft het aantal geaccepteerde."""
        accepted = 0
        device_id = self.store.device_id()
        for _ in range(max_batches):
            after = int(self.store.get("ack_seq", 0))
            events = self.store.pending(after, MAX_BATCH_EVENTS, MAX_BATCH_BYTES - 1024)
            if not events:
                self._events_waiting = False
                break
            result = self.client.post_events(event_batch(device_id, events))
            accepted += int(result.get("accepted", 0))
            ack_seq = int(result["ack_seq"])
            self._acknowledged(ack_seq)
            if ack_seq < events[-1]["seq"]:
                # De cloud mist eerdere gebeurtenissen of weigert iets: later opnieuw.
                raise CloudError(f"De cloud bevestigde tot seq {ack_seq} van {events[-1]['seq']}.")
        return accepted

    def relay_batch(self, after_seq, max_events, relay_token) -> dict:
        """Ondertekende batch voor de telefoon (logboek via bluetooth, 8.5)."""
        device_id = self.store.device_id()
        if not device_id:
            raise ProtocolError("De slingbag is niet gekoppeld.", "niet_toegestaan")
        issued = verify_relay_token(relay_token, self.trust, device_id, "log", self.clock(),
                                    self._clock_ok(), self._newest_issued())
        self._seen_issued(issued)
        if isinstance(after_seq, bool) or not isinstance(after_seq, int) or after_seq < 0:
            raise ProtocolError("after_seq moet een geheel getal zijn.")
        if isinstance(max_events, bool) or not isinstance(max_events, int) or max_events < 1:
            max_events = 200
        # De cursor van de telefoon is de ack_seq van de cloud: alles t/m die seq is daar binnen.
        self._acknowledged(after_seq)
        events = self.store.pending(after_seq, min(max_events, MAX_BATCH_EVENTS), RELAY_MAX_BYTES - 512)
        return event_batch(device_id, events, self.identity)

    # --- opdrachten (paragraaf 7) -----------------------------------------------------------------

    def _clock_ok(self) -> bool:
        try:
            return bool(self.clock_synced())
        except Exception:
            return False

    def _newest_issued(self) -> float | None:
        value = self.store.get("nieuwste_issued_at")
        return float(value) if value else None

    def handle_command(self, token, via: str) -> dict:
        """Controleert en voert een opdracht uit; dezelfde ``cmd_id`` wordt hooguit één keer uitgevoerd."""
        cmd_id = token.get("cmd_id") if isinstance(token, dict) else None
        cmd_id = cmd_id if isinstance(cmd_id, str) else ""
        with self._command_lock:
            device_id = self.store.device_id()
            if not device_id:
                return _ack(cmd_id, "geweigerd", "De slingbag is niet gekoppeld.")
            try:
                verify_command(token, self.trust, device_id, self.clock(), self._clock_ok(), self._newest_issued())
            except ProtocolError as exc:
                result = "verlopen" if exc.code == "verlopen" else "geweigerd"
                log.warning("Opdracht via %s geweigerd: %s", via, exc)
                return _ack(cmd_id, result, str(exc))
            earlier = self.store.seen_command(cmd_id, self.clock())
            if earlier:
                return earlier
            self._seen_issued(parse_utc(token["issued_at"]))
            try:
                result, message = self._execute(token["command"], token["args"])
            except Exception as exc:  # een opdracht mag de koppeling nooit laten vastlopen
                log.exception("Opdracht %s mislukt", token.get("command"))
                result, message = "fout", f"Uitvoeren mislukt: {exc}"[:300]
            ack = _ack(cmd_id, result, message)
            self.store.remember_command(cmd_id, ack, self.clock())
        self._log_event("cloud_opdracht", f"{token['command']} via {via}: {result}")
        return ack

    def _execute(self, command: str, args: dict) -> tuple[str, str]:
        service = self.service
        if command == "volume":
            current = service.config_store.get()["volume"]
            volume = args["volume"] if "volume" in args else current + args["stap"]
            return "ok", f"Volume {service.set_volume_live(volume)}."
        if command == "hulp_begeleider":
            ok, message = service.call(lambda: service.controller.caretaker_helped(args["soort"]))
            return ("ok" if ok else "fout"), message
        if command == "profiel":
            ids = [p.get("id") for p in service.config_store.get()["profielen"]]
            if args["profiel"] not in ids:
                return "geweigerd", "Dit gebruikersprofiel bestaat niet op de slingbag."
            service.set_profile_live(args["profiel"])
            return "ok", f"Profiel {args['profiel']} actief."
        if command == "uitnodigen":
            if service.config_store.activity(args["activiteit"]) is None:
                return "geweigerd", "Deze activiteit bestaat niet op de slingbag."
            ok, message = service.call(lambda: service.controller.invite(args["activiteit"], "cloud"))
            return ("ok" if ok else "fout"), message
        if command == "stop":
            service.call(lambda: service.controller.stop("cloud"))
            return "ok", "Gestopt."
        return "geweigerd", "Onbekende opdracht."  # pragma: no cover - verify_command vangt dit al

    # --- status ------------------------------------------------------------------------------------

    def status_message(self) -> dict:
        status = self.service.status()
        status["volume"] = self.service.config_store.get()["volume"]
        return status_message(status, __version__, self.applied_version())

    def quick_signature(self) -> tuple:
        """Goedkope vingerafdruk van de toestand: verandert die, dan stuurt de Pi een nieuwe status."""
        c = self.service.controller
        assistant = getattr(c, "assistant", None)
        return (c.state, c.step, c.session, c.error, self.service.config_store.get()["volume"],
                self.service.config_store.get()["profiel"], getattr(assistant, "phase", None),
                self.applied_version())

    # --- setup (eerste installatie, paragraaf 8.5 en 8.7) -------------------------------------------

    def setup_state(self) -> dict:
        return dict(self._setup_state)

    def setup_stage(self, name: str, text: str = "", notify: Callable[[dict], None] | None = None,
                    **extra) -> None:
        """Legt de voortgang van de setup vast (voor ``GET /api/cloud/setup``) en meldt die eventueel."""
        self._setup_state = {"t": "setup", "stage": name, "message": text}
        if notify:
            notify({"t": "setup", "stage": name, "message": text, **extra})

    def handle_setup(self, message, notify: Callable[[dict], None] | None = None, relay: bool = False) -> None:
        """Verwerkt ``{"t":"setup","wifi":{…}|null,"claim_code":"…"|null}`` (synchroon; roep aan vanuit een thread).

        ``relay`` geeft aan dat de telefoon een koppelverzoek kan doorgeven (bluetooth); via de hotspot
        kan dat niet. Gooit ``ProtocolError`` als de vorm niet klopt of de koppelmodus uit staat.
        """
        if not isinstance(message, dict) or message.get("t") != "setup":
            raise ProtocolError("Onbekend setupbericht.")
        if not self.pairing_mode():
            raise ProtocolError("Setup kan alleen in de koppelmodus.", "niet_toegestaan")
        wifi, code = message.get("wifi"), message.get("claim_code")
        if wifi is not None and (not isinstance(wifi, dict) or not isinstance(wifi.get("ssid"), str)):
            raise ProtocolError("Wifigegevens zijn ongeldig.")
        if code is not None:
            from .protocol import normalize_code
            normalize_code(code)
        if not self._setup_busy.acquire(blocking=False):
            raise ProtocolError("Er loopt al een setup.", "niet_toegestaan")

        def stage(name: str, text: str = "", **extra) -> None:
            self.setup_stage(name, text, notify, **extra)

        try:
            if wifi is not None:
                stage("wifi_verbinden", f"Verbinden met {wifi['ssid'][:32]} …")
                ok, text = self.wifi.connect(wifi["ssid"], wifi.get("password"))
                stage("wifi_ok" if ok else "wifi_fout", text)
                if not ok:
                    return
                self._log_event("wifi_ingesteld", "")
            if code is None:
                return
            stage("koppelen", "Koppelen met de cloud …")
            try:
                self.pair(code)
                stage("gekoppeld", "De slingbag is gekoppeld.")
            except CloudOffline:
                if relay:
                    self._pending_relay_claim = True
                    stage("claim_relay", "Geen internet op de slingbag; de telefoon geeft het koppelverzoek door.",
                          claim=self.claim_message(code))
                else:
                    stage("koppelen_fout", "De slingbag heeft nog geen internet. Controleer de wifi.")
            except (CloudError, ProtocolError) as exc:
                stage("koppelen_fout", str(exc))
        finally:
            self._setup_busy.release()

    def handle_claim_result(self, message, notify: Callable[[dict], None] | None = None) -> None:
        def stage(name: str, text: str) -> None:
            self.setup_stage(name, text, notify)

        try:
            self.pair_from_result(message.get("result") if isinstance(message, dict) else None)
            stage("gekoppeld", "De slingbag is gekoppeld.")
        except ProtocolError as exc:
            stage("koppelen_fout", str(exc))

    # --- overzicht voor de lokale app -------------------------------------------------------------

    def overview(self) -> dict:
        pairing = self.store.pairing()
        error = self.store.get("laatste_fout")
        return {
            "actief": self.enabled(),
            "gekoppeld": pairing is not None,
            "ingetrokken": self.revoked(),
            "apparaat_id": pairing.get("device_id") if pairing else None,
            "organisatie_id": pairing.get("org_id") if pairing else None,
            "client_id": pairing.get("client_id") if pairing else None,
            "api_adres": self.api_base(),
            "gekoppeld_op": pairing.get("gekoppeld_op") if pairing else None,
            "laatste_sync": self.store.get("laatste_sync"),
            "laatste_fout": error,
            "wachtend": self.store.pending_count() if pairing else 0,
            "laatste_seq": self.store.last_seq() if pairing else 0,
            "bevestigd_seq": int(self.store.get("ack_seq", 0)) if pairing else 0,
            "instellingen_versie": self.applied_version(),
            "instellingen_toegepast_op": self.store.get("settings_toegepast_op"),
            "koppelmodus": self.pairing_mode(),
            "koppelmodus_tot": (local_iso(datetime.fromtimestamp(self._pairing_until))
                                if self.paired() and self._pairing_until > self.clock() else None),
            "vingerafdruk": self.identity.fingerprint,
            "bluetooth_naam": self.identity.ble_name,
            "websocket": self.live.describe() if self.live else {"beschikbaar": False, "verbonden": False,
                                                                 "melding": "Niet gestart."},
            "bluetooth": self.ble.describe() if self.ble else {"beschikbaar": False, "actief": False,
                                                              "melding": "Niet gestart."},
            "sleutels": self.trust.describe(),
            "ed25519": ed25519.BACKEND,
            "setup": self.setup_state(),
        }


def _ack(cmd_id: str, result: str, message: str) -> dict:
    return {"t": "ack", "cmd_id": cmd_id, "result": result, "message": str(message)[:300]}


__all__ = ["CloudSync", "CloudHTTPError", "WifiManager", "backoff_delay", "ntp_synchronised"]
