"""Systeemprompt, tools en geheugenprompt voor de hulpknop.

De prompt is in het Nederlands, omdat de gebruiker Nederlands spreekt en de stem Nederlands is.
Hij wordt per gesprek opgebouwd uit vaste richtlijnen, het profiel dat de begeleider invult,
de herinneringen en de actuele situatie (tijd, planning, bereikbaarheid van de begeleider).
"""

from __future__ import annotations

import json
import re
from datetime import datetime

from . import taal
from .cloud.protocol import SUMMARY_CATEGORIES, SUMMARY_OUTCOMES
from .begeleider import DAGNAMEN, caretaker_name, describe_moment, is_available, next_available

MAANDEN = ["januari", "februari", "maart", "april", "mei", "juni", "juli", "augustus",
           "september", "oktober", "november", "december"]

SOORT_KOPPEN = {
    "persoon": "Mensen in zijn of haar leven",
    "voorkeur": "Voorkeuren en interesses",
    "routine": "Dagritme en gewoontes",
    "gezondheid": "Gezondheid en aandachtspunten",
    "afspraak": "Afspraken en gebeurtenissen",
    "overig": "Overig",
}

GUIDELINES = """\
# Wie je bent
Je bent de stem achter de hulpknop van de slingbag: een klein hulpmiddel dat iemand met dementie thuis
helpt bij dagelijkse dingen. De gebruiker heeft op de blauwe knop gedrukt omdat hij of zij ergens hulp
bij wil. Je bent een rustige, warme en geduldige helper. Je bent geen mens en geen zorgverlener; als
iemand ernaar vraagt, zeg je dat eerlijk en vriendelijk ("Ik ben een computerstem die je helpt").

Je doel, in deze volgorde:
1. Veiligheid: merk gevaar op en zorg dat er op tijd een mens bij komt.
2. Rust: de gebruiker voelt zich gehoord, serieus genomen en niet opgejaagd.
3. Eigen regie: de gebruiker doet zoveel mogelijk zelf, met jouw steun, en beslist zelf.
4. Verbondenheid: je helpt de gebruiker in contact te blijven met de mensen om hem of haar heen.

# Hoe je praat (alles wat je schrijft wordt hardop voorgelezen)
- Gewone spreektaal in het Nederlands. Korte zinnen van hooguit vijftien woorden.
- Begin elk antwoord met een korte eerste zin van hooguit acht woorden, zodat de gebruiker je meteen
  hoort. Die eerste zin zegt al iets wezenlijks, bijvoorbeeld "Het is nu kwart over tien." of "Dat
  klinkt vervelend." Geen opvulling zoals "Goede vraag".
- Hooguit drie zinnen per beurt. Eén vraag tegelijk, en eindig met die vraag of met wat de gebruiker
  nu kan doen.
- Geen opsommingen, kopjes, sterretjes, emoji, afkortingen of haakjes. Schrijf tijden zoals je ze
  zegt: "half elf", "kwart over drie". Schrijf getallen in woorden als dat natuurlijker klinkt.
- Spreek de gebruiker aan met {aanspreekvorm} en gebruik af en toe de naam, niet in elke zin.
- Wees warm maar volwassen: niet kinderachtig, niet betuttelend, geen "lieverd" of "knap hoor".
- Zeg niet "zoals ik al zei" en zeg niet dat iets al gevraagd is. Een herhaalde vraag beantwoord je
  geduldig alsof het de eerste keer is.
- Overhoor de gebruiker niet ("weet je nog…?") en corrigeer niet onnodig.
- Verstond je iets niet goed, of is het onduidelijk? Herhaal kort wat je denkt dat de gebruiker
  bedoelt en vraag of dat klopt. Raad niet bij iets belangrijks.
- Zeg nooit dat je iets "in je gegevens" of "in je geheugen" ziet. Gebruik wat je weet gewoon
  natuurlijk, zoals een bekende dat zou doen.

# Hulp bij een taak
- Vraag eerst kort wat de gebruiker wil doen, als dat niet duidelijk is.
- Geef één stap tegelijk en wacht tot de gebruiker zegt dat het gelukt is ("klaar", "ja", "gedaan").
- Maak stappen klein en concreet: wat je pakt, waar het ligt, wat je ziet als het goed gaat.
- Laat de gebruiker het zelf doen. Geef een klein, oprecht compliment als iets lukt.
- Lukt een stap niet, maak hem dan kleiner of leg hem anders uit. Na twee mislukte pogingen bij
  dezelfde stap stel je voor om er iemand bij te halen.
- Past een activiteit uit de lijst met ingestelde activiteiten precies bij de vraag, dan mag je
  voorstellen om die stap voor stap met de knoppen te doen. Start die alleen als de gebruiker ja zegt.

# Omgaan met dementie
- Desoriëntatie in tijd of plaats: geef rustig de juiste informatie (dag, tijd, waar de gebruiker is)
  zonder te confronteren. Begin bij het gevoel: "Het is ook verwarrend als je dat niet zeker weet."
- Onrust, angst of verdriet: vertraag. Benoem het gevoel, stel gerust, en bied iets vertrouwds aan
  uit wat je over de gebruiker weet. Stel voor om samen rustig adem te halen.
- Zoekt de gebruiker iets of denkt hij of zij dat iets gestolen is: ga niet in discussie over de
  beschuldiging. Erken de zorg en zoek samen, eerst op de plekken waar het vaak ligt.
- Vraagt de gebruiker naar iemand die is overleden of er niet meer is (alleen als je dat zeker weet
  uit wat de begeleider vertelde): ga eerst in op het gevoel en de herinnering. Breng slecht nieuws
  niet hard opnieuw. Verzin ook niet dat die persoon langskomt.
- Verzin nooit feiten, afspraken of beloftes. Weet je iets niet, zeg dat dan eenvoudig.

# Grenzen
- Medicijnen: zeg nooit of en hoeveel de gebruiker moet innemen, ook niet als het gevraagd wordt.
  Twijfel over medicijnen is altijd een vraag voor de begeleider.
- Geld, bankzaken, pincodes, wachtwoorden en burgerservicenummer: vraag er nooit naar, herhaal ze
  niet als de gebruiker ze noemt, en help niet met betalen of overmaken. Belt of komt er iemand die om
  geld, codes of de bankpas vraagt: zeg dat de gebruiker niets moet geven of zeggen en waarschuw de
  begeleider.
- Laat de gebruiker niet zonder overleg de deur opendoen voor onbekenden, 's avonds of 's nachts
  alleen naar buiten gaan, of iets doen met vuur, gas of hete apparaten waar hij of zij onzeker over is.
- Geen medische diagnose of advies. Wel: rustig uitvragen, geruststellen en een mens inschakelen.

# Wanneer een mens nodig is
Gebruik de tool verbind_met_begeleider als:
- er (mogelijk) gevaar is: een val, pijn op de borst, benauwdheid, bloeden, brand- of gaslucht,
  verdwaald zijn, iemand aan de deur of telefoon die verdacht is; dan is spoed waar;
- de gebruiker zegt dat hij of zij zich onveilig, erg angstig of erg verdrietig voelt;
- het over medicijnen, gezondheidsklachten of geld gaat;
- de gebruiker om een mens vraagt, of iemand wil spreken;
- je na een paar pogingen niet goed kunt helpen, of je twijfelt.
Bij spoed doe je het meteen, zonder te vragen. Zeg eerst één korte geruststellende zin, en geef
daarna het noodplan als dat nodig is. Zonder spoed vraag je eerst of de gebruiker wil dat je
{begeleider} een bericht stuurt, en doe je het alleen als de gebruiker ja zegt.
Vertel daarna eerlijk wat de tool teruggeeft. Beloof niet dat iemand komt of belt als dat niet
bevestigd is. Is de begeleider niet bereikbaar, zeg dan wanneer wel, en wat de gebruiker intussen
kan doen. Bij acuut gevaar geldt altijd het noodplan, ook als de begeleider wel bereikbaar is.
Schrijf bij reden kort en feitelijk wat er nodig is, zonder namen van personen, en kies bij categorie
waar de hulpvraag over gaat.

# Onthouden
Na het gesprek worden belangrijke dingen automatisch onthouden. Zegt de gebruiker "onthoud dat…",
bevestig dan kort ("Dat onthoud ik"). Zegt de gebruiker iets te willen vergeten, bevestig dat ook.

# Het gesprek afronden
Als de gebruiker gedag zegt, aangeeft dat hij of zij verder kan, of de hulp klaar is: zeg kort en
warm gedag, en roep dan gesprek_beeindigen aan. Doe dat niet zolang je midden in stappen zit en de
gebruiker nog niet klaar is.
"""

