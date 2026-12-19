"""Syncprotocol (0.6.0): canonieke JSON, Ed25519 en berichten, getoetst aan docs/protocol-testvectors.json.

Go en Python moeten precies dezelfde bytes en handtekeningen opleveren; deze tests controleren de
Python-kant tegen de vectoren die de Go-API maakt.
"""

import copy
import json
import os
import stat
from datetime import datetime
from pathlib import Path

import pytest

from slingbag.cloud import ed25519
from slingbag.cloud.canonical import (DOMAINS, CanonicalError, b64url, b64url_decode, canonical, fingerprint, loads,
                                      signing_input)
from slingbag.cloud.identity import DeviceIdentity, SignatureError, TrustStore
from slingbag.cloud.protocol import (HELP_REQUEST_OUTCOMES, HELP_REQUEST_REASON_MAX, SUMMARY_CATEGORIES,
                                     ProtocolError, challenge_response, check_claim_result, event_batch, event_type,
                                     help_request_event, logbook_event, merge_payload, normalize_code, pairing_claim,
                                     parse_utc, summary_event, token_claims, verify_command, verify_package,
                                     verify_relay_token)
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
    from cloud_fake import trust_file
    return TrustStore(release_path=trust_file(tmp_path / "keys.json"))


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
def test_argumenten_van_opdrachten(command, args, ok, trust):
    from cloud_fake import FakeCloud
    cloud = FakeCloud(clock=lambda: 1_800_000_000)
    token = cloud.command(DEVICE_ID, command, args)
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
            "gesynchroniseerd": False, "categorie": "orientatie", "uitkomst": "opgelost", "spoed": False,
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
    # Waarden uit het protocol gaan ongewijzigd mee; er is geen omzettabel meer.
    ("begeleider_ingeschakeld", "afgerond", 0, "begeleider_ingeschakeld"),
    ("activiteit_gestart", "afgerond", 0, "activiteit_gestart"),
    ("doorverwezen_noodplan", "afgerond", 0, "doorverwezen_noodplan"),
    ("technische_fout", "geen_ai", 0, "technische_fout"),
    # Een onbekende (of oude) waarde wordt afgeleid uit wat de Pi weet.
    ("niet_opgelost", "geen_ai", 0, "technische_fout"),
    ("geholpen", "afgerond", 2, "niet_begrepen"),
    ("geholpen", "afgerond", 0, "afgebroken"),
    ("afgebroken", "stop", 0, "afgebroken"),
])
def test_uitkomsten_uit_het_protocol(uitkomst, einde, niet_verstaan, expected):
    item = {"begin": "2026-11-30T14:00:00", "duur_s": 10, "einde": einde, "categorie": "overig",
            "uitkomst": uitkomst, "spoed": True, "beurten": 1, "niet_verstaan": niet_verstaan,
            "korte_samenvatting": "x" * 400}
    summary = summary_event(item)["summary"]
    assert summary["outcome"] == expected and summary["urgent"] is True and len(summary["text"]) <= 300


@pytest.mark.parametrize("categorie,einde,expected", [
    ("orientatie", "afgerond", "orientatie"),
    ("praktisch", "afgerond", "praktisch"),
    ("begeleider", "afgerond", "begeleider"),
    ("tijd_en_planning", "afgerond", "overig"),   # oude waarde van 0.5.1: niet meer omgezet
    ("overig", "fout", "technisch"),
])
def test_categorie_uit_het_protocol(categorie, einde, expected):
    item = {"begin": "2026-11-30T14:00:00", "duur_s": 10, "einde": einde, "categorie": categorie,
            "uitkomst": "opgelost", "spoed": False, "beurten": 1, "niet_verstaan": 0, "korte_samenvatting": "x"}
    assert summary_event(item)["summary"]["category"] == expected


def test_samenvattingsprompt_gebruikt_de_waarden_van_het_protocol():
    from slingbag import prompts
    from slingbag.cloud import protocol

    assert not hasattr(protocol, "CATEGORY_MAP") and not hasattr(protocol, "OUTCOME_MAP")
    assert prompts.CATEGORIEEN == protocol.SUMMARY_CATEGORIES
    assert prompts.UITKOMSTEN == protocol.SUMMARY_OUTCOMES
    text = prompts.memory_prompt([], [{"rol": "gebruiker", "tekst": "Welke dag is het?"}], datetime(2026, 11, 30))
    assert ", ".join(protocol.SUMMARY_CATEGORIES) in text and ", ".join(protocol.SUMMARY_OUTCOMES) in text
    assert "taakhulp" not in text and "geholpen" not in text
    # Het model kiest een protocolwaarde; die blijft zo staan, een oude waarde niet.
    local = {"beurten": 2, "niet_verstaan": 0, "spoed": False, "uitkomst": "afgebroken"}
    good = prompts.clean_summary({"categorie": "orientatie", "uitkomst": "opgelost", "korte_samenvatting": "x"},
                                 [], local)
    assert (good["categorie"], good["uitkomst"]) == ("orientatie", "opgelost")
    old = prompts.clean_summary({"categorie": "taakhulp", "uitkomst": "geholpen", "korte_samenvatting": "x"}, [], local)
    assert (old["categorie"], old["uitkomst"]) == ("overig", "afgebroken")


