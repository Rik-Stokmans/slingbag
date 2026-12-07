"""Web-API: HTTP/JSON-koppeling tussen de begeleidersapp en de slingbag-service (FR-07, TR-07).

Alle routes zijn alleen bereikbaar binnen het lokale netwerk of de eigen wifi van de slingbag.
"""

from __future__ import annotations

import re
import tempfile
import threading
from pathlib import Path

from flask import Flask, Response, jsonify, request, send_file, send_from_directory

from .bluetooth import MAC
from .cloud.client import CloudError
from .cloud.protocol import ProtocolError
from .config import MODELKEUZES, ONLINE_STEMMEN, ConfigError
from .geheugen import SOORTEN
from .openrouter import AIUnavailable
from .speech import SpeechUnavailable
from . import taal
from .texts import DEFAULT_TEXTS

WEB_DIR = Path(__file__).resolve().parent.parent / "web"
BUTTONS = {"groen", "geel", "blauw", "rood"}
_RECORDING_ID = re.compile(r"^[a-f0-9]{12}$")
_ITEM_ID = re.compile(r"^[a-f0-9]{8}$")
_CONVERSATION_ID = re.compile(r"^\d{8}-\d{6}$")
MAX_UPLOAD = 15 * 1024 * 1024
PAIRING_MODE_HINT = "Koppelen kan alleen in de koppelmodus. Houd op de slingbag geel en blauw samen 5 seconden vast."
# Velden over vertrouwde cloudsleutels: die bestaan niet in config.json en de lokale app kan ze niet
# zetten. Vertrouwen komt alleen uit slingbag/cloud_keys.json en het ontwikkelbestand van de dienst.
TRUST_FIELDS = ("extra_sleutels", "sleutels", "cloud_keys", "vertrouwde_sleutels", "ontwikkelsleutels")


def _trust_fields(config) -> list[str]:
    """Namen van velden over vertrouwde sleutels in een config uit de app (op het hoogste niveau en in cloud)."""
    found = []
    if isinstance(config, dict):
        found += [k for k in TRUST_FIELDS if k in config]
        cloud = config.get("cloud")
        if isinstance(cloud, dict):
            found += [f"cloud.{k}" for k in TRUST_FIELDS if k in cloud]
    return found


def _check_setup(message: dict) -> None:
    from .cloud.protocol import normalize_code

    wifi, code = message.get("wifi"), message.get("claim_code")
    if wifi is not None and (not isinstance(wifi, dict) or not isinstance(wifi.get("ssid"), str)
                             or not wifi["ssid"].strip()):
        raise ProtocolError("Vul de naam van het wifinetwerk in.")
    if code is not None:
        normalize_code(code)
    if wifi is None and code is None:
        raise ProtocolError("Vul een wifinetwerk of een koppelcode in.")