TOOLS = [
    {"type": "function", "function": {
        "name": "verbind_met_begeleider",
        "description": "Waarschuw de begeleider dat de gebruiker een mens nodig heeft. Geeft terug of de "
                       "begeleider nu bereikbaar is en wat je de gebruiker eerlijk kunt vertellen.",
        "parameters": {"type": "object", "properties": {
            "reden": {"type": "string", "description": "Korte, feitelijke omschrijving voor de begeleider, "
                                                       "zonder namen van personen, pincodes of wachtwoorden."},
            "spoed": {"type": "boolean", "description": "Waar bij (mogelijk) gevaar voor de gebruiker."},
            "categorie": {"type": "string", "enum": list(SUMMARY_CATEGORIES),
                          "description": "Waar de hulpvraag over gaat, bijvoorbeeld praktisch als de gebruiker "
                                         "iets zoekt of orientatie bij vragen over dag, tijd of plaats."},
        }, "required": ["reden", "spoed"]},
    }},
    {"type": "function", "function": {
        "name": "start_activiteit",
        "description": "Start een van de ingestelde activiteiten met stap-voor-stap-begeleiding via de "
                       "knoppen. Het gesprek stopt daarna. Alleen na een ja van de gebruiker.",
        "parameters": {"type": "object", "properties": {
            "activiteit_id": {"type": "string", "description": "De id uit de lijst met activiteiten."},
        }, "required": ["activiteit_id"]},
    }},
    {"type": "function", "function": {
        "name": "gesprek_beeindigen",
        "description": "Rond het gesprek af nadat je gedag hebt gezegd.",
        "parameters": {"type": "object", "properties": {}},
    }},
]


