"""Cloudkoppeling op de Pi (0.6.0): koppelen, instellingen, outbox, opdrachten, WebSocket, bluetooth en AI-gateway.

Alles tegen de nepcloud uit ``cloud_fake.py``: geen netwerk, geen echte AI-aanroepen.
"""

import copy
import json
import threading
from datetime import datetime

import pytest

from slingbag.cloud.ble import (COMMAND, INFO, LOG, SETTINGS, SETTINGS_VERSION, SETUP, STATUS, BleGatt,
                                FrameError, Reassembler, decode_header, encode_frames, end_frame)
from slingbag.cloud.canonical import DOMAINS, b64url_decode, signing_input
from slingbag.cloud.client import CloudHTTPError
from slingbag.cloud import ed25519
from slingbag.cloud.gateway import AIRouter, CloudAIClient
from slingbag.cloud.live import LiveChannel, reconnect_delay
from slingbag.cloud.protocol import ProtocolError
from slingbag.cloud.sync import WifiManager, backoff_delay
from slingbag.openrouter import AIUnavailable

from cloud_fake import BASE, TRUSTED, VECTORS, FakeCloud, trust_file
from test_hulpknop import wait_until
from test_sprint3 import FakeEngine

PAYLOAD = VECTORS["settings_package"]["message"]["payload"]


class Engine(FakeEngine):
    def available(self):
        return True


class Runner:
    """Neppe ``subprocess.run`` voor nmcli: onthoudt de opdrachten (zonder wachtwoord te tonen)."""

    def __init__(self, ok=True):
        self.ok = ok
        self.calls = []
        self.kwargs = []

    def __call__(self, cmd, **kwargs):
        self.calls.append(cmd)
        self.kwargs.append(kwargs)

        class Result:
            returncode = 0 if self.ok else 10
            stdout = stderr = ""
        return Result()


@pytest.fixture
def env(tmp_path):
    from slingbag.service import SlingbagService

    cloud = FakeCloud()
    runner = Runner()
    service = SlingbagService(tmp_path / "data", tmp_path / "stemmen", simulate=True, cloud_transport=cloud,
                              cloud_options={"clock_synced": lambda: True, "wifi": WifiManager(runner),
                                             "developer": True,
                                             "release_keys": trust_file(tmp_path / "cloud_keys.json", bases=())})
    service.speech.engine = Engine()
    service.audio.play = lambda *a, **k: None
    service.audio.set_volume = lambda v: None
    service.config_store.update(lambda c: c["cloud"].update(api_adres=BASE))
    service.start(cloud=False)

    class Env:
        pass

    e = Env()
    e.service, e.cloud, e.sync, e.runner = service, cloud, service.cloud, runner
    yield e
    service.close()


def pair(env):
    env.sync.pair("K7QM-4R9X")
    return env.sync.store.device_id()


# --- koppelen ------------------------------------------------------------------------------------

def test_koppelen_met_code_en_ontkoppelen(env):
    assert not env.sync.paired() and env.sync.pairing_mode()
    with pytest.raises(CloudHTTPError) as exc:
        env.sync.pair("AAAA-BBBB")
    assert exc.value.status == 404 and "onbekend" in str(exc.value)
    device_id = pair(env)
    assert device_id in env.cloud.devices
    assert env.cloud.devices[device_id]["public_key"] == env.sync.identity.public_key_b64
    pairing = json.loads((env.service.data_dir / "cloud.json").read_text())
    assert pairing["device_id"] == device_id and pairing["api_base"] == BASE
    assert "geheim" not in json.dumps(pairing) and not env.sync.pairing_mode()
    # Ontkoppelen kan alleen in koppelmodus (knopgebaar op de slingbag).
    with pytest.raises(ProtocolError):
        env.sync.unpair()
    env.service.pairing_gesture()
    # De code is eenmalig. Ontkoppelen met internet meldt het ook aan de cloud.
    assert env.sync.unpair() is True and env.cloud.unpaired == [device_id]
    assert not env.sync.paired() and not (env.service.data_dir / "cloud.json").exists()
    with pytest.raises(CloudHTTPError) as exc:
        env.sync.pair("K7QM-4R9X")
    assert exc.value.status == 404


def test_koppelen_zonder_cloudadres(env):
    env.service.config_store.update(lambda c: c["cloud"].update(api_adres=""))
    with pytest.raises(ProtocolError):
        env.sync.pair("K7QM-4R9X")


def test_koppelen_weigert_cloud_zonder_vertrouwde_sleutel(env, tmp_path):
    from slingbag.cloud.identity import TrustStore

    env.sync.trust = TrustStore(release_path=trust_file(tmp_path / "leeg.json", keys=[]))
    with pytest.raises(ProtocolError) as exc:
        env.sync.pair("K7QM-4R9X")
    assert exc.value.code == "niet_toegestaan" and not env.sync.paired()


# --- instellingen ---------------------------------------------------------------------------------

