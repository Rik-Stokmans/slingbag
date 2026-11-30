"""Hulpknop via de AI-gateway van de cloud in plaats van rechtstreeks via OpenRouter.

``CloudAIClient`` heeft dezelfde methoden als ``OpenRouterClient`` (``openrouter.py``), zodat
``assistent.py`` en ``stem.py`` niet hoeven te weten welke route er wordt gebruikt. De gateway
(``/v1/device/ai/*`` in ``cloud/api/openapi.yaml``) kiest per organisatie het model, de stem en
het denkniveau, vraagt OpenRouter om ``zdr`` en ``data_collection: deny`` en houdt de kosten bij.
De Pi heeft dan geen eigen OpenRouter-sleutel nodig. Herinneringen blijven op de Pi: de
geheugenprompt gaat mee voor één aanroep en wordt in de cloud niet bewaard.

``AIRouter`` kiest per aanroep: via de cloud als dat is ingesteld en de slingbag gekoppeld is,
anders rechtstreeks (zoals in 0.5).
"""

from __future__ import annotations

import base64
import logging
import socket
import time
from typing import Callable

from ..openrouter import AIUnavailable, ChatResult, parse_stream
from .client import CloudClient, CloudError

log = logging.getLogger(__name__)


class CloudAIClient:
    def __init__(self, client: CloudClient, ready: Callable[[], bool],
                 on_usage: Callable[[dict], None] | None = None):
        self.client = client
        self.ready = ready          # gekoppeld en niet ingetrokken
        self.on_usage = on_usage

    def available(self) -> bool:
        return bool(self.ready())

    def _emit(self, soort: str, began: float, ok: bool, data: dict | None = None, **extra) -> None:
        if self.on_usage is None:
            return
        from ..kosten import usage_fields
        data = data if isinstance(data, dict) else {}
        entry = {"soort": soort, "model": str(data.get("model") or "cloud-gateway")[:100], "ok": ok,
                 "duur_s": time.monotonic() - began, **usage_fields(data.get("usage")),
                 **{k: v for k, v in extra.items() if v is not None}}
        try:
            self.on_usage(entry)
        except Exception:
            log.exception("Kostenlog bijwerken mislukt")

    def _post(self, path: str, body: dict, timeout: float = 30, stream: bool = False):
        if not self.available():
            raise AIUnavailable("De slingbag is niet gekoppeld met de cloud.")
        try:
            resp = self.client.call("POST", path, body, timeout=timeout, stream=stream)
        except CloudError as exc:
            raise AIUnavailable(f"AI-gateway van de cloud niet bereikbaar ({exc}).") from exc
        if not 200 <= resp.status < 300:
            resp.close()
            hint = " (geen AI ingesteld of tijdelijk niet beschikbaar)" if resp.status == 503 else ""
            raise AIUnavailable(f"AI-gateway gaf fout {resp.status}{hint}.")
        return resp

    def check(self) -> dict:
        try:
            self.client.token()
        except CloudError as exc:
            raise AIUnavailable(f"De cloud is niet bereikbaar ({exc}).") from exc
        return {"limiet": None, "verbruikt": None, "via": "cloud"}

    def transcribe(self, wav: bytes, language: str = "nl") -> str:
        body = {"input_audio": {"data": base64.b64encode(wav).decode("ascii"), "format": "wav"},
                "language": language if language in ("nl", "en") else "nl"}
        began = time.monotonic()
        try:
            data = self._post("/v1/device/ai/transcribe", body).json() or {}
        except (AIUnavailable, CloudError) as exc:
            self._emit("transcriptie", began, False)
            raise exc if isinstance(exc, AIUnavailable) else AIUnavailable(str(exc))
        self._emit("transcriptie", began, True, data)
        return str(data.get("text") or "").strip()

    def speech(self, text: str) -> bytes:
        """16-bit mono PCM op 24 kHz. Stem en tempo kiest de cloud (instellingen van de organisatie)."""
        body = {"input": text[:1000], "response_format": "pcm", "purpose": "spraak"}
        began = time.monotonic()
        try:
            pcm = self._post("/v1/device/ai/speech", body).body
        except AIUnavailable:
            self._emit("stem", began, False, tekens=len(text))
            raise
        self._emit("stem", began, True, tekens=len(text))
        return pcm

    def chat(self, messages: list[dict], max_tokens: int = 1500, json_mode: bool = False,
             model: str | None = None, effort: str = "medium", soort: str = "geheugen") -> str:
        """Het geheugen (JSON) gaat via ``/memory`` met het geheugenmodel van de organisatie; de rest via ``/chat``."""
        began = time.monotonic()
        try:
            if soort == "geheugen" or json_mode:
                data = self._post("/v1/device/ai/memory", {"messages": messages[:4]}, timeout=60).json() or {}
                self._emit(soort, began, True, data)
                return str(data.get("content") or "")
            body = {"messages": messages, "stream": False, "max_tokens": max(1, min(4000, max_tokens))}
            data = self._post("/v1/device/ai/chat", body, timeout=60).json() or {}
        except (AIUnavailable, CloudError) as exc:
            self._emit(soort, began, False)
            raise exc if isinstance(exc, AIUnavailable) else AIUnavailable(str(exc))
        self._emit(soort, began, True, data)
        try:
            return data["choices"][0]["message"].get("content") or ""
        except (KeyError, IndexError, TypeError) as exc:
            raise AIUnavailable("Onverwacht antwoord van de AI-gateway.") from exc

    def chat_stream(self, messages: list[dict], tools: list[dict] | None = None,
                    on_text: Callable[[str], None] | None = None,
                    should_stop: Callable[[], bool] | None = None,
                    max_tokens: int = 1000, meta: dict | None = None) -> ChatResult:
        body = {"messages": messages, "stream": True, "max_tokens": max(1, min(4000, max_tokens))}
        if tools:
            body["tools"] = tools
        began = time.monotonic()
        first: dict = {}

        def text_seen(chunk: str) -> None:
            first.setdefault("token", time.monotonic() - began)
            if on_text:
                on_text(chunk)

        try:
            resp = self._post("/v1/device/ai/chat", body, stream=True)
        except AIUnavailable:
            self._emit("gesprek", began, False)
            raise
        try:
            result = parse_stream(resp.lines(), text_seen, should_stop)
        except (socket.timeout, TimeoutError, ConnectionError, OSError) as exc:
            self._emit("gesprek", began, False)
            raise AIUnavailable(f"Verbinding met de AI-gateway onderbroken ({exc}).") from exc
        except AIUnavailable:
            self._emit("gesprek", began, False)
            raise
        finally:
            resp.close()
        self._emit("gesprek", began, True, {"usage": result.usage},
                   eerste_token_s=first.get("token"), eerste_zin_s=(meta or {}).get("zin"))
        return result

    def prewarm(self, messages: list[dict], tools: list[dict] | None = None) -> dict:
        """De gateway kent geen apart opwarmen: één aanroep met het kleinste antwoord (1 token)."""
        body = {"messages": messages, "stream": False, "max_tokens": 1}
        if tools:
            body["tools"] = tools
        began = time.monotonic()
        try:
            data = self._post("/v1/device/ai/chat", body).json() or {}
        except (AIUnavailable, CloudError) as exc:
            self._emit("opwarmen", began, False)
            raise exc if isinstance(exc, AIUnavailable) else AIUnavailable(str(exc))
        self._emit("opwarmen", began, True, data)
        return data.get("usage") or {}