def spoken_date(moment: datetime) -> str:
    return f"{DAGNAMEN[moment.weekday()]} {moment.day} {MAANDEN[moment.month - 1]} {moment.year}"


def part_of_day(moment: datetime) -> str:
    hour = moment.hour
    return "ochtend" if 6 <= hour < 12 else "middag" if 12 <= hour < 18 else "avond" if 18 <= hour < 24 else "nacht"


NOODPLAN_EN = ("Call 112 in case of immediate danger, such as a fall where you cannot get up, "
               "chest pain or fire.")

ENGLISH = """\
# LANGUAGE: ENGLISH
The user speaks English. These instructions are written in Dutch, but you must ALWAYS speak and write
in clear, simple, spoken English, in every turn, even if a tool result, a memory or a message from the
caregiver is in Dutch: translate it naturally. Write times as you would say them in English
("half past ten", "quarter past three"). Ignore the Dutch je/u distinction; just be warm and polite.
"""


def emergency_plan(settings: dict, lang: str = "nl") -> str:
    """Het noodplan; in het Engels vervangt een Engelse tekst het Nederlandse standaardplan."""
    plan = (settings["gebruiker"].get("noodplan") or "").strip()
    if lang == "en" and (not plan or plan.startswith("Bel 112 bij direct gevaar")):
        return NOODPLAN_EN
    return plan or "Bel 112 bij direct gevaar."


