"""HTTPS-client voor de cloud-API (paden uit ``cloud/api/openapi.yaml``).

Alleen de standaardbibliotheek (``urllib``), zoals ``openrouter.py``. Het transport is
vervangbaar, zodat de tests een nepcloud gebruiken in plaats van het netwerk.

Het apparaattoken (paragraaf 4 van docs/protocol.md) haalt de client zelf: uitdaging ophalen,
ondertekenen met de apparaatsleutel en inwisselen. Hij vernieuwt het token als het minder dan
2 minuten geldig is of na een ``401``. Tokens en inhoud komen nooit in het log.
"""

from __future__ import annotations

import json
import logging
import socket
import threading
import time
import urllib.error
import urllib.request
from dataclasses import dataclass, field
from typing import Callable, Iterator

from .canonical import CanonicalError, loads
from .identity import DeviceIdentity, TrustStore
from .protocol import ProtocolError, challenge_response, parse_utc, token_claims

log = logging.getLogger(__name__)

TOKEN_REFRESH_S = 120


class CloudError(RuntimeError):
    """Iets ging mis met de cloud; de melding is Nederlands en zonder geheimen."""


class CloudOffline(CloudError):
    """Geen verbinding (geen internet, DNS of time-out)."""


class CloudHTTPError(CloudError):
    def __init__(self, status: int, message: str, code: str = ""):
        super().__init__(message)
        self.status = status
        self.code = code


class DeviceRevoked(CloudHTTPError):
    """De cloud weigert dit apparaat (ingetrokken of onbekend)."""


class NotPaired(CloudError):
    pass


class AccessBlocked(CloudError):
    """Cloudflare Access laat dit verzoek niet door (geen of een ongeldig servicetoken)."""


_ACCESS_MESSAGE = ("Cloudflare Access blokkeert de slingbag. Zet het servicetoken in "
                   "/etc/slingbag/cloud-toegang.json (zie docs/cloudflare-access.md) en herstart de dienst.")


def _blocked_by_access(resp: "HttpResponse") -> bool:
    """Access antwoordt met een doorverwijzing naar de inlogpagina of met een HTML-foutpagina; de cloud zelf
    antwoordt altijd met JSON. Zo wordt een Access-weigering nooit aangezien voor 'apparaat ingetrokken'."""
    if 300 <= resp.status < 400:
        return True
    if resp.status in (401, 403):
        kind = str(resp.headers.get("content-type", "")).lower()
        return "html" in kind or (not kind and resp.body[:1] == b"<")
    return False


@dataclass
class HttpResponse:
    status: int
    headers: dict = field(default_factory=dict)
    body: bytes = b""
    stream: object | None = None  # iterabel met regels (bytes) bij ``stream=True``

    def json(self):
        try:
            return loads(self.body) if self.body else None
        except CanonicalError as exc:
            raise CloudError("De cloud stuurde ongeldige JSON.") from exc

    def lines(self) -> Iterator[str]:
        for raw in self.stream or []:
            yield (raw.decode("utf-8", errors="replace") if isinstance(raw, bytes) else str(raw)).strip()

    def close(self) -> None:
        close = getattr(self.stream, "close", None)
        if close:
            close()


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


_OPENER = urllib.request.build_opener(_NoRedirect)


class UrllibTransport:
    """Echte HTTPS-verzoeken. Een HTTP-fout geeft een antwoord met die status, geen uitzondering."""

    def request(self, method: str, url: str, body: bytes | None = None, headers: dict | None = None,
                timeout: float = 20, stream: bool = False) -> HttpResponse:
        req = urllib.request.Request(url, data=body, method=method, headers=headers or {})
        try:
            # Geen doorverwijzingen volgen: Access stuurt naar een inlogpagina en dan mogen de headers
            # (met het servicetoken) nooit naar een ander adres.
            resp = _OPENER.open(req, timeout=timeout)
        except urllib.error.HTTPError as exc:
            return HttpResponse(exc.code, {k.lower(): v for k, v in exc.headers.items()}, exc.read()[:65536])
        except (urllib.error.URLError, socket.timeout, TimeoutError, ConnectionError, OSError) as exc:
            raise CloudOffline(f"Geen verbinding met de cloud ({getattr(exc, 'reason', exc)}).") from exc
        headers = {k.lower(): v for k, v in resp.headers.items()}
        if stream:
            return HttpResponse(resp.status, headers, b"", resp)
        try:
            data = resp.read()
        except (socket.timeout, TimeoutError, ConnectionError, OSError) as exc:
            raise CloudOffline(f"Verbinding met de cloud onderbroken ({exc}).") from exc
        finally:
            resp.close()
        return HttpResponse(resp.status, headers, data)


