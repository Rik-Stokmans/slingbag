"""Cloudkoppeling van de slingbag: koppelen, instellingen, gebeurtenissen en opdrachten.

``CloudSync`` is het ene punt waar alle routes samenkomen. Rechtstreeks over HTTPS (de eigen
syncthread en de WebSocket) en via de telefoon over Bluetooth gebruiken dezelfde functies:

* ``apply_package``: een instellingenpakket controleren en toepassen (paragraaf 5.2);
* ``handle_command``: een opdrachttoken controleren en uitvoeren (paragraaf 7.1);
* ``relay_batch``: een ondertekende gebeurtenissenbatch voor de telefoon (paragraaf 8.5);
* ``handle_setup``: wifi en koppelcode bij de eerste installatie (paragraaf 8.5 en 8.7);
* ``report``: een door de Pi ondertekende melding (pakketresultaat, opdrachtbevestiging of status)
  die de telefoon ongewijzigd doorgeeft.

Koppelen kan alleen in koppelmodus, niet terwijl de slingbag al gekoppeld is, en alleen met een
cloudadres uit de vertrouwde lijst van de software (``slingbag/cloud_keys.json``). Het adres uit de
instellingen telt alleen mee als de dienst is gestart met ``--cloud-ontwikkelen`` (of
``SLINGBAG_CLOUD_ONTWIKKELEN=1``); dat kan de lokale app niet aanzetten.

Koppelmodus is er alleen na het knopgebaar op de slingbag zelf (geel en blauw 5 seconden) of in de
eerste 10 minuten na de allereerste start, zolang er nog nooit gekoppeld is. Niet gekoppeld zijn is
geen koppelmodus. Eén controle (``require_pairing_mode``) geldt voor koppelen, setup via bluetooth of
de hotspot en ontkoppelen in de lokale app; alleen een slingbag die de cloud al heeft ingetrokken mag
zonder koppelmodus zijn eigen koppeling opruimen.

Gebeurtenissen gaan pas uit de outbox na een door de cloud ondertekende bevestiging (``ack``), of die
nu rechtstreeks binnenkomt of via de telefoon.

De telefoon is daarbij alleen een doorgeefluik: wat hij aanlevert gaat door precies dezelfde
controles als wat de Pi zelf van de cloud haalt.

De syncthread werkt offline-first: alles wat moet worden verstuurd staat eerst in de outbox
(SQLite) en gaat mee zodra er verbinding is, met oplopende wachttijd na een fout. De
gebeurtenislus van de service wacht nooit op het netwerk: opdrachten worden met
``service.call`` in die lus uitgevoerd, vanuit de thread van de WebSocket of Bluetooth.
"""

from __future__ import annotations

import json
import logging
import random
import shutil
import subprocess
import threading
import time
import uuid
from datetime import datetime
from pathlib import Path
from typing import Callable

from .. import __version__
from ..config import ConfigError, validate
from . import ed25519
from .client import CloudClient, CloudError, CloudHTTPError, CloudOffline, DeviceRevoked, NotPaired
from .canonical import DOMAINS
from .identity import DeviceIdentity, SignatureError, TrustStore
from .protocol import (MAX_BATCH_BYTES, MAX_BATCH_EVENTS, ProtocolError, check_claim_result, device_report,
                       event_batch, help_request_event, local_iso, local_iso_from_text, logbook_event, merge_payload,
                       pairing_claim, parse_utc, scrub_names, status_message, summary_event, verify_command,
                       verify_event_ack, verify_package, verify_relay_token)
from .store import CloudStore, command_keep_s
from .toegang import load_access_headers

log = logging.getLogger(__name__)

