"""Tweede beveiligingsreview van de cloudkoppeling op de Pi (0.6.0).

Elke test speelt eerst de aanval na die de review vond en controleert daarna dat die niet meer lukt:

1. Iemand op het lokale netwerk ontkoppelt de slingbag zonder login en koppelt hem daarna aan een eigen
   server, omdat "niet gekoppeld" gelijkstond aan koppelmodus.
2. Iemand op het lokale netwerk zet via ``PUT /api/config`` een eigen cloudsleutel in
   ``cloud.extra_sleutels``, die de Pi daarna onvoorwaardelijk vertrouwde.
3. Een telefoon met een relaytoken stuurt een hoge cursor (``after_seq``) en maakt zo de outbox leeg
   zonder iets af te leveren.

Alles tegen de nepcloud uit ``cloud_fake.py``: geen netwerk, geen echte AI-aanroepen.
"""

import copy
import json
import os
from datetime import datetime

import pytest

from slingbag.cloud import ed25519
from slingbag.cloud.ble import LOG, SETUP, BleGatt
from slingbag.cloud.canonical import DOMAINS, b64url
from slingbag.cloud.client import CloudError
from slingbag.cloud.identity import TrustStore
from slingbag.cloud.protocol import ProtocolError, format_utc
from slingbag.cloud.sync import PAIRING_MODE_S, CloudSync

from cloud_fake import BASE, TRUSTED, FakeCloud, cloud_sign, trust_file
from test_cloud_beveiliging import make  # noqa: F401 - fixture
from test_cloud_sync import PAYLOAD, Phone

ATTACKER_SEED = bytes(range(100, 132))
ATTACKER_KEY = {"key_id": "aanvaller-1", "public_key": b64url(ed25519.public_key(ATTACKER_SEED))}
EVIL = "https://kwaadaardig.example"


class Clock:
    """Monotone nepklok die een test kan laten verspringen."""

    def __init__(self):
        self.now = 1000.0

    def __call__(self):
        return self.now


def logged(env, n=3):
    for i in range(n):
        env.service.logbook.write(datetime.now(), "", "stap", "rust", detail=f"r{i}")
    return [e["seq"] for e in env.sync.store.pending()]


# --- 1. ontkoppelen en koppelmodus ---------------------------------------------------------------------

def test_lan_aanvaller_kan_niet_ontkoppelen_en_daarna_opnieuw_koppelen(make):
    env = make()
    assert env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"}).status_code == 200
    device_id = env.sync.store.device_id()
    # Aanval, stap 1: ontkoppelen zonder login. Buiten koppelmodus geweigerd, ook rechtstreeks in CloudSync.
    response = env.http.post("/api/cloud/ontkoppelen")
    assert response.status_code == 403 and "koppelmodus" in response.get_json()["fout"]
    with pytest.raises(ProtocolError) as exc:
        env.sync.unpair()
    assert exc.value.code == "niet_toegestaan"
    assert env.sync.store.device_id() == device_id and env.cloud.unpaired == []
    # Aanval, stap 2: opnieuw koppelen (met een eigen adres). Ook geweigerd.
    env.cloud.codes.add("AAAABBBB")
    assert env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB", "api_adres": EVIL}).status_code == 403
    assert env.sync.store.device_id() == device_id and [u for u in env.cloud.urls if u.startswith(EVIL)] == []


def test_niet_gekoppeld_is_geen_koppelmodus(make):
    clock = Clock()
    env = make(monotonic=clock)
    env.sync.pair("K7QM-4R9X")
    env.service.pairing_gesture()
    assert env.http.post("/api/cloud/ontkoppelen").status_code == 200 and not env.sync.paired()
    # Het knopgebaar is na 10 minuten voorbij. Niet gekoppeld zijn geeft daarna geen koppelmodus meer:
    # niet via de lokale app, de hotspotpagina of bluetooth (één controle).
    clock.now += PAIRING_MODE_S + 1
    assert not env.sync.pairing_mode() and env.sync.overview()["koppelmodus"] is False
    env.cloud.codes.add("AAAABBBB")
    assert env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB"}).status_code == 403
    assert env.http.post("/api/cloud/setup", json={"claim_code": "AAAA-BBBB"}).status_code == 403
    assert env.http.post("/api/cloud/setup", json={"wifi": {"ssid": "Thuis", "password": "wachtwoord1"}}) \
        .status_code == 403
    phone = Phone(BleGatt(env.sync, threaded=False, sleep=lambda s: None))
    phone.write(SETUP, {"t": "setup", "wifi": {"ssid": "Thuis", "password": "wachtwoord1"}, "claim_code": None})
    assert phone.messages[-1]["t"] == "fout" and phone.messages[-1]["code"] == "niet_toegestaan"
    assert env.runner.calls == [] and not env.sync.paired() and "AAAABBBB" in env.cloud.codes
    # Met het knopgebaar wel weer.
    env.service.pairing_gesture()
    assert env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB"}).status_code == 200