class AIRouter:
    """Zelfde methoden als ``OpenRouterClient``; kiest per aanroep de route."""

    def __init__(self, direct, cloud: CloudAIClient | None, use_cloud: Callable[[], bool]):
        self.direct = direct
        self.cloud = cloud
        self.use_cloud = use_cloud

    @property
    def on_usage(self):
        return self.direct.on_usage

    def route(self) -> str:
        if self.cloud is not None and self.use_cloud() and self.cloud.available():
            return "cloud"
        return "direct"

    def _pick(self):
        return self.cloud if self.route() == "cloud" else self.direct

    def available(self) -> bool:
        return self._pick().available()

    def check(self) -> dict:
        return {"via": "openrouter", **self._pick().check()} if self.route() == "direct" else self.cloud.check()

    def transcribe(self, wav: bytes, language: str = "nl") -> str:
        return self._pick().transcribe(wav, language=language)

    def speech(self, text: str) -> bytes:
        return self._pick().speech(text)

    def chat(self, messages, **kwargs) -> str:
        return self._pick().chat(messages, **kwargs)

    def chat_stream(self, messages, tools=None, **kwargs) -> ChatResult:
        return self._pick().chat_stream(messages, tools, **kwargs)

    def prewarm(self, messages, tools=None) -> dict:
        return self._pick().prewarm(messages, tools)


__all__ = ["AIRouter", "CloudAIClient"]