SETTINGS_POLL_S = 15 * 60       # zonder WebSocket: elke 15 minuten naar nieuwe instellingen vragen
EVENT_DEBOUNCE_S = 3            # gebeurtenissen kort verzamelen, zodat niet elke knopdruk een verzoek is
BACKOFF_MAX_S = 5 * 60
PAIRING_MODE_S = 10 * 60
RELAY_MAX_BYTES = 16 * 1024     # logboek via bluetooth: hooguit 16 KiB per batch
IDLE_WAIT_S = 30
REJECT_LIMIT = 3                # zo vaak 422 op één gebeurtenis, dan gaat ze in quarantaine
TRANSCRIPT_TURN_MAX = 2000      # tekens per beurt in een transcriptie
TRANSCRIPT_TURNS_MAX = 200      # beurten per transcriptie
TRANSCRIPT_MAX_BYTES = 120 * 1024  # de cloud neemt hooguit 128 KiB aan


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
    """Verbindt met een wifinetwerk via NetworkManager (``nmcli``).

    Het wachtwoord gaat via stdin (``nmcli --ask``), nooit op de opdrachtregel: zo is het niet te zien
    in ``ps`` of ``/proc/<pid>/cmdline`` en komt het nooit in een log.
    """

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
            # nmcli vraagt met --ask zelf om het ontbrekende wachtwoord en leest het van stdin.
            cmd = ["nmcli", "--ask", *cmd[1:]]
            io = {"input": password + "\n"}
        else:
            io = {"stdin": subprocess.DEVNULL}
        try:
            result = self.runner(cmd, capture_output=True, text=True, timeout=60, **io)
        except (OSError, subprocess.TimeoutExpired):
            return False, "Verbinden met de wifi duurde te lang."
        if result.returncode == 0:
            return True, f"Verbonden met {ssid}."
        return False, "Verbinden met de wifi is niet gelukt. Controleer de naam en het wachtwoord."