def test_koppelmodus_duurt_hooguit_tien_minuten_ook_als_de_klok_verspringt(make):
    clock = Clock()
    wall = [1_800_000_000.0]
    env = make(monotonic=clock, clock=lambda: wall[0])
    env.sync.pair("K7QM-4R9X")
    env.service.pairing_gesture()
    assert env.sync.pairing_mode() and env.sync.overview()["koppelmodus_reden"] == "knopgebaar"
    wall[0] -= 86400  # systeemklok een dag terug (bijvoorbeeld na NTP): verlengt de koppelmodus niet
    clock.now += PAIRING_MODE_S - 1
    assert env.sync.pairing_mode()
    clock.now += 2
    assert not env.sync.pairing_mode() and env.sync.overview()["koppelmodus_tot"] is None


def test_eerste_start_geeft_tien_minuten_koppelmodus_en_daarna_nooit_meer(make, tmp_path):
    clock = Clock()
    env = make(monotonic=clock)
    # Allereerste start, nog nooit gekoppeld: 10 minuten koppelmodus (zo werkt de eerste installatie
    # via bluetooth of de hotspot zonder knopgebaar).
    assert env.sync.pairing_mode() and env.sync.overview()["koppelmodus_reden"] == "eerste_start"
    clock.now += PAIRING_MODE_S + 1
    assert not env.sync.pairing_mode()
    assert env.http.post("/api/cloud/koppelen", json={"code": "K7QM-4R9X"}).status_code == 403
    data_dir = env.service.data_dir
    env.service.close()

    # Een herstart (stroom eraf en erop) van een slingbag die nooit gekoppeld was: geen nieuw venster.
    class Stub:
        pass
    restarted = CloudSync(Stub(), data_dir, lambda: {"actief": True}, transport=FakeCloud(),
                          release_keys=trust_file(tmp_path / "keys.json"), monotonic=Clock())
    try:
        assert not restarted.pairing_mode()
    finally:
        restarted.close()

    # Een slingbag die al eens gekoppeld was, krijgt na ontkoppelen en herstarten ook geen venster.
    other = make("ooit-gekoppeld")
    other.sync.pair("K7QM-4R9X")
    other.service.pairing_gesture()
    other.sync.unpair()
    assert other.sync.store.get("ooit_gekoppeld") is True
    other_dir = other.service.data_dir
    other.service.close()
    again = CloudSync(Stub(), other_dir, lambda: {"actief": True}, transport=FakeCloud(),
                      release_keys=trust_file(tmp_path / "keys2.json"), monotonic=Clock())
    try:
        assert not again.pairing_mode()
    finally:
        again.close()


