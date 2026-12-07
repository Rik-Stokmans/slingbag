"""Nepcloud voor de tests: speelt de cloud-API na volgens docs/protocol.md, zonder netwerk.

Ondertekent met de testsleutel uit docs/protocol-testvectors.json (``cloud-test-1``) en
controleert wat de Pi stuurt zoals de echte API dat zou doen (vorm van gebeurtenissen en
samenvattingen, handtekeningen, idempotent op seq).
"""

from __future__ import annotations

import json
import re
import secrets
import time
import uuid
from pathlib import Path
from urllib.parse import parse_qs, urlparse

from slingbag.cloud import ed25519
from slingbag.cloud.canonical import DOMAINS, b64url, b64url_decode, canonical, fingerprint, signing_input
from slingbag.cloud.client import CloudOffline, HttpResponse
from slingbag.cloud.protocol import format_utc, normalize_code

VECTORS = json.loads((Path(__file__).resolve().parent.parent / "docs" / "protocol-testvectors.json")
                     .read_text(encoding="utf-8"))
CLOUD_SEED = bytes.fromhex(VECTORS["keys"]["cloud"]["seed_hex"])
DEVICE_SEED = bytes.fromhex(VECTORS["keys"]["device"]["seed_hex"])
CLOUD_KEY_ID = VECTORS["keys"]["cloud"]["key_id"]
CLOUD_PUBLIC = VECTORS["keys"]["cloud"]["public_key"]
TRUSTED = [{"key_id": CLOUD_KEY_ID, "public_key": CLOUD_PUBLIC}]
BASE = "https://api.slingbag.test"

EVENT_FIELDS = {"seq", "ts", "type", "session", "state", "activity", "step", "detail", "summary", "help_request"}
HELP_REQUEST_FIELDS = {"category", "reason", "urgent", "requested_at"}  # plus optioneel outcome
HELP_REQUEST_OUTCOMES = {None, "begeleider_gemeld", "bericht_klaargezet"}
SUMMARY_FIELDS = {"category", "outcome", "urgent", "turns", "misunderstandings", "duration_s", "started_at", "text"}
CATEGORIES = {"activiteit", "orientatie", "herinnering", "gezelschap", "praktisch", "gezondheid", "onrust",
              "begeleider", "technisch", "overig"}
OUTCOMES = {"opgelost", "activiteit_gestart", "begeleider_ingeschakeld", "doorverwezen_noodplan", "afgebroken",
            "niet_begrepen", "technische_fout"}


def trust_file(path: Path, bases=(BASE,), keys=None) -> Path:
    """Schrijft een sleutellijst zoals ``slingbag/cloud_keys.json`` (met de testsleutel) en geeft het pad."""
    path = Path(path)
    path.write_text(json.dumps({"keys": TRUSTED if keys is None else keys, "api_bases": list(bases)}))
    return path


def cloud_sign(domain: str, message: dict, seed: bytes = CLOUD_SEED, key_id: str = CLOUD_KEY_ID) -> dict:
    unsigned = {k: v for k, v in message.items() if k != "signature"}
    unsigned["key_id"] = key_id
    return {**unsigned, "signature": b64url(ed25519.sign(seed, signing_input(domain, unsigned)))}