class CloudSync:
    def __init__(self, service, data_dir: Path, settings: Callable[[], dict], transport=None,
                 clock: Callable[[], float] = time.time, clock_synced: Callable[[], bool] = ntp_synchronised,
                 wifi: WifiManager | None = None, release_keys: Path | None = None, developer: bool = False,
                 monotonic: Callable[[], float] = time.monotonic, developer_keys: Path | None = None,
                 access_file: Path | None = None):
        self.service = service
        self.settings = settings  # geeft config["cloud"]
        self.clock = clock
        self.monotonic = monotonic
        # Ontwikkelmodus: alleen via de opdrachtregel of de omgeving van de dienst, nooit via de app.
        self.developer = bool(developer)
        self.clock_synced = clock_synced
        self.wifi = wifi or WifiManager()
        self.store = CloudStore(data_dir)
        key_path = Path(data_dir) / "geheim" / "apparaat.key"
        first_start = not key_path.exists() and self.store.get("eerste_start") is None
        self.identity = DeviceIdentity(key_path)
        # Vertrouwde sleutels: alleen de release en (met --cloud-ontwikkelsleutels) het ontwikkelbestand.
        # Nooit iets uit config.json: dat kan de lokale app (en een pakket) veranderen.
        kwargs = {"release_path": release_keys} if release_keys else {}
        self.trust = TrustStore(developer_keys=developer_keys, **kwargs)
        self.client = CloudClient(self.identity, self.trust, self.store.pairing, transport, clock, __version__,
                                  access=load_access_headers(access_file))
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
        self._pairing_until: float | None = None   # monotone klok; None = geen koppelmodus
        self._pairing_reason = ""
        self._pending_relay_claim = False
        self._setup_state: dict = {"t": "setup", "stage": None, "message": ""}
        self._setup_busy = threading.Lock()
        self._thread: threading.Thread | None = None
        self._first_start(first_start)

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
        self.collect_help_requests()
        self.push_events()
        self.push_transcripts()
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
        allowed = self._allowed_bases()
        return allowed[0] if allowed else ""

    def _configured_base(self) -> str:
        return (self.settings().get("api_adres") or "").rstrip("/")

    def _allowed_bases(self) -> list[str]:
        """Cloudadressen waarmee gekoppeld mag worden: de vertrouwde lijst uit de software, en alleen in
        ontwikkelmodus ook het adres uit de instellingen (dat zet de lokale app, dus zonder die modus niet)."""
        configured = self._configured_base() if self.developer else ""
        bases = [*([configured] if configured else []), *self.trust.api_bases]
        return list(dict.fromkeys(b.rstrip("/") for b in bases if b))

    def check_api_base(self, api_base: str | None) -> str:
        """Geeft het adres om mee te koppelen, of gooit ``ProtocolError`` als het niet vertrouwd is."""
        base = (api_base or self.api_base()).rstrip("/")
        if not base:
            raise ProtocolError("Deze softwareversie kent nog geen cloudadres. Werk de software bij.",
                                "niet_toegestaan")
        if base not in self._allowed_bases():
            raise ProtocolError("Dit cloudadres staat niet in de vertrouwde lijst van deze slingbag.",
                                "niet_toegestaan")
        if not base.startswith(("https://", "http://")):
            raise ProtocolError("Ongeldig cloudadres.", "niet_toegestaan")
        return base

    def check_can_pair(self) -> None:
        """Koppelen mag alleen in koppelmodus en niet terwijl de slingbag al gekoppeld is."""
        if self.paired():
            raise ProtocolError("De slingbag is al gekoppeld. Ontkoppel eerst in de lokale app.", "al_gekoppeld")
        self.require_pairing_mode("Koppelen")

    def _first_start(self, first_start: bool) -> None:
        """Eerste venster: 10 minuten koppelmodus na de allereerste start, als er nog nooit gekoppeld is.

        "Allereerste start" betekent: de apparaatsleutel bestond nog niet en de koppelstore heeft nog
        nooit een start gezien. Een herstart, of een slingbag die al eens gekoppeld was, krijgt dit
        venster niet; dan is het knopgebaar nodig.
        """
        if self.paired():
            self.store.set("ooit_gekoppeld", True)
        if self.store.get("eerste_start") is None:
            self.store.set("eerste_start", local_iso(datetime.now()))
            if first_start and not self.store.get("ooit_gekoppeld"):
                self._pairing_until = self.monotonic() + PAIRING_MODE_S
                self._pairing_reason = "eerste_start"
                log.info("Eerste start: 10 minuten koppelmodus.")

    def pairing_mode(self) -> bool:
        """Alleen na het knopgebaar of in het eerste venster, en hooguit 10 minuten."""
        return self._pairing_until is not None and self.monotonic() < self._pairing_until

    def pairing_mode_left(self) -> float:
        return max(0.0, self._pairing_until - self.monotonic()) if self.pairing_mode() else 0.0

    def require_pairing_mode(self, action: str = "Dit") -> None:
        """De ene controle voor koppelen, setup (bluetooth en hotspot) en ontkoppelen in de lokale app."""
        if not self.pairing_mode():
            raise ProtocolError(f"{action} kan alleen in de koppelmodus. Houd op de slingbag geel en blauw samen "
                                "5 seconden vast.", "niet_toegestaan")

    def start_pairing_mode(self) -> None:
        """Koppelmodus voor 10 minuten (knopgebaar geel + blauw op de slingbag zelf)."""
        self._pairing_until = self.monotonic() + PAIRING_MODE_S
        self._pairing_reason = "knopgebaar"
        self._log_event("koppelmodus", "10 minuten")

    def _end_pairing_mode(self) -> None:
        self._pairing_until = None
        self._pairing_reason = ""

    def claim_message(self, code: str) -> dict:
        return pairing_claim(self.identity, code, __version__)

    def pair(self, code: str, api_base: str | None = None) -> dict:
        """Koppelt rechtstreeks met een koppelcode. Gooit ``ProtocolError`` of ``CloudError``.

        Elke route (lokale app, hotspotpagina, bluetooth) komt hier langs, met dezelfde controles.
        """
        self.check_can_pair()
        base = self.check_api_base(api_base)
        claim = self.claim_message(code)
        result = self.client.claim(base, claim)
        return self._finish_pairing(result, base)

    def pair_from_result(self, result) -> dict:
        """Koppelantwoord dat de telefoon heeft doorgegeven (``claim_result`` via bluetooth)."""
        if not self._pending_relay_claim:
            raise ProtocolError("Er loopt geen koppelverzoek via de telefoon.", "niet_toegestaan")
        self.require_pairing_mode("Koppelen")
        self.check_can_pair()
        base = self.check_api_base(None)
        pairing = self._finish_pairing(result, base)
        self._pending_relay_claim = False
        return pairing

    def _finish_pairing(self, result, base: str) -> dict:
        # Het adres waar het verzoek heen ging is al gecontroleerd; een ander adres uit het antwoord
        # wordt alleen overgenomen als het zelf in de vertrouwde lijst staat (nooit "erbij gezet").
        checked = check_claim_result(result, self.trust, self._allowed_bases(), base)
        pairing = {**checked, "gekoppeld_op": local_iso(datetime.now())}
        self.client.forget_token()
        self.store.set_pairing(pairing)
        self.store.set("ooit_gekoppeld", True)
        self._end_pairing_mode()
        self._log_event("cloud_gekoppeld", f"apparaat {checked['device_id'][:8]}")
        self.sync_now()
        if self.live:
            self.live.reconnect()
        return pairing

    def unpair(self) -> bool:
        """Ontkoppelt. Met internet hoort de cloud het meteen (``POST /v1/device/unpair``); daarna lokaal.

        Alleen in koppelmodus (dezelfde controle als koppelen): anders kan iemand op het netwerk de
        slingbag ontkoppelen. Heeft de cloud de slingbag al ingetrokken, dan mag het opruimen ook zonder
        koppelmodus; opnieuw koppelen vraagt daarna wel weer koppelmodus. Gooit ``ProtocolError``.

        Gebeurtenissen die nog niet verstuurd zijn, vervallen. Geeft terug of de cloud het weet.
        """
        if not self.paired():
            return False
        if not self.revoked():
            self.require_pairing_mode("Ontkoppelen")
        told = False
        if self.enabled() and not self.revoked():
            try:
                self.client.unpair()
                told = True
            except CloudError as exc:
                log.info("Cloud niet ingelicht over het ontkoppelen: %s", exc)
        self._log_event("cloud_ontkoppeld", "cloud ingelicht" if told else "alleen lokaal")
        self.client.forget_token()
        self.store.clear_pairing()
        self._pending_relay_claim = False
        if self.live:
            self.live.reconnect()
        return told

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
            body = {"version": int(pending["version"]), "result": pending["result"],
                    "errors": [str(e)[:300] for e in (pending.get("errors") or [])[:20]]}
            self.client.ack_settings(self.report("settings_result", body))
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
            # Toestemming voor transcripties hoort bij het pakket zelf, niet in config.json: zo kan de
            # lokale app hem niet aanzetten. Alleen precies ``true`` telt.
            payload = dict(payload)
            share = payload.pop("transcripten_delen", None) is True
            if isinstance(payload.get("hulpknop"), dict) and "transcripten_delen" in payload["hulpknop"]:
                payload["hulpknop"] = dict(payload["hulpknop"])
                share = payload["hulpknop"].pop("transcripten_delen") is True or share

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
            if not share and self.store.get("transcripten_delen"):
                self.store.clear_transcripts()  # toestemming ingetrokken: wat nog wacht, gaat niet meer weg
            self.store.set("transcripten_delen", share)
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
            # Extra zekerheid: bekende namen gaan nooit mee in de toelichting van een gebeurtenis.
            detail = scrub_names(str(detail or ""), *self._names())
            self.store.add_event(logbook_event(when, session, event, state, activity, step, detail))
            if event == "samenvatting_bewaard":
                self.collect_summaries()
            elif event in ("hulp_begeleider", "hulp_terugval"):
                self.collect_help_requests()
        except Exception:  # het logboek mag nooit falen door de cloud
            log.exception("Gebeurtenis niet in de outbox gezet")
            return
        self._events_waiting = True
        self._wake.set()

    def _names(self) -> tuple[str, str]:
        """(naam van de gebruiker, naam van de begeleider) uit de instellingen."""
        try:
            help_cfg = self.service.config_store.get()["hulpknop"]
            return help_cfg["gebruiker"].get("naam", "") or "", help_cfg["begeleider"].get("naam", "") or ""
        except (KeyError, TypeError, AttributeError):
            return "", ""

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
            names = self._names()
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

    def collect_help_requests(self) -> int:
        """Zet nieuwe hulpvragen als ``hulpvraag`` in de outbox (6.5).

        Alleen de vaste velden (categorie, korte reden zonder namen, spoed, uitkomst, tijdstip); nooit
        gesprekstekst. Hulpvragen van vóór het koppelen gaan niet mee. Een hulpvraag gaat één keer mee:
        de outbox zelf zorgt dat hij aankomt.
        """
        pairing = self.store.pairing()
        if not pairing:
            return 0
        with self._summary_lock:
            queued = list(self.store.get("hulpvragen_in_outbox", []))
            seen = set(queued)
            since = datetime.fromisoformat(local_iso_from_text(pairing.get("gekoppeld_op", ""))).timestamp()
            names = self._names()
            added = 0
            for item in self.service.memory.help_requests():
                if item.get("id") in seen:
                    continue
                moment = datetime.fromisoformat(local_iso_from_text(item.get("tijdstip", ""))).timestamp()
                if moment < since:
                    continue
                if self.store.add_event(help_request_event(item, *names), meta={"hulpvraag": item["id"]}):
                    queued.append(item["id"])
                    seen.add(item["id"])
                    added += 1
            if added:
                self.store.set("hulpvragen_in_outbox", queued[-300:])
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
        """Verstuurt de outbox in batches (hooguit 500 of 256 KiB). Geeft het aantal geaccepteerde.

        Weigert de cloud een batch (``422``), dan gaan de volgende batches steeds half zo groot tot de
        foute gebeurtenis alleen gaat. Na drie weigeringen van die ene gebeurtenis gaat ze lokaal in
        quarantaine en komt er een lege vervanger op haar ``seq``, zodat de rest gewoon doorgaat.
        """
        accepted = 0
        device_id = self.store.device_id()
        for _ in range(max_batches):
            after = int(self.store.get("ack_seq", 0))
            events = self.store.pending(after, self._batch_limit(after), MAX_BATCH_BYTES - 1024)
            if not events:
                self._events_waiting = False
                break
            try:
                result = self.client.post_events(event_batch(device_id, events))
            except CloudHTTPError as exc:
                if exc.status != 422:
                    raise
                self._rejected(events, exc)
                continue
            accepted += int(result.get("accepted", 0))
            # Alleen een door de cloud ondertekende bevestiging haalt iets uit de outbox.
            try:
                ack_seq = verify_event_ack(result.get("ack"), self.trust, device_id)
            except ProtocolError as exc:
                raise CloudError(f"De bevestiging van de cloud klopt niet: {exc}") from exc
            self._acknowledged(ack_seq)
            if ack_seq < events[-1]["seq"]:
                # De cloud mist eerdere gebeurtenissen of weigert iets: later opnieuw.
                raise CloudError(f"De cloud bevestigde tot seq {ack_seq} van {events[-1]['seq']}.")
        return accepted

    def _batch_limit(self, after: int) -> int:
        state = self.store.get("afgewezen")
        if state and after < int(state.get("tot", 0)):
            return max(1, int(state.get("grootte", 1)))
        if state:
            self.store.set("afgewezen", None)
        return MAX_BATCH_EVENTS

    def _rejected(self, events: list[dict], exc: CloudHTTPError) -> None:
        state = self.store.get("afgewezen") or {}
        attempts = dict(state.get("pogingen") or {})
        last = max(int(state.get("tot", 0)), events[-1]["seq"])
        if len(events) > 1:
            # Welke gebeurtenis het is, weten we niet: meteen opnieuw met een half zo grote batch.
            self.store.set("afgewezen", {"tot": last, "grootte": max(1, len(events) // 2), "pogingen": attempts})
            return
        seq = events[0]["seq"]
        count = int(attempts.get(str(seq), 0)) + 1
        if count < REJECT_LIMIT:
            attempts[str(seq)] = count
            self.store.set("afgewezen", {"tot": last, "grootte": 1, "pogingen": attempts})
            raise CloudError(f"De cloud weigert gebeurtenis {seq} ({count} van {REJECT_LIMIT}): {exc}")
        attempts.pop(str(seq), None)
        placeholder = {"ts": local_iso(datetime.now()), "type": "gebeurtenis_geweigerd", "session": "", "state": "",
                       "activity": "", "step": None, "detail": "Door de cloud geweigerd; bewaard op de slingbag."}
        self.store.quarantine(seq, str(exc), placeholder)
        self.store.set("afgewezen", {"tot": last, "grootte": 1, "pogingen": attempts})
        log.warning("Gebeurtenis %s na %s weigeringen in quarantaine gezet.", seq, REJECT_LIMIT)
        self._log_event("gebeurtenis_quarantaine", f"seq {seq}")

    # --- transcripties (alleen als de organisatie dat per cliënt heeft aangezet) ------------------

    def sharing_transcripts(self) -> bool:
        return self.paired() and self.store.get("transcripten_delen") is True

    def queue_transcript(self, transcript: list[dict], started: datetime | None) -> bool:
        """Zet het transcript van een afgelopen gesprek klaar voor de cloud, als dat mag.

        Alleen met ``transcripten_delen`` in het laatst toegepaste pakket. De tekst komt nooit in het
        logboek of de outbox met gebeurtenissen en gaat nooit via bluetooth.
        """
        if not self.sharing_transcripts():
            return False
        turns = []
        for turn in transcript or []:
            role = turn.get("rol") if isinstance(turn, dict) else None
            text = " ".join(str(turn.get("tekst") or "").split()) if isinstance(turn, dict) else ""
            if role in ("gebruiker", "assistent") and text:
                turns.append({"role": role, "text": text[:TRANSCRIPT_TURN_MAX]})
        if not turns:
            return False
        kept, size = [], 0
        for turn in turns[:TRANSCRIPT_TURNS_MAX]:
            size += len(json.dumps(turn, ensure_ascii=False).encode("utf-8")) + 1
            if size > TRANSCRIPT_MAX_BYTES:
                break
            kept.append(turn)
        body = {"conversation_id": str(uuid.uuid4()),
                "started_at": local_iso(started) if started else local_iso(datetime.now()),
                "turns": kept}
        if not self.store.add_transcript(body["conversation_id"], body):
            return False
        self._wake.set()
        return True

    def push_transcripts(self) -> int:
        """Verstuurt wachtende transcripties (``POST /v1/device/transcripts``). Geeft het aantal verstuurde."""
        if not self.sharing_transcripts():
            if self.store.transcript_count():
                self.store.clear_transcripts()
            return 0
        sent = 0
        for body in self.store.transcripts():
            status = self.client.post_transcript(body)
            if 200 <= status < 300 or status == 409:
                sent += 1
                self.store.drop_transcript(body["conversation_id"])
            elif status in (400, 403, 404, 413, 422):
                # De cloud wil dit transcript niet (bijvoorbeeld toestemming uit): niet blijven proberen.
                log.warning("Transcriptie geweigerd door de cloud (%s); niet opnieuw verstuurd.", status)
                self.store.drop_transcript(body["conversation_id"])
            else:
                raise CloudHTTPError(status, f"Transcriptie versturen: de cloud gaf {status}.")
        return sent

    def relay_batch(self, after_seq, max_events, relay_token, ack=None) -> dict:
        """Ondertekende batch voor de telefoon (logboek via bluetooth, 8.5).

        ``after_seq`` kiest alleen welke gebeurtenissen klaargezet worden. Uit de outbox gaat pas iets
        met ``ack``: de door de cloud ondertekende bevestiging van de vorige ronde, ongewijzigd
        doorgegeven door de telefoon. Een telefoon met een relaytoken kan de outbox dus niet leegmaken
        zonder af te leveren.
        """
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
        if ack is not None:
            self._acknowledged(verify_event_ack(ack, self.trust, device_id))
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
        """Controleert en voert een opdracht uit; dezelfde ``cmd_id`` wordt hooguit één keer uitgevoerd.

        Uitgevoerde ``cmd_id``'s blijven bewaard tot de looptijd van het token plus een marge voorbij is,
        gemeten op de monotone klok. Is de klok niet gesynchroniseerd, dan weigert de Pi ook tokens
        die ouder zijn dan de oudste opdracht die hij nog onthoudt (of even oud als een vergeten opdracht).
        """
        cmd_id = token.get("cmd_id") if isinstance(token, dict) else None
        cmd_id = cmd_id if isinstance(cmd_id, str) else ""
        with self._command_lock:
            device_id = self.store.device_id()
            if not device_id:
                return _ack(cmd_id, "geweigerd", "De slingbag is niet gekoppeld.")
            clock_ok = self._clock_ok()
            try:
                verify_command(token, self.trust, device_id, self.clock(), clock_ok, self._newest_issued())
            except ProtocolError as exc:
                result = "verlopen" if exc.code == "verlopen" else "geweigerd"
                log.warning("Opdracht via %s geweigerd: %s", via, exc)
                return _ack(cmd_id, result, str(exc))
            mono = self.monotonic()
            earlier = self.store.seen_command(cmd_id, mono)
            if earlier:
                return earlier
            issued, expires = parse_utc(token["issued_at"]), parse_utc(token["expires_at"])
            if not clock_ok:
                oldest, forgotten = self.store.command_floor(mono)
                if issued <= forgotten or (oldest is not None and issued < oldest):
                    log.warning("Opdracht via %s geweigerd: ouder dan onthouden opdrachten (klok niet gelijk).", via)
                    return _ack(cmd_id, "verlopen", "Het token is ouder dan opdrachten die de slingbag al heeft "
                                                    "gezien (klok niet gesynchroniseerd).")
            self._seen_issued(issued)
            try:
                result, message = self._execute(token["command"], token["args"])
            except Exception as exc:  # een opdracht mag de koppeling nooit laten vastlopen
                log.exception("Opdracht %s mislukt", token.get("command"))
                result, message = "fout", f"Uitvoeren mislukt: {exc}"[:300]
            ack = _ack(cmd_id, result, message)
            keep = command_keep_s(issued, expires, self.clock() if clock_ok else None)
            self.store.remember_command(cmd_id, ack, issued, expires, keep, mono)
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

    def report(self, kind: str, body: dict) -> dict:
        """Ondertekende melding voor de telefoon (``settings_result``, ``command_ack`` of ``status``).

        Niet gekoppeld: het bericht zelf (er is dan niets door te geven aan de cloud).
        """
        device_id = self.store.device_id()
        if not device_id:
            return body
        return device_report(self.identity, device_id, kind, body, self.clock())

    def command_report(self, token, ack: dict) -> dict:
        """Opdrachtbevestiging voor de telefoon: alleen ondertekend als het token echt van de cloud kwam
        en voor deze slingbag is. Een verzonnen token krijgt wel antwoord, maar niets wat de cloud gelooft."""
        device_id = self.store.device_id()
        try:
            self.trust.verify(DOMAINS["command"], token)
        except SignatureError:
            return ack
        if not device_id or not isinstance(token, dict) or token.get("device_id") != device_id:
            return ack
        return self.report("command_ack", ack)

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
        self.require_pairing_mode("Setup")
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
            "api_adressen": self._allowed_bases(),
            "toegang_token": bool(self.client.access),
            "gekoppeld_op": pairing.get("gekoppeld_op") if pairing else None,
            "laatste_sync": self.store.get("laatste_sync"),
            "laatste_fout": error,
            "wachtend": self.store.pending_count() if pairing else 0,
            "laatste_seq": self.store.last_seq() if pairing else 0,
            "bevestigd_seq": int(self.store.get("ack_seq", 0)) if pairing else 0,
            "instellingen_versie": self.applied_version(),
            "instellingen_toegepast_op": self.store.get("settings_toegepast_op"),
            "koppelmodus": self.pairing_mode(),
            "ontwikkelmodus": self.developer,
            "quarantaine": len(self.store.quarantined()) if pairing else 0,
            "transcripten_delen": self.sharing_transcripts(),
            "transcripten_wachtend": self.store.transcript_count() if pairing else 0,
            "koppelmodus_tot": (local_iso(datetime.fromtimestamp(time.time() + self.pairing_mode_left()))
                                if self.pairing_mode() else None),
            "koppelmodus_reden": self._pairing_reason if self.pairing_mode() else None,
            "ontwikkelsleutels": self.trust.developer_message or None,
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
