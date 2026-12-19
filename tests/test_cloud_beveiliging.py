"""Beveiliging van de cloudkoppeling op de Pi (bevindingen uit de beveiligingsreview, 0.6.0).

Koppelen alleen in koppelmodus en met een vertrouwd adres (via elke route), ondertekende meldingen
via de telefoon, geen namen in de outbox, herhaalde opdrachten zonder gesynchroniseerde klok, de
AI-gateway als standaard met terugval, transcripties alleen met toestemming, wifi via stdin,
ontkoppelen bij de cloud melden en quarantaine voor geweigerde gebeurtenissen.

Alles tegen de nepcloud uit ``cloud_fake.py``: geen netwerk, geen echte AI-aanroepen.
"""

import copy
import json
import subprocess
from datetime import datetime

import pytest

from slingbag.cloud.ble import COMMAND, SETUP, STATUS, BleGatt
from slingbag.cloud.gateway import AIRouter, CloudAIClient, GatewayUnreachable
from slingbag.cloud.protocol import ProtocolError
from slingbag.cloud.store import COMMAND_MARGIN_S, COMMAND_MEMORY_S
from slingbag.cloud.sync import REJECT_LIMIT, WifiManager
from slingbag.openrouter import AIUnavailable, ChatResult

from cloud_fake import BASE, TRUSTED, FakeCloud
from test_cloud_sync import PAYLOAD, Engine, Phone, Runner
from test_hulpknop import wait_until

EVIL = "https://kwaadaardig.example"


@pytest.fixture
def make(tmp_path):
    """Maakt een service met nepcloud. ``bases`` is de vertrouwde lijst uit de release (cloud_keys.json)."""
    from slingbag.service import SlingbagService

    services = []

    def build(name="pi", bases=(BASE,), developer=False, clock_synced=lambda: True, clock=None, monotonic=None,
              cloud_clock=None):
        root = tmp_path / name
        root.mkdir()
        release = root / "cloud_keys.json"
        release.write_text(json.dumps({"keys": TRUSTED, "api_bases": list(bases)}))
        cloud = FakeCloud(**({"clock": cloud_clock} if cloud_clock else {}))
        runner = Runner()
        options = {"clock_synced": clock_synced, "wifi": WifiManager(runner), "developer": developer,
                   "release_keys": release}
        if clock:
            options["clock"] = clock
        if monotonic:
            options["monotonic"] = monotonic
        service = SlingbagService(root / "data", root / "stemmen", simulate=True, cloud_transport=cloud,
                                  cloud_options=options)
        service.speech.engine = Engine()
        service.audio.play = lambda *a, **k: None
        service.audio.set_volume = lambda v: None
        service.start(cloud=False)
        services.append(service)

        class Env:
            pass

        e = Env()
        e.service, e.cloud, e.sync, e.runner = service, cloud, service.cloud, runner
        from slingbag.api import create_app
        e.http = create_app(service).test_client()
        return e

    yield build
    for service in services:
        service.close()


def evil_requests(env) -> list[str]:
    return [url for url in env.cloud.urls if url.startswith(EVIL)]


def set_config(env, change) -> None:
    """Zoals de lokale app: GET /api/config, aanpassen, PUT /api/config."""
    config = env.http.get("/api/config").get_json()
    change(config)
    assert env.http.put("/api/config", json=config).status_code == 200


# --- 1. koppelen: koppelmodus, niet al gekoppeld, alleen vertrouwde adressen ------------------------

