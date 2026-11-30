"""Syncprotocol (0.6.0): canonieke JSON, Ed25519 en berichten, getoetst aan docs/protocol-testvectors.json.

Go en Python moeten precies dezelfde bytes en handtekeningen opleveren; deze tests controleren de
Python-kant tegen de vectoren die de Go-API maakt.
"""

import copy
import os
import stat

import pytest

from slingbag.cloud import ed25519
from slingbag.cloud.canonical import (DOMAINS, CanonicalError, b64url, b64url_decode, canonical, fingerprint, loads,
                                      signing_input)
from slingbag.cloud.identity import DeviceIdentity, SignatureError, TrustStore
from slingbag.cloud.protocol import (ProtocolError, challenge_response, check_claim_result, event_batch, event_type,
                                     logbook_event, merge_payload, normalize_code, pairing_claim, parse_utc,
                                     summary_event, token_claims, verify_command, verify_package, verify_relay_token)
from slingbag.config import DEFAULT_CONFIG, validate

from cloud_fake import CLOUD_SEED, DEVICE_SEED, TRUSTED, VECTORS

DEVICE_ID = "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c"
MESSAGE_VECTORS = ["settings_package", "command_token", "pairing_claim", "event_batch", "relay_token"]


def backends():
    found = ["python"]
    if ed25519.BACKEND != "python":
        found.append(ed25519.BACKEND)
    return found


@pytest.fixture
def trust(tmp_path):
    return TrustStore(release_path=tmp_path / "geen.json", extra=lambda: TRUSTED)


@pytest.fixture
def device(tmp_path):
    path = tmp_path / "geheim" / "apparaat.key"
    path.parent.mkdir()
    path.write_bytes(DEVICE_SEED)
    return DeviceIdentity(path)


# --- canonieke JSON ------------------------------------------------------------------------------

@pytest.mark.parametrize("case", VECTORS["canonical_json"], ids=lambda c: c["name"])
def test_canonieke_json_volgens_de_vectoren(case):
    if case.get("error"):
        with pytest.raises(CanonicalError):
            canonical(loads(case["input"].encode("utf-8")))
    else:
        assert canonical(loads(case["input"].encode("utf-8"))).decode("utf-8") == case["canonical"]


def test_bom_en_ongeldige_utf8_worden_geweigerd():
    with pytest.raises(CanonicalError):
        loads(b"\xef\xbb\xbf{}")
    with pytest.raises(CanonicalError):
        loads(b'{"a":"\xff"}')
    with pytest.raises(CanonicalError):
        canonical({"a": float("nan")})


def test_base64url_alleen_de_juiste_schrijfwijze():
    assert b64url(b"\xff\xfe") == "__4"
    assert b64url_decode("__4") == b"\xff\xfe"
    for wrong in ("__4=", "__5", "+/4", 12):
        with pytest.raises(ValueError):
            b64url_decode(wrong)


# --- handtekeningen ----------------------------------------------------------------------------

@pytest.mark.parametrize("name", MESSAGE_VECTORS)
@pytest.mark.parametrize("backend", backends())
def test_bytes_en_handtekeningen_gelijk_aan_go(name, backend):
    vector = VECTORS[name]
    message = vector["message"]
    if name == "pairing_claim":
        # Het bewijs gaat alleen over de genormaliseerde code en de publieke sleutel (paragraaf 3.2).
        message = {"code": normalize_code(message["code"]), "public_key": message["public_key"]}
    data = signing_input(vector["domain"], message)
    assert data.hex() == vector["signing_input_hex"]
    assert data.split(b"\n", 1)[1].decode("utf-8") == vector["unsigned_canonical"]
    seed = CLOUD_SEED if vector["signed_by"] == "cloud" else DEVICE_SEED
    # Ed25519 is deterministisch: zelfde sleutel en invoer geven dezelfde handtekening.
    assert b64url(ed25519.sign(seed, data, backend=backend)) == vector["signature"]
    public = ed25519.public_key(seed, backend=backend)
    assert ed25519.verify(public, data, b64url_decode(vector["signature"]), backend=backend)
    assert not ed25519.verify(public, data + b" ", b64url_decode(vector["signature"]), backend=backend)


@pytest.mark.parametrize("backend", backends())
def test_publieke_sleutels_en_vingerafdrukken(backend):
    for who, seed in (("cloud", CLOUD_SEED), ("device", DEVICE_SEED)):
        public = ed25519.public_key(seed, backend=backend)
        assert b64url(public) == VECTORS["keys"][who]["public_key"]
        assert fingerprint(public) == VECTORS["keys"][who]["fingerprint"]