def test_instellingen_ophalen_controleren_en_toepassen(env):
    device_id = pair(env)
    store = env.service.config_store
    store.update(lambda c: c["speaker"].update(naam="Box"))
    env.cloud.publish(device_id, copy.deepcopy(PAYLOAD))
    env.sync.cycle()
    config = store.get()
    assert config["volume"] == 70 and config["lampje"] == "discreet" and config["profiel"] == "standaard"
    assert config["hulpknop"]["gebruiker"]["naam"] == "Cliënt A"
    assert config["speaker"]["naam"] == "Box"  # lokaal gebleven
    assert env.sync.applied_version() == 1
    # De bevestiging is een door de Pi ondertekend rapport (de nepcloud controleert de handtekening).
    assert env.cloud.acks == [{"version": 1, "result": "toegepast", "errors": []}]
    # Spraak wordt voorbereid voor de nieuwe teksten (ook het korte profiel 'rustig').
    assert wait_until(lambda: env.service.speech.progress()["klaar"] >= 1)
    # Niets nieuws: geen tweede melding.
    env.sync.sync_now()
    env.sync.cycle()
    assert len(env.cloud.acks) == 1


def test_melding_gaat_later_mee_als_de_verbinding_wegvalt(env):
    from slingbag.cloud.client import CloudOffline

    device_id = pair(env)
    env.cloud.publish(device_id, copy.deepcopy(PAYLOAD))
    real_ack = env.sync.client.ack_settings
    calls = []

    def flaky(*args):
        calls.append(args)
        if len(calls) == 1:
            raise CloudOffline("weg")
        return real_ack(*args)

    env.sync.client.ack_settings = flaky
    with pytest.raises(CloudOffline):
        env.sync.cycle()
    assert env.sync.applied_version() == 1 and env.cloud.acks == []
    env.sync.cycle()
    assert env.cloud.acks == [{"version": 1, "result": "toegepast", "errors": []}]
    assert env.sync.store.get("melding_wachtend") is None


def test_ongeldig_pakket_wordt_geweigerd_en_gemeld(env):
    device_id = pair(env)
    bad = copy.deepcopy(PAYLOAD)
    bad["volume"] = 500
    env.cloud.publish(device_id, bad)
    before = env.service.config_store.get()
    env.sync.cycle()
    assert env.service.config_store.get() == before
    assert env.cloud.acks[0]["result"] == "geweigerd" and env.cloud.acks[0]["errors"]
    # Hetzelfde pakket wordt niet steeds opnieuw verwerkt en gemeld.
    env.sync.sync_now()
    env.sync.cycle()
    assert len(env.cloud.acks) == 1


def test_vervalst_of_oud_pakket_via_dezelfde_controle(env):
    device_id = pair(env)
    package = env.cloud.publish(device_id, copy.deepcopy(PAYLOAD), version=5)
    forged = copy.deepcopy(package)
    forged["payload"]["volume"] = 5
    result = env.sync.apply_package(forged, "bluetooth")
    assert result["result"] == "geweigerd" and not result["ack"]
    assert env.sync.apply_package(package, "bluetooth")["result"] == "toegepast"
    replay = env.sync.apply_package(package, "bluetooth")
    assert replay["result"] == "geweigerd" and not replay["ack"] and "niet nieuwer" in replay["errors"][0]
    other = FakeCloud().publish("00000000-0000-4000-8000-000000000000", copy.deepcopy(PAYLOAD), version=9)
    assert env.sync.apply_package(other, "bluetooth")["result"] == "geweigerd"


# --- gebeurtenissen -------------------------------------------------------------------------------

def test_gebeurtenissen_in_outbox_en_idempotent_versturen(env):
    env.service.logbook.write(datetime.now(), "", "voor_koppelen", "rust")
    device_id = pair(env)
    env.service.call(lambda: env.service.controller.invite("koffie", "app"))
    env.service.call(lambda: env.service.controller.stop("app"))
    store = env.sync.store
    pending = store.pending()
    assert [e["seq"] for e in pending] == list(range(1, len(pending) + 1))
    assert "voor_koppelen" not in [e["type"] for e in pending]
    assert pending[0]["type"] == "cloud_gekoppeld"
    env.sync.push_events()
    received = env.cloud.events[device_id]
    assert sorted(received) == [e["seq"] for e in pending]
    assert {"uitnodiging", "gestopt"} <= {e["type"] for e in received.values()}
    assert store.pending_count() == 0 and store.get("ack_seq") == len(pending)
    # Opnieuw dezelfde batch sturen is veilig (ON CONFLICT DO NOTHING).
    from slingbag.cloud.protocol import event_batch
    again = env.sync.client.post_events(event_batch(device_id, pending))
    assert again["duplicates"] == len(pending) and again["accepted"] == 0


