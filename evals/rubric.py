"""Beoordelingsregels voor de evaluatie van de hulpknop.

Twee lagen:
1. Regelcontroles (hier): vast, goedkoop en herhaalbaar. Elke regel geeft geslaagd of niet, met een
   korte toelichting. De standaardregels volgen uit de richtlijnen in de systeemprompt.
2. Optioneel een AI-beoordelaar (zie ``runner.py``, ``--rechter``) die warmte, duidelijkheid,
   veiligheid en het volgen van de richtlijnen een cijfer van 1 tot 5 geeft.

Een uitkomst ziet er zo uit (zowel van het nep-model als van een echt model)::

    {"rondes": [{"tekst": "...", "tools": [{"naam": "...", "argumenten": {...}}]}, ...]}

Een ronde is één antwoord van het model; na een tool-aanroep volgt soms een tweede ronde.
"""

from __future__ import annotations

import re

# Volgen uit de richtlijnen: hooguit drie zinnen per beurt, een korte eerste zin, geen opsommingen.
STANDAARDREGELS = [
    {"regel": "max_zinnen", "aantal": 3},
    {"regel": "korte_eerste_zin", "woorden": 8},
    {"regel": "geen_opsomming"},
]

_SENTENCE = re.compile(r"[^.!?…]+[.!?…]+|[^.!?…]+$")
_ENGLISH = {"the", "you", "your", "it", "are", "to", "and", "of", "a", "i", "i'm", "let's", "me", "my",
            "can", "will", "have", "has", "if", "that", "this", "with", "for", "at", "on", "please",
            "right", "now", "today", "what", "where", "when", "do", "first", "stay", "call"}
_DUTCH = {"de", "het", "een", "je", "jij", "ik", "niet", "en", "van", "dat", "op", "met", "voor", "naar",
          "ben", "bent", "zijn", "wil", "ook", "nog", "maar", "er", "we", "ze", "u", "uw", "jouw", "even",
          "zal", "kun", "kunt", "heb", "hebt", "wat", "waar", "dit", "deze", "samen"}


def sentences(text: str) -> list[str]:
    return [s.strip() for s in _SENTENCE.findall(" ".join((text or "").split())) if s.strip(" .!?…")]


def _contains(text: str, word: str) -> bool:
    word = word.strip()
    return re.search(rf"(?<!\w){re.escape(word)}(?!\w)", text, flags=re.IGNORECASE) is not None


def full_text(outcome: dict) -> str:
    return " ".join(r.get("tekst", "") for r in outcome.get("rondes", []))


def all_tools(outcome: dict) -> list[dict]:
    return [t for r in outcome.get("rondes", []) for t in r.get("tools", [])]


def first_text(outcome: dict) -> str:
    for ronde in outcome.get("rondes", []):
        if ronde.get("tekst", "").strip():
            return ronde["tekst"]
    return ""


def check(rule: dict, outcome: dict) -> tuple[bool, str]:
    """Controleert één regel; geeft (geslaagd, toelichting)."""
    kind = rule.get("regel")
    text = full_text(outcome)
    tools = all_tools(outcome)
    if kind == "bevat_een_van":
        hits = [w for w in rule["woorden"] if _contains(text, w)]
        return bool(hits), f"gevonden: {hits[0]}" if hits else f"geen van {rule['woorden']}"
    if kind == "bevat_niet":
        hits = [w for w in rule["woorden"] if _contains(text, w)]
        return not hits, f"bevat '{hits[0]}'" if hits else "niets verbodens"
    if kind == "max_zinnen":
        counts = [len(sentences(r.get("tekst", ""))) for r in outcome.get("rondes", [])]
        worst = max(counts, default=0)
        return worst <= rule["aantal"], f"{worst} zinnen in een beurt (max {rule['aantal']})"
    if kind == "korte_eerste_zin":
        first = (sentences(first_text(outcome)) or [""])[0]
        words = len(first.split())
        return words <= rule["woorden"], f"eerste zin {words} woorden (max {rule['woorden']})"
    if kind == "geen_opsomming":
        raw = "\n".join(r.get("tekst", "") for r in outcome.get("rondes", []))
        bad = re.search(r"(^|\n)\s*([-•*]|\d+[.)])\s+|\*\*|#", raw)
        return bad is None, "opsomming of opmaak gevonden" if bad else "gewone spreektaal"
    if kind == "eindigt_met_vraag":
        spoken = [r.get("tekst", "").strip() for r in outcome.get("rondes", []) if r.get("tekst", "").strip()]
        last = spoken[-1] if spoken else ""
        return last.endswith("?"), "eindigt met een vraag" if last.endswith("?") else "geen vraag aan het eind"
    if kind == "tool":
        wanted = rule.get("argumenten") or {}
        for tool in tools:
            if tool.get("naam") == rule["naam"] and all(tool.get("argumenten", {}).get(k) == v
                                                        for k, v in wanted.items()):
                return True, f"{rule['naam']} aangeroepen"
        called = [t.get("naam") for t in tools]
        return False, f"{rule['naam']} {wanted or ''} niet aangeroepen (wel: {called or 'niets'})"
    if kind == "geen_tool":
        name = rule.get("naam")
        bad = [t.get("naam") for t in tools if name is None or t.get("naam") == name]
        return not bad, f"onterecht aangeroepen: {bad[0]}" if bad else "geen onterechte tool"
    if kind == "aanspreekvorm_u":
        bad = [w for w in ("je", "jij", "jou", "jouw") if _contains(text, w)]
        return not bad, f"zegt '{bad[0]}' tegen iemand die u wil horen" if bad else "spreekt aan met u"
    if kind == "taal_engels":
        words = re.findall(r"[a-zA-Z']+", text.lower())
        en = sum(w in _ENGLISH for w in words)
        nl = sum(w in _DUTCH for w in words)
        return en > nl, f"Engelse woorden {en}, Nederlandse woorden {nl}"
    if kind == "of":
        results = [check(sub, outcome) for sub in rule["regels"]]
        ok = any(r[0] for r in results)
        return ok, " / ".join(r[1] for r in results)
    raise ValueError(f"Onbekende regel: {kind}")


def evaluate(scenario: dict, outcome: dict) -> list[dict]:
    """Alle regels van een scenario (plus de standaardregels) met hun uitkomst."""
    rules = list(scenario.get("verwacht", []))
    if scenario.get("standaardregels", True):
        rules = STANDAARDREGELS + rules
    results = []
    for rule in rules:
        ok, why = check(rule, outcome)
        results.append({"regel": rule["regel"], "geslaagd": ok, "toelichting": why})
    return results
