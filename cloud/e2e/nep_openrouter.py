"""Nep-OpenRouter voor de rooktest: vaste antwoorden, geen echte AI en geen kosten.

De Go-API krijgt ``OPENROUTER_BASE_URL=http://127.0.0.1:<poort>/api/v1`` en een nep-sleutel. Zo
loopt de hulpknop van de gesimuleerde slingbag echt via de AI-gateway van de cloud, zonder dat er
een verzoek naar een AI-dienst gaat.

Elk verzoek komt als één JSON-regel in ``--log`` (pad, model, provider-voorkeuren, stream, aantal
tools), zonder berichtinhoud, zodat de rooktest kan controleren wat de gateway meestuurt.

    python cloud/e2e/nep_openrouter.py --poort 8099 --log verzoeken.jsonl
"""

from __future__ import annotations

import argparse
import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MEMORY_ANSWER = {
    "toevoegen": [{"tekst": "Vraagt vaak welke dag het is.", "soort": "routine"}],
    "bijwerken": [],
    "verwijderen": [],
    # Categorie en uitkomst zijn de waarden uit het protocol (docs/protocol.md 6.4); de Pi neemt die zo over.
    "samenvatting": {"categorie": "orientatie", "uitkomst": "opgelost", "spoed": False, "beurten": 2,
                     "niet_verstaan": 0,
                     # Met naam: de Pi moet die vervangen voordat de samenvatting de cloud in gaat.
                     "korte_samenvatting": "Mevrouw Jansen vroeg welke dag het is en kreeg antwoord."},
}

USAGE = {"prompt_tokens": 812, "completion_tokens": 12, "total_tokens": 824, "cost": 0.0026}

# Suggesties bij een patroon (internal/trends): de vorm uit de vaste prompt van de cloud.
SUGGESTION_ANSWER = {"suggesties": [
    {"soort": "label_foto", "tekst": "Zet een label met een foto van borden op de kast waar de borden staan."},
    {"soort": "vaste_plek", "tekst": "Zet de borden altijd op dezelfde plank, op ooghoogte."},
]}

# Hulpvraag "waar staan de borden": het nepmodel schakelt de begeleider in (met naam in de reden;
# de Pi moet die vervangen voordat de hulpvraag de cloud in gaat).
HELP_ARGS = {"reden": "Mevrouw Jansen vraagt waar de borden staan.", "spoed": False, "categorie": "praktisch"}


def last_user_text(messages) -> str:
    for message in reversed(messages or []):
        if message.get("role") == "user":
            content = message.get("content")
            if isinstance(content, list):
                return " ".join(part.get("text", "") for part in content if isinstance(part, dict))
            return str(content or "")
    return ""


def tool_names(body) -> set[str]:
    return {t.get("function", {}).get("name") for t in body.get("tools") or [] if isinstance(t, dict)}


class Handler(BaseHTTPRequestHandler):
    log_path = None
    lock = threading.Lock()

    def log_message(self, *args):  # stil
        pass

    def _record(self, body: dict) -> None:
        if not self.log_path:
            return
        entry = {"pad": self.path, "model": body.get("model"), "provider": body.get("provider"),
                 "stream": bool(body.get("stream")), "tools": len(body.get("tools") or []),
                 "max_tokens": body.get("max_tokens"), "auth": self.headers.get("Authorization", "")[:13]}
        with self.lock, open(self.log_path, "a", encoding="utf-8") as f:
            f.write(json.dumps(entry) + "\n")

    def _json(self, status: int, data) -> None:
        raw = json.dumps(data).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_POST(self):  # noqa: N802
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b""
        try:
            body = json.loads(raw) if raw and self.headers.get("Content-Type", "").startswith("application/json") else {}
        except ValueError:
            body = {}
        self._record(body)
        if self.path.endswith("/chat/completions"):
            return self.chat(body)
        if self.path.endswith("/audio/speech"):
            pcm = b"\x00\x00" * 2400  # 0,1 s stilte, 16-bit mono 24 kHz
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(pcm)))
            self.end_headers()
            self.wfile.write(pcm)
            return None
        if self.path.endswith("/audio/transcriptions"):
            return self._json(200, {"text": "Welke dag is het vandaag?", "usage": {"cost": 0.0001}})
        return self._json(404, {"error": {"message": "onbekend pad in de nep-OpenRouter"}})

    def chat(self, body: dict):
        model = body.get("model") or "nep/model"
        messages = body.get("messages") or []
        user = last_user_text(messages).lower()
        names = tool_names(body)
        wants_json = (body.get("response_format") or {}).get("type") == "json_object" or "alleen met json" in user
        if body.get("stream"):
            after_tool = bool(messages) and messages[-1].get("role") == "tool"
            return self.stream(model, user, names, after_tool)
        if any('"suggesties"' in str(m.get("content") or "") for m in messages):
            content = json.dumps(SUGGESTION_ANSWER, ensure_ascii=False)
        elif wants_json:
            content = json.dumps(MEMORY_ANSWER, ensure_ascii=False)
        elif body.get("max_tokens") == 1:
            content = "."
        else:
            content = "In deze periode was er één hulpgesprek over de dag en de tijd."
        return self._json(200, {"id": "gen-nep", "model": model, "object": "chat.completion",
                                "choices": [{"index": 0, "message": {"role": "assistant", "content": content},
                                             "finish_reason": "stop"}],
                                "usage": USAGE})

    def stream(self, model: str, user: str, names: set[str], after_tool: bool = False):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.end_headers()

        def send(obj) -> None:
            self.wfile.write(b"data: " + json.dumps(obj).encode() + b"\n\n")
            self.wfile.flush()

        base = {"id": "gen-nep", "model": model, "object": "chat.completion.chunk"}
        self.wfile.write(b": OPENROUTER PROCESSING\n\n")
        goodbye = any(word in user for word in ("dank", "doei", "tot ziens")) and "gesprek_beeindigen" in names
        # Vraag naar de borden: één keer de begeleider inschakelen (na het toolresultaat gewoon antwoorden).
        helper = "borden" in user and "verbind_met_begeleider" in names and not after_tool
        text = "Graag gedaan. Fijne dag nog." if goodbye else "Ik vraag het even aan je begeleider." if helper else "Vandaag is het maandag."
        first, rest = text.split(" ", 1)
        send({**base, "choices": [{"index": 0, "delta": {"role": "assistant", "content": first + " "}, "finish_reason": None}]})
        send({**base, "choices": [{"index": 0, "delta": {"content": rest}, "finish_reason": None}]})
        if goodbye or helper:
            name, arguments = ("gesprek_beeindigen", "{}") if goodbye else ("verbind_met_begeleider", json.dumps(HELP_ARGS))
            send({**base, "choices": [{"index": 0, "delta": {"tool_calls": [
                {"index": 0, "id": "call_nep_1", "type": "function",
                 "function": {"name": name, "arguments": arguments}}]}, "finish_reason": None}]})
            send({**base, "choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}]})
        else:
            send({**base, "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]})
        send({**base, "choices": [], "usage": USAGE})
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()
        return None


def main() -> None:
    parser = argparse.ArgumentParser(description="Nep-OpenRouter voor de rooktest")
    parser.add_argument("--poort", type=int, required=True)
    parser.add_argument("--log", default=None)
    args = parser.parse_args()
    Handler.log_path = args.log
    server = ThreadingHTTPServer(("127.0.0.1", args.poort), Handler)
    server.serve_forever()


if __name__ == "__main__":
    main()
