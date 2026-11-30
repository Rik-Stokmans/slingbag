"""Apparaatsleutel en vertrouwde cloudsleutels (docs/protocol.md, paragraaf 2.3).

* De Pi maakt bij de eerste start een Ed25519-sleutelpaar. De privésleutel (seed van 32 bytes) staat
  in ``<data>/geheim/apparaat.key``, alleen leesbaar voor de dienst. Bij opnieuw koppelen blijft
  dezelfde sleutel in gebruik.
* De Pi vertrouwt alleen cloudsleutels uit de software-release (``slingbag/cloud_keys.json``) en,
  voor ontwikkelen, uit de instelling ``cloud.extra_sleutels``. Sleutels uit een koppelantwoord
  neemt hij alleen over als ze ook in die lijst staan; zo kan een telefoon die berichten doorgeeft
  nooit een eigen sleutel laten vertrouwen.
"""

from __future__ import annotations

import json
import logging
import os
from pathlib import Path
from typing import Callable

from . import ed25519
from .canonical import CanonicalError, b64url, b64url_decode, fingerprint, signing_input

log = logging.getLogger(__name__)

RELEASE_KEYS = Path(__file__).resolve().parent.parent / "cloud_keys.json"


class SignatureError(ValueError):
    """Een handtekening, sleutel of ondertekend bericht klopt niet."""


class DeviceIdentity:
    def __init__(self, path: Path):
        self.path = Path(path)
        self._seed = self._load_or_create()
        self.public_key = ed25519.public_key(self._seed)
        self.public_key_b64 = b64url(self.public_key)
        self.fingerprint = fingerprint(self.public_key)

    def _load_or_create(self) -> bytes:
        self.path.parent.mkdir(parents=True, exist_ok=True)
        os.chmod(self.path.parent, 0o700)
        try:
            seed = self.path.read_bytes()
            if len(seed) == 32:
                return seed
            # Een beschadigde sleutel bewaren voor onderzoek en een nieuwe maken; koppelen moet dan opnieuw.
            log.error("Apparaatsleutel heeft een onverwachte lengte; er wordt een nieuwe gemaakt.")
            os.replace(self.path, self.path.with_name(self.path.name + ".kapot"))
        except FileNotFoundError:
            pass
        seed = ed25519.generate_seed()
        fd = os.open(self.path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            os.write(fd, seed)
            os.fsync(fd)
        finally:
            os.close(fd)
        log.info("Nieuwe apparaatsleutel gemaakt (vingerafdruk %s).", fingerprint(ed25519.public_key(seed)))
        return seed

    @property
    def ble_name(self) -> str:
        """Naam waarmee de Pi via Bluetooth adverteert: laatste 4 tekens van de vingerafdruk."""
        return "Slingbag-" + self.fingerprint[-4:].upper()

    def sign(self, domain: str, message: dict) -> str:
        return b64url(ed25519.sign(self._seed, signing_input(domain, message)))

    def sign_bytes(self, data: bytes) -> str:
        return b64url(ed25519.sign(self._seed, data))

    def signed(self, domain: str, message: dict) -> dict:
        """Het bericht met een veld ``signature`` erbij (het oude veld telt niet mee)."""
        unsigned = {k: v for k, v in message.items() if k != "signature"}
        return {**unsigned, "signature": self.sign(domain, unsigned)}


def _parse_key(entry) -> tuple[str, bytes] | None:
    if not isinstance(entry, dict):
        return None
    key_id, public = entry.get("key_id"), entry.get("public_key")
    if not isinstance(key_id, str) or not key_id or len(key_id) > 64:
        return None
    try:
        raw = b64url_decode(public)
    except ValueError:
        return None
    return (key_id, raw) if len(raw) == 32 else None


class TrustStore:
    """Publieke cloudsleutels die de Pi accepteert, en de bekende API-adressen van de cloud."""

    def __init__(self, release_path: Path = RELEASE_KEYS, extra: Callable[[], list] | None = None):
        self.release_path = Path(release_path)
        self.extra = extra or (lambda: [])
        try:
            data = json.loads(self.release_path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            data = {}
        self._release = dict(filter(None, (_parse_key(k) for k in data.get("keys", []))))
        self.api_bases = [b.rstrip("/") for b in data.get("api_bases", []) if isinstance(b, str)]

    def keys(self) -> dict[str, bytes]:
        keys = dict(self._release)
        for entry in self.extra() or []:
            parsed = _parse_key(entry)
            if parsed and parsed[0] not in self._release:
                keys[parsed[0]] = parsed[1]
        return keys

    def describe(self) -> list[dict]:
        release = set(self._release)
        return [{"key_id": key_id, "vingerafdruk": fingerprint(raw),
                 "bron": "release" if key_id in release else "instelling"}
                for key_id, raw in self.keys().items()]

    def verify(self, domain: str, message: dict) -> None:
        """Controleert een door de cloud ondertekend bericht; gooit ``SignatureError`` bij elke fout."""
        if not isinstance(message, dict):
            raise SignatureError("Het bericht is geen object.")
        key = self.keys().get(message.get("key_id"))
        if key is None:
            raise SignatureError(f"Onbekende cloudsleutel {str(message.get('key_id'))[:40]!r}.")
        try:
            signature = b64url_decode(message.get("signature"))
            data = signing_input(domain, message)
        except (ValueError, CanonicalError) as exc:
            raise SignatureError("Het bericht of de handtekening is ongeldig.") from exc
        if len(signature) != 64 or not ed25519.verify(key, data, signature):
            raise SignatureError("De handtekening klopt niet.")

    def verify_raw(self, key_id: str, data: bytes, signature_b64: str) -> None:
        key = self.keys().get(key_id)
        if key is None:
            raise SignatureError("Onbekende cloudsleutel.")
        try:
            signature = b64url_decode(signature_b64)
        except ValueError as exc:
            raise SignatureError("Ongeldige handtekening.") from exc
        if len(signature) != 64 or not ed25519.verify(key, data, signature):
            raise SignatureError("De handtekening klopt niet.")

    def accept_cloud_keys(self, offered) -> list[dict]:
        """Neemt uit een koppelantwoord alleen de sleutels over die de Pi al vertrouwt."""
        trusted, accepted = self.keys(), []
        for entry in offered if isinstance(offered, list) else []:
            parsed = _parse_key(entry)
            if parsed and trusted.get(parsed[0]) == parsed[1]:
                accepted.append({"key_id": parsed[0], "public_key": b64url(parsed[1]),
                                 "fingerprint": fingerprint(parsed[1])})
            elif parsed:
                log.warning("Cloudsleutel %s uit het koppelantwoord staat niet in de vertrouwde lijst.", parsed[0])
        return accepted