def _error_message(resp: HttpResponse) -> tuple[str, str]:
    try:
        data = json.loads(resp.body.decode("utf-8"))
        err = data.get("error") if isinstance(data, dict) else None
        if isinstance(err, dict):
            return str(err.get("message") or "")[:300], str(err.get("code") or "")[:40]
    except (ValueError, UnicodeDecodeError, AttributeError):
        pass
    return "", ""


class CloudClient:
    def __init__(self, identity: DeviceIdentity, trust: TrustStore, pairing: Callable[[], dict | None],
                 transport=None, clock: Callable[[], float] = time.time, software: str = "",
                 access: dict | None = None):
        self.identity = identity
        self.trust = trust
        self.pairing = pairing          # geeft de huidige koppeling (device_id, api_base, ...) of None
        self.transport = transport or UrllibTransport()
        self.clock = clock
        self.software = software
        self.access = dict(access or {})  # CF-Access-Client-Id/-Secret, alleen over https
        self._token: tuple[str, float, str] | None = None  # (token, verloopt, device_id)
        self._token_lock = threading.Lock()

    # --- algemeen ------------------------------------------------------------------------

    def access_headers(self, base: str) -> dict:
        """Servicetoken voor Cloudflare Access; alleen over https, nooit over een onbeveiligde verbinding."""
        return dict(self.access) if base.startswith("https://") else {}

    def _headers(self, extra: dict | None = None) -> dict:
        headers = {"Accept": "application/json", "User-Agent": f"slingbag/{self.software}"}
        headers.update(extra or {})
        return headers

    def _send(self, base: str, method: str, path: str, body=None, token: str | None = None,
              timeout: float = 20, stream: bool = False, raw: bytes | None = None,
              content_type: str = "application/json") -> HttpResponse:
        headers = self._headers(self.access_headers(base))
        data = raw
        if body is not None:
            data = json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        if data is not None:
            headers["Content-Type"] = content_type
        if token:
            headers["Authorization"] = f"Bearer {token}"
        resp = self.transport.request(method, base.rstrip("/") + path, data, headers, timeout, stream)
        if _blocked_by_access(resp):
            resp.close()
            raise AccessBlocked(_ACCESS_MESSAGE)
        return resp

    @staticmethod
    def _raise_for(resp: HttpResponse, what: str) -> None:
        if 200 <= resp.status < 300:
            return
        message, code = _error_message(resp)
        text = f"{what}: de cloud gaf {resp.status}" + (f" ({message})" if message else ".")
        if resp.status == 403:
            raise DeviceRevoked(resp.status, text, code)
        raise CloudHTTPError(resp.status, text, code)

    def _paired(self) -> dict:
        pairing = self.pairing()
        if not pairing:
            raise NotPaired("De slingbag is niet gekoppeld.")
        return pairing

    # --- koppelen ----------------------------------------------------------------------------

    def claim(self, api_base: str, claim: dict) -> dict:
        resp = self._send(api_base, "POST", "/v1/pairing/claim", claim)
        if resp.status in (400, 404, 409, 429):
            message, code = _error_message(resp)
            reason = {404: "De koppelcode is onbekend of verlopen.",
                      409: "De koppelcode is al gebruikt, of deze slingbag is al aan een ander apparaat gekoppeld.",
                      400: "De cloud accepteert het koppelverzoek niet.",
                      429: "Te veel pogingen; wacht even en probeer het opnieuw."}[resp.status]
            raise CloudHTTPError(resp.status, reason, code)
        self._raise_for(resp, "Koppelen")
        return resp.json()

    # --- apparaattoken ----------------------------------------------------------------------

    def forget_token(self) -> None:
        with self._token_lock:
            self._token = None

    def token(self) -> str:
        pairing = self._paired()
        with self._token_lock:
            if (self._token and self._token[2] == pairing["device_id"]
                    and self._token[1] - self.clock() > TOKEN_REFRESH_S):
                return self._token[0]
            base = pairing["api_base"]
            resp = self._send(base, "POST", "/v1/device/auth/challenge", {"device_id": pairing["device_id"]})
            self._raise_for(resp, "Uitdaging ophalen")
            try:
                answer = challenge_response(self.identity, resp.json(), self.trust, pairing["device_id"])
            except ProtocolError as exc:
                raise CloudError(f"De uitdaging van de cloud klopt niet: {exc}") from exc
            resp = self._send(base, "POST", "/v1/device/auth/token", answer)
            if resp.status == 401:
                raise CloudHTTPError(401, "De cloud herkent de sleutel van deze slingbag niet.")
            self._raise_for(resp, "Apparaattoken ophalen")
            data = resp.json() or {}
            token = data.get("token")
            try:
                claims = token_claims(token, self.trust)
                expires = parse_utc(claims.get("exp"))
            except ProtocolError as exc:
                raise CloudError(f"Het apparaattoken klopt niet: {exc}") from exc
            if claims.get("device_id") != pairing["device_id"]:
                raise CloudError("Het apparaattoken is voor een ander apparaat.")
            # De eigen klok kan afwijken (geen klokbatterij): reken met de looptijd uit het token.
            lifetime = max(0.0, expires - parse_utc(claims.get("iat")))
            self._token = (token, self.clock() + lifetime, pairing["device_id"])
            return token

    def call(self, method: str, path: str, body=None, timeout: float = 20, stream: bool = False,
             raw: bytes | None = None) -> HttpResponse:
        """Verzoek met apparaattoken; na een ``401`` één keer een nieuw token proberen."""
        pairing = self._paired()
        for attempt in (1, 2):
            resp = self._send(pairing["api_base"], method, path, body, self.token(), timeout, stream, raw)
            if resp.status != 401 or attempt == 2:
                return resp
            resp.close()
            self.forget_token()
        return resp  # pragma: no cover

    # --- sync -------------------------------------------------------------------------------

    def get_settings(self, known_version: int):
        resp = self.call("GET", f"/v1/device/settings?known_version={int(known_version)}")
        if resp.status == 204:
            return None
        self._raise_for(resp, "Instellingen ophalen")
        return resp.json()

    def ack_settings(self, report: dict) -> None:
        """Bevestiging van een pakket als door de Pi ondertekend rapport ``settings_result``."""
        self._raise_for(self.call("POST", "/v1/device/settings/ack", report), "Instellingen bevestigen")

    def post_events(self, batch: dict) -> dict:
        resp = self.call("POST", "/v1/device/events", batch, timeout=30)
        self._raise_for(resp, "Gebeurtenissen versturen")
        data = resp.json()
        if not isinstance(data, dict) or not isinstance(data.get("ack"), dict):
            raise CloudError("De cloud gaf geen ondertekende bevestiging (ack) terug.")
        return data

    def post_transcript(self, body: dict) -> int:
        """Transcriptie van één gesprek (alleen met toestemming). Geeft de HTTP-status; de inhoud komt nooit in het log.

        ``PUT /v1/device/conversations/{conversation_id}/transcript`` (idempotent per gesprek); kent de
        cloud die route niet, dan ``POST /v1/device/transcripts`` met hetzelfde bericht en het id erin.
        """
        upload = {k: v for k, v in body.items() if k != "conversation_id"}
        resp = self.call("PUT", f"/v1/device/conversations/{body['conversation_id']}/transcript", upload, timeout=30)
        resp.close()
        if resp.status in (404, 405):
            resp = self.call("POST", "/v1/device/transcripts", body, timeout=30)
            resp.close()
        return resp.status

    def unpair(self) -> None:
        """Meldt de cloud dat de slingbag lokaal wordt ontkoppeld. ``403``/``404``: de cloud kent hem al niet meer."""
        resp = self.call("POST", "/v1/device/unpair", {}, timeout=10)
        if resp.status in (403, 404):
            return
        self._raise_for(resp, "Ontkoppelen melden")

    def websocket_url(self) -> str:
        base = self._paired()["api_base"]
        if base.startswith("https://"):
            return "wss://" + base[len("https://"):] + "/v1/device/ws"
        if base.startswith("http://"):
            return "ws://" + base[len("http://"):] + "/v1/device/ws"
        raise CloudError("Ongeldig API-adres.")
