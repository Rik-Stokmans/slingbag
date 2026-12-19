"""Berichten van het syncprotocol, zonder netwerk (docs/protocol.md, paragrafen 3 tot en met 7).

Alles hier is los te testen: koppelcodes normaliseren, een koppelverzoek maken, een
instellingenpakket of opdrachttoken controleren, de payload samenvoegen met ``config.json``,
logboekregels en gesprekssamenvattingen omzetten naar gebeurtenissen, en de status opbouwen.
Elke controle gooit ``ProtocolError`` met een Nederlandse melding; de aanroeper beslist wat
ermee gebeurt (bevestigen, weigeren, loggen).
"""

from __future__ import annotations

import copy
import re
from datetime import datetime, timezone

from .canonical import DOMAINS, b64url_decode, canonical
from .identity import DeviceIdentity, SignatureError, TrustStore

PROTOCOL_VERSION = 1
CODE_ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
CLOCK_SKEW_S = 120          # speling op de geldigheid van opdrachten en relaytokens
UNSYNCED_WINDOW_S = 10 * 60  # zonder gesynchroniseerde klok: niet ouder dan de nieuwste issued_at min dit
MAX_BATCH_EVENTS = 500
MAX_BATCH_BYTES = 256 * 1024

_UTC = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$")
_UUID = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
_EVENT_TYPE = re.compile(r"^[a-z][a-z0-9_]{0,39}$")
_PROFILE_ID = re.compile(r"^[a-z0-9][a-z0-9_-]{0,39}$")

# Blijft lokaal op de Pi (paragraaf 5.3); staat het toch in een pakket, dan wordt het genegeerd.
# Ook velden over vertrouwde cloudsleutels: een pakket kan het vertrouwen van de Pi nooit veranderen.
LOCAL_ONLY = {"versie", "stem", "stem_en", "aandachtsgeluid", "speaker", "teksten", "cloud",
              "extra_sleutels", "sleutels", "cloud_keys", "vertrouwde_sleutels", "ontwikkelsleutels"}
LOCAL_ONLY_HELP = {"model", "transcriptiemodel", "stemmodel", "stembron", "online_stem", "spreeksnelheid",
                   "denkniveau", "alleen_zdr", "geheugenmodel", "pushmelding"}

# Gesprekssamenvatting (6.4): de Pi gebruikt deze waarden zelf ook, al in de prompt voor het model
# (prompts.py). Er is dus geen omzetting meer; een onbekende waarde wordt "overig" of wordt afgeleid.
SUMMARY_CATEGORIES = ("activiteit", "orientatie", "herinnering", "gezelschap", "praktisch", "gezondheid",
                      "onrust", "begeleider", "technisch", "overig")
SUMMARY_OUTCOMES = ("opgelost", "activiteit_gestart", "begeleider_ingeschakeld", "doorverwezen_noodplan",
                    "afgebroken", "niet_begrepen", "technische_fout")
SUMMARY_TEXT_MAX = 300

# Hulpvraag (6.5): een moment waarop de hulpknop een mens inschakelde.
HELP_REQUEST_REASON_MAX = 200
HELP_REQUEST_OUTCOMES = ("begeleider_gemeld", "bericht_klaargezet")
_PHONE = re.compile(r"\+?\d[\d\s-]{7,}\d")  # zelfde patroon als prompts.clean_summary

COMMANDS = ("volume", "hulp_begeleider", "profiel", "uitnodigen", "stop")
HELP_KINDS = ("aanwijzing", "voorgedaan", "overgenomen")


class ProtocolError(ValueError):
    """Een bericht voldoet niet aan het protocol. ``code`` is kort en stabiel (voor acks en frames)."""

    def __init__(self, message: str, code: str = "ongeldig"):
        super().__init__(message)
        self.code = code


# --- tijden ---------------------------------------------------------------------------------