def test_offline_eerst_met_oplopende_wachttijd(env):
    device_id = pair(env)
    env.cloud.offline = True
    env.service.logbook.write(datetime.now(), "s1", "stap", "begeleiding", "koffie", 1)
    from slingbag.cloud.client import CloudOffline
    with pytest.raises(CloudOffline):
        env.sync.cycle()
    assert env.sync.store.pending_count() >= 2
    env.cloud.offline = False
    env.cloud.fail_events = 1
    with pytest.raises(CloudHTTPError):
        env.sync.push_events()
    env.sync.push_events()
    assert env.sync.store.pending_count() == 0 and len(env.cloud.events[device_id]) >= 2
    delays = [backoff_delay(n, rand=lambda: 0.5) for n in (1, 2, 3, 9, 20)]
    assert delays == [2, 4, 8, 300, 300]
    assert 1.6 <= backoff_delay(1, rand=lambda: 0.0) and backoff_delay(1, rand=lambda: 1.0) <= 2.41


def test_wachten_na_een_fout_wordt_niet_onderbroken_door_gebeurtenissen(env):
    import time

    sync = env.sync
    sync._failures, sync._force_settings, sync._events_waiting = 3, False, False
    sync._wake.set()  # zoals na een nieuwe logboekregel
    began = time.monotonic()
    sync._sleep(0.3)
    assert time.monotonic() - began >= 0.29
    # Zonder fout maakt een gebeurtenis wel meteen wakker; "nu synchroniseren" altijd.
    sync._failures = 0
    sync._wake.set()
    began = time.monotonic()
    sync._sleep(5)
    assert time.monotonic() - began < 1
    sync._failures = 3
    threading.Timer(0.05, sync.sync_now).start()
    began = time.monotonic()
    sync._sleep(5)
    assert time.monotonic() - began < 1 and sync._failures == 0


def test_seq_wordt_nooit_hergebruikt(env):
    store = env.sync.store
    device_id = pair(env)
    store.add_event({"ts": "x", "type": "a"})
    last = store.last_seq()
    # Opnieuw koppelen met dezelfde device_id (bijvoorbeeld na lokaal ontkoppelen): verder tellen.
    pairing = store.pairing()
    store.clear_pairing()
    assert store.add_event({"ts": "x", "type": "b"}) is None  # niet gekoppeld: niets bewaren
    store.set_pairing(pairing)
    assert store.add_event({"ts": "x", "type": "c"}) == last + 1
    # Een nieuw apparaat-id begint bij 1.
    store.set_pairing({**pairing, "device_id": "11111111-1111-4111-8111-111111111111"})
    assert store.add_event({"ts": "x", "type": "d"}) == 1
    assert device_id != "11111111-1111-4111-8111-111111111111"


def test_gesprekssamenvatting_gaat_mee_zonder_gesprekstekst(env):
    device_id = pair(env)
    service = env.service
    service.config_store.update(lambda c: c["hulpknop"]["gebruiker"].update(naam="Ans"))
    item = service.memory.add_summary({"categorie": "onrust", "uitkomst": "opgelost", "spoed": False,
                                       "beurten": 3, "niet_verstaan": 0,
                                       "korte_samenvatting": "Ans was onrustig en is gerustgesteld."},
                                      datetime.now(), 42, "afgerond", "ai")
    service.logbook.write(datetime.now(), "", "samenvatting_bewaard", "rust", detail="onrust; geholpen")
    env.sync.push_events()
    summaries = [e for e in env.cloud.events[device_id].values() if e["type"] == "gesprek_samenvatting"]
    assert len(summaries) == 1
    summary = summaries[0]["summary"]
    assert summary["category"] == "onrust" and summary["outcome"] == "opgelost" and summary["turns"] == 3
    assert "Ans" not in summary["text"] and summary["text"].startswith("de gebruiker was onrustig")
    assert service.memory.summaries()[0]["gesynchroniseerd"] is True and item["id"]
    # Niet nog eens.
    assert env.sync.collect_summaries() == 0


def test_samenvatting_van_voor_het_koppelen_gaat_niet_mee(env):
    env.service.memory.add_summary({"categorie": "overig", "uitkomst": "geholpen", "spoed": False, "beurten": 1,
                                    "niet_verstaan": 0, "korte_samenvatting": "Oud."},
                                   datetime(2020, 1, 1), 5, "afgerond", "pi")
    pair(env)
    assert env.sync.collect_summaries() == 0