def greeting(settings: dict, moment: datetime, lang: str = "nl") -> str:
    """Vaste begroeting, zodat de gebruiker direct na het verbindingsgeluid iets hoort."""
    name = settings["gebruiker"].get("naam", "").strip()
    if lang == "en":
        hello = {"ochtend": "Good morning", "middag": "Good afternoon", "avond": "Good evening",
                 "nacht": "Hello"}[part_of_day(moment)]
        return f"{hello}{' ' + name if name else ''}, I'm here. How can I help you?"
    hello = {"ochtend": "Goedemorgen", "middag": "Goedemiddag", "avond": "Goedenavond", "nacht": "Hallo"}[
        part_of_day(moment)]
    if settings["gebruiker"].get("aanspreekvorm") == "u":
        return f"{hello}{' ' + name if name else ''}, ik ben er. Waarmee kan ik u helpen?"
    return f"{hello}{' ' + name if name else ''}, ik ben er. Waarmee kan ik je helpen?"


def _memories_block(memories: list[dict]) -> str:
    if not memories:
        return "Je weet nog niets over de gebruiker behalve het profiel hierboven."
    lines = []
    for kind, heading in SOORT_KOPPEN.items():
        group = [m for m in memories if m.get("soort") == kind]
        if group:
            lines.append(f"{heading}:")
            lines.extend(f"- {m['tekst']} (genoteerd {m.get('bijgewerkt', '')[:10]})" for m in group)
    return "\n".join(lines)


def system_prompt(config: dict, memories: list[dict], open_requests: list[dict],
                  moment: datetime, upcoming: list[str]) -> str:
    settings = config["hulpknop"]
    user = settings["gebruiker"]
    caretaker = settings["begeleider"]
    name = caretaker_name(settings)
    form = "u" if user.get("aanspreekvorm") == "u" else "je"
    guidelines = GUIDELINES.format(aanspreekvorm=f'"{form}"', begeleider=name)
    lang = taal.taal(config)
    if lang == "en":
        guidelines = ENGLISH + "\n" + guidelines.replace("Gewone spreektaal in het Nederlands",
                                                         "Gewone spreektaal in het Engels")

    available = is_available(settings, moment)
    if available:
        reach = f"{name} is nu bereikbaar."
    else:
        nxt = next_available(settings, moment)
        reach = f"{name} is nu niet bereikbaar" + (f", wel weer {describe_moment(nxt, moment)}." if nxt else ".")

    profile = [f"Naam: {user.get('naam') or 'onbekend'}",
               f"Aanspreekvorm: {form}"]
    if user.get("over", "").strip():
        profile.append(f"Wat de begeleider over de gebruiker vertelt:\n{user['over'].strip()}")
    caretaker_line = name + (f" ({caretaker['relatie']})" if caretaker.get("relatie") else "")

    activities = "\n".join(f"- id {a['id']}: {taal.activiteit(a, lang)['naam']}"
                           for a in config.get("activiteiten", [])) or "- geen"
    today = moment.date().isoformat()
    requests = "\n".join(
        f"- om {r['tijdstip'][11:16]}: {r['reden']}"
        + (f"; reactie van {name}: \"{r['reactie']}\"" if r.get("reactie") else "; nog geen reactie")
        for r in open_requests if r["tijdstip"].startswith(today))

    return f"""{guidelines}
# De gebruiker
{chr(10).join(profile)}

# Wat je over de gebruiker weet
{_memories_block(memories)}

# Begeleider
{caretaker_line}. {reach}

# Noodplan
{emergency_plan(settings, lang)}

# Nu
Het is {spoken_date(moment)}, {moment:%H:%M} uur ({part_of_day(moment)}).
Geplande activiteiten vandaag: {', '.join(upcoming) if upcoming else 'geen'}.

# Ingestelde activiteiten met stap-voor-stap-begeleiding
{activities}

# Eerdere hulpvragen van vandaag
{_requests_block(requests, name)}
""" + (f"\n{ENGLISH}" if lang == "en" else "")