def parse_utc(value) -> float:
    """``2026-11-30T09:15:00Z`` naar epoch-seconden; alleen precies die vorm."""
    if not isinstance(value, str) or not _UTC.match(value):
        raise ProtocolError(f"Ongeldig tijdstip {str(value)[:40]!r}.")
    try:
        moment = datetime.strptime(value, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
    except ValueError as exc:
        raise ProtocolError(f"Ongeldig tijdstip {value!r}.") from exc
    return moment.timestamp()


def format_utc(epoch: float) -> str:
    return datetime.fromtimestamp(int(epoch), tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def local_iso(moment: datetime) -> str:
    """Lokale tijd met offset (``2026-11-30T10:30:00+01:00``), ook als ``moment`` geen tijdzone heeft."""
    if moment.tzinfo is None:
        moment = moment.astimezone()
    return moment.isoformat(timespec="seconds")


def local_iso_from_text(text: str) -> str:
    """Een tijd uit het logboek of een samenvatting (zonder of met offset) met offset teruggeven."""
    try:
        return local_iso(datetime.fromisoformat(text))
    except (TypeError, ValueError):
        return local_iso(datetime.now())


# --- koppelen (paragraaf 3) ----------------------------------------------------------------------

def normalize_code(code: str) -> str:
    """Hoofdletters, ``-`` en spaties weg, O→0 en I/L→1; daarna precies 8 tekens uit het alfabet."""
    if not isinstance(code, str):
        raise ProtocolError("Vul de koppelcode in.")
    text = code.upper().replace("-", "").replace(" ", "").replace("O", "0").replace("I", "1").replace("L", "1")
    if len(text) != 8 or any(ch not in CODE_ALPHABET for ch in text):
        raise ProtocolError("Een koppelcode heeft 8 tekens, zoals K7QM-4R9X.")
    return text


def pairing_claim(identity: DeviceIdentity, code: str, software: str, model: str = "Raspberry Pi 3B") -> dict:
    """Koppelverzoek (3.2). ``proof`` gaat alleen over de genormaliseerde code en de publieke sleutel."""
    normalized = normalize_code(code)
    proof = identity.sign(DOMAINS["pairing_claim"], {"code": normalized, "public_key": identity.public_key_b64})
    return {
        "code": code.strip(),
        "public_key": identity.public_key_b64,
        "device_info": {"model": model[:60], "software": software[:30]},
        "proof": proof,
    }


def check_claim_result(result, trust: TrustStore, allowed_bases: list[str], fallback_base: str) -> dict:
    """Controleert een koppelantwoord (3.3), ook als de telefoon het heeft doorgegeven.

    Alleen cloudsleutels uit de vertrouwde lijst worden overgenomen, en een ``api_base`` alleen als
    die in de lijst met bekende adressen staat; anders blijft het adres waar het verzoek heen ging.
    """
    if not isinstance(result, dict):
        raise ProtocolError("Het koppelantwoord is geen object.")
    ids = {}
    for key in ("device_id", "org_id", "client_id"):
        value = result.get(key)
        if not isinstance(value, str) or not _UUID.match(value):
            raise ProtocolError(f"Het koppelantwoord mist een geldige {key}.")
        ids[key] = value
    keys = trust.accept_cloud_keys(result.get("cloud_keys"))
    if not keys:
        raise ProtocolError("Het koppelantwoord bevat geen cloudsleutel die deze slingbag vertrouwt. "
                            "Werk de software bij of voeg voor ontwikkelen de sleutel toe.", "niet_toegestaan")
    base = result.get("api_base")
    base = base.rstrip("/") if isinstance(base, str) else ""
    allowed = {b.rstrip("/") for b in allowed_bases if b}
    if base not in allowed:
        base = fallback_base.rstrip("/")
    if not base:
        raise ProtocolError("Onbekend API-adres in het koppelantwoord.", "niet_toegestaan")
    return {**ids, "api_base": base, "cloud_keys": keys}


# --- apparaat-authenticatie (paragraaf 4) ----------------------------------------------------

def challenge_response(identity: DeviceIdentity, challenge: dict, trust: TrustStore, device_id: str,
                       now: float | None = None) -> dict:
    """Ondertekent de volledige uitdaging (inclusief de handtekening van de cloud)."""
    trust.verify(DOMAINS["challenge"], challenge)
    if challenge.get("device_id") != device_id:
        raise ProtocolError("De uitdaging is voor een ander apparaat.")
    if now is not None and parse_utc(challenge.get("expires_at")) + CLOCK_SKEW_S < now:
        raise ProtocolError("De uitdaging is verlopen.", "verlopen")
    # Hier telt de handtekening van de cloud wél mee (paragraaf 4, stap 2).
    data = DOMAINS["device_auth"].encode("utf-8") + b"\n" + canonical(challenge)
    return {"challenge": challenge, "device_signature": identity.sign_bytes(data)}


def token_claims(token: str, trust: TrustStore | None = None) -> dict:
    """Leest de claims uit een apparaattoken ``sbd1.<claims>.<handtekening>`` en controleert ze desgewenst."""
    from .canonical import loads

    parts = token.split(".") if isinstance(token, str) else []
    if len(parts) != 3 or parts[0] != "sbd1":
        raise ProtocolError("Ongeldig apparaattoken.")
    try:
        raw = b64url_decode(parts[1])
        claims = loads(raw)
    except ValueError as exc:
        raise ProtocolError("Ongeldig apparaattoken.") from exc
    if not isinstance(claims, dict) or canonical(claims) != raw:
        raise ProtocolError("De claims van het token zijn niet canoniek.")
    if trust is not None:
        try:
            trust.verify_raw(claims.get("key_id"), DOMAINS["device_token"].encode() + b"\n" + raw, parts[2])
        except SignatureError as exc:
            raise ProtocolError(str(exc), "niet_toegestaan") from exc
    return claims


# --- instellingenpakket (paragraaf 5) ---------------------------------------------------------

def verify_package(package, trust: TrustStore, device_id: str, applied_version: int) -> dict:
    """Stap 1 tot en met 3 van 5.2: handtekening, eigen apparaat, hogere versie. Geeft de payload."""
    if not isinstance(package, dict):
        raise ProtocolError("Het instellingenpakket is geen object.")
    try:
        trust.verify(DOMAINS["settings"], package)
    except SignatureError as exc:
        raise ProtocolError(str(exc), "niet_toegestaan") from exc
    if package.get("device_id") != device_id:
        raise ProtocolError("Het pakket is voor een ander apparaat.", "niet_toegestaan")
    version = package.get("version")
    if isinstance(version, bool) or not isinstance(version, int) or version < 1:
        raise ProtocolError("Het pakket heeft geen geldige versie.")
    if version <= applied_version:
        raise ProtocolError(f"Versie {version} is niet nieuwer dan de toegepaste versie {applied_version}.",
                            "verouderd")
    parse_utc(package.get("issued_at"))
    if not isinstance(package.get("payload"), dict):
        raise ProtocolError("Het pakket heeft geen payload.")
    return package["payload"]


def merge_payload(config: dict, payload: dict) -> tuple[dict, list[str]]:
    """Stap 4 van 5.2: ``config.json`` blijft de basis; geeft de nieuwe config en genegeerde sleutels.

    Elke sleutel op het hoogste niveau vervangt de lokale waarde, behalve ``hulpknop``: daarvan alleen
    de meegestuurde subsleutels, en binnen ``hulpknop.begeleider`` blijft ``pushmelding`` lokaal.
    Lokale instellingen (stem, speaker, teksten, modelkeuzes, ...) blijven altijd staan. Een profiel
    zonder ``spreekpauze_s`` houdt de lokale waarde van het profiel met hetzelfde id.
    """
    merged = copy.deepcopy(config)
    ignored = []
    for key, value in payload.items():
        if key in LOCAL_ONLY:
            ignored.append(key)
            continue
        if key == "hulpknop" and isinstance(value, dict) and isinstance(merged.get("hulpknop"), dict):
            help_cfg = merged["hulpknop"]
            for sub, sub_value in value.items():
                if sub in LOCAL_ONLY_HELP:
                    ignored.append(f"hulpknop.{sub}")
                    continue
                if sub == "begeleider" and isinstance(sub_value, dict):
                    local_push = (help_cfg.get("begeleider") or {}).get("pushmelding")
                    sub_value = {k: copy.deepcopy(v) for k, v in sub_value.items() if k != "pushmelding"}
                    if local_push is not None:
                        sub_value["pushmelding"] = copy.deepcopy(local_push)
                help_cfg[sub] = copy.deepcopy(sub_value)
            continue
        merged[key] = copy.deepcopy(value)
    if isinstance(payload.get("profielen"), list):
        local = {p.get("id"): p for p in config.get("profielen", []) if isinstance(p, dict)}
        for profile in merged["profielen"]:
            if isinstance(profile, dict) and "spreekpauze_s" not in profile:
                profile["spreekpauze_s"] = (local.get(profile.get("id")) or {}).get("spreekpauze_s")
    return merged, ignored


# --- opdrachten en relaytokens (paragrafen 7 en 8) ------------------------------------------------

def check_time_window(message: dict, now: float, clock_synced: bool, newest_seen: float | None) -> float:
    """Geldigheid volgens 7.1 stap 2; geeft ``issued_at`` als epoch terug."""
    issued = parse_utc(message.get("issued_at"))
    expires = parse_utc(message.get("expires_at"))
    if clock_synced:
        if not issued - CLOCK_SKEW_S <= now <= expires + CLOCK_SKEW_S:
            raise ProtocolError("Het token is verlopen of nog niet geldig.", "verlopen")
    elif newest_seen is not None and issued < newest_seen - UNSYNCED_WINDOW_S:
        raise ProtocolError("Het token is ouder dan eerder ontvangen berichten (klok niet gesynchroniseerd).",
                            "verlopen")
    return issued


def verify_command(token, trust: TrustStore, device_id: str, now: float, clock_synced: bool,
                   newest_seen: float | None) -> dict:
    """Stap 1 en 2 van 7.1 plus de vorm van de argumenten (stap 4 hangt af van de toestand)."""
    if not isinstance(token, dict):
        raise ProtocolError("Het opdrachttoken is geen object.")
    try:
        trust.verify(DOMAINS["command"], token)
    except SignatureError as exc:
        raise ProtocolError(str(exc), "geweigerd") from exc
    if token.get("device_id") != device_id:
        raise ProtocolError("De opdracht is voor een ander apparaat.", "geweigerd")
    if not isinstance(token.get("cmd_id"), str) or not token["cmd_id"] or len(token["cmd_id"]) > 64:
        raise ProtocolError("De opdracht heeft geen geldige cmd_id.", "geweigerd")
    check_time_window(token, now, clock_synced, newest_seen)
    command, args = token.get("command"), token.get("args")
    if command not in COMMANDS:
        raise ProtocolError(f"Onbekende opdracht {str(command)[:30]!r}.", "geweigerd")
    if not isinstance(args, dict):
        raise ProtocolError("De argumenten van de opdracht ontbreken.", "geweigerd")
    _check_args(command, args)
    return token


def _int_in(value, low: int, high: int) -> bool:
    return isinstance(value, int) and not isinstance(value, bool) and low <= value <= high


def _check_args(command: str, args: dict) -> None:
    if command == "volume":
        if ("volume" in args) == ("stap" in args):
            raise ProtocolError("Geef precies één van volume of stap.", "geweigerd")
        if "volume" in args and not _int_in(args["volume"], 0, 100):
            raise ProtocolError("Volume moet tussen 0 en 100 liggen.", "geweigerd")
        if "stap" in args and not _int_in(args["stap"], -100, 100):
            raise ProtocolError("Stap moet tussen -100 en 100 liggen.", "geweigerd")
    elif command == "hulp_begeleider":
        if args.get("soort") not in HELP_KINDS:
            raise ProtocolError("Onbekende soort hulp.", "geweigerd")
    elif command == "profiel":
        if not isinstance(args.get("profiel"), str) or not _PROFILE_ID.match(args["profiel"]):
            raise ProtocolError("Ongeldig profiel.", "geweigerd")
    elif command == "uitnodigen":
        if not isinstance(args.get("activiteit"), str) or not _PROFILE_ID.match(args["activiteit"]):
            raise ProtocolError("Ongeldige activiteit.", "geweigerd")


def verify_relay_token(token, trust: TrustStore, device_id: str, scope: str, now: float, clock_synced: bool,
                       newest_seen: float | None) -> float:
    if not isinstance(token, dict):
        raise ProtocolError("Het relaytoken ontbreekt.", "niet_toegestaan")
    try:
        trust.verify(DOMAINS["relay"], token)
    except SignatureError as exc:
        raise ProtocolError(str(exc), "niet_toegestaan") from exc
    if token.get("device_id") != device_id:
        raise ProtocolError("Het relaytoken is voor een ander apparaat.", "niet_toegestaan")
    if not isinstance(token.get("scope"), list) or scope not in token["scope"]:
        raise ProtocolError("Het relaytoken geeft geen toegang tot het logboek.", "niet_toegestaan")
    return check_time_window(token, now, clock_synced, newest_seen)


# --- gebeurtenissen (paragraaf 6) ---------------------------------------------------------------

def event_type(name: str) -> str:
    """Een gebeurtenisnaam uit het logboek als geldig type (bijvoorbeeld ``time-out`` → ``time_out``)."""
    text = re.sub(r"[^a-z0-9_]", "_", str(name).lower())[:40]
    if not text or not text[0].isalpha():
        text = ("e_" + text)[:40]
    return text if _EVENT_TYPE.match(text) else "onbekend"


def logbook_event(when: datetime, session: str, event: str, state: str, activity: str = "",
                  step=None, detail: str = "") -> dict:
    """Eén logboekregel als gebeurtenis (zonder ``seq``; die geeft de outbox)."""
    if isinstance(step, bool) or not isinstance(step, int) or step < 0:
        try:
            step = int(step) if str(step).strip() else None
        except (TypeError, ValueError):
            step = None
        if step is not None and step < 0:
            step = None
    return {
        "ts": local_iso(when),
        "type": event_type(event),
        "session": str(session or "")[:40],
        "state": str(state or "")[:40],
        "activity": str(activity or "")[:40],
        "step": step,
        "detail": str(detail or "")[:500],
    }


def _replace_names(text: str, names: dict[str, str]) -> str:
    for name, replacement in sorted(names.items(), key=lambda item: len(item[0]), reverse=True):
        name = name.strip()
        if len(name) > 1:
            text = re.sub(rf"\b{re.escape(name)}\b", replacement, text, flags=re.IGNORECASE)
    return text


def name_table(user_name: str = "", caretaker_name: str = "") -> dict[str, str]:
    """Bekende namen (en hun delen van meer dan twee letters) met hun vervanging."""
    names: dict[str, str] = {}
    for name, replacement in ((user_name, "de gebruiker"), (caretaker_name, "de begeleider")):
        if isinstance(name, str) and name.strip():
            names[name] = replacement
            for part in name.split():
                if len(part) > 2:
                    names.setdefault(part, replacement)
    return names


def scrub_names(text: str, user_name: str = "", caretaker_name: str = "") -> str:
    """Vervangt de naam van de gebruiker en de begeleider door "de gebruiker" en "de begeleider"."""
    names = name_table(user_name, caretaker_name)
    return _replace_names(text, names) if names and text else text


def summary_event(item: dict, user_name: str = "", caretaker_name: str = "") -> dict:
    """Een samenvatting uit ``MemoryStore`` als gebeurtenis ``gesprek_samenvatting`` (6.4).

    Alleen de vaste velden; nooit gesprekstekst. Bekende namen worden "de gebruiker" en "de begeleider".
    Categorie en uitkomst zijn al waarden uit het protocol; een onbekende waarde wordt afgeleid.
    """
    technical = item.get("einde") in ("geen_ai", "fout")
    category = item.get("categorie") if item.get("categorie") in SUMMARY_CATEGORIES else "overig"
    misunderstood = _count(item.get("niet_verstaan"))
    if item.get("uitkomst") in SUMMARY_OUTCOMES:
        outcome = item["uitkomst"]
    elif technical:
        outcome = "technische_fout"
    elif misunderstood:
        outcome = "niet_begrepen"
    else:
        outcome = "afgebroken"
    if technical and category == "overig":
        category = "technisch"
    text = " ".join(str(item.get("korte_samenvatting") or "").split())
    text = scrub_names(text, user_name, caretaker_name)
    if len(text) > SUMMARY_TEXT_MAX:
        text = text[:SUMMARY_TEXT_MAX - 1].rsplit(" ", 1)[0] + "…"
    started = local_iso_from_text(item.get("begin") or "")
    duration = min(max(_count(item.get("duur_s")), 0), 7200)
    try:
        ended = datetime.fromisoformat(started).timestamp() + duration
        ts = local_iso(datetime.fromtimestamp(ended).astimezone())
    except (TypeError, ValueError, OverflowError):
        ts = started
    return {
        "ts": ts,
        "type": "gesprek_samenvatting",
        "session": "",
        "state": "rust",
        "activity": "",
        "step": None,
        "detail": "",
        "summary": {
            "category": category,
            "outcome": outcome,
            "urgent": item.get("spoed") is True,
            "turns": min(_count(item.get("beurten")), 500),
            "misunderstandings": min(misunderstood, 500),
            "duration_s": duration,
            "started_at": started,
            "text": text,
        },
    }


def help_request_event(item: dict, user_name: str = "", caretaker_name: str = "") -> dict:
    """Een hulpvraag uit ``MemoryStore`` als gebeurtenis ``hulpvraag`` (6.5).

    Alleen de vaste velden; nooit gesprekstekst. Bekende namen worden "de gebruiker" en "de begeleider",
    telefoonnummers "[nummer]". De uitkomst volgt uit of de begeleider bereikbaar was (onbekend = null).
    """
    category = item.get("categorie") if item.get("categorie") in SUMMARY_CATEGORIES else "begeleider"
    reason = " ".join(str(item.get("reden") or "").split())
    reason = _PHONE.sub("[nummer]", scrub_names(reason, user_name, caretaker_name))
    if len(reason) > HELP_REQUEST_REASON_MAX:
        reason = reason[:HELP_REQUEST_REASON_MAX - 1].rsplit(" ", 1)[0] + "…"
    reachable = item.get("begeleider_bereikbaar")
    outcome = None
    if reachable is True:
        outcome = "begeleider_gemeld"
    elif reachable is False:
        outcome = "bericht_klaargezet"
    requested = local_iso_from_text(item.get("tijdstip") or "")
    return {
        "ts": requested,
        "type": "hulpvraag",
        "session": "",
        "state": "hulpgesprek",
        "activity": "",
        "step": None,
        "detail": "",
        "help_request": {
            "category": category,
            "reason": reason or "Hulp gevraagd",
            "urgent": item.get("spoed") is True,
            "outcome": outcome,
            "requested_at": requested,
        },
    }


def _count(value) -> int:
    if isinstance(value, bool) or not isinstance(value, (int, float)) or value < 0:
        return 0
    return int(value)


def event_batch(device_id: str, events: list[dict], identity: DeviceIdentity | None = None) -> dict:
    """Batch (6.1); met ``identity`` ondertekend (verplicht bij relay via de telefoon, 6.3)."""
    batch = {"device_id": device_id, "events": events}
    return identity.signed(DOMAINS["event_batch"], batch) if identity else batch


def verify_event_ack(ack, trust: TrustStore, device_id: str) -> int:
    """Controleert een door de cloud ondertekende bevestiging van gebeurtenissen (6.2) en geeft ``ack_seq``.

    ``{"device_id", "ack_seq", "ts", "key_id", "signature"}``, domein ``slingbag/event-ack/v1``. Alleen
    zo'n bevestiging mag gebeurtenissen uit de outbox halen, rechtstreeks én via de telefoon: een kale
    ``ack_seq`` of de cursor van een telefoon kan iedereen invullen. Gooit ``ProtocolError``.
    """
    if not isinstance(ack, dict):
        raise ProtocolError("De bevestiging van de cloud ontbreekt.", "niet_toegestaan")
    try:
        trust.verify(DOMAINS["event_ack"], ack)
    except SignatureError as exc:
        raise ProtocolError(f"Bevestiging van de cloud geweigerd: {exc}", "niet_toegestaan") from exc
    if ack.get("device_id") != device_id:
        raise ProtocolError("De bevestiging is voor een ander apparaat.", "niet_toegestaan")
    seq = ack.get("ack_seq")
    if isinstance(seq, bool) or not isinstance(seq, int) or seq < 0:
        raise ProtocolError("De bevestiging heeft geen geldige ack_seq.")
    parse_utc(ack.get("ts"))
    return seq


# --- apparaatmeldingen via de telefoon -----------------------------------------------------------

REPORT_KINDS = ("settings_result", "command_ack", "status")


def device_report(identity: DeviceIdentity, device_id: str, kind: str, body: dict, now: float) -> dict:
    """Door de Pi ondertekende melding die de telefoon ongewijzigd doorgeeft (domein ``slingbag/device-report/v1``).

    ``{"device_id", "kind", "body", "ts", "signature"}``: ``kind`` is ``settings_result``, ``command_ack``
    of ``status``; ``body`` is het bericht zelf (zoals over de WebSocket); ``ts`` is UTC
    (``2026-11-30T09:15:00Z``). Zo kan de telefoon geen bevestiging of status verzinnen of aanpassen.
    """
    if kind not in REPORT_KINDS:
        raise ValueError(f"onbekende soort melding {kind!r}")
    report = {"device_id": device_id, "kind": kind, "body": body, "ts": format_utc(now)}
    return identity.signed(DOMAINS["device_report"], report)


# --- status (paragraaf 7.2) -------------------------------------------------------------------

def status_message(status: dict, software: str, settings_version: int) -> dict:
    """Status voor de cloud uit ``SlingbagService.status()``: geen namen, geen gespreksinhoud."""
    help_info = status.get("hulp") or {}
    speaker = status.get("speaker") or {}
    return {
        "t": "status",
        "ts": local_iso_from_text(status.get("tijd") or ""),
        "toestand": status.get("toestand"),
        "activiteit": status.get("activiteit_id"),
        "stap": status.get("stap"),
        "stappen": status.get("stappen"),
        "sessie": status.get("sessie"),
        "profiel": status.get("profiel"),
        "volume": status.get("volume"),
        "lamp": status.get("lamp"),
        "fout": status.get("fout"),
        "hulp_fase": help_info.get("fase") if help_info.get("fase") not in (None, "", "uit") else None,
        "speaker_verbonden": speaker.get("verbonden") if speaker.get("soort") == "bluetooth" else None,
        "software": software,
        "settings_version": int(settings_version),
        "waarschuwingen": list(status.get("waarschuwingen") or [])[:10],
    }