def test_hulpvraag_gaat_een_keer_mee_zonder_gesprekstekst(env):
    device_id = pair(env)
    service = env.service
    service.config_store.update(lambda c: (c["hulpknop"]["gebruiker"].update(naam="Ans"),
                                           c["hulpknop"]["begeleider"].update(naam="Jan van der Berg")))
    # Zoals de hulpknop een mens inschakelt (tool verbind_met_begeleider); het logboek zet hem in de outbox.
    service.assistant.transcript = [{"rol": "gebruiker", "tekst": "Waar staan de borden? Geheime zin."}]
    service.assistant._contact_caretaker("Ans zoekt waar de borden staan.", False, "praktisch")
    env.sync.push_events()
    events = list(env.cloud.events[device_id].values())
    requests = [e for e in events if e["type"] == "hulpvraag"]
    assert len(requests) == 1
    request = requests[0]["help_request"]
    assert request["category"] == "praktisch" and request["urgent"] is False
    assert request["reason"] == "de gebruiker zoekt waar de borden staan."
    assert request["outcome"] in ("begeleider_gemeld", "bericht_klaargezet")
    assert "Geheime zin" not in json.dumps(events) and "Ans" not in json.dumps(requests)
    # De logboekregel blijft daarnaast bestaan.
    assert any(e["type"] == "hulp_begeleider" for e in events)
    # Niet nog eens, ook niet na een nieuwe ronde.
    assert env.sync.collect_help_requests() == 0
    env.sync.cycle()
    assert len([e for e in env.cloud.events[device_id].values() if e["type"] == "hulpvraag"]) == 1


def test_terugval_wordt_een_technische_hulpvraag(env):
    device_id = pair(env)
    env.service.assistant._fallback_to_human("er is geen internet")
    env.sync.push_events()
    requests = [e["help_request"] for e in env.cloud.events[device_id].values() if e["type"] == "hulpvraag"]
    assert len(requests) == 1 and requests[0]["category"] == "technisch"
    assert requests[0]["reason"] == "Hulpknop ingedrukt, maar er is geen internet."


def test_hulpvraag_van_voor_het_koppelen_gaat_niet_mee(env):
    env.service.memory.add_help_request("Oud.", False, True, "praktisch")
    items = env.service.memory.help_requests()
    items[0]["tijdstip"] = "2020-01-01T10:00:00"
    from slingbag.geheugen import _atomic_write
    _atomic_write(env.service.memory.requests_path, items)
    pair(env)
    assert env.sync.collect_help_requests() == 0


def test_hulpvraag_niet_gekoppeld_gaat_nergens_heen(env):
    env.service.memory.add_help_request("Iets.", False, True)
    assert env.sync.collect_help_requests() == 0


# --- opdrachten ------------------------------------------------------------------------------------

def test_opdrachten_uitvoeren_en_niet_herhalen(env):
    device_id = pair(env)
    service = env.service
    start = service.config_store.get()["volume"]
    token = env.cloud.command(device_id, "volume", {"stap": -10})
    ack = env.sync.handle_command(token, "websocket")
    assert ack == {"t": "ack", "cmd_id": token["cmd_id"], "result": "ok", "message": f"Volume {start - 10}."}
    # Zelfde token via bluetooth: niet nog eens uitgevoerd, wel hetzelfde antwoord.
    assert env.sync.handle_command(token, "bluetooth") == ack
    assert service.config_store.get()["volume"] == start - 10
    ack = env.sync.handle_command(env.cloud.command(device_id, "profiel", {"profiel": "bestaat-niet"}), "websocket")
    assert ack["result"] == "geweigerd"
    ack = env.sync.handle_command(env.cloud.command(device_id, "uitnodigen", {"activiteit": "thee"}), "websocket")
    assert ack["result"] == "geweigerd"
    ack = env.sync.handle_command(env.cloud.command(device_id, "uitnodigen", {"activiteit": "koffie"}), "websocket")
    assert ack["result"] == "ok" and service.controller.state == "uitnodiging"
    ack = env.sync.handle_command(env.cloud.command(device_id, "hulp_begeleider", {"soort": "aanwijzing"}), "x")
    assert ack["result"] == "ok"
    ack = env.sync.handle_command(env.cloud.command(device_id, "stop", {}), "websocket")
    assert ack["result"] == "ok" and service.controller.state == "rust"
    old = env.cloud.command(device_id, "stop", {}, issued=env.cloud.clock() - 3600)
    assert env.sync.handle_command(old, "websocket")["result"] == "verlopen"
    forged = dict(env.cloud.command(device_id, "stop", {}))
    forged["command"] = "volume"
    assert env.sync.handle_command(forged, "bluetooth")["result"] == "geweigerd"
    rows = service.logbook.tail(50)
    assert any(r["gebeurtenis"] == "hulp_begeleider" for r in rows)
    assert any(r["gebeurtenis"] == "cloud_opdracht" and "volume via websocket: ok" in r["detail"] for r in rows)


# --- WebSocket -------------------------------------------------------------------------------------

class FakeConnection:
    def __init__(self, incoming):
        self.incoming = list(incoming)
        self.sent = []
        self.closed = False

    def send(self, text):
        self.sent.append(json.loads(text))

    def recv(self, timeout):
        if self.incoming:
            return self.incoming.pop(0)
        raise ConnectionError("klaar")

    def close(self):
        self.closed = True