def test_ingetrokken_slingbag_kan_zonder_koppelmodus_opruimen(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    # De cloud heeft de slingbag ingetrokken (zoals de syncthread vastlegt na een 403 van de cloud).
    env.sync.store.set("ingetrokken", True)
    response = env.http.post("/api/cloud/ontkoppelen")
    assert response.status_code == 200 and response.get_json()["gekoppeld"] is False
    # Opnieuw koppelen vraagt daarna wel weer koppelmodus.
    env.cloud.codes.add("AAAABBBB")
    assert env.http.post("/api/cloud/koppelen", json={"code": "AAAA-BBBB"}).status_code == 403


# --- 2. vertrouwde sleutels --------------------------------------------------------------------------

def test_put_config_kan_geen_cloudsleutel_toevoegen(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    before = dict(env.sync.trust.keys())
    # Aanval: een eigen sleutel via de lokale app, zonder login.
    config = env.http.get("/api/config").get_json()
    assert "extra_sleutels" not in config["cloud"]
    config["cloud"]["extra_sleutels"] = [ATTACKER_KEY]
    response = env.http.put("/api/config", json=config)
    assert response.status_code == 422 and "cloud.extra_sleutels" in response.get_json()["fouten"][0]
    config["cloud"].pop("extra_sleutels")
    config["cloud_keys"] = [ATTACKER_KEY]
    assert env.http.put("/api/config", json=config).status_code == 422
    assert env.sync.trust.keys() == before and "aanvaller-1" not in env.sync.trust.keys()
    assert "extra_sleutels" not in json.loads((env.service.data_dir / "config.json").read_text())["cloud"]
    # Een opdracht met die sleutel wordt dus geweigerd.
    now = env.sync.clock()
    forged = cloud_sign(DOMAINS["command"], {"cmd_id": "c0ffee00-1111-4222-8333-444455556666", "device_id": device_id,
                                             "command": "volume", "args": {"volume": 5}, "issued_at": format_utc(now),
                                             "expires_at": format_utc(now + 60)},
                        seed=ATTACKER_SEED, key_id="aanvaller-1")
    assert env.sync.handle_command(forged, "test")["result"] == "geweigerd"
    assert env.service.config_store.get()["volume"] != 5


def test_oude_config_met_extra_sleutels_wordt_opgeschoond(tmp_path):
    from slingbag.config import ConfigStore, DEFAULT_CONFIG

    config = copy.deepcopy(DEFAULT_CONFIG)
    config["cloud"]["extra_sleutels"] = [ATTACKER_KEY]
    path = tmp_path / "config.json"
    path.write_text(json.dumps(config))
    store = ConfigStore(path)
    assert "extra_sleutels" not in store.get()["cloud"]


def test_instellingenpakket_kan_vertrouwen_niet_veranderen(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    before = dict(env.sync.trust.keys())
    payload = copy.deepcopy(PAYLOAD)
    payload["cloud"] = {"extra_sleutels": [ATTACKER_KEY], "api_adres": EVIL}
    payload["extra_sleutels"] = [ATTACKER_KEY]
    payload["cloud_keys"] = [ATTACKER_KEY]
    env.cloud.publish(device_id, payload)
    env.sync.cycle()
    assert env.sync.applied_version() == 1
    config = env.service.config_store.get()
    assert "extra_sleutels" not in config and "cloud_keys" not in config
    assert "extra_sleutels" not in config["cloud"] and config["cloud"]["api_adres"] != EVIL
    assert env.sync.trust.keys() == before
    # En de lokale app kan daarna gewoon weer opslaan (er staat niets in wat PUT weigert).
    assert env.http.put("/api/config", json=env.http.get("/api/config").get_json()).status_code == 200


def test_ontwikkelsleutels_alleen_uit_een_veilig_bestand_met_de_vlag(tmp_path, monkeypatch):
    from slingbag.__main__ import parse_args

    release = trust_file(tmp_path / "release.json", keys=[], bases=())
    dev = tmp_path / "ontwikkel.json"
    dev.write_text(json.dumps({"keys": TRUSTED, "api_bases": ["http://127.0.0.1:8080/"]}))
    os.chmod(dev, 0o644)  # ook leesbaar/schrijfbaar voor anderen: genegeerd
    open_trust = TrustStore(release_path=release, developer_keys=dev)
    assert open_trust.keys() == {} and "chmod 600" in open_trust.developer_message
    os.chmod(dev, 0o600)
    trust = TrustStore(release_path=release, developer_keys=dev)
    assert set(trust.keys()) == {TRUSTED[0]["key_id"]} and trust.api_bases == ["http://127.0.0.1:8080"]
    assert trust.describe()[0]["bron"] == "ontwikkelbestand"
    link = tmp_path / "link.json"
    link.symlink_to(dev)
    assert TrustStore(release_path=release, developer_keys=link).keys() == {}
    # Zonder vlag geen ontwikkelbestand; er is geen omgevingsvariabele voor.
    monkeypatch.setenv("SLINGBAG_CLOUD_ONTWIKKELSLEUTELS", str(dev))
    assert parse_args([]).cloud_ontwikkelsleutels is None
    assert parse_args(["--cloud-ontwikkelsleutels", str(dev)]).cloud_ontwikkelsleutels == dev
    assert TrustStore(release_path=release).keys() == {}


# --- 3. bevestiging van gebeurtenissen -----------------------------------------------------------------

def test_telefoon_kan_outbox_niet_leegmaken_zonder_bevestiging_van_de_cloud(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    device_id = env.sync.store.device_id()
    seqs = logged(env, 4)
    phone = Phone(BleGatt(env.sync, threaded=False, sleep=lambda s: None))
    token = env.cloud.relay_token(device_id)
    # Aanval: een hoge cursor zonder bevestiging. Vroeger telde die als ack van de cloud.
    phone.write(LOG, {"after_seq": 10_000, "max": 200, "relay_token": token})
    assert [e["seq"] for e in env.sync.store.pending()] == seqs
    assert int(env.sync.store.get("ack_seq", 0)) == 0
    # Een verzonnen of aangepaste bevestiging helpt ook niet.
    real = env.cloud.event_ack(device_id, ack_seq=seqs[-1])
    forged_seq = {**real, "ack_seq": 10_000}
    unsigned = {k: v for k, v in real.items() if k != "signature"}
    by_attacker = cloud_sign(DOMAINS["event_ack"], {"device_id": device_id, "ack_seq": 10_000,
                                                     "ts": real["ts"]}, seed=ATTACKER_SEED, key_id="aanvaller-1")
    other_device = env.cloud.event_ack("11111111-2222-4333-8444-555555555555", ack_seq=10_000)
    as_relay_token = cloud_sign(DOMAINS["relay"], {"device_id": device_id, "ack_seq": 10_000, "ts": real["ts"]})
    for bad in (forged_seq, unsigned, by_attacker, other_device, as_relay_token, "ack", 5):
        phone.write(LOG, {"after_seq": 0, "max": 200, "relay_token": token, "ack": bad})
        assert phone.messages[-1]["t"] == "fout" and phone.messages[-1]["code"] in ("niet_toegestaan", "ongeldig")
        assert [e["seq"] for e in env.sync.store.pending()] == seqs
    # Na echt afleveren: de bevestiging van de cloud, ongewijzigd doorgegeven, haalt alles t/m ack_seq weg.
    phone.write(LOG, {"after_seq": 0, "max": 200, "relay_token": token})
    batch = phone.read(LOG)
    result = env.cloud.relay_events(batch)
    phone.write(LOG, {"after_seq": result["ack_seq"], "max": 200, "relay_token": token, "ack": result["ack"]})
    assert int(env.sync.store.get("ack_seq")) >= seqs[-1]
    assert all(e["seq"] > seqs[-1] for e in env.sync.store.pending())


def test_rechtstreeks_alleen_wissen_na_ondertekende_bevestiging(make):
    env = make()
    env.sync.pair("K7QM-4R9X")
    seqs = logged(env, 3)
    for mode in ("geen", "vervalst"):
        env.cloud.ack_mode = mode
        with pytest.raises(CloudError):
            env.sync.push_events()
        assert seqs[-1] in [e["seq"] for e in env.sync.store.pending()]
        assert int(env.sync.store.get("ack_seq", 0)) == 0
    env.cloud.ack_mode = "ok"
    env.sync.push_events()
    assert env.sync.store.pending_count() == 0 and int(env.sync.store.get("ack_seq")) >= seqs[-1]


def test_event_ack_uit_de_testvector(tmp_path):
    from cloud_fake import VECTORS
    from slingbag.cloud.canonical import canonical, signing_input
    from slingbag.cloud.protocol import verify_event_ack

    vec = VECTORS["event_ack"]
    message = vec["message"]
    unsigned = {k: v for k, v in message.items() if k != "signature"}
    assert canonical(unsigned).decode() == vec["unsigned_canonical"]
    assert signing_input(DOMAINS["event_ack"], message).hex() == vec["signing_input_hex"]

    trust = TrustStore(release_path=trust_file(tmp_path / "k.json"))
    assert verify_event_ack(message, trust, message["device_id"]) == 103
    with pytest.raises(ProtocolError):
        verify_event_ack({**message, "ack_seq": 104}, trust, message["device_id"])