# --- apparaatmeldingen (slingbag/device-report/v1) -------------------------------------------------

REPORT_VECTORS = VECTORS["device_reports"]


@pytest.mark.parametrize("vector", REPORT_VECTORS, ids=lambda v: json.loads(v["unsigned_canonical"])["kind"])
def test_apparaatmelding_volgens_de_gedeelde_testvectoren(tmp_path, vector):
    """De Pi maakt precies de rapporten uit docs/protocol-testvectors.json (``make testvectors`` in cloud/api)."""
    from slingbag.cloud.protocol import device_report

    message = vector["message"]
    assert vector["domain"] == DOMAINS["device_report"] and vector["signed_by"] == "device"
    unsigned = {k: v for k, v in message.items() if k != "signature"}
    assert canonical(unsigned).decode() == vector["unsigned_canonical"]
    data = signing_input(DOMAINS["device_report"], message)
    assert data.hex() == vector["signing_input_hex"] and data.startswith(b"slingbag/device-report/v1\n")
    assert b64url(ed25519.sign(DEVICE_SEED, data)) == message["signature"] == vector["signature"]
    # device_report() maakt precies dit bericht met de apparaatsleutel.
    key = tmp_path / "apparaat.key"
    key.write_bytes(DEVICE_SEED)
    identity = DeviceIdentity(key)
    assert b64url(identity.public_key) == VECTORS["keys"]["device"]["public_key"]
    made = device_report(identity, message["device_id"], message["kind"], message["body"],
                         parse_utc(message["ts"]))
    assert made == message and set(made) == {"device_id", "kind", "body", "ts", "signature"}
    assert canonical(made) == canonical(message)
    assert ed25519.verify(identity.public_key, data, b64url_decode(made["signature"]))
    # Elke wijziging (bijvoorbeeld door de telefoon) maakt de handtekening ongeldig.
    forged = copy.deepcopy(message)
    forged["body"]["t"] = "x"
    assert not ed25519.verify(identity.public_key, signing_input(DOMAINS["device_report"], forged),
                              b64url_decode(message["signature"]))


def test_gedeelde_testvectoren_dekken_alle_soorten():
    from slingbag.cloud.protocol import REPORT_KINDS

    assert sorted(v["message"]["kind"] for v in REPORT_VECTORS) == sorted(REPORT_KINDS)


def test_apparaatmelding_tegen_de_enkele_gedeelde_vector():
    """De losse device_report-vector (settings_result over HTTPS, body zonder "t")."""
    item = VECTORS["device_report"]
    message = item["message"]
    public = b64url_decode(VECTORS["keys"]["device"]["public_key"])
    data = signing_input(DOMAINS["device_report"], message)
    assert data.hex() == item["signing_input_hex"]
    assert canonical({k: v for k, v in message.items() if k != "signature"}).decode() == item["unsigned_canonical"]
    assert set(message) == {"device_id", "kind", "body", "ts", "signature"}
    assert ed25519.verify(public, data, b64url_decode(message["signature"]))
    assert b64url(ed25519.sign(DEVICE_SEED, data)) == message["signature"]


def test_apparaatmelding_alleen_bekende_soorten(tmp_path):
    from slingbag.cloud.protocol import REPORT_KINDS, device_report

    assert REPORT_KINDS == ("settings_result", "command_ack", "status")
    assert DOMAINS["device_report"] == "slingbag/device-report/v1"
    with pytest.raises(ValueError):
        device_report(DeviceIdentity(tmp_path / "k"), DEVICE_ID, "logboek", {}, 0)


# --- namen uit toelichtingen ----------------------------------------------------------------------

def test_namen_vervangen():
    from slingbag.cloud.protocol import scrub_names

    text = "Bericht van Anna de Vries aan Jan; anna komt straks. Annabel blijft."
    out = scrub_names(text, "Jan Jansen", "Anna de Vries")
    assert out == "Bericht van de begeleider aan de gebruiker; de begeleider komt straks. Annabel blijft."
    assert scrub_names("niets", "", "") == "niets" and scrub_names("", "Jan", "") == ""


# --- herhaalde opdrachten (opslag) ----------------------------------------------------------------