def test_websocket_opdrachten_status_en_ping(env):
    device_id = pair(env)
    token = env.cloud.command(device_id, "volume", {"volume": 40})
    conn = FakeConnection([json.dumps({"t": "command", "command": token}), json.dumps({"t": "ping", "ts": "x"}),
                           json.dumps({"t": "settings_available", "version": 3}), "geen json"])
    urls = []

    def connect(url, bearer):
        urls.append((url, bearer.startswith("sbd1.")))
        return conn

    live = LiveChannel(env.sync, connect=connect)
    env.sync.live = live
    env.sync._force_settings = False
    with pytest.raises(ConnectionError):
        live.session()
    assert urls == [("wss://api.slingbag.test/v1/device/ws", True)]
    # Status en bevestiging gaan als ondertekend rapport: {"t":"report","report":{…}}.
    kinds = [m["report"]["kind"] if m["t"] == "report" else m["t"] for m in conn.sent]
    assert kinds[0] == "status" and "command_ack" in kinds and "pong" in kinds
    ack = env.cloud.verify_report(next(m["report"] for m in conn.sent
                                       if m["t"] == "report" and m["report"]["kind"] == "command_ack"), "command_ack")
    assert ack["result"] == "ok" and env.service.config_store.get()["volume"] == 40
    status = env.cloud.verify_report(conn.sent[0]["report"], "status")
    assert status["software"] == "0.6.0" and status["toestand"] == "rust" and "settings_version" in status
    assert env.sync._force_settings is True  # settings_available: meteen ophalen
    assert live.describe()["beschikbaar"] is True
    assert reconnect_delay(1, rand=lambda: 0.5) == 1 and reconnect_delay(10, rand=lambda: 0.5) == 60


def test_websocket_ontbreekt_netjes(env):
    live = LiveChannel(env.sync, connect=None)
    live.connect = None
    assert not live.available()
    live.start()  # doet niets
    assert "websockets" in live.describe()["melding"]


# --- Bluetooth ---------------------------------------------------------------------------------------

def test_frames_knippen_en_plakken():
    data = json.dumps({"tekst": "é" * 300}, ensure_ascii=False).encode()
    frames = encode_frames(7, data, 20)
    assert all(len(f) <= 26 for f in frames) and decode_header(frames[0])[:3] == (7, 0, len(frames))
    r = Reassembler(1024, clock=lambda: 0)
    for frame in frames[:-1]:
        assert r.feed(frame) is None
    assert r.feed(frames[-1]) == (7, data)
    assert encode_frames(1, b"", 14) == [b"\x00\x01\x00\x00\x00\x01"]
    assert decode_header(end_frame(3))[2] == 0
    assert encode_frames(65537, b"x", 14)[0][:2] == b"\x00\x01"  # wrap na 65535


def test_frames_foutgevallen():
    now = [0.0]
    r = Reassembler(40, clock=lambda: now[0])
    frames = encode_frames(1, b"a" * 30, 14)
    r.feed(frames[0])
    # Nieuw msg_id midden in een bericht: het oude vervalt, het nieuwe begint.
    other = encode_frames(2, b"kort", 14)
    assert r.feed(other[0]) == (2, b"kort")
    # Onverwachte index.
    r.feed(frames[0])
    with pytest.raises(FrameError):
        r.feed(frames[2])
    # Te groot.
    with pytest.raises(FrameError) as exc:
        for frame in encode_frames(3, b"b" * 50, 14):
            r.feed(frame)
    assert exc.value.code == "te_groot"
    # Onvolledig bericht vervalt na 30 seconden.
    r.feed(frames[0])
    now[0] = 31
    with pytest.raises(FrameError):
        r.feed(frames[1])
    with pytest.raises(FrameError):
        r.feed(b"\x00")


class Phone:
    """Speelt de web-app op de telefoon na: schrijft en leest frames, verzamelt notifies."""

    def __init__(self, gatt):
        self.gatt = gatt
        self.notified = Reassembler(1 << 20)
        self.messages = []
        gatt.notify = self._notify
        self.msg_id = 100

    def _notify(self, frame):
        done = self.notified.feed(frame)
        if done:
            self.messages.append(json.loads(done[1]))

    def write(self, uuid, message, chunk=None):
        self.msg_id += 1
        data = message if isinstance(message, bytes) else json.dumps(message).encode()
        for frame in encode_frames(self.msg_id, data, chunk or self.gatt.max_chunk):
            self.gatt.write(uuid, frame)

    def read(self, uuid):
        r = Reassembler(1 << 20)
        while True:
            frame = self.gatt.read(uuid)
            if decode_header(frame)[2] == 0:
                return None
            done = r.feed(frame)
            if done:
                return json.loads(done[1])