def create_app(service) -> Flask:
    app = Flask(__name__, static_folder=None)
    app.config["MAX_CONTENT_LENGTH"] = MAX_UPLOAD

    def error(message: str, status: int = 400, **extra):
        return jsonify({"fout": message, **extra}), status

    # --- app-bestanden -------------------------------------------------------------

    @app.get("/")
    def index():
        return send_from_directory(WEB_DIR, "index.html")

    @app.get("/koppelen")
    def pairing_page():
        """Koppelpagina voor de eerste installatie via de hotspot (bijvoorbeeld met een iPhone)."""
        return send_from_directory(WEB_DIR, "koppelen.html")

    @app.get("/<path:name>")
    def static_file(name: str):
        return send_from_directory(WEB_DIR, name)

    # --- status en instellingen -----------------------------------------------------

    @app.get("/api/status")
    def status():
        return jsonify(service.status())

    @app.get("/api/config")
    def get_config():
        return jsonify(service.config_store.get())

    @app.put("/api/config")
    def put_config():
        config = request.get_json(force=True)
        trust = _trust_fields(config)
        if trust:
            # Geweigerd, niet stil genegeerd: zo ziet ook een ontwikkelaar meteen dat dit niet meer kan.
            return error("Vertrouwde cloudsleutels kun je niet via de app instellen.", 422,
                         fouten=[f"{name}: niet toegestaan. Vertrouwde sleutels komen alleen uit de software "
                                 "(of het ontwikkelbestand van de dienst)." for name in trust])
        try:
            service.config_store.save(config)
        except ConfigError as exc:
            return error("De instellingen zijn niet opgeslagen.", 422, fouten=exc.errors)
        service.config_saved()
        return jsonify({"ok": True})

    @app.get("/api/standaardteksten")
    def default_texts():
        return jsonify(DEFAULT_TEXTS)

    @app.get("/api/stemmen")
    def voices():
        return jsonify(service.speech.engine.voices())

    # --- acties -----------------------------------------------------------------------

    @app.post("/api/acties/uitnodigen")
    def invite():
        activity_id = (request.get_json(silent=True) or {}).get("activiteit", "")
        ok, message = service.call(lambda: service.controller.invite(activity_id, "app"))
        return (jsonify({"ok": True, "melding": message}) if ok else error(message, 409))

    @app.post("/api/acties/stop")
    def stop():
        service.call(lambda: service.controller.stop("app"))
        return jsonify({"ok": True})

    @app.post("/api/acties/volume")
    def live_volume():
        """Volume bijstellen, ook midden in een sessie; ``volume`` (0-100) of ``stap`` (bijv. +10 of -10)."""
        data = request.get_json(silent=True) or {}
        current = service.config_store.get()["volume"]
        try:
            volume = int(data["volume"]) if "volume" in data else current + int(data.get("stap", 0))
        except (TypeError, ValueError):
            return error("Geef een volume of stap als getal.")
        return jsonify({"ok": True, "volume": service.set_volume_live(volume)})

    @app.post("/api/acties/profiel")
    def live_profile():
        profile_id = str((request.get_json(silent=True) or {}).get("profiel", ""))
        try:
            service.set_profile_live(profile_id)
        except ConfigError:
            return error("Dit gebruikersprofiel bestaat niet.", 404)
        return jsonify({"ok": True, "profiel": profile_id})

    @app.post("/api/acties/begeleiderhulp")
    def caretaker_help():
        """Markeert dat een begeleider heeft geholpen; komt bij de huidige sessie en stap in het logboek."""
        kind = str((request.get_json(silent=True) or {}).get("soort", ""))
        ok, message = service.call(lambda: service.controller.caretaker_helped(kind))
        return jsonify({"ok": True, "melding": message}) if ok else error(message)

    @app.post("/api/acties/voorbeeld")
    def preview():
        """Laat een tekst of opname horen op de slingbag zelf, zodat de begeleider het volume kan beoordelen."""
        data = request.get_json(silent=True) or {}
        config = service.config_store.get()
        item = {"tekst": data.get("tekst", ""), "opname": data.get("opname")}
        voice = data.get("stem") or taal.stem(config)
        if "volume" in data:
            service.audio.set_volume(int(data["volume"]))
        try:
            speed = float(data.get("snelheid", 1.0))
        except (TypeError, ValueError):
            speed = 1.0
        try:
            path = service.speech.resolve(item, voice, speed=speed)
        except SpeechUnavailable as exc:
            return error(str(exc), 422)
        if service.controller.state != "rust":
            return error("Wacht tot de huidige sessie klaar is.", 409)
        service.audio.play([path])
        return jsonify({"ok": True})

    # --- bluetoothspeaker ---------------------------------------------------------------

    @app.get("/api/bluetooth")
    def bluetooth_status():
        return jsonify(service.bluetooth_status())

    @app.get("/api/bluetooth/apparaten")
    def bluetooth_devices():
        control = service.audio.bluetooth.control
        return jsonify(control.devices() if control.available() else [])

    @app.post("/api/bluetooth/vergeten")
    def bluetooth_forget():
        address = str((request.get_json(silent=True) or {}).get("adres", "")).upper()
        if not MAC.match(address):
            return error("Ongeldig bluetoothadres.")
        service.bluetooth_forget(address)
        return jsonify({"ok": True, "speaker": service.config_store.get()["speaker"]})

    @app.post("/api/bluetooth/zoeken")
    def bluetooth_scan():
        control = service.audio.bluetooth.control
        if not control.available():
            return error("Bluetooth is niet geïnstalleerd op de slingbag. Werk de software bij.", 422)
        return jsonify(control.scan())

    @app.post("/api/bluetooth/koppelen")
    def bluetooth_pair():
        data = request.get_json(silent=True) or {}
        address = str(data.get("adres", "")).upper()
        if not MAC.match(address):
            return error("Ongeldig bluetoothadres.")
        ok, message = service.bluetooth_pair(address, str(data.get("naam", "")))
        if not ok:
            return error(message, 422)
        return jsonify({"ok": True, "melding": message, "speaker": service.config_store.get()["speaker"]})

    @app.post("/api/knop/<color>")
    def button(color: str):
        if color not in BUTTONS:
            return error("Onbekende knop.", 404)
        service.press(color)
        return jsonify({"ok": True})

    # --- opnames ----------------------------------------------------------------------

    @app.post("/api/opnames")
    def upload_recording():
        upload = request.files.get("bestand")
        if upload is None or not upload.filename:
            return error("Kies een audiobestand.")
        suffix = Path(upload.filename).suffix[:8] or ".audio"
        with tempfile.NamedTemporaryFile(suffix=suffix) as tmp:
            upload.save(tmp.name)
            try:
                result = service.speech.import_recording(Path(tmp.name))
            except SpeechUnavailable as exc:
                return error(str(exc), 422)
        return jsonify(result)

    @app.get("/api/opnames/<recording_id>")
    def get_recording(recording_id: str):
        path = service.speech.recording_path(recording_id)
        if not _RECORDING_ID.match(recording_id) or not path.exists():
            return error("Opname niet gevonden.", 404)
        return send_file(path, mimetype="audio/wav")

    # --- hulpknop -----------------------------------------------------------------------

    def body() -> dict:
        data = request.get_json(silent=True)
        return data if isinstance(data, dict) else {}

    @app.get("/api/hulp/opties")
    def help_options():
        return jsonify({"online_stemmen": ONLINE_STEMMEN, "soorten": list(SOORTEN), "modellen": MODELKEUZES})

    @app.get("/api/hulp/sleutel")
    def key_status():
        return jsonify(service.keys.summary())

    @app.put("/api/hulp/sleutel")
    def set_key():
        key = str(body().get("sleutel", "")).strip()
        if key and not re.match(r"^sk-or-[A-Za-z0-9_-]{20,200}$", key):
            return error("Dit lijkt geen OpenRouter-sleutel (die begint met sk-or-).")
        service.keys.set(key)
        return jsonify(service.keys.summary())

    @app.post("/api/hulp/test")
    def test_connection():
        try:
            return jsonify({"ok": True, **service.ai.check()})
        except AIUnavailable as exc:
            return error(str(exc), 502)

    @app.post("/api/hulp/start")
    def start_help():
        ok, message = service.call(lambda: service.controller.start_help("app"))
        return jsonify({"ok": True, "melding": message}) if ok else error(message, 409)

    @app.post("/api/hulp/zeg")
    def say():
        text = str(body().get("tekst", ""))[:500]
        if not service.assistant.say_text(text):
            return error("Er loopt geen hulpgesprek.", 409)
        return jsonify({"ok": True})

    @app.post("/api/hulp/stemtest")
    def voice_test():
        if service.controller.state != "rust":
            return error("Wacht tot de huidige sessie klaar is.", 409)
        config = service.config_store.get()
        name = config["hulpknop"]["gebruiker"].get("naam") or ""
        if taal.is_engels(config):
            text = f"Hello{' ' + name if name else ''}, this is how I sound when you press the blue button."
        else:
            text = f"Hallo{' ' + name if name else ''}, zo klink ik als je op de blauwe knop drukt."
        service.assistant.announce(text)
        return jsonify({"ok": True, "stem": service.voice.mode()})

    @app.post("/api/hulp/pushtest")
    def push_test():
        if not service.notifier.push_enabled():
            return error("Zet de pushmelding aan, vul een onderwerp in en sla eerst op.")
        ok = service.notifier.send(False, wait=True)
        return jsonify({"ok": True}) if ok else error("De pushmelding kon niet worden verstuurd.", 502)

    @app.get("/api/hulp/herinneringen")
    def memories():
        return jsonify(service.memory.memories())

    @app.post("/api/hulp/herinneringen")
    def add_memory():
        data = body()
        try:
            return jsonify(service.memory.add_memory(data.get("tekst", ""), data.get("soort", "overig")))
        except ValueError as exc:
            return error(str(exc))

    @app.put("/api/hulp/herinneringen/<memory_id>")
    def update_memory(memory_id: str):
        data = body()
        try:
            item = service.memory.update_memory(memory_id, data.get("tekst", ""), data.get("soort"))
        except ValueError as exc:
            return error(str(exc))
        return jsonify(item) if item else error("Herinnering niet gevonden.", 404)

    @app.delete("/api/hulp/herinneringen/<memory_id>")
    def delete_memory(memory_id: str):
        if not _ITEM_ID.match(memory_id) or not service.memory.delete_memory(memory_id):
            return error("Herinnering niet gevonden.", 404)
        return jsonify({"ok": True})

    @app.delete("/api/hulp/herinneringen")
    def clear_memories():
        service.memory.clear_memories()
        return jsonify({"ok": True})

    @app.get("/api/hulp/hulpvragen")
    def help_requests():
        return jsonify(service.memory.help_requests()[::-1])

    @app.post("/api/hulp/hulpvragen/<request_id>")
    def respond(request_id: str):
        data = body()
        message = str(data.get("bericht") or "").strip()[:200] or None
        try:
            item = service.caretaker_reply(request_id, data.get("status", "gezien"), message)
        except ValueError as exc:
            return error(str(exc))
        return jsonify(item) if item else error("Hulpvraag niet gevonden.", 404)

    @app.get("/api/hulp/gesprekken")
    def conversations():
        return jsonify(service.memory.conversations())

    @app.get("/api/hulp/gesprekken/<conversation_id>")
    def conversation(conversation_id: str):
        item = service.memory.conversation(conversation_id) if _CONVERSATION_ID.match(conversation_id) else None
        return jsonify(item) if item else error("Gesprek niet gevonden.", 404)

    @app.delete("/api/hulp/gesprekken")
    def clear_conversations():
        service.memory.clear_conversations()
        return jsonify({"ok": True})

    @app.get("/api/hulp/samenvattingen")
    def summaries():
        return jsonify(service.memory.summaries()[::-1])

    @app.delete("/api/hulp/samenvattingen")
    def clear_summaries():
        service.memory.clear_summaries()
        return jsonify({"ok": True})

    @app.get("/api/hulp/kosten")
    def costs():
        """Kosten en snelheid van de hulpknop: totalen per dag en de laatste aanroepen."""
        return jsonify({"dagen": service.costs.daily_totals(), "recent": service.costs.recent(20)})

    @app.delete("/api/hulp/kosten")
    def clear_costs():
        service.costs.clear()
        return jsonify({"ok": True})

    # --- logboek ----------------------------------------------------------------------

    @app.get("/api/logboek")
    def logbook():
        return jsonify(service.logbook.tail(int(request.args.get("aantal", 50))))

    @app.get("/api/logboek.csv")
    def logbook_csv():
        return Response(service.logbook.read_csv(), mimetype="text/csv",
                        headers={"Content-Disposition": "attachment; filename=slingbag-logboek.csv"})

    @app.delete("/api/logboek")
    def clear_logbook():
        service.logbook.clear()
        return jsonify({"ok": True})

    # --- cloud ------------------------------------------------------------------------

    def cloud_overview_json() -> dict:
        # Koppelmodus starten kan alleen op de slingbag zelf; in de simulatie (zonder knoppen) ook via de app.
        return {**service.cloud.overview(), "koppelmodus_via_app": bool(service.panel.simulated)}

    @app.get("/api/cloud")
    def cloud_overview():
        return jsonify(cloud_overview_json())

    @app.post("/api/cloud/koppelen")
    def cloud_pair():
        """Koppelen met een koppelcode. Dezelfde regels als de hotspotpagina en bluetooth: alleen in
        koppelmodus, niet als de slingbag al gekoppeld is, en alleen met een vertrouwd cloudadres."""
        if not service.cloud.pairing_mode():
            return error(PAIRING_MODE_HINT, 403)
        if service.cloud.paired():
            return error("De slingbag is al gekoppeld. Ontkoppel eerst.", 409)
        data = body()
        address = str(data.get("api_adres") or "").strip() or None
        try:
            service.cloud.check_api_base(address)
            service.cloud.pair(str(data.get("code", "")), address)
        except ProtocolError as exc:
            status = {"niet_toegestaan": 403, "al_gekoppeld": 409}.get(exc.code, 422)
            return error(str(exc), status)
        except CloudError as exc:
            return error(str(exc), 502)
        return jsonify(cloud_overview_json())

    @app.post("/api/cloud/ontkoppelen")
    def cloud_unpair():
        """Ontkoppelen kan alleen in koppelmodus (dezelfde controle als koppelen), zodat iemand op het
        netwerk de slingbag niet kan ontkoppelen en daarna aan een eigen cloud koppelen. Heeft de cloud
        de slingbag al ingetrokken, dan mag opruimen ook zonder koppelmodus."""
        try:
            told = service.cloud.unpair()
        except ProtocolError as exc:
            return error(str(exc), 403)
        return jsonify({**cloud_overview_json(), "cloud_ingelicht": told})

    @app.post("/api/cloud/sync")
    def cloud_sync():
        if not service.cloud.paired():
            return error("De slingbag is niet gekoppeld.", 409)
        service.cloud.sync_now()
        return jsonify({"ok": True})

    @app.post("/api/cloud/koppelmodus")
    def cloud_pairing_mode():
        """Alleen in de simulatie: op een echte slingbag start de koppelmodus met het knopgebaar
        (geel en blauw 5 seconden), zodat iemand op het netwerk de slingbag niet kan overnemen."""
        if not service.panel.simulated:
            return error("De koppelmodus start je op de slingbag zelf: houd geel en blauw samen 5 seconden vast.",
                         403)
        service.cloud.start_pairing_mode()
        return jsonify(cloud_overview_json())

    @app.get("/api/cloud/setup")
    def cloud_setup_state():
        return jsonify({**service.cloud.setup_state(), "koppelmodus": service.cloud.pairing_mode(),
                        "gekoppeld": service.cloud.paired(), "naam": service.cloud.identity.ble_name})

    @app.post("/api/cloud/setup")
    def cloud_setup():
        """Hetzelfde setupbericht als via bluetooth, maar dan vanaf de koppelpagina (hotspot)."""
        message = {"t": "setup", "wifi": None, "claim_code": None, **body()}
        if not service.cloud.pairing_mode():
            return error(PAIRING_MODE_HINT, 403)
        if message.get("claim_code") is not None and service.cloud.paired():
            return error("De slingbag is al gekoppeld. Ontkoppel eerst.", 409)

        def run():
            try:
                service.cloud.handle_setup(message, relay=False)
            except ProtocolError as exc:
                service.cloud.setup_stage("koppelen_fout", str(exc))

        # Eerst de vorm controleren (zonder iets te doen), daarna op de achtergrond verbinden en koppelen.
        try:
            _check_setup(message)
        except ProtocolError as exc:
            return error(str(exc), 422)
        threading.Thread(target=run, name="cloud-setup", daemon=True).start()
        return jsonify({"ok": True}), 202

    # --- systeem ----------------------------------------------------------------------

    @app.post("/api/systeem/afsluiten")
    def shutdown():
        service.shutdown()
        return jsonify({"ok": True, "simulatie": service.panel.simulated})

    @app.post("/api/systeem/klok")
    def set_clock():
        epoch_ms = (request.get_json(silent=True) or {}).get("tijd_ms")
        if not isinstance(epoch_ms, (int, float)):
            return error("Geef de tijd van de telefoon mee.")
        return jsonify({"gelijkgezet": service.set_clock(epoch_ms / 1000)})

    @app.after_request
    def no_cache(response):
        # De app moet altijd de actuele status en bestanden tonen.
        response.headers["Cache-Control"] = "no-store"
        return response

    return app