def test_lokale_app_koppelen_vereist_koppelmodus_en_eerst_ontkoppelen(make):
    env = make()
    ok = env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"})
    assert ok.status_code == 200 and ok.get_json()["gekoppeld"] and ok.get_json()["api_adres"] == BASE
    device_id = env.sync.store.device_id()
    env.cloud.codes.add("AAAABBBB")
    # Gekoppeld en geen koppelmodus: 403, zoals de hotspotpagina.
    again = env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB"})
    assert again.status_code == 403 and "koppelmodus" in again.get_json()["fout"]
    # Koppelmodus met het knopgebaar, maar nog gekoppeld: eerst ontkoppelen.
    env.service.pairing_gesture()
    again = env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB"})
    assert again.status_code == 409 and "Ontkoppel" in again.get_json()["fout"]
    assert env.sync.store.device_id() == device_id and "AAAABBBB" in env.cloud.codes
    # Ook rechtstreeks in CloudSync (de route van bluetooth en de hotspot) geweigerd.
    with pytest.raises(ProtocolError) as exc:
        env.sync.pair("AAAA-BBBB")
    assert exc.value.code == "al_gekoppeld"
    # Ontkoppelen kan in de koppelmodus van het knopgebaar; daarna kan opnieuw koppelen.
    env.http.post("/api/cloud/ontkoppelen")
    assert env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB"}).status_code == 200


def test_lokale_app_kan_geen_eigen_cloudadres_opgeven(make):
    env = make(bases=())
    # Wat de lokale app wel kan: het adres in de instellingen zetten. Zonder ontwikkelmodus telt dat niet.
    set_config(env, lambda c: c["cloud"].update(api_adres=EVIL))
    response = env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"})
    assert response.status_code == 403 and not env.sync.paired()
    response = env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X", "api_adres": EVIL})
    assert response.status_code == 403 and "vertrouwde lijst" in response.get_json()["fout"]
    assert evil_requests(env) == [] and env.cloud.urls == []
    assert env.sync.overview()["api_adres"] == "" and env.sync.overview()["ontwikkelmodus"] is False

    trusted = make("vertrouwd")
    response = trusted.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X", "api_adres": EVIL})
    assert response.status_code == 403 and evil_requests(trusted) == []
    response = trusted.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X", "api_adres": BASE + "/"})
    assert response.status_code == 200 and trusted.sync.store.pairing()["api_base"] == BASE


def test_ontwikkeladres_alleen_met_de_vlag_van_de_dienst(make, monkeypatch):
    from slingbag.__main__ import parse_args

    dev = make(bases=(), developer=True)
    set_config(dev, lambda c: c["cloud"].update(api_adres=BASE))
    assert dev.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"}).status_code == 200
    assert dev.sync.overview()["ontwikkelmodus"] is True
    # De lokale app kan de ontwikkelmodus niet aanzetten: er is geen instelling voor.
    plain = make("gewoon", bases=())
    set_config(plain, lambda c: (c["cloud"].update(api_adres=BASE, ontwikkelen=True),
                                 c.update(cloud_ontwikkelen=True, developer=True)))
    assert plain.sync.developer is False
    assert plain.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"}).status_code == 403
    # Alleen de opdrachtregel of de omgeving van de dienst.
    monkeypatch.delenv("SLINGBAG_CLOUD_ONTWIKKELEN", raising=False)
    assert parse_args([]).cloud_ontwikkelen is False
    assert parse_args(["--cloud-ontwikkelen"]).cloud_ontwikkelen is True
    monkeypatch.setenv("SLINGBAG_CLOUD_ONTWIKKELEN", "1")
    assert parse_args([]).cloud_ontwikkelen is True


def test_koppelantwoord_voegt_geen_adres_toe_aan_de_vertrouwde_lijst(make):
    env = make()
    result = env.cloud.claim_result(env.sync.identity.public_key_b64)
    result["api_base"] = EVIL
    pairing = env.sync._finish_pairing(result, BASE)
    assert pairing["api_base"] == BASE
    assert EVIL not in env.sync._allowed_bases() and env.sync._allowed_bases() == [BASE]


