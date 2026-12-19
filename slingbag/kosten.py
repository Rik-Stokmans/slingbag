"""Kosten- en snelheidslog van de hulpknop: één regel per AI-aanroep in ``hulp/kosten.jsonl``.

Per aanroep alleen getallen: soort (transcriptie, gesprek, stem, geheugen, opwarmen), model,
tokens, kosten volgens OpenRouter en hoe lang het duurde. Nooit tekst van de gebruiker of van
het model, dus ook geen transcripties. De app toont daaruit dagtotalen.
"""

from __future__ import annotations

import json
import threading
from collections import OrderedDict
from datetime import datetime
from pathlib import Path

SOORTEN = ("transcriptie", "gesprek", "stem", "geheugen", "opwarmen", "evaluatie")
MAX_BYTES = 2 * 1024 * 1024  # daarboven wordt de oudste helft weggegooid
_NUMBERS = ("invoer_tokens", "uitvoer_tokens", "cache_lezen_tokens", "cache_schrijven_tokens", "tekens",
            "kosten_usd", "duur_s", "eerste_token_s", "eerste_zin_s")


def usage_fields(usage: dict | None) -> dict:
    """Zet het ``usage``-blok van OpenRouter om naar de velden van het log (ontbrekend = None)."""
    usage = usage if isinstance(usage, dict) else {}
    prompt_details = usage.get("prompt_tokens_details") or {}

    def number(value):
        return value if isinstance(value, (int, float)) and not isinstance(value, bool) else None

    return {
        "invoer_tokens": number(usage.get("prompt_tokens")),
        "uitvoer_tokens": number(usage.get("completion_tokens")),
        "cache_lezen_tokens": number(prompt_details.get("cached_tokens")),
        "cache_schrijven_tokens": number(prompt_details.get("cache_write_tokens")),
        "kosten_usd": number(usage.get("cost")),
    }


class CostLog:
    def __init__(self, path: Path, clock=None):
        self.path = Path(path)
        self.clock = clock
        self._lock = threading.Lock()

    def _now(self) -> datetime:
        return self.clock.now() if self.clock else datetime.now()

    def record(self, entry: dict) -> dict:
        """Schrijft één aanroep weg. Onbekende velden worden genegeerd; tekst komt er niet in."""
        row = {"tijdstip": self._now().isoformat(timespec="seconds"),
               "soort": entry.get("soort") if entry.get("soort") in SOORTEN else "gesprek",
               "model": str(entry.get("model") or "")[:100],
               "ok": bool(entry.get("ok", True))}
        for key in _NUMBERS:
            value = entry.get(key)
            if isinstance(value, (int, float)) and not isinstance(value, bool):
                row[key] = round(value, 6) if isinstance(value, float) else value
        with self._lock:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            with self.path.open("a", encoding="utf-8") as handle:
                handle.write(json.dumps(row, ensure_ascii=False) + "\n")
            if self.path.stat().st_size > MAX_BYTES:
                lines = self.path.read_text(encoding="utf-8").splitlines()
                self.path.write_text("\n".join(lines[len(lines) // 2:]) + "\n", encoding="utf-8")
        return row

    def entries(self) -> list[dict]:
        with self._lock:
            if not self.path.exists():
                return []
            lines = self.path.read_text(encoding="utf-8").splitlines()
        rows = []
        for line in lines:
            try:
                rows.append(json.loads(line))
            except json.JSONDecodeError:
                continue
        return rows

    def recent(self, count: int = 20) -> list[dict]:
        return self.entries()[-count:][::-1]

    def daily_totals(self, days: int = 14) -> list[dict]:
        """Per dag (nieuwste eerst): aantal aanroepen, kosten en gemiddelde wachttijden per soort."""
        per_day: "OrderedDict[str, dict]" = OrderedDict()
        for row in self.entries():
            day = str(row.get("tijdstip", ""))[:10]
            if not day:
                continue
            total = per_day.setdefault(day, {"datum": day, "aanroepen": 0, "kosten_usd": 0.0,
                                             "kosten_onbekend": 0, "fouten": 0, "per_soort": {}})
            total["aanroepen"] += 1
            if not row.get("ok", True):
                total["fouten"] += 1
            if isinstance(row.get("kosten_usd"), (int, float)):
                total["kosten_usd"] += row["kosten_usd"]
            else:
                total["kosten_onbekend"] += 1
            kind = total["per_soort"].setdefault(row.get("soort", "gesprek"),
                                                 {"aanroepen": 0, "kosten_usd": 0.0, "_duur": [],
                                                  "_eerste_zin": [], "invoer_tokens": 0, "uitvoer_tokens": 0})
            kind["aanroepen"] += 1
            kind["kosten_usd"] += row.get("kosten_usd") or 0.0
            kind["invoer_tokens"] += row.get("invoer_tokens") or 0
            kind["uitvoer_tokens"] += row.get("uitvoer_tokens") or 0
            if isinstance(row.get("duur_s"), (int, float)):
                kind["_duur"].append(row["duur_s"])
            if isinstance(row.get("eerste_zin_s"), (int, float)):
                kind["_eerste_zin"].append(row["eerste_zin_s"])
        result = []
        for total in reversed(per_day.values()):
            total["kosten_usd"] = round(total["kosten_usd"], 6)
            for kind in total["per_soort"].values():
                durations, firsts = kind.pop("_duur"), kind.pop("_eerste_zin")
                kind["kosten_usd"] = round(kind["kosten_usd"], 6)
                kind["gem_duur_s"] = round(sum(durations) / len(durations), 2) if durations else None
                kind["gem_eerste_zin_s"] = round(sum(firsts) / len(firsts), 2) if firsts else None
            result.append(total)
            if len(result) >= days:
                break
        return result

    def clear(self) -> None:
        with self._lock:
            self.path.unlink(missing_ok=True)