def test_handtekening_met_verkeerde_lengte_of_punt_wordt_geweigerd():
    public = ed25519.public_key(CLOUD_SEED, backend="python")
    assert not ed25519.verify(public, b"x", b"\x00" * 63, backend="python")
    assert not ed25519.verify(public, b"x", b"\xff" * 64, backend="python")
    assert not ed25519.verify(b"\x00" * 31, b"x", b"\x00" * 64, backend="python")


def test_trust_store_controleert_cloudberichten(trust):
    trust.verify(DOMAINS["settings"], VECTORS["settings_package"]["message"])
    tampered = copy.deepcopy(VECTORS["settings_package"]["message"])
    tampered["payload"]["volume"] = 100
    with pytest.raises(SignatureError):
        trust.verify(DOMAINS["settings"], tampered)
    # Een geldige handtekening onder een ander domein telt niet.
    with pytest.raises(SignatureError):
        trust.verify(DOMAINS["command"], VECTORS["settings_package"]["message"])
    unknown = {**VECTORS["settings_package"]["message"], "key_id": "cloud-onbekend"}
    with pytest.raises(SignatureError):
        trust.verify(DOMAINS["settings"], unknown)


def test_trust_store_neemt_alleen_bekende_sleutels_over(tmp_path):
    release = tmp_path / "keys.json"
    release.write_text('{"keys": [{"key_id": "cloud-test-1", "public_key": "%s"}], "api_bases": ["https://a/"]}'
                       % TRUSTED[0]["public_key"])
    trust = TrustStore(release_path=release)
    assert trust.api_bases == ["https://a"]
    other = b64url(ed25519.public_key(DEVICE_SEED))
    accepted = trust.accept_cloud_keys([{"key_id": "cloud-test-1", "public_key": TRUSTED[0]["public_key"]},
                                        {"key_id": "cloud-test-1", "public_key": other},
                                        {"key_id": "cloud-telefoon", "public_key": other}])
    assert [k["key_id"] for k in accepted] == ["cloud-test-1"]
    assert accepted[0]["public_key"] == TRUSTED[0]["public_key"]


def test_release_bevat_geen_testsleutel():
    trust = TrustStore()
    assert "cloud-test-1" not in trust.keys()


# --- apparaatsleutel ---------------------------------------------------------------------------

def test_apparaatsleutel_wordt_gemaakt_en_hergebruikt(tmp_path):
    path = tmp_path / "data" / "geheim" / "apparaat.key"
    first = DeviceIdentity(path)
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
    assert stat.S_IMODE(os.stat(path.parent).st_mode) == 0o700
    assert len(path.read_bytes()) == 32
    second = DeviceIdentity(path)
    assert first.public_key_b64 == second.public_key_b64
    assert first.ble_name == "Slingbag-" + first.fingerprint[-4:].upper()


def test_beschadigde_sleutel_wordt_vervangen(tmp_path):
    path = tmp_path / "geheim" / "apparaat.key"
    path.parent.mkdir()
    path.write_bytes(b"kort")
    identity = DeviceIdentity(path)
    assert len(path.read_bytes()) == 32 and (path.parent / "apparaat.key.kapot").exists()
    assert len(identity.public_key) == 32


def test_apparaatsleutel_uit_de_vectoren(device):
    assert device.public_key_b64 == VECTORS["keys"]["device"]["public_key"]
    assert device.fingerprint == VECTORS["keys"]["device"]["fingerprint"]


# --- koppelen en authenticatie --------------------------------------------------------------------

def test_koppelcode_normaliseren():
    assert normalize_code("k7qm 4r9x") == "K7QM4R9X"
    assert normalize_code("K7QM-4R9X") == "K7QM4R9X"
    assert normalize_code("oiL0-1111") == "01101111"
    for wrong in ("K7QM-4R9", "K7QM-4R9XX", "K7QM-4R9U", "", None):
        with pytest.raises(ProtocolError):
            normalize_code(wrong)


def test_koppelverzoek_gelijk_aan_de_vector(device):
    assert pairing_claim(device, "K7QM-4R9X", "0.6.0") == VECTORS["pairing_claim"]["message"]
    # Het bewijs gaat over de genormaliseerde code: andere schrijfwijze, zelfde bewijs.
    assert pairing_claim(device, "k7qm 4r9x", "0.6.0")["proof"] == VECTORS["pairing_claim"]["message"]["proof"]