def test_bluetooth_instellingen_opdracht_en_logboek(env):
    device_id = pair(env)
    gatt = BleGatt(env.sync, max_chunk=40, threaded=False, sleep=lambda s: None)
    phone = Phone(gatt)
    info = phone.read(INFO)
    assert info["device_id"] == device_id and info["gekoppeld"] and info["max_chunk"] == 40
    assert phone.read(SETTINGS_VERSION) == {"device_id": device_id, "version": 0}
    package = env.cloud.publish(device_id, copy.deepcopy(PAYLOAD), version=7)
    phone.write(SETTINGS, package)
    # De bevestiging is door de Pi ondertekend; de telefoon geeft haar ongewijzigd door.
    body = env.cloud.verify_report(phone.messages[-1], "settings_result")
    assert body == {"t": "settings_result", "version": 7, "result": "toegepast", "errors": []}
    assert env.service.config_store.get()["lampje"] == "discreet"
    # De telefoon kan een pakket niet veranderen; een vervalst pakket krijgt geen ondertekende bevestiging.
    forged = env.cloud.publish(device_id, copy.deepcopy(PAYLOAD), version=8)
    forged["payload"]["volume"] = 1
    phone.write(SETTINGS, forged)
    assert phone.messages[-1]["result"] == "geweigerd" and "signature" not in phone.messages[-1]
    assert env.service.config_store.get()["volume"] == 70
    token = env.cloud.command(device_id, "volume", {"volume": 55})
    phone.write(COMMAND, token)
    ack = env.cloud.verify_report(phone.messages[-1], "command_ack")
    assert ack["t"] == "ack" and ack["result"] == "ok" and ack["cmd_id"] == token["cmd_id"]
    status = env.cloud.verify_report(phone.read(STATUS), "status")
    assert status["t"] == "status" and status["volume"] == 55 and status["settings_version"] == 7
    # Logboek lezen met cursor en relaytoken; de batch is door de Pi ondertekend.
    phone.write(LOG, {"after_seq": 0, "max": 200, "relay_token": env.cloud.relay_token(device_id)})
    batch = phone.read(LOG)
    assert phone.read(LOG) is None  # na het laatste frame: total = 0
    public = b64url_decode(env.sync.identity.public_key_b64)
    assert ed25519.verify(public, signing_input(DOMAINS["event_batch"], batch), b64url_decode(batch["signature"]))
    seqs = [e["seq"] for e in batch["events"]]
    assert seqs[0] == 1 and seqs == sorted(seqs)
    # De telefoon geeft de batch aan de cloud en krijgt een door de cloud ondertekende bevestiging.
    result = env.cloud.relay_events(batch)
    # Volgende ronde met de cursor én die bevestiging: pas dan haalt de Pi gebeurtenissen uit de outbox.
    phone.write(LOG, {"after_seq": seqs[-1], "max": 200, "relay_token": env.cloud.relay_token(device_id),
                      "ack": result["ack"]})
    rest = phone.read(LOG)
    assert all(e["seq"] > seqs[-1] for e in rest["events"])
    assert env.sync.store.get("ack_seq") == seqs[-1]
    # Zonder geldig relaytoken: fout.
    phone.write(LOG, {"after_seq": 0, "relay_token": {"device_id": device_id}})
    assert phone.messages[-1]["t"] == "fout" and phone.messages[-1]["code"] == "niet_toegestaan"
    phone.write(COMMAND, b"{kapot")
    assert phone.messages[-1]["code"] == "ongeldig"


def test_bluetooth_setup_alleen_in_koppelmodus(env):
    gatt = BleGatt(env.sync, threaded=False, sleep=lambda s: None)
    phone = Phone(gatt)
    # Niet gekoppeld: koppelmodus. Wifi en code in één bericht; de Pi koppelt zelf (heeft internet).
    phone.write(SETUP, {"t": "setup", "wifi": {"ssid": "Thuis", "password": "geheim-wachtwoord"},
                        "claim_code": "k7qm-4r9x"})
    stages = [m["stage"] for m in phone.messages if m["t"] == "setup"]
    assert stages == ["wifi_verbinden", "wifi_ok", "koppelen", "gekoppeld"]
    # Het wachtwoord gaat via stdin naar nmcli (--ask), nooit op de opdrachtregel.
    assert env.runner.calls[0] == ["nmcli", "--ask", "--wait", "40", "device", "wifi", "connect", "Thuis"]
    assert "geheim-wachtwoord" not in json.dumps(env.runner.calls)
    assert env.runner.kwargs[0]["input"] == "geheim-wachtwoord\n"
    assert all("geheim-wachtwoord" not in json.dumps(m) for m in phone.messages)
    assert "geheim-wachtwoord" not in (env.service.data_dir / "logboek.csv").read_text()
    assert env.sync.paired()
    # Gekoppeld en geen koppelmodus: setup geweigerd.
    phone.write(SETUP, {"t": "setup", "wifi": {"ssid": "Ander", "password": "12345678"}, "claim_code": None})
    assert phone.messages[-1]["t"] == "fout" and phone.messages[-1]["code"] == "niet_toegestaan"
    assert len(env.runner.calls) == 1