def test_hotspotpagina_volgt_dezelfde_regels(make):
    env = make()
    assert env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"}).status_code == 200
    env.cloud.codes.add("AAAABBBB")
    assert env.http.post("/api/cloud/setup", json={"claim_code": "AAAA-BBBB"}).status_code == 403
    env.service.pairing_gesture()
    assert env.http.post("/api/cloud/setup", json={"claim_code": "AAAA-BBBB"}).status_code == 409
    # Alleen wifi wijzigen mag in koppelmodus wel.
    assert env.http.post("/api/cloud/setup", json={"wifi": {"ssid": "Thuis", "password": "wachtwoord1"}}) \
        .status_code == 202
    assert wait_until(lambda: env.http.get("/api/cloud/setup").get_json()["stage"] == "wifi_ok")
    assert wait_until(lambda: not env.sync._setup_busy.locked())
    # En ook als iemand het verzoek rechtstreeks aan CloudSync geeft: niet opnieuw koppelen.
    env.sync.handle_setup({"t": "setup", "wifi": None, "claim_code": "AAAA-BBBB"})
    assert env.sync.setup_state()["stage"] == "koppelen_fout" and "AAAABBBB" in env.cloud.codes

    other = make("hotspot", bases=())
    set_config(other, lambda c: c["cloud"].update(api_adres=EVIL))
    assert other.http.post("/api/cloud/setup", json={"claim_code": "K7QM-4R9X"}).status_code == 202
    assert wait_until(lambda: other.http.get("/api/cloud/setup").get_json()["stage"] == "koppelen_fout")
    assert not other.sync.paired() and evil_requests(other) == []


def test_bluetooth_setup_volgt_dezelfde_regels(make):
    env = make()
    phone = Phone(BleGatt(env.sync, threaded=False, sleep=lambda s: None))
    phone.write(SETUP, {"t": "setup", "wifi": None, "claim_code": "K7QM-4R9X"})
    assert phone.messages[-1]["stage"] == "gekoppeld"
    device_id = env.sync.store.device_id()
    env.cloud.codes.add("AAAABBBB")
    env.service.pairing_gesture()
    phone.write(SETUP, {"t": "setup", "wifi": None, "claim_code": "AAAA-BBBB"})
    assert phone.messages[-1]["stage"] == "koppelen_fout" and "gekoppeld" in phone.messages[-1]["message"]
    assert env.sync.store.device_id() == device_id and "AAAABBBB" in env.cloud.codes
    # Een koppelantwoord via de telefoon terwijl de slingbag gekoppeld is: geweigerd.
    env.sync._pending_relay_claim = True
    phone.write(SETUP, {"t": "claim_result", "result": env.cloud.claim_result(env.sync.identity.public_key_b64)})
    assert phone.messages[-1]["stage"] == "koppelen_fout" and env.sync.store.device_id() == device_id

    untrusted = make("bluetooth", bases=())
    set_config(untrusted, lambda c: c["cloud"].update(api_adres=EVIL))
    phone = Phone(BleGatt(untrusted.sync, threaded=False, sleep=lambda s: None))
    phone.write(SETUP, {"t": "setup", "wifi": None, "claim_code": "K7QM-4R9X"})
    assert phone.messages[-1]["stage"] == "koppelen_fout" and not untrusted.sync.paired()
    assert evil_requests(untrusted) == [] and untrusted.cloud.urls == []


def test_bluetooth_koppelantwoord_zonder_internet_neemt_geen_vreemd_adres_over(make):
    env = make()
    env.cloud.offline = True
    phone = Phone(BleGatt(env.sync, threaded=False, sleep=lambda s: None))
    phone.write(SETUP, {"t": "setup", "wifi": None, "claim_code": "K7QM-4R9X"})
    assert phone.messages[-1]["stage"] == "claim_relay"
    env.cloud.offline = False
    result = env.cloud.claim_result(env.sync.identity.public_key_b64)
    result["api_base"] = EVIL
    phone.write(SETUP, {"t": "claim_result", "result": result})
    assert phone.messages[-1]["stage"] == "gekoppeld" and env.sync.store.pairing()["api_base"] == BASE
    assert EVIL not in env.sync._allowed_bases()