def test_antwoord_op_de_uitdaging_gelijk_aan_de_vector(device, trust):
    vector = VECTORS["device_challenge"]
    challenge = vector["challenge"]["message"]
    response = challenge_response(device, challenge, trust, DEVICE_ID, now=parse_utc(vector["verify_at"]))
    signed = DOMAINS["device_auth"].encode() + b"\n" + canonical(challenge)
    assert signed.hex() == vector["device_signing_input_hex"]
    assert canonical(challenge).decode() == vector["device_signed_canonical"]
    assert signing_input(DOMAINS["challenge"], challenge).hex() == vector["challenge"]["signing_input_hex"]
    assert response == vector["response"]
    assert response["device_signature"] == vector["device_signature"]
    with pytest.raises(ProtocolError):
        challenge_response(device, challenge, trust, "ander-apparaat")
    with pytest.raises(ProtocolError):
        challenge_response(device, challenge, trust, DEVICE_ID, now=parse_utc(challenge["expires_at"]) + 600)
    with pytest.raises(SignatureError):
        challenge_response(device, {**challenge, "nonce": "x" + challenge["nonce"][1:]}, trust, DEVICE_ID)


def test_apparaattoken_lezen_en_controleren(trust):
    vector = VECTORS["device_token"]
    assert token_claims(vector["token"], trust) == vector["claims"]
    head, claims, sig = vector["token"].split(".")
    with pytest.raises(ProtocolError):
        token_claims(f"{head}.{claims}.{'A' + sig[1:]}", trust)
    with pytest.raises(ProtocolError):
        token_claims("sbd2." + claims + "." + sig, trust)


def test_koppelantwoord_controleren(trust):
    keys = [{"key_id": "cloud-test-1", "alg": "Ed25519", "public_key": TRUSTED[0]["public_key"],
             "fingerprint": "56475aa75463474c", "current": True}]
    result = {"device_id": DEVICE_ID, "org_id": DEVICE_ID, "client_id": DEVICE_ID, "cloud_keys": keys,
              "api_base": "https://evil.example"}
    # Een onbekend api-adres (bijvoorbeeld via een telefoon) wordt niet overgenomen.
    checked = check_claim_result(result, trust, ["https://api.slingbag.test"], "https://api.slingbag.test")
    assert checked["api_base"] == "https://api.slingbag.test"
    checked = check_claim_result({**result, "api_base": "https://api.slingbag.test/"}, trust,
                                 ["https://api.slingbag.test"], "https://x")
    assert checked["api_base"] == "https://api.slingbag.test"
    with pytest.raises(ProtocolError):
        check_claim_result({**result, "cloud_keys": []}, trust, [], "https://x")
    with pytest.raises(ProtocolError):
        check_claim_result({**result, "device_id": "geen-uuid"}, trust, [], "https://x")


# --- instellingenpakket ----------------------------------------------------------------------------

def test_pakket_uit_de_vector_controleren(trust):
    package = VECTORS["settings_package"]["message"]
    payload = verify_package(package, trust, DEVICE_ID, applied_version=41)
    assert payload["volume"] == 70
    for applied, code in ((42, "verouderd"), (50, "verouderd")):
        with pytest.raises(ProtocolError) as exc:
            verify_package(package, trust, DEVICE_ID, applied)
        assert exc.value.code == code
    with pytest.raises(ProtocolError) as exc:
        verify_package(package, trust, "ander", 0)
    assert exc.value.code == "niet_toegestaan"
    tampered = copy.deepcopy(package)
    tampered["version"] = 43
    with pytest.raises(ProtocolError) as exc:
        verify_package(tampered, trust, DEVICE_ID, 0)
    assert exc.value.code == "niet_toegestaan"