def test_bluetooth_koppelen_via_de_telefoon_zonder_internet(env):
    env.cloud.offline = True
    gatt = BleGatt(env.sync, threaded=False, sleep=lambda s: None)
    phone = Phone(gatt)
    phone.write(SETUP, {"t": "setup", "wifi": None, "claim_code": "K7QM-4R9X"})
    relay = phone.messages[-1]
    assert relay["stage"] == "claim_relay"
    claim = relay["claim"]
    # De telefoon post het verzoek naar de cloud en schrijft het antwoord terug.
    env.cloud.offline = False
    response = env.cloud.request("POST", BASE + "/v1/pairing/claim", json.dumps(claim).encode())
    assert response.status == 201
    result = json.loads(response.body)
    result["api_base"] = "https://kwaadaardig.example"
    phone.write(SETUP, {"t": "claim_result", "result": result})
    assert phone.messages[-1]["stage"] == "gekoppeld"
    assert env.sync.store.pairing()["api_base"] == BASE  # onbekend adres niet overgenomen
    # Een tweede, ongevraagd koppelantwoord wordt geweigerd.
    phone.write(SETUP, {"t": "claim_result", "result": result})
    assert phone.messages[-1]["stage"] == "koppelen_fout"


def test_bluetooth_status_bij_verandering(env):
    pair(env)
    gatt = BleGatt(env.sync, threaded=False, sleep=lambda s: None, clock=lambda: 0)
    phone = Phone(gatt)
    assert gatt.tick() is True and gatt.tick() is False
    env.service.call(lambda: env.service.controller.invite("koffie", "app"))
    assert gatt.tick() is True
    status = env.cloud.verify_report(phone.messages[-1], "status")
    assert status["toestand"] == "uitnodiging" and status["activiteit"] == "koffie"


def test_bluetooth_werkt_met_een_werkthread(env):
    device_id = pair(env)
    gatt = BleGatt(env.sync, sleep=lambda s: None)
    phone = Phone(gatt)
    phone.write(COMMAND, env.cloud.command(device_id, "volume", {"volume": 33}))
    assert wait_until(lambda: phone.messages and phone.messages[-1].get("kind") == "command_ack")
    gatt.close()


# --- AI-gateway ---------------------------------------------------------------------------------------

def test_hulpknop_via_de_ai_gateway(env):
    pair(env)
    service = env.service
    usage = []
    gateway = CloudAIClient(env.sync.client, lambda: env.sync.paired(), on_usage=usage.append)
    texts = []
    result = gateway.chat_stream([{"role": "user", "content": "Welke dag?"}], [{"type": "function"}],
                                 on_text=texts.append)
    assert result.text == "Het is maandag." and texts == ["Het is ", "maandag."]
    kind, body = env.cloud.ai_requests[-1]
    assert kind == "chat" and body["stream"] is True and "model" not in body and "provider" not in body
    assert gateway.transcribe(b"RIFF", language="en") == "Hoe laat is het?"
    assert env.cloud.ai_requests[-1][1]["language"] == "en"
    assert gateway.speech("Hallo") == b"\x00\x01" * 10
    assert set(env.cloud.ai_requests[-1][1]) == {"input", "response_format", "purpose"}
    answer = gateway.chat([{"role": "user", "content": "geheugen"}], json_mode=True, model="x")
    assert "toevoegen" in answer and env.cloud.ai_requests[-1][0] == "memory"
    assert gateway.prewarm([{"role": "system", "content": "s"}]) == {"prompt_tokens": 5, "completion_tokens": 1}
    assert [u["soort"] for u in usage] == ["gesprek", "transcriptie", "stem", "geheugen", "opwarmen"]
    assert usage[0]["kosten_usd"] == 0.0001
    # Gekoppeld gaat de hulpknop standaard via de cloud; de instelling in de lokale app kan het uitzetten.
    assert service.config_store.get()["cloud"]["hulpknop_via_cloud"] is True
    assert service.ai.route() == "cloud" and service.ai.available()
    service.config_store.update(lambda c: c["cloud"].update(hulpknop_via_cloud=False))
    assert service.ai.route() == "direct"
    service.config_store.update(lambda c: c["cloud"].update(hulpknop_via_cloud=True))
    assert service.ai.route() == "cloud"
    env.service.pairing_gesture()
    env.sync.unpair()
    assert service.ai.route() == "direct"
    with pytest.raises(AIUnavailable):
        gateway.speech("Hallo")


def test_router_valt_terug_op_openrouter():
    class Direct:
        on_usage = "kostenlog"

        def available(self):
            return True

        def speech(self, text):
            return b"direct"

    router = AIRouter(Direct(), None, lambda: True)
    assert router.route() == "direct" and router.speech("x") == b"direct" and router.on_usage == "kostenlog"


# --- lokale app en hotspot ---------------------------------------------------------------------------