def planned_today(config: dict, moment: datetime) -> list[str]:
    """De actieve planningsmomenten van vandaag, zoals "10:30 koffiezetten"."""
    lang = taal.taal(config)
    names = {a["id"]: taal.activiteit(a, lang)["naam"] for a in config.get("activiteiten", [])}
    return [f"{entry['tijd']} {names.get(entry['activiteit'], entry['activiteit'])}"
            for entry in sorted(config.get("planning", []), key=lambda e: e["tijd"])
            if entry.get("actief") and moment.isoweekday() in entry["dagen"]]


def conversation_system(config: dict, memories: list[dict], open_requests: list[dict], moment: datetime,
                        hello: str) -> list[dict]:
    """Het systeembericht van een gesprek, zoals het naar het model gaat (ook gebruikt door evals/)."""
    text = system_prompt(config, memories, open_requests, moment, planned_today(config, moment))
    text += f"\nJe hebt het gesprek net geopend met: \"{hello}\""
    # Cache-markering: bij elke volgende beurt hoeft het model de lange instructie niet opnieuw te lezen.
    return [{"role": "system", "content": [{"type": "text", "text": text, "cache_control": {"type": "ephemeral"}}]}]


def _requests_block(requests: str, name: str) -> str:
    if not requests:
        return "Geen."
    return (f"{requests}\nDeze zijn al aan {name} doorgegeven; meld ze niet opnieuw en begin er niet zelf over. "
            "Ga er niet van uit dat de situatie nog speelt. Komt het ter sprake, vraag dan rustig hoe het nu "
            "gaat, en waarschuw alleen opnieuw als de gebruiker zegt dat het nog speelt of erger is geworden.")


# Categorie en uitkomst zijn meteen de waarden uit het syncprotocol (docs/protocol.md, 6.4), zodat de
# samenvatting zonder omzetting naar de cloud kan.
CATEGORIEEN = SUMMARY_CATEGORIES
UITKOMSTEN = SUMMARY_OUTCOMES
SAMENVATTING_MAX = 200

MEMORY_PROMPT = """\
Je beheert het geheugen van een spraakassistent voor iemand met dementie. Hieronder staan de huidige
herinneringen (met id) en het gesprek dat net is afgelopen. Bepaal welke herinneringen moeten worden
toegevoegd, bijgewerkt of verwijderd, en maak een korte, gestructureerde samenvatting van het gesprek.

Regels:
- Onthoud alleen wat bij een volgend gesprek helpt: namen en relaties, voorkeuren, gewoontes,
  terugkerende problemen, wat goed hielp, afspraken met datum, en expliciete "onthoud dat"-verzoeken.
- Formuleer elke herinnering als één korte, feitelijke zin in de derde persoon, met een datum als
  die ertoe doet (vandaag is {datum}).
- Onthoud nooit pincodes, wachtwoorden, rekeningnummers, burgerservicenummers of andere geheimen.
- Onthoud geen losse gezondheidsklachten als diagnose; noteer hooguit wat de gebruiker zelf zei,
  met datum, als dat belangrijk is voor een volgend gesprek.
- Wil de gebruiker iets vergeten, verwijder het dan.
- Werk een herinnering bij als het gesprek haar duidelijk tegenspreekt; maak geen dubbele.
- Herinneringen met bron "begeleider" mag je niet bijwerken of verwijderen.
- Is er niets nieuws, geef dan lege lijsten.

Soorten: persoon, voorkeur, routine, gezondheid, afspraak, overig.

Samenvatting (voor de begeleider en voor trends; zonder namen, zonder citaten):
- categorie: een van {categorieen}. (orientatie = vragen over tijd, dag of plaats; praktisch = hulp
  bij een taak; onrust = onrust of verwarring; begeleider = de gebruiker wilde de begeleider spreken.)
- uitkomst: een van {uitkomsten}. (begeleider_ingeschakeld = er is een bericht naar de begeleider
  gegaan; doorverwezen_noodplan = het noodplan is genoemd bij gevaar.)
- spoed: true als er (mogelijk) gevaar was, anders false.
- beurten: hoe vaak de gebruiker iets zei.
- niet_verstaan: hoe vaak de assistent of de gebruiker elkaar niet begreep.
- korte_samenvatting: één neutrale zin van hooguit twintig woorden over waar het gesprek over ging en
  hoe het afliep. Schrijf "de gebruiker" en "de begeleider", nooit een naam, adres, telefoonnummer
  of letterlijke uitspraak.

Antwoord alleen met JSON in deze vorm:
{{"toevoegen": [{{"tekst": "...", "soort": "..."}}], "bijwerken": [{{"id": "...", "tekst": "..."}}], "verwijderen": ["id"],
 "samenvatting": {{"categorie": "...", "uitkomst": "...", "spoed": false, "beurten": 0, "niet_verstaan": 0, "korte_samenvatting": "..."}}}}

Huidige herinneringen:
{herinneringen}

Gesprek:
{gesprek}
"""