def test_payload_samenvoegen_houdt_lokale_instellingen():
    config = copy.deepcopy(DEFAULT_CONFIG)
    config["speaker"] = {"soort": "bluetooth", "adres": "AA:BB:CC:DD:EE:FF", "naam": "Box", "wakker_houden": True}
    config["hulpknop"]["begeleider"]["pushmelding"] = {"actief": True, "server": "https://ntfy.sh",
                                                       "onderwerp": "slingbag-test"}
    config["hulpknop"]["model"] = "anthropic/claude-haiku-5.5"
    config["profielen"][0]["spreekpauze_s"] = 2.0
    payload = copy.deepcopy(VECTORS["settings_package"]["message"]["payload"])
    payload["speaker"] = {"soort": "aux"}            # mag nooit uit de cloud komen
    payload["hulpknop"]["model"] = "iets/anders"    # modelkeuze blijft lokaal
    merged, ignored = merge_payload(config, payload)
    assert validate(merged) == []
    assert merged["speaker"]["naam"] == "Box"
    assert merged["hulpknop"]["begeleider"]["pushmelding"]["onderwerp"] == "slingbag-test"
    assert merged["hulpknop"]["begeleider"]["naam"] == "Team De Linde"
    assert merged["hulpknop"]["model"] == "anthropic/claude-haiku-5.5"
    assert merged["hulpknop"]["opvulzinnen"] == config["hulpknop"]["opvulzinnen"]  # niet meegestuurd
    assert merged["volume"] == 70 and merged["lampje"] == "discreet"
    assert [p["id"] for p in merged["profielen"]] == ["standaard", "rustig"]
    assert merged["profielen"][0]["spreekpauze_s"] == 2.0 and merged["profielen"][1]["spreekpauze_s"] is None
    assert set(ignored) == {"speaker", "hulpknop.model"}
    assert config["volume"] == DEFAULT_CONFIG["volume"]  # het origineel blijft ongewijzigd


# --- opdrachten en relaytokens ----------------------------------------------------------------------

def test_opdrachttoken_uit_de_vector(trust):
    token = VECTORS["command_token"]["message"]
    issued = parse_utc(token["issued_at"])
    assert verify_command(token, trust, DEVICE_ID, issued + 30, True, None)["args"] == {"stap": -10}
    # Speling van 120 seconden aan beide kanten.
    verify_command(token, trust, DEVICE_ID, issued - 100, True, None)
    with pytest.raises(ProtocolError) as exc:
        verify_command(token, trust, DEVICE_ID, parse_utc(token["expires_at"]) + 121, True, None)
    assert exc.value.code == "verlopen"
    with pytest.raises(ProtocolError):
        verify_command(token, trust, DEVICE_ID, issued - 121, True, None)
    with pytest.raises(ProtocolError) as exc:
        verify_command(token, trust, "ander", issued, True, None)
    assert exc.value.code == "geweigerd"


def test_opdracht_zonder_gesynchroniseerde_klok(trust):
    token = VECTORS["command_token"]["message"]
    issued = parse_utc(token["issued_at"])
    # De klok van de Pi staat ver terug (geen NTP), maar het token is niet ouder dan eerder gezien.
    verify_command(token, trust, DEVICE_ID, 0, False, issued - 300)
    verify_command(token, trust, DEVICE_ID, 0, False, None)
    with pytest.raises(ProtocolError) as exc:
        verify_command(token, trust, DEVICE_ID, 0, False, issued + 601)
    assert exc.value.code == "verlopen"


@pytest.mark.parametrize("command,args,ok", [
    ("volume", {"volume": 50}, True), ("volume", {"stap": 10}, True), ("volume", {"volume": 50, "stap": 1}, False),
    ("volume", {}, False), ("volume", {"volume": 101}, False), ("volume", {"stap": True}, False),
    ("hulp_begeleider", {"soort": "voorgedaan"}, True), ("hulp_begeleider", {"soort": "x"}, False),
    ("profiel", {"profiel": "rustig"}, True), ("profiel", {"profiel": "Rustig!"}, False),
    ("uitnodigen", {"activiteit": "koffie"}, True), ("stop", {}, True), ("herstart", {}, False),
])
def test_argumenten_van_opdrachten(command, args, ok):
    from cloud_fake import FakeCloud
    cloud = FakeCloud(clock=lambda: 1_800_000_000)
    token = cloud.command(DEVICE_ID, command, args)
    trust = TrustStore(release_path="/niet/bestaand", extra=lambda: TRUSTED)
    if ok:
        verify_command(token, trust, DEVICE_ID, 1_800_000_010, True, None)
    else:
        with pytest.raises(ProtocolError):
            verify_command(token, trust, DEVICE_ID, 1_800_000_010, True, None)