class FakeCloud:
    def __init__(self, clock=time.time):
        self.clock = clock
        self.codes = {"K7QM4R9X"}
        self.devices: dict[str, dict] = {}       # device_id -> {public_key, revoked}
        self.packages: dict[str, list] = {}       # device_id -> ondertekende pakketten
        self.events: dict[str, dict[int, dict]] = {}
        self.acks: list[dict] = []
        self.requests: list[tuple] = []
        self.urls: list[str] = []                  # volledige adressen (welke host kreeg het verzoek)
        self.batches: list[dict] = []
        self.offline = False
        self.fail_events = 0                       # zoveel keer 500 op events
        self.reject_types: set[str] = set()        # gebeurtenistypen die de cloud met 422 weigert
        self.transcripts: list[dict] = []
        self.transcript_status = 201
        self.transcript_put = True                 # False: de cloud kent alleen POST /v1/device/transcripts
        self.unpaired: list[str] = []
        self.ack_mode = "ok"                       # "geen" of "vervalst": bevestiging van events weglaten/aanpassen
        self.ai_requests: list[tuple[str, dict]] = []
        self.sse = [
            'data: {"choices":[{"delta":{"content":"Het is "}}]}',
            ": OPENROUTER PROCESSING",
            'data: {"choices":[{"delta":{"content":"maandag."},"finish_reason":"stop"}],'
            '"usage":{"prompt_tokens":10,"completion_tokens":3,"cost":0.0001}}',
            "data: [DONE]",
        ]

    # --- hulpmiddelen voor tests --------------------------------------------------------------

    def publish(self, device_id: str, payload: dict, version: int | None = None, **overrides) -> dict:
        packages = self.packages.setdefault(device_id, [])
        version = version or (packages[-1]["version"] + 1 if packages else 1)
        package = cloud_sign(DOMAINS["settings"], {"device_id": device_id, "version": version,
                                                   "issued_at": format_utc(self.clock()), "payload": payload,
                                                   **overrides})
        packages.append(package)
        return package

    def command(self, device_id: str, command: str, args: dict, ttl: int = 60, issued: float | None = None) -> dict:
        issued = self.clock() if issued is None else issued
        return cloud_sign(DOMAINS["command"], {"cmd_id": str(uuid.uuid4()), "device_id": device_id,
                                               "command": command, "args": args, "issued_at": format_utc(issued),
                                               "expires_at": format_utc(issued + ttl)})

    def relay_token(self, device_id: str, ttl: int = 300) -> dict:
        now = self.clock()
        return cloud_sign(DOMAINS["relay"], {"device_id": device_id, "scope": ["log"],
                                             "issued_at": format_utc(now), "expires_at": format_utc(now + ttl)})

    def claim_result(self, public_key: str) -> dict:
        device_id = str(uuid.uuid4())
        self.devices[device_id] = {"public_key": public_key, "revoked": False}
        return {"device_id": device_id, "org_id": str(uuid.uuid4()), "client_id": str(uuid.uuid4()),
                "cloud_keys": [{"key_id": CLOUD_KEY_ID, "alg": "Ed25519", "public_key": CLOUD_PUBLIC,
                                "fingerprint": fingerprint(b64url_decode(CLOUD_PUBLIC)), "current": True}],
                "api_base": BASE}

    def verify_report(self, report: dict, kind: str) -> dict:
        """Controleert een apparaatmelding zoals de API: handtekening met de apparaatsleutel, vorm en soort."""
        assert set(report) == {"device_id", "kind", "body", "ts", "signature"}, report
        assert report["kind"] == kind
        device = self.devices[report["device_id"]]
        assert ed25519.verify(b64url_decode(device["public_key"]), signing_input(DOMAINS["device_report"], report),
                              b64url_decode(report["signature"]))
        return report["body"]

    def event_ack(self, device_id: str, ack_seq: int | None = None) -> dict:
        """Ondertekende bevestiging van ontvangen gebeurtenissen (domein ``slingbag/event-ack/v1``)."""
        seq = self.ack_seq(device_id) if ack_seq is None else ack_seq
        return cloud_sign(DOMAINS["event_ack"], {"device_id": device_id, "ack_seq": seq,
                                                 "ts": format_utc(self.clock())})

    def relay_events(self, batch: dict) -> dict:
        """``POST /v1/relay/devices/{id}/events``: controleert de apparaathandtekening, bewaart en bevestigt."""
        device = self.devices[batch["device_id"]]
        assert ed25519.verify(b64url_decode(device["public_key"]), signing_input(DOMAINS["event_batch"], batch),
                              b64url_decode(batch["signature"]))
        stored = self.events.setdefault(batch["device_id"], {})
        for event in batch["events"]:
            stored.setdefault(event["seq"], event)
        return {"accepted": len(batch["events"]), "duplicates": 0, "ack_seq": self.ack_seq(batch["device_id"]),
                "ack": self.event_ack(batch["device_id"])}

    def ack_seq(self, device_id: str) -> int:
        seqs, n = self.events.get(device_id, {}), 0
        while n + 1 in seqs:
            n += 1
        return n

    # --- transport ---------------------------------------------------------------------------

    def request(self, method, url, body=None, headers=None, timeout=20, stream=False):
        self.urls.append(url)
        if self.offline:
            raise CloudOffline("Geen verbinding met de cloud (test).")
        parsed = urlparse(url)
        data = json.loads(body.decode("utf-8")) if body else None
        self.requests.append((method, parsed.path))
        handler = getattr(self, "_" + method.lower() + parsed.path.replace("/", "_").replace("-", "_"), None)
        match = re.fullmatch(r"/v1/device/conversations/([A-Za-z0-9_-]{1,64})/transcript", parsed.path)
        if match and method == "PUT" and self.transcript_put:
            handler = lambda data, **kw: self._put_transcript(data, conversation_id=match.group(1), **kw)  # noqa: E731
        if handler is None:
            return self._json(404, {"error": {"code": "niet_gevonden", "message": "Onbekende route.",
                                              "request_id": "t"}})
        if parsed.path.startswith("/v1/device/") and not parsed.path.startswith("/v1/device/auth/"):
            device_id = self._auth(headers or {})
            if device_id is None:
                return self._json(401, {"error": {"code": "niet_ingelogd", "message": "Token ongeldig.",
                                                  "request_id": "t"}})
            return handler(data, device_id=device_id, query=parse_qs(parsed.query), stream=stream)
        return handler(data)

    @staticmethod
    def _json(status: int, data) -> HttpResponse:
        return HttpResponse(status, {"content-type": "application/json"},
                            json.dumps(data).encode("utf-8") if data is not None else b"")

    def _auth(self, headers: dict):
        token = (headers.get("Authorization") or "").removeprefix("Bearer ")
        parts = token.split(".")
        if len(parts) != 3 or parts[0] != "sbd1":
            return None
        raw = b64url_decode(parts[1])
        if not ed25519.verify(ed25519.public_key(CLOUD_SEED), DOMAINS["device_token"].encode() + b"\n" + raw,
                              b64url_decode(parts[2])):
            return None
        claims = json.loads(raw)
        device = self.devices.get(claims["device_id"])
        if not device or device["revoked"]:
            return None
        return claims["device_id"]

    def _post_v1_pairing_claim(self, data):
        try:
            code = normalize_code(data["code"])
        except Exception:
            return self._json(400, {"error": {"code": "validatie", "message": "Code ongeldig.", "request_id": "t"}})
        public = b64url_decode(data["public_key"])
        proof_input = DOMAINS["pairing_claim"].encode() + b"\n" + canonical(
            {"code": code, "public_key": data["public_key"]})
        if not ed25519.verify(public, proof_input, b64url_decode(data["proof"])):
            return self._json(400, {"error": {"code": "validatie", "message": "Bewijs klopt niet.",
                                              "request_id": "t"}})
        if code not in self.codes:
            return self._json(404, {"error": {"code": "niet_gevonden", "message": "Onbekende code.",
                                              "request_id": "t"}})
        self.codes.discard(code)
        return self._json(201, self.claim_result(data["public_key"]))

    def _post_v1_device_auth_challenge(self, data):
        return self._json(200, cloud_sign(DOMAINS["challenge"], {
            "device_id": data["device_id"], "nonce": b64url(secrets.token_bytes(32)),
            "expires_at": format_utc(self.clock() + 60)}))

    def _post_v1_device_auth_token(self, data):
        challenge = data["challenge"]
        if not ed25519.verify(ed25519.public_key(CLOUD_SEED), signing_input(DOMAINS["challenge"], challenge),
                              b64url_decode(challenge["signature"])):
            return self._json(401, {"error": {"code": "niet_ingelogd", "message": "x", "request_id": "t"}})
        device = self.devices.get(challenge["device_id"])
        if device is None:
            return self._json(401, {"error": {"code": "niet_ingelogd", "message": "x", "request_id": "t"}})
        if device["revoked"]:
            return self._json(403, {"error": {"code": "geen_toegang", "message": "Ingetrokken.",
                                              "request_id": "t"}})
        signed = DOMAINS["device_auth"].encode() + b"\n" + canonical(challenge)
        if not ed25519.verify(b64url_decode(device["public_key"]), signed, b64url_decode(data["device_signature"])):
            return self._json(401, {"error": {"code": "niet_ingelogd", "message": "x", "request_id": "t"}})
        now = self.clock()
        claims = {"client_id": "c", "device_id": challenge["device_id"], "exp": format_utc(now + 900),
                  "iat": format_utc(now), "key_id": CLOUD_KEY_ID, "org_id": "o"}
        raw = canonical(claims)
        sig = ed25519.sign(CLOUD_SEED, DOMAINS["device_token"].encode() + b"\n" + raw)
        return self._json(200, {"token": f"sbd1.{b64url(raw)}.{b64url(sig)}", "expires_at": claims["exp"]})

    def _get_v1_device_settings(self, data, device_id, query, stream):
        known = int(query.get("known_version", ["0"])[0])
        packages = self.packages.get(device_id, [])
        if not packages or packages[-1]["version"] <= known:
            return self._json(204, None)
        return self._json(200, packages[-1])

    def _post_v1_device_settings_ack(self, data, device_id, query, stream):
        # Zoals de API: alleen een door het apparaat ondertekend rapport settings_result.
        body = self.verify_report(data, "settings_result")
        assert data["device_id"] == device_id
        self.acks.append({k: v for k, v in body.items() if k != "t"})
        return self._json(204, None)

    def _post_v1_device_events(self, data, device_id, query, stream):
        if self.fail_events:
            self.fail_events -= 1
            return self._json(500, {"error": {"code": "intern", "message": "Even niet.", "request_id": "t"}})
        bad = {f"events[{i}].type": "Geweigerd (test)." for i, e in enumerate(data["events"])
               if e["type"] in self.reject_types}
        if bad:
            self.batches.append({"geweigerd": [e["seq"] for e in data["events"]]})
            return self._json(422, {"error": {"code": "validatie", "message": "Ongeldige gebeurtenis.",
                                              "request_id": "t", "fields": bad}})
        assert data["device_id"] == device_id
        assert 1 <= len(data["events"]) <= 500
        self.batches.append(data)
        stored = self.events.setdefault(device_id, {})
        accepted = duplicates = 0
        for event in data["events"]:
            assert set(event) <= EVENT_FIELDS, set(event) - EVENT_FIELDS
            assert {"seq", "ts", "type"} <= set(event)
            assert len(event.get("detail", "")) <= 500 and len(event.get("session", "")) <= 40
            if event["type"] == "gesprek_samenvatting":
                summary = event["summary"]
                assert set(summary) == SUMMARY_FIELDS
                assert summary["category"] in CATEGORIES and summary["outcome"] in OUTCOMES
                assert len(summary["text"]) <= 300
            else:
                assert "summary" not in event
            if event["type"] == "hulpvraag":
                # Zoals de cloud (docs/protocol.md 6.5): vaste velden, onbekende velden geweigerd.
                request = event["help_request"]
                assert HELP_REQUEST_FIELDS <= set(request) <= HELP_REQUEST_FIELDS | {"outcome"}, set(request)
                assert request["category"] in CATEGORIES and isinstance(request["urgent"], bool)
                assert 1 <= len(request["reason"]) <= 200
                assert request.get("outcome") in HELP_REQUEST_OUTCOMES
            else:
                assert "help_request" not in event
            if event["seq"] in stored:
                duplicates += 1
            else:
                stored[event["seq"]] = event
                accepted += 1
        result = {"accepted": accepted, "duplicates": duplicates, "ack_seq": self.ack_seq(device_id),
                  "ack": self.event_ack(device_id)}
        if self.ack_mode == "geen":          # een cloud (of tussenpersoon) zonder ondertekende bevestiging
            del result["ack"]
        elif self.ack_mode == "vervalst":    # ack_seq achteraf opgehoogd: handtekening klopt niet meer
            result["ack"] = {**result["ack"], "ack_seq": result["ack_seq"] + 1000}
        return self._json(200, result)

    def _put_transcript(self, data, conversation_id, device_id, query, stream):
        # PUT /v1/device/conversations/{conversation_id}/transcript, zoals de Go-API.
        assert set(data) <= {"started_at", "turns", "summary_seq"} and {"started_at", "turns"} <= set(data)
        return self._post_v1_device_transcripts({"conversation_id": conversation_id, **data}, device_id, query, stream)

    def _post_v1_device_transcripts(self, data, device_id, query, stream):
        assert set(data) == {"conversation_id", "started_at", "turns"}
        assert 1 <= len(data["turns"]) <= 200
        assert all(set(t) == {"role", "text"} and t["role"] in ("gebruiker", "assistent") for t in data["turns"])
        assert len(json.dumps(data, ensure_ascii=False).encode("utf-8")) <= 128 * 1024
        self.transcripts.append(data)
        return self._json(self.transcript_status, {"id": data["conversation_id"]}
                          if self.transcript_status < 300 else None)

    def _post_v1_device_unpair(self, data, device_id, query, stream):
        self.unpaired.append(device_id)
        self.devices[device_id]["revoked"] = True
        return self._json(204, None)

    # --- AI-gateway --------------------------------------------------------------------------

    def _post_v1_device_ai_chat(self, data, device_id, query, stream):
        self.ai_requests.append(("chat", data))
        if data.get("stream"):
            return HttpResponse(200, {"content-type": "text/event-stream"}, b"",
                                [line.encode() + b"\n" for line in self.sse])
        return self._json(200, {"model": "anthropic/claude-sonnet-5.5",
                                "choices": [{"message": {"content": "Hallo."}}],
                                "usage": {"prompt_tokens": 5, "completion_tokens": 1}})

    def _post_v1_device_ai_memory(self, data, device_id, query, stream):
        self.ai_requests.append(("memory", data))
        return self._json(200, {"content": '{"toevoegen": [], "bijwerken": [], "verwijderen": []}'})

    def _post_v1_device_ai_transcribe(self, data, device_id, query, stream):
        self.ai_requests.append(("transcribe", data))
        return self._json(200, {"text": " Hoe laat is het? "})

    def _post_v1_device_ai_speech(self, data, device_id, query, stream):
        self.ai_requests.append(("speech", data))
        return HttpResponse(200, {"content-type": "audio/pcm"}, b"\x00\x01" * 10)
