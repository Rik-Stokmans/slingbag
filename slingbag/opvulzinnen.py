"""Opvulzinnen: korte zinnen in de eigen stem van de assistent terwijl het antwoord nog onderweg is.

In plaats van een stilte of een toon zegt de slingbag na ruim een seconde zonder antwoord iets als
"Even nadenken." of, als het model een bericht naar de begeleider stuurt, "Ik stuur een bericht
naar Anna.". De zinnen worden vooraf omgezet naar spraak en bewaard, net als de andere vaste zinnen,
zodat ze direct klinken.

Regels (zie ook ``HelpAssistant``):
* pas na de ingestelde wachttijd (standaard 1,2 s) zonder antwoord;
* hooguit één opvulzin per beurt; daarna eventueel nog één keer de zachte nadenktoon;
* nooit twee keer achter elkaar dezelfde zin;
* kort (een paar woorden), onderbreekbaar en nooit onderdeel van de gespreksgeschiedenis;
* alleen als de spraak al klaarstaat: een opvulzin die eerst nog moet worden omgezet, komt te laat.
"""

from __future__ import annotations

import random
import re

DENKEN, UITZOEKEN, BERICHT = "denken", "uitzoeken", "bericht"
SOORTEN = (DENKEN, UITZOEKEN, BERICHT)
MAX_TEKENS = 32  # voor denken en uitzoeken (ongeveer een seconde); de berichtzin noemt ook een naam

# Per taal en aanspreekvorm. "planning" is de uitzoekzin die alleen past bij vragen over de dag.
ZINNEN = {
    "nl": {
        "je": {DENKEN: ["Even nadenken.", "Momentje.", "Hmm, even kijken."],
               UITZOEKEN: ["Ik zoek het even voor je uit."],
               "planning": ["Ik kijk even in je planning."],
               BERICHT: ["Ik stuur een bericht naar {begeleider}."]},
        "u": {DENKEN: ["Even nadenken.", "Momentje.", "Hmm, even kijken."],
              UITZOEKEN: ["Ik zoek het even voor u uit."],
              "planning": ["Ik kijk even in uw planning."],
              BERICHT: ["Ik stuur een bericht naar {begeleider}."]},
    },
    "en": {
        "je": {DENKEN: ["Let me think.", "One moment.", "Hmm, let me see."],
               UITZOEKEN: ["Let me find out."],
               "planning": ["Let me check your schedule."],
               BERICHT: ["I'm sending {begeleider} a message."]},
    },
}

_QUESTION_START = re.compile(
    r"^\s*(wie|wat|waar|wanneer|hoe|waarom|welke?|hoeveel|moet|kan|kun|mag|heb|is|ben|zijn|"
    r"who|what|where|when|how|why|which|do|does|did|can|could|should|is|are|am|have|has)\b",
    re.IGNORECASE)
_PLANNING = re.compile(
    r"\b(planning|vandaag|morgen|straks|vanmiddag|vanavond|vanochtend|afspraak|afspraken|hoe laat|"
    r"welke dag|wat voor dag|datum|agenda|gepland|schedule|today|tomorrow|appointment|what time|"
    r"which day|what day|planned)\b",
    re.IGNORECASE)


def phrases(lang: str, form: str, caretaker: str) -> dict[str, list[str]]:
    """De opvulzinnen voor deze taal, aanspreekvorm en begeleider."""
    table = ZINNEN.get(lang, ZINNEN["nl"])
    table = table.get(form, table["je"])
    return {kind: [text.format(begeleider=caretaker) for text in texts] for kind, texts in table.items()}


def for_config(config: dict) -> dict[str, list[str]]:
    """De opvulzinnen bij de instellingen: taal, aanspreekvorm en naam van de begeleider."""
    settings = config["hulpknop"]
    lang = "en" if config.get("taal") == "en" else "nl"
    form = "u" if settings["gebruiker"].get("aanspreekvorm") == "u" else "je"
    name = (settings["begeleider"].get("naam") or "").strip()
    if not name:
        name = "your caregiver" if lang == "en" else ("uw begeleider" if form == "u" else "je begeleider")
    return phrases(lang, form, name)


def all_texts(table: dict[str, list[str]]) -> list[str]:
    """Alle zinnen uit een tabel, om vooraf om te zetten naar spraak."""
    return [text for texts in table.values() for text in texts]


def kind_for(heard: str) -> tuple[str, bool]:
    """Kiest de soort opvulzin bij wat de gebruiker zei: (soort, gaat over de planning)."""
    text = heard or ""
    planning = bool(_PLANNING.search(text))
    question = "?" in text or bool(_QUESTION_START.match(text))
    if planning or question:
        return UITZOEKEN, planning
    return DENKEN, False


class FillerPicker:
    """Kiest een opvulzin en onthoudt de vorige, zodat dezelfde zin nooit twee keer achter elkaar komt."""

    def __init__(self, rng: random.Random | None = None):
        self.rng = rng or random.Random()
        self.last: str | None = None

    def choose(self, table: dict[str, list[str]], kind: str, planning: bool = False) -> str | None:
        if kind == UITZOEKEN:
            candidates = table.get("planning", []) + table.get(UITZOEKEN, []) if planning \
                else list(table.get(UITZOEKEN, []))
        else:
            candidates = list(table.get(kind, []))
        candidates = [c for c in candidates if c != self.last]
        if not candidates and kind != DENKEN:
            # Bijvoorbeeld twee keer achter elkaar een bericht: dan een gewone denkzin.
            candidates = [c for c in table.get(DENKEN, []) if c != self.last]
        if not candidates:
            return None
        if kind == UITZOEKEN and planning and candidates[0] in table.get("planning", []):
            choice = candidates[0]  # bij een vraag over de dag past de planningszin het best
        else:
            choice = self.rng.choice(candidates)
        self.last = choice
        return choice