def test_relaytoken_uit_de_vector(trust):
    token = VECTORS["relay_token"]["message"]
    now = parse_utc(token["issued_at"]) + 10
    assert verify_relay_token(token, trust, DEVICE_ID, "log", now, True, None) == parse_utc(token["issued_at"])
    with pytest.raises(ProtocolError):
        verify_relay_token(token, trust, DEVICE_ID, "instellingen", now, True, None)
    with pytest.raises(ProtocolError):
        verify_relay_token(token, trust, DEVICE_ID, "log", now + 3600, True, None)
    with pytest.raises(ProtocolError):
        verify_relay_token(None, trust, DEVICE_ID, "log", now, True, None)


# --- gebeurtenissen --------------------------------------------------------------------------------

def test_ondertekende_batch_gelijk_aan_de_vector(device):
    vector = VECTORS["event_batch"]
    batch = event_batch(DEVICE_ID, copy.deepcopy(vector["message"]["events"]), device)
    assert batch == vector["message"]
    assert event_batch(DEVICE_ID, [])["events"] == [] and "signature" not in event_batch(DEVICE_ID, [])


def test_logboekregel_als_gebeurtenis():
    from datetime import datetime, timedelta, timezone

    when = datetime(2026, 11, 30, 10, 30, tzinfo=timezone(timedelta(hours=1)))
    event = logbook_event(when, "s-8f2a", "time-out", "begeleiding", "koffie", 2, "x" * 600)
    assert event == {"ts": "2026-11-30T10:30:00+01:00", "type": "time_out", "session": "s-8f2a",
                     "state": "begeleiding", "activity": "koffie", "step": 2, "detail": "x" * 500}
    assert logbook_event(when, "", "uitnodiging", "rust", step="")["step"] is None
    assert logbook_event(when, "", "stap", "rust", step="3")["step"] == 3
    # Zonder tijdzone krijgt de tijd de lokale offset.
    import re
    assert re.match(r"^2026-11-30T10:30:00[+-]\d{2}:\d{2}$", logbook_event(datetime(2026, 11, 30, 10, 30), "", "x",
                                                                         "rust")["ts"])
    assert event_type("Hulp-Gevraagd!") == "hulp_gevraagd_"
    assert event_type("1abc") == "e_1abc"


def test_samenvatting_als_gebeurtenis_zonder_namen():
    item = {"id": "abcd1234", "begin": "2026-11-30T14:00:36", "duur_s": 95, "einde": "afgerond", "bron": "ai",
            "gesynchroniseerd": False, "categorie": "tijd_en_planning", "uitkomst": "geholpen", "spoed": False,
            "beurten": 4, "niet_verstaan": 1,
            "korte_samenvatting": "Ans vroeg welke dag het is; Jan van der Berg komt morgen."}
    event = summary_event(item, user_name="Ans", caretaker_name="Jan van der Berg")
    summary = event["summary"]
    assert event["type"] == "gesprek_samenvatting" and event["state"] == "rust" and event["step"] is None
    assert summary["category"] == "orientatie" and summary["outcome"] == "opgelost"
    assert summary["turns"] == 4 and summary["misunderstandings"] == 1 and summary["duration_s"] == 95
    assert "Ans" not in summary["text"] and "Jan" not in summary["text"]
    assert summary["text"].startswith("de gebruiker vroeg") and "de begeleider komt morgen" in summary["text"]
    assert summary["started_at"].startswith("2026-11-30T14:00:36")
    assert set(summary) == {"category", "outcome", "urgent", "turns", "misunderstandings", "duration_s",
                            "started_at", "text"}


@pytest.mark.parametrize("uitkomst,einde,niet_verstaan,expected", [
    ("doorverwezen_naar_begeleider", "afgerond", 0, "begeleider_ingeschakeld"),
    ("activiteit_gestart", "afgerond", 0, "activiteit_gestart"),
    ("niet_opgelost", "geen_ai", 0, "technische_fout"),
    ("niet_opgelost", "afgerond", 2, "niet_begrepen"),
    ("niet_opgelost", "afgerond", 0, "afgebroken"),
    ("afgebroken", "stop", 0, "afgebroken"),
])
def test_uitkomsten_omzetten(uitkomst, einde, niet_verstaan, expected):
    item = {"begin": "2026-11-30T14:00:00", "duur_s": 10, "einde": einde, "categorie": "overig",
            "uitkomst": uitkomst, "spoed": True, "beurten": 1, "niet_verstaan": niet_verstaan,
            "korte_samenvatting": "x" * 400}
    summary = summary_event(item)["summary"]
    assert summary["outcome"] == expected and summary["urgent"] is True and len(summary["text"]) <= 300