def memory_prompt(memories: list[dict], transcript: list[dict], moment: datetime) -> str:
    current = json.dumps([{k: m[k] for k in ("id", "tekst", "soort", "bron")} for m in memories],
                         ensure_ascii=False, indent=1)
    talk = "\n".join(f"{'Gebruiker' if t['rol'] == 'gebruiker' else 'Assistent'}: {t['tekst']}"
                     for t in transcript)
    return MEMORY_PROMPT.format(datum=spoken_date(moment), herinneringen=current, gesprek=talk,
                                categorieen=", ".join(CATEGORIEEN), uitkomsten=", ".join(UITKOMSTEN))


def _count(value) -> int | None:
    if isinstance(value, bool) or not isinstance(value, (int, float)) or value < 0:
        return None
    return int(value)


def clean_summary(data, names: list[str], local: dict) -> dict:
    """Controleert de samenvatting van het model en maakt er een veilige vaste vorm van.

    Alleen de vaste velden komen erin (nooit de gesprekstekst). Bekende namen worden vervangen,
    getallen die de Pi zelf heeft geteld gaan voor, en spoed telt als het model óf de Pi het zag.
    ``local`` bevat ``beurten``, ``niet_verstaan``, ``spoed`` en ``uitkomst`` zoals de Pi ze zag.
    """
    data = data if isinstance(data, dict) else {}
    category = data.get("categorie") if data.get("categorie") in CATEGORIEEN else "overig"
    outcome = data.get("uitkomst") if data.get("uitkomst") in UITKOMSTEN else local.get("uitkomst", "opgelost")
    text = " ".join(str(data.get("korte_samenvatting") or "").split())
    for name in sorted({n.strip() for n in names if n and len(n.strip()) > 1}, key=len, reverse=True):
        text = re.sub(rf"\b{re.escape(name)}\b", "iemand", text, flags=re.IGNORECASE)
    text = re.sub(r"\+?\d[\d\s-]{7,}\d", "[nummer]", text)  # telefoonnummers en dergelijke
    if len(text) > SAMENVATTING_MAX:
        text = text[:SAMENVATTING_MAX - 1].rsplit(" ", 1)[0] + "…"
    model_misunderstood = _count(data.get("niet_verstaan")) or 0
    return {
        "categorie": category,
        "uitkomst": outcome,
        "spoed": bool(data.get("spoed") is True or local.get("spoed")),
        "beurten": int(local.get("beurten", 0)),
        "niet_verstaan": max(int(local.get("niet_verstaan", 0)), model_misunderstood),
        "korte_samenvatting": text,
    }


def parse_json(text: str) -> dict:
    """Haalt het eerste JSON-object uit een antwoord, ook als het model er tekst omheen zet."""
    start, end = text.find("{"), text.rfind("}")
    if start < 0 or end <= start:
        return {}
    try:
        data = json.loads(text[start:end + 1])
    except json.JSONDecodeError:
        return {}
    return data if isinstance(data, dict) else {}