def test_koppelmodus_alleen_met_het_knopgebaar(make):
    env = make()
    env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"})
    env.service.panel.simulated = False  # een echte slingbag met knoppen
    response = env.http.post("/api/cloud/koppelmodus")
    assert response.status_code == 403 and "geel en blauw" in response.get_json()["fout"]
    assert not env.sync.pairing_mode() and env.http.get("/api/cloud").get_json()["koppelmodus_via_app"] is False
    env.service.pairing_gesture()
    assert env.sync.pairing_mode()
    env.service.panel.simulated = True  # simulatie zonder knoppen: dan wel via de app
    assert env.http.post("/api/cloud/koppelmodus").status_code == 200


# --- 2. ondertekende meldingen via de telefoon -------------------------------------------------------

def test_vervalste_opdracht_krijgt_geen_ondertekende_bevestiging(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    phone = Phone(BleGatt(env.sync, threaded=False, sleep=lambda s: None))
    forged = dict(env.cloud.command(device_id, "volume", {"volume": 5}))
    forged["args"] = {"volume": 100}
    phone.write(COMMAND, forged)
    assert phone.messages[-1]["t"] == "ack" and phone.messages[-1]["result"] == "geweigerd"
    assert "signature" not in phone.messages[-1]
    other = env.cloud.command("00000000-0000-4000-8000-000000000000", "stop", {})
    phone.write(COMMAND, other)
    assert "signature" not in phone.messages[-1]
    # Een echt maar verlopen token wordt wel ondertekend gemeld (de cloud mag weten dat het niet lukte).
    old = env.cloud.command(device_id, "stop", {}, issued=env.cloud.clock() - 3600)
    phone.write(COMMAND, old)
    assert env.cloud.verify_report(phone.messages[-1], "command_ack")["result"] == "verlopen"
    # Een gewijzigde melding klopt niet meer.
    report = copy.deepcopy(phone.messages[-1])
    report["body"]["result"] = "ok"
    with pytest.raises(AssertionError):
        env.cloud.verify_report(report, "command_ack")


def test_status_zonder_koppeling_is_niet_ondertekend(make):
    env = make()
    phone = Phone(BleGatt(env.sync, threaded=False, sleep=lambda s: None))
    status = phone.read(STATUS)
    assert status["t"] == "status" and "signature" not in status


# --- 3. geen namen in de outbox ----------------------------------------------------------------------

def test_namen_gaan_nooit_mee_in_de_toelichting(make):
    env = make()
    set_config(env, lambda c: (c["hulpknop"]["gebruiker"].update(naam="Ans Peters"),
                               c["hulpknop"]["begeleider"].update(naam="Anna de Vries")))
    env.sync.pair("K7QM-4R9X")
    env.service.logbook.write(datetime.now(), "", "bericht_voorgelezen", "rust",
                              detail="Bericht van Anna de Vries voor Ans: Anna komt om drie uur.")
    events = env.sync.store.pending()
    detail = [e["detail"] for e in events if e["type"] == "bericht_voorgelezen"][0]
    assert detail == "Bericht van de begeleider voor de gebruiker: de begeleider komt om drie uur."
    outbox = json.dumps(events, ensure_ascii=False)
    assert "Anna" not in outbox and "Ans" not in outbox and "Peters" not in outbox


# --- 4. herhaalde opdrachten zonder gesynchroniseerde klok ------------------------------------------

def test_herhaling_zonder_klok_op_de_monotone_klok(make):
    cloud_now = [1_800_000_000.0]
    pi_wall = [cloud_now[0]]
    mono = [500.0]
    synced = [False]
    env = make(clock_synced=lambda: synced[0], clock=lambda: pi_wall[0], monotonic=lambda: mono[0],
               cloud_clock=lambda: cloud_now[0])
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    store = env.service.config_store
    first = env.cloud.command(device_id, "volume", {"volume": 40})
    assert env.sync.handle_command(first, "websocket")["result"] == "ok"
    store.update(lambda c: c.update(volume=70))
    assert env.sync.handle_command(first, "bluetooth")["result"] == "ok" and store.get()["volume"] == 70
    # De wandklok springt twee uur vooruit (bijvoorbeeld de telefoon zet de klok): het token blijft onthouden.
    pi_wall[0] += 7200
    assert env.sync.handle_command(first, "bluetooth")["result"] == "ok" and store.get()["volume"] == 70
    # Op de monotone klok is de bewaartijd voorbij: vergeten, maar een herhaling wordt toch geweigerd.
    mono[0] += max(COMMAND_MEMORY_S, 60 + COMMAND_MARGIN_S) + 1
    replay = env.sync.handle_command(first, "bluetooth")
    assert replay["result"] == "verlopen" and store.get()["volume"] == 70
    # Een nieuwe opdracht gaat gewoon.
    cloud_now[0] += 60
    second = env.cloud.command(device_id, "volume", {"volume": 30})
    assert env.sync.handle_command(second, "websocket")["result"] == "ok" and store.get()["volume"] == 30
    # Ouder dan de oudste opdracht die de Pi nog onthoudt: geweigerd (ook al is het binnen 10 minuten).
    older = env.cloud.command(device_id, "volume", {"volume": 90}, issued=cloud_now[0] - 30)
    result = env.sync.handle_command(older, "bluetooth")
    assert result["result"] == "verlopen" and store.get()["volume"] == 30
    # Met een gesynchroniseerde klok geldt gewoon het tijdvenster van het token.
    synced[0] = True
    pi_wall[0] = cloud_now[0]
    assert env.sync.handle_command(older, "websocket")["result"] == "ok" and store.get()["volume"] == 90


def test_herhaling_na_herstart_zonder_klok(make):
    mono = [100.0]
    env = make(clock_synced=lambda: False, monotonic=lambda: mono[0])
    env.sync.pair("K7QM-4R9X")
    token = env.cloud.command(env.sync.store.device_id(), "volume", {"volume": 45})
    assert env.sync.handle_command(token, "websocket")["result"] == "ok"
    # Een nieuwe run (herstart): de monotone klok begint opnieuw, het token blijft onthouden.
    from slingbag.cloud.store import CloudStore
    env.sync.store.close()
    env.sync.store = CloudStore(env.service.data_dir)
    mono[0] = 1.0
    env.service.config_store.update(lambda c: c.update(volume=70))
    assert env.sync.handle_command(token, "bluetooth")["result"] == "ok"
    assert env.service.config_store.get()["volume"] == 70


# --- 5. AI-gateway als standaard, met terugval -------------------------------------------------------

class _Direct:
    on_usage = None

    def __init__(self, key=True):
        self.key = key
        self.calls = []

    def available(self):
        return self.key

    def transcribe(self, wav, language="nl"):
        self.calls.append("transcribe")
        return "rechtstreeks"

    def speech(self, text):
        self.calls.append("speech")
        return b"direct"

    def chat(self, messages, **kwargs):
        self.calls.append("chat")
        return "direct"

    def chat_stream(self, messages, tools=None, on_text=None, should_stop=None, max_tokens=1000, meta=None):
        self.calls.append("chat_stream")
        if on_text:
            on_text("Rechtstreeks.")
        return ChatResult(text="Rechtstreeks.", tool_calls=[], usage={})

    def prewarm(self, messages, tools=None):
        return {}


class _Gateway:
    def __init__(self, error=GatewayUnreachable("weg"), speak_first=False):
        self.error = error
        self.speak_first = speak_first
        self.calls = []

    def available(self):
        return True

    def _fail(self, name):
        self.calls.append(name)
        raise self.error

    def transcribe(self, wav, language="nl"):
        self._fail("transcribe")

    def speech(self, text):
        self._fail("speech")

    def chat(self, messages, **kwargs):
        self._fail("chat")

    def chat_stream(self, messages, tools=None, on_text=None, **kwargs):
        if self.speak_first and on_text:
            on_text("Het is ")
        self._fail("chat_stream")


def test_router_valt_terug_op_de_eigen_sleutel_als_de_gateway_wegvalt():
    now = [0.0]
    direct, gateway = _Direct(), _Gateway()
    router = AIRouter(direct, gateway, lambda: True, monotonic=lambda: now[0])
    assert router.route() == "cloud"
    assert router.transcribe(b"RIFF") == "rechtstreeks" and gateway.calls == ["transcribe"]
    # De volgende minuut meteen rechtstreeks, zonder opnieuw op de gateway te wachten.
    assert router.route() == "direct" and router.speech("x") == b"direct" and gateway.calls == ["transcribe"]
    now[0] = 61
    assert router.route() == "cloud"
    texts = []
    assert router.chat_stream([], None, on_text=texts.append).text == "Rechtstreeks."
    assert texts == ["Rechtstreeks."] and gateway.calls[-1] == "chat_stream"


def test_router_zonder_eigen_sleutel_geeft_de_fout_door():
    router = AIRouter(_Direct(key=False), _Gateway(), lambda: True)
    with pytest.raises(GatewayUnreachable):
        router.transcribe(b"RIFF")  # de assistent valt dan terug op een mens
    # Een gewone fout van de gateway (bijvoorbeeld 400) is geen reden om rechtstreeks te gaan.
    router = AIRouter(_Direct(), _Gateway(error=AIUnavailable("400")), lambda: True)
    with pytest.raises(AIUnavailable):
        router.chat([])
    # Al iets uitgesproken: niet opnieuw beginnen via de andere route.
    direct = _Direct()
    router = AIRouter(direct, _Gateway(speak_first=True), lambda: True)
    with pytest.raises(GatewayUnreachable):
        router.chat_stream([], None, on_text=lambda chunk: None)
    assert direct.calls == []


def test_gateway_fouten_worden_onbereikbaar_of_gewoon_een_fout(make):
    from slingbag.cloud.client import HttpResponse

    env = make()
    env.sync.pair("K7QM-4R9X")
    gateway = CloudAIClient(env.sync.client, env.sync.paired)
    for status, unreachable in ((503, True), (500, True), (429, True), (400, False), (422, False)):
        env.cloud._post_v1_device_ai_transcribe = (
            lambda data, device_id, query, stream, s=status: HttpResponse(s, {}, b""))
        with pytest.raises(AIUnavailable) as exc:
            gateway.transcribe(b"RIFF")
        assert isinstance(exc.value, GatewayUnreachable) is unreachable, status
    env.cloud.offline = True
    with pytest.raises(GatewayUnreachable):
        gateway.speech("Hallo")


def test_gekoppeld_standaard_via_de_cloud_en_terugval_in_de_service(make):
    env = make()
    service = env.service
    assert service.ai.route() == "direct"  # niet gekoppeld
    env.sync.pair("K7QM-4R9X")
    assert service.ai.route() == "cloud"
    assert service.ai.transcribe(b"RIFF") == "Hoe laat is het?"
    # Gateway onbereikbaar en een eigen sleutel: rechtstreeks (nep, geen echte aanroep).
    env.cloud.offline = True
    service.openrouter.available = lambda: True
    service.openrouter.transcribe = lambda wav, language="nl": "via de eigen sleutel"
    assert service.ai.transcribe(b"RIFF") == "via de eigen sleutel"
    # Zonder eigen sleutel: de fout gaat door naar de assistent (terugval naar een mens).
    service.ai._cloud_paused_until = 0
    service.openrouter.available = lambda: False
    with pytest.raises(AIUnavailable):
        service.ai.transcribe(b"RIFF")
    assert service.config_store.get()["cloud"]["hulpknop_via_cloud"] is True


# --- 7. transcripties alleen met toestemming ---------------------------------------------------------

TURNS = [{"rol": "assistent", "tekst": "Hallo Ans, waarmee kan ik helpen?", "tijd": "x"},
         {"rol": "gebruiker", "tekst": "Welke dag is het?", "tijd": "x"},
         {"rol": "assistent", "tekst": "Het is maandag.", "tijd": "x"}]


def _publish(env, share):
    payload = copy.deepcopy(PAYLOAD)
    if share is not None:
        payload["transcripten_delen"] = share
    env.cloud.publish(env.sync.store.device_id(), payload)
    env.sync.sync_now()
    env.sync.cycle()


def test_transcriptie_alleen_als_het_pakket_het_toestaat(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    # Standaard uit: nooit klaargezet of verstuurd.
    assert env.sync.queue_transcript(TURNS, datetime(2026, 11, 30, 14, 0)) is False
    _publish(env, None)
    assert env.sync.queue_transcript(TURNS, datetime(2026, 11, 30, 14, 0)) is False
    assert env.cloud.transcripts == [] and "transcripten_delen" not in env.service.config_store.get()
    # De organisatie zet het voor deze cliënt aan.
    _publish(env, True)
    assert env.sync.sharing_transcripts() and env.sync.overview()["transcripten_delen"] is True
    assert env.sync.queue_transcript(TURNS, datetime(2026, 11, 30, 14, 0)) is True
    env.sync.cycle()
    assert len(env.cloud.transcripts) == 1
    sent = env.cloud.transcripts[0]
    assert sent["started_at"].startswith("2026-11-30T14:00:00") and len(sent["conversation_id"]) == 36
    assert sent["turns"] == [{"role": "assistent", "text": "Hallo Ans, waarmee kan ik helpen?"},
                             {"role": "gebruiker", "text": "Welke dag is het?"},
                             {"role": "assistent", "text": "Het is maandag."}]
    assert env.sync.store.transcript_count() == 0
    # Nooit in het logboek, de outbox met gebeurtenissen of via bluetooth.
    assert "Welke dag" not in (env.service.data_dir / "logboek.csv").read_text()
    assert "Welke dag" not in json.dumps(env.sync.store.pending(), ensure_ascii=False)
    assert all("Welke dag" not in json.dumps(b, ensure_ascii=False) for b in env.cloud.batches)
    assert "transcripten_delen" not in env.service.config_store.get()


def test_transcriptie_toestemming_ingetrokken_en_niet_lokaal_aan_te_zetten(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    set_config(env, lambda c: c.update(transcripten_delen=True))  # de lokale app kan dit niet aanzetten
    assert env.sync.queue_transcript(TURNS, None) is False
    _publish(env, True)
    env.cloud.offline = True
    assert env.sync.queue_transcript(TURNS, None) is True and env.sync.store.transcript_count() == 1
    env.cloud.offline = False
    # Een nieuw pakket zonder toestemming: wat nog wachtte gaat niet meer weg.
    env.cloud.publish(env.sync.store.device_id(), copy.deepcopy(PAYLOAD))
    env.sync.sync_now()
    env.sync.cycle()
    assert env.sync.store.transcript_count() == 0 and env.cloud.transcripts == []
    # Alleen precies true telt.
    _publish(env, "ja")
    assert env.sync.sharing_transcripts() is False


def test_transcriptie_geweigerd_door_de_cloud_wordt_niet_herhaald(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    _publish(env, True)
    env.cloud.transcript_status = 403
    env.sync.queue_transcript(TURNS, None)
    env.sync.cycle()
    assert env.sync.store.transcript_count() == 0 and not env.sync.revoked()
    env.cloud.transcript_status = 500
    env.sync.queue_transcript(TURNS, None)
    with pytest.raises(Exception):
        env.sync.cycle()
    assert env.sync.store.transcript_count() == 1  # later opnieuw
    env.cloud.transcript_status = 201
    env.sync.cycle()
    assert env.sync.store.transcript_count() == 0


def test_assistent_geeft_het_transcript_na_het_gesprek_door(make):
    env = make()
    service = env.service
    assert service.assistant.on_transcript == service.cloud.queue_transcript
    seen = []
    service.assistant.on_transcript = lambda transcript, started: seen.append((transcript, started))
    set_config(env, lambda c: c["hulpknop"].update(samenvatting_maken=False, geheugen_bijwerken=False))
    service.assistant._after_conversation(TURNS, datetime(2026, 11, 30, 14, 0), "afgerond", 30.0)
    assert seen == [(TURNS, datetime(2026, 11, 30, 14, 0))]


# --- 8. wifi via stdin, ontkoppelen melden, quarantaine ----------------------------------------------

def test_wifi_wachtwoord_nooit_op_de_opdrachtregel():
    runner = Runner()
    wifi = WifiManager(runner)
    assert wifi.connect("Thuis", "geheim-wachtwoord")[0]
    assert runner.calls[-1] == ["nmcli", "--ask", "--wait", "40", "device", "wifi", "connect", "Thuis"]
    assert runner.kwargs[-1]["input"] == "geheim-wachtwoord\n"
    assert all("geheim-wachtwoord" not in part for part in runner.calls[-1])
    # Open netwerk: geen --ask en niets op stdin.
    assert wifi.connect("Gast", None)[0]
    assert runner.calls[-1] == ["nmcli", "--wait", "40", "device", "wifi", "connect", "Gast"]
    assert runner.kwargs[-1]["stdin"] is subprocess.DEVNULL and "input" not in runner.kwargs[-1]
    assert wifi.connect("Thuis", "kort") == (False, "Een wifiwachtwoord heeft 8 tot 63 tekens.")


def test_ontkoppelen_meldt_het_aan_de_cloud_als_dat_kan(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    env.service.pairing_gesture()
    response = env.http.post("/api/cloud/ontkoppelen").get_json()
    assert response["gekoppeld"] is False and response["cloud_ingelicht"] is True
    assert env.cloud.unpaired == [device_id] and ("POST", "/v1/device/unpair") in env.cloud.requests
    # Zonder internet: alleen lokaal, zonder foutmelding.
    offline = make("offline")
    offline.sync.pair("K7QM-4R9X")
    offline.cloud.offline = True
    offline.service.pairing_gesture()
    response = offline.http.post("/api/cloud/ontkoppelen").get_json()
    assert response["gekoppeld"] is False and response["cloud_ingelicht"] is False
    assert offline.cloud.unpaired == []


def test_geweigerde_gebeurtenis_gaat_na_drie_keer_in_quarantaine(make):
    from slingbag.cloud.client import CloudError

    env = make()
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    for i in range(6):
        env.service.logbook.write(datetime.now(), "", "slecht" if i == 3 else "stap", "rust", detail=f"r{i}")
    bad_seq = [e["seq"] for e in env.sync.store.pending() if e["type"] == "slecht"][0]
    env.cloud.reject_types = {"slecht"}
    attempts = 0
    for _ in range(REJECT_LIMIT):
        try:
            env.sync.push_events()
            break
        except CloudError as exc:
            attempts += 1
            assert f"gebeurtenis {bad_seq}" in str(exc)
    assert attempts == REJECT_LIMIT - 1
    # De batch werd steeds kleiner, tot de foute gebeurtenis alleen ging; daarna in quarantaine.
    rejected = [b["geweigerd"] for b in env.cloud.batches if "geweigerd" in b]
    assert len(rejected[0]) > 1 and rejected[-1] == [bad_seq]
    assert sum(1 for r in rejected if r == [bad_seq]) == REJECT_LIMIT
    quarantined = env.sync.store.quarantined()
    assert [q["seq"] for q in quarantined] == [bad_seq] and quarantined[0]["event"]["detail"] == "r3"
    received = env.cloud.events[device_id]
    assert received[bad_seq]["type"] == "gebeurtenis_geweigerd" and "r3" not in received[bad_seq]["detail"]
    env.sync.push_events()  # ook de melding over de quarantaine zelf
    assert env.sync.store.pending_count() == 0 and env.cloud.ack_seq(device_id) == env.sync.store.last_seq()
    assert env.sync.overview()["quarantaine"] == 1
    assert any(e["type"] == "gebeurtenis_quarantaine" for e in received.values())
    assert not (env.sync.store.get("afgewezen") or {}).get("pogingen")