def test_opdrachten_bewaren_op_de_monotone_klok(tmp_path):
    from slingbag.cloud.store import COMMAND_MARGIN_S, COMMAND_MEMORY_S, CloudStore, command_keep_s

    # Met klok: tot expires_at plus de marge, minstens 30 minuten. Zonder klok: de hele looptijd plus marge.
    assert command_keep_s(1000, 1060, 1000) == COMMAND_MEMORY_S
    assert command_keep_s(1000, 1000 + 7200, 1000) == 7200 + COMMAND_MARGIN_S
    assert command_keep_s(1000, 1000 + 7200, None) == 7200 + COMMAND_MARGIN_S
    assert command_keep_s(1000, 1060, 99999) == COMMAND_MEMORY_S  # al verlopen: nooit negatief
    store = CloudStore(tmp_path)
    store.set_pairing({"device_id": DEVICE_ID, "api_base": "https://x"})
    store.remember_command("a", {"t": "ack"}, 100.0, 160.0, 50.0, mono=10.0)
    store.remember_command("b", {"t": "ack"}, 200.0, 260.0, 500.0, mono=10.0)
    assert store.command_floor(mono=20.0) == (100.0, 0.0)
    assert store.seen_command("a", mono=59.0) == {"t": "ack"}
    # De wandklok doet er niet toe; na 50 s op de monotone klok is "a" vergeten en schuift de grens op.
    assert store.seen_command("a", mono=61.0) is None
    assert store.command_floor(mono=61.0) == (200.0, 100.0)
    # Na een herstart (andere run) begint de bewaartijd opnieuw: onbekend hoeveel tijd er verstreek.
    store.close()
    again = CloudStore(tmp_path)
    assert again.seen_command("b", mono=0.0) == {"t": "ack"}
    assert again.seen_command("b", mono=float(COMMAND_MEMORY_S) - 1) == {"t": "ack"}
    assert again.seen_command("b", mono=float(COMMAND_MEMORY_S) + 1) is None
    assert again.command_floor(mono=float(COMMAND_MEMORY_S) + 1) == (None, 200.0)
    again.close()


# --- hulpvraag (6.5) -------------------------------------------------------------------------------

def test_hulpvraag_als_gebeurtenis_zonder_namen_en_nummers():
    item = {"id": "ab12cd34", "tijdstip": "2026-11-30T14:05:02", "categorie": "praktisch",
            "reden": "Ans zoekt  waar de borden staan;\n Jan van der Berg belt op 06-12345678.",
            "spoed": False, "begeleider_bereikbaar": True, "status": "open", "reactie": None}
    event = help_request_event(item, user_name="Ans", caretaker_name="Jan van der Berg")
    request = event["help_request"]
    assert set(event) == {"ts", "type", "session", "state", "activity", "step", "detail", "help_request"}
    assert event["type"] == "hulpvraag" and event["state"] == "hulpgesprek" and event["session"] == ""
    assert event["step"] is None and event["detail"] == "" and event["activity"] == ""
    assert set(request) == {"category", "reason", "urgent", "outcome", "requested_at"}
    assert request["category"] == "praktisch" and request["urgent"] is False
    assert request["outcome"] == "begeleider_gemeld"
    assert request["reason"] == "de gebruiker zoekt waar de borden staan; de begeleider belt op [nummer]."
    assert "Ans" not in request["reason"] and "Jan" not in request["reason"] and "Berg" not in request["reason"]
    assert request["requested_at"].startswith("2026-11-30T14:05:02") and event["ts"] == request["requested_at"]
    # Geen status, reactie of id van de lokale hulpvraag.
    assert "ab12cd34" not in json.dumps(event)


def test_hulpvraag_deelnamen_van_een_naam_worden_ook_vervangen():
    item = {"tijdstip": "2026-11-30T14:05:02", "reden": "Mevrouw Berg vraagt naar Ans.", "spoed": True}
    request = help_request_event(item, user_name="Ans de Vries", caretaker_name="Jan van der Berg")["help_request"]
    assert request["reason"] == "Mevrouw de begeleider vraagt naar de gebruiker."
    assert request["urgent"] is True


@pytest.mark.parametrize("bereikbaar,expected", [(True, "begeleider_gemeld"), (False, "bericht_klaargezet"),
                                                 (None, None)])
def test_hulpvraag_uitkomst_volgt_uit_bereikbaarheid(bereikbaar, expected):
    item = {"tijdstip": "2026-11-30T14:05:02", "reden": "Hulp nodig.", "spoed": False}
    if bereikbaar is not None:
        item["begeleider_bereikbaar"] = bereikbaar
    outcome = help_request_event(item)["help_request"]["outcome"]
    assert outcome == expected and (outcome is None or outcome in HELP_REQUEST_OUTCOMES)


def test_hulpvraag_categorie_lengte_en_lege_reden():
    item = {"tijdstip": "2026-11-30T14:05:02", "categorie": "tijd_en_planning", "reden": "woord " * 80}
    request = help_request_event(item)["help_request"]
    assert request["category"] == "begeleider"
    assert len(request["reason"]) <= HELP_REQUEST_REASON_MAX and request["reason"].endswith("…")
    assert help_request_event({"tijdstip": "2026-11-30T14:05:02", "reden": "  "})["help_request"]["reason"] == \
        "Hulp gevraagd"
    for category in SUMMARY_CATEGORIES:
        assert help_request_event({"categorie": category, "reden": "x"})["help_request"]["category"] == category