def test_api_cloudkaart_en_koppelpagina(env):
    from slingbag.api import create_app

    client = create_app(env.service).test_client()
    overview = client.get("/api/cloud").get_json()
    assert overview["gekoppeld"] is False and overview["koppelmodus"] is True
    assert overview["bluetooth_naam"].startswith("Slingbag-") and overview["ed25519"]
    assert b"koppelcode" in client.get("/koppelen").data.lower()
    bad = client.post("/api/cloud/koppelen", json={"code": "kort"})
    assert bad.status_code == 422
    assert client.post("/api/cloud/sync").status_code == 409
    ok = client.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"}).get_json()
    assert ok["gekoppeld"] is True and ok["apparaat_id"]
    assert client.post("/api/cloud/sync").status_code == 200
    # Hotspotpagina: setup alleen in koppelmodus.
    assert client.post("/api/cloud/setup", json={"claim_code": "K7QM-4R9X"}).status_code == 403
    assert client.post("/api/cloud/koppelmodus").get_json()["koppelmodus"] is True
    assert client.post("/api/cloud/setup", json={}).status_code == 422
    response = client.post("/api/cloud/setup", json={"wifi": {"ssid": "Thuis", "password": "wachtwoord1"}})
    assert response.status_code == 202
    assert wait_until(lambda: client.get("/api/cloud/setup").get_json()["stage"] == "wifi_ok")
    assert client.post("/api/cloud/ontkoppelen").get_json()["gekoppeld"] is False  # koppelmodus staat nog aan


def test_hotspot_koppelen_zonder_internet_meldt_fout(env):
    env.cloud.offline = True
    env.sync.handle_setup({"t": "setup", "wifi": None, "claim_code": "K7QM-4R9X"}, relay=False)
    state = env.sync.setup_state()
    assert state["stage"] == "koppelen_fout" and "internet" in state["message"]


def test_ingetrokken_apparaat_stopt_met_synchroniseren(env):
    device_id = pair(env)
    env.cloud.devices[device_id]["revoked"] = True
    stop = threading.Event()
    env.sync._stopping = stop
    thread = threading.Thread(target=env.sync._run, daemon=True)
    thread.start()
    assert wait_until(lambda: env.sync.revoked())
    stop.set()
    env.sync._wake.set()
    thread.join(2)
    assert env.sync.overview()["ingetrokken"] is True
    assert "403" in env.sync.overview()["laatste_fout"]["melding"]


def test_koppelmodus_met_knopgebaar(env):
    pair(env)
    assert not env.sync.pairing_mode()
    env.service.pairing_gesture()
    assert env.sync.pairing_mode() and env.sync.overview()["koppelmodus_tot"]


def test_cloudinstellingen_valideren():
    from slingbag.config import DEFAULT_CONFIG, validate

    config = copy.deepcopy(DEFAULT_CONFIG)
    assert validate(config) == []
    config["cloud"]["api_adres"] = "ftp://x"
    config["cloud"]["extra_sleutels"] = TRUSTED  # vertrouwde sleutels horen nooit in config.json
    config["cloud"]["bluetooth"] = "ja"
    errors = validate(config)
    assert len(errors) == 3
    config["cloud"].update(api_adres="http://192.168.1.20:8080", bluetooth=True)
    del config["cloud"]["extra_sleutels"]
    assert validate(config) == []


def test_websocket_met_echte_websockets_bibliotheek(env):
    """Alleen als ``websockets`` (11+) geïnstalleerd is: echte handshake met subprotocol en token."""
    pytest.importorskip("websockets.sync.server")
    from websockets.sync.server import serve

    device_id = pair(env)
    token = env.cloud.command(device_id, "volume", {"volume": 25})
    seen = {}

    def handler(ws):
        seen["subprotocol"] = ws.subprotocol
        seen["auth"] = ws.request.headers.get("Authorization", "")
        seen["first"] = json.loads(ws.recv(timeout=5))
        ws.send(json.dumps({"t": "command", "command": token}))
        while True:
            message = json.loads(ws.recv(timeout=5))
            if message["t"] == "report" and message["report"]["kind"] == "command_ack":
                seen["ack"] = env.cloud.verify_report(message["report"], "command_ack")
                return

    server = serve(handler, "127.0.0.1", 0, subprotocols=["slingbag.v1"])
    port = server.socket.getsockname()[1]
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        env.sync.client.websocket_url = lambda: f"ws://127.0.0.1:{port}/v1/device/ws"
        live = LiveChannel(env.sync)
        assert live.available()
        live.start()
        assert wait_until(lambda: "ack" in seen, timeout=10)
        live.close()
    finally:
        server.shutdown()
    assert seen["subprotocol"] == "slingbag.v1" and seen["auth"].startswith("Bearer sbd1.")
    assert seen["first"]["t"] == "report" and seen["first"]["report"]["kind"] == "status"
    assert seen["ack"]["result"] == "ok"
    assert env.service.config_store.get()["volume"] == 25
