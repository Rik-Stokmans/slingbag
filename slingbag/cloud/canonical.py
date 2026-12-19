"""Canonieke JSON en de te ondertekenen bytes van het syncprotocol (docs/protocol.md, paragraaf 2).

Een handtekening gaat altijd over de canonieke vorm van een bericht, nooit over de bytes zoals ze
binnenkwamen. Deze code volgt de referentie in het protocol en is getest tegen
``docs/protocol-testvectors.json``.
"""

from __future__ import annotations

import base64
import hashlib
import json
import math

MAX_SAFE = 2**53 - 1
_SHORT = {'"': '\\"', "\\": "\\\\", "\b": "\\b", "\f": "\\f", "\n": "\\n", "\r": "\\r", "\t": "\\t"}

DOMAINS = {
    "settings": "slingbag/settings/v1",
    "command": "slingbag/command/v1",
    "challenge": "slingbag/challenge/v1",
    "device_auth": "slingbag/device-auth/v1",
    "device_token": "slingbag/device-token/v1",
    "pairing_claim": "slingbag/pairing-claim/v1",
    "event_batch": "slingbag/events/v1",
    "relay": "slingbag/relay/v1",
    "device_report": "slingbag/device-report/v1",
    "event_ack": "slingbag/event-ack/v1",
}


class CanonicalError(ValueError):
    """De invoer is geen geldige JSON volgens de strenge regels van het protocol."""


def _pairs(pairs):
    obj = {}
    for key, value in pairs:
        if key in obj:
            raise CanonicalError(f"dubbele sleutel {key!r}")
        obj[key] = value
    return obj


def _no_constant(name):
    raise CanonicalError(f"{name} is niet toegestaan")


def loads(data: bytes | str):
    """Leest JSON streng: geldige UTF-8, geen BOM, geen dubbele sleutels, geen NaN."""
    try:
        text = data.decode("utf-8") if isinstance(data, (bytes, bytearray)) else data
        return json.loads(text, object_pairs_hook=_pairs, parse_constant=_no_constant)
    except CanonicalError:
        raise
    except (UnicodeDecodeError, ValueError) as exc:
        raise CanonicalError(str(exc)) from exc


def _number(x) -> str:
    if isinstance(x, int):
        if abs(x) > MAX_SAFE:
            raise CanonicalError("geheel getal buiten bereik")
        return str(x)
    if math.isinf(x) or math.isnan(x):
        raise CanonicalError("getal niet weer te geven")
    if x.is_integer():
        if abs(x) > MAX_SAFE:
            raise CanonicalError("geheel getal buiten bereik")
        return str(int(x))
    if not 1e-4 <= abs(x) < 1e15:
        raise CanonicalError("breuk buiten bereik")
    return repr(x)


def _string(s: str) -> str:
    try:
        s.encode("utf-8")  # weigert losse surrogaten
    except UnicodeEncodeError as exc:
        raise CanonicalError("losse surrogaat in tekst") from exc
    out = ['"']
    for ch in s:
        if ch in _SHORT:
            out.append(_SHORT[ch])
        elif ord(ch) < 0x20:
            out.append("\\u%04x" % ord(ch))
        else:
            out.append(ch)
    out.append('"')
    return "".join(out)


def _write(v) -> str:
    if v is None:
        return "null"
    if v is True:
        return "true"
    if v is False:
        return "false"
    if isinstance(v, (int, float)):
        return _number(v)
    if isinstance(v, str):
        return _string(v)
    if isinstance(v, (list, tuple)):
        return "[" + ",".join(_write(i) for i in v) + "]"
    if isinstance(v, dict):
        for key in v:
            if not isinstance(key, str):
                raise CanonicalError("sleutels moeten tekst zijn")
        return "{" + ",".join(_string(k) + ":" + _write(v[k]) for k in sorted(v)) + "}"
    raise CanonicalError(f"type {type(v).__name__} kan niet in JSON")


def canonical(value) -> bytes:
    return _write(value).encode("utf-8")


def signing_input(domain: str, message: dict) -> bytes:
    """UTF-8(domein) || 0x0A || canonieke JSON van het bericht zonder het veld ``signature``."""
    unsigned = {k: v for k, v in message.items() if k != "signature"}
    return domain.encode("utf-8") + b"\n" + canonical(unsigned)


# --- base64url zonder opvulling en vingerafdruk ------------------------------------------

def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def b64url_decode(text: str) -> bytes:
    if not isinstance(text, str) or "=" in text:
        raise ValueError("ongeldige base64url")
    try:
        raw = base64.urlsafe_b64decode(text + "=" * (-len(text) % 4))
    except (ValueError, TypeError) as exc:
        raise ValueError("ongeldige base64url") from exc
    if b64url(raw) != text:  # alleen de ene juiste schrijfwijze
        raise ValueError("ongeldige base64url")
    return raw


def fingerprint(public_key: bytes) -> str:
    """Eerste 16 hextekens van SHA-256 over de 32 ruwe sleutelbytes (om een sleutel te tonen)."""
    return hashlib.sha256(public_key).hexdigest()[:16]
