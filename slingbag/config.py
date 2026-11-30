"""Instellingenopslag: leest, controleert en bewaart ``config.json`` (TR-02, TR-07)."""

from __future__ import annotations

import copy
import json
import os
import re
import threading
from pathlib import Path

from .texts import DEFAULT_TEXTS

DEFAULT_CONFIG = {
    "versie": 1,
    "volume": 70,
    "stem": "nl_NL-pim-medium",
    # Taal van alles wat de slingbag zegt: "nl" of "en" (zie taal.py). De app zelf blijft Nederlands.
    "taal": "nl",
    "stem_en": "en_US-lessac-medium",
    "aandachtsgeluid": True,
    # Statuslampje: "normaal", "discreet" (zwak en zonder knipperen) of "uit" (zie hardware.py).
    "lampje": "normaal",
    # Begeleiding per gebruiker: tempo, wachttijd en hoeveel uitleg. "profiel" is het actieve profiel.
    # "spreekpauze_s" in een profiel: na hoeveel stilte de hulpknop de beurt als klaar ziet;
    # None = de waarde van de hulpknop gebruiken.
    "profiel": "standaard",
    "profielen": [
        {"id": "standaard", "naam": "Standaard", "spreeksnelheid": 1.0, "antwoord_wachttijd_s": 60,
         "knopuitleg": True, "korte_stappen": False, "spreekpauze_s": None}
    ],
    # Uitgang: "aux" = 3,5mm-aansluiting, "bluetooth" = gekoppelde bluetoothspeaker (zie bluetooth.py).
    "speaker": {"soort": "aux", "adres": "", "naam": "", "wakker_houden": True},
    "tijden": {
        "uitstel_min": 15,
        "pauze_max_min": 30,
        "sessie_max_min": 90,
    },
    "teksten": {},
    "activiteiten": [
        {
            "id": "koffie",
            "naam": "koffiezetten",
            "uitnodiging": {"tekst": "Het is koffietijd. Wil je koffiezetten?", "opname": None},
            "stappen": [
                {"tekst": "Pak je favoriete kopje.", "opname": None},
                {"tekst": "Zet het kopje onder het koffiezetapparaat.", "opname": None},
                {"tekst": "Druk op de knop van het apparaat.", "opname": None},
                {"tekst": "Neem het kopje mee naar de tafel.", "opname": None},
            ],
            "afsluiting": {"tekst": "Goed gedaan. Geniet van je koffie!", "opname": None},
        }
    ],
    "planning": [
        {"id": "p1", "activiteit": "koffie", "tijd": "10:30", "dagen": [1, 2, 3, 4, 5, 6, 7], "actief": False}
    ],
    # Hulpknop: in rust start de blauwe knop een gesprek met een AI-model (zie assistent.py).
    "hulpknop": {
        "actief": True,
        "model": "anthropic/claude-sonnet-5.5",
        "transcriptiemodel": "mistralai/voxtral-mini-transcribe-3-0",
        "stemmodel": "google/gemini-3.8-flash-lite-tts",
        "stembron": "online",
        "online_stem": "Achird",
        "spreeksnelheid": 0.9,
        "denkniveau": "low",
        "alleen_zdr": True,
        "geheugen_bijwerken": True,
        # Apart model voor het bijwerken van het geheugen en de gespreksamenvatting na afloop.
        "geheugenmodel": "anthropic/claude-sonnet-5.5",
        # Na een gesprek met minder beurten van de gebruiker dan dit geen AI-aanroep voor het geheugen.
        "geheugen_min_beurten": 2,
        # Korte, gestructureerde samenvatting per gesprek (zonder namen of letterlijke tekst).
        "samenvatting_maken": True,
        # Systeemprompt alvast in de cache van het model zetten terwijl de begroeting speelt.
        "cache_opwarmen": True,
        # Korte opvulzinnen ("Even nadenken.") als het antwoord even op zich laat wachten.
        "opvulzinnen": {"actief": True, "na_s": 1.2},
        "gesprekken_bewaren": False,
        "bewaartermijn_dagen": 7,
        "spreekpauze_s": 1.6,
        "stilte_s": 10,
        "gesprek_max_min": 20,
        "gebruiker": {
            "naam": "",
            "aanspreekvorm": "je",
            "over": "",
            "noodplan": "Bel 112 bij direct gevaar, zoals een val waarbij je niet kunt opstaan, "
                        "pijn op de borst of brand.",
        },
        "begeleider": {
            "naam": "",
            "relatie": "",
            "bereikbaar": True,
            "tijden": [],
            "pushmelding": {"actief": False, "server": "https://ntfy.sh", "onderwerp": ""},
        },
    },
    # Koppeling met het cloudplatform (zie cloud/sync.py en docs/protocol.md). Blijft altijd lokaal:
    # een instellingenpakket uit de cloud verandert dit nooit.
    "cloud": {
        "actief": True,
        # Adres van de cloud-API, alleen voor ontwikkelen: telt alleen mee als de dienst met
        # --cloud-ontwikkelen is gestart. Anders gelden de adressen uit slingbag/cloud_keys.json.
        "api_adres": "",
        # Alleen voor ontwikkelen: extra vertrouwde publieke cloudsleutels [{"key_id", "public_key"}].
        "extra_sleutels": [],
        # Hulpknop via de AI-gateway van de cloud zodra de slingbag gekoppeld is (standaard). Is de
        # gateway onbereikbaar en staat er een eigen OpenRouter-sleutel op de Pi, dan rechtstreeks.
        "hulpknop_via_cloud": True,
        # Bluetooth-doorgeven via de telefoon (GATT-server); werkt alleen met het pakket bless.
        "bluetooth": True,
    },
}

ONLINE_STEMMEN = ["Achird", "Sulafat", "Kore", "Aoede", "Leda", "Charon", "Orus", "Puck"]

# Keuzes voor het gespreks- en geheugenmodel in de app. Een eigen modelnaam invullen blijft mogelijk.
MODELKEUZES = [
    {"id": "anthropic/claude-sonnet-5.5", "naam": "Claude Sonnet 5.5 (standaard)", "notitie": ""},
    {"id": "anthropic/claude-haiku-5.5", "naam": "Claude Haiku 5.5 (sneller en goedkoper)",
     "notitie": "De kwaliteit van dit model voor deze doelgroep wordt nog geëvalueerd (zie evals/)."},
]

_TIME = re.compile(r"^([01]\d|2[0-3]):[0-5]\d$")
_ID = re.compile(r"^[a-z0-9][a-z0-9_-]{0,39}$")
_TOPIC = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
_MAC = re.compile(r"^[0-9A-F]{2}(:[0-9A-F]{2}){5}$")
_KEY_ID = re.compile(r"^[A-Za-z0-9._-]{1,64}$")
_B64URL_KEY = re.compile(r"^[A-Za-z0-9_-]{43}$")
_URL = re.compile(r"^https?://[A-Za-z0-9.-]+(:\d{1,5})?(/[A-Za-z0-9._~/-]*)?$")
_MODEL = re.compile(r"^[a-z0-9~][a-z0-9._~:/-]{2,99}$")
LAMPJE = ("normaal", "discreet", "uit")
SPREEKPAUZE = (0.6, 5)
SPREEKSNELHEID = (0.7, 1.3)
ANTWOORD_WACHTTIJD = (10, 600)
KORT_MAX = 200
_LIMITS = {
    "uitstel_min": (1, 240),
    "pauze_max_min": (1, 240),
    "sessie_max_min": (5, 480),
}


class ConfigError(ValueError):
    def __init__(self, errors: list[str]):
        super().__init__("; ".join(errors))
        self.errors = errors


def _check_item(item, where: str, errors: list[str], required: bool = True) -> None:
    if not isinstance(item, dict):
        errors.append(f"{where}: ontbreekt.")
        return
    tekst = item.get("tekst")
    opname = item.get("opname")
    if not isinstance(tekst, str) or (required and not tekst.strip() and not opname):
        errors.append(f"{where}: vul een tekst in of voeg een opname toe.")
    if opname is not None and not (isinstance(opname, str) and _ID.match(opname)):
        errors.append(f"{where}: ongeldige verwijzing naar opname.")


def _check_short(step, where: str, errors: list[str]) -> None:
    """Optionele korte formulering van een stap, voor gebruikers die de activiteit al kennen."""
    if not isinstance(step, dict) or step.get("kort") is None:
        return
    if not isinstance(step["kort"], str) or len(step["kort"]) > KORT_MAX:
        errors.append(f"{where}: korte versie moet tekst zijn van hooguit {KORT_MAX} tekens.")


def _validate_profiles(config: dict, errors: list[str]) -> None:
    profiles = config.get("profielen")
    if not isinstance(profiles, list) or not profiles:
        errors.append("Voeg minstens één gebruikersprofiel toe.")
        return
    ids = set()
    for index, prof in enumerate(profiles, start=1):
        if not isinstance(prof, dict):
            errors.append(f"Profiel {index} is ongeldig.")
            continue
        name = prof.get("naam") if isinstance(prof.get("naam"), str) and prof["naam"].strip() else None
        where = f"Profiel '{name}'" if name else f"Profiel {index}"
        if name is None or len(name) > 40:
            errors.append(f"{where}: geef een naam van hooguit 40 tekens.")
        if not isinstance(prof.get("id"), str) or not _ID.match(prof["id"]):
            errors.append(f"{where}: ongeldige id.")
        elif prof["id"] in ids:
            errors.append(f"{where}: id '{prof['id']}' komt dubbel voor.")
        ids.add(prof.get("id"))
        speed = prof.get("spreeksnelheid")
        low, high = SPREEKSNELHEID
        if isinstance(speed, bool) or not isinstance(speed, (int, float)) or not low <= speed <= high:
            errors.append(f"{where}: spreeksnelheid moet tussen {low} en {high} liggen.")
        wait = prof.get("antwoord_wachttijd_s")
        low, high = ANTWOORD_WACHTTIJD
        if isinstance(wait, bool) or not isinstance(wait, int) or not low <= wait <= high:
            errors.append(f"{where}: wachten op antwoord moet tussen {low} en {high} seconden liggen.")
        for key in ("knopuitleg", "korte_stappen"):
            if not isinstance(prof.get(key), bool):
                errors.append(f"{where}: '{key}' moet aan of uit zijn.")
        pause = prof.get("spreekpauze_s")
        low, high = SPREEKPAUZE
        if pause is not None and (isinstance(pause, bool) or not isinstance(pause, (int, float))
                                  or not low <= pause <= high):
            errors.append(f"{where}: spreekpauze moet leeg zijn of tussen {low} en {high} seconden liggen.")
    if config.get("profiel") not in ids:
        errors.append("Kies een bestaand gebruikersprofiel.")


def active_profile(config: dict) -> dict:
    """Het gekozen gebruikersprofiel; valt terug op het eerste (of de standaard) als dat ontbreekt."""
    profiles = config.get("profielen") or DEFAULT_CONFIG["profielen"]
    for prof in profiles:
        if prof.get("id") == config.get("profiel"):
            return prof
    return profiles[0]


def speaking_pause(config: dict) -> float:
    """Stilte waarna de hulpknop de beurt als klaar ziet: eerst het profiel, anders de hulpknop."""
    pause = active_profile(config).get("spreekpauze_s")
    if isinstance(pause, (int, float)) and not isinstance(pause, bool):
        return float(pause)
    return float(config["hulpknop"]["spreekpauze_s"])


def migrate(config: dict) -> dict:
    """Zet oudere instellingen om.

    0.5.0: knopuitleg en antwoordwachttijd horen bij een gebruikersprofiel.
    0.5.1: elk profiel krijgt een eigen spreekpauze (leeg = de waarde van de hulpknop).
    """
    tijden = config.get("tijden") if isinstance(config.get("tijden"), dict) else {}
    if not isinstance(config.get("profielen"), list):
        profile = copy.deepcopy(DEFAULT_CONFIG["profielen"][0])
        if isinstance(config.get("knopuitleg"), bool):
            profile["knopuitleg"] = config["knopuitleg"]
        wait = tijden.get("antwoord_wachttijd_s")
        if isinstance(wait, int) and not isinstance(wait, bool):
            profile["antwoord_wachttijd_s"] = wait
        config["profielen"] = [profile]
        config["profiel"] = profile["id"]
    config.pop("knopuitleg", None)
    tijden.pop("antwoord_wachttijd_s", None)
    for profile in config["profielen"]:
        if isinstance(profile, dict):
            profile.setdefault("spreekpauze_s", None)
    return config


def _check_english(en, name: str, errors: list[str]) -> None:
    """De Engelse versie van een activiteit is optioneel; lege velden vallen terug op het Nederlands."""
    if en is None:
        return
    if not isinstance(en, dict):
        errors.append(f"{name}: Engelse versie is ongeldig.")
        return
    if not isinstance(en.get("naam", ""), str):
        errors.append(f"{name}: Engelse naam moet tekst zijn.")
    for key in ("uitnodiging", "afsluiting"):
        if en.get(key) is not None:
            _check_item(en[key], f"{name}, Engelse {key}", errors, required=False)
    steps = en.get("stappen", [])
    if not isinstance(steps, list):
        errors.append(f"{name}: Engelse stappen moeten een lijst zijn.")
        return
    for n, step in enumerate(steps, start=1):
        _check_item(step, f"{name}, Engelse stap {n}", errors, required=False)


def validate(config: dict) -> list[str]:
    """Geeft een lijst met begrijpelijke fouten; leeg betekent geldig."""
    errors: list[str] = []
    if not isinstance(config, dict):
        return ["De configuratie moet een object zijn."]
    volume = config.get("volume")
    if not isinstance(volume, int) or not 0 <= volume <= 100:
        errors.append("Volume moet een geheel getal van 0 tot en met 100 zijn.")
    if not isinstance(config.get("stem"), str) or not config["stem"]:
        errors.append("Kies een stem.")
    if config.get("taal", "nl") not in ("nl", "en"):
        errors.append("Kies Nederlands of Engels als taal.")
    if not isinstance(config.get("stem_en", ""), str):
        errors.append("Kies een Engelse stem.")
    if not isinstance(config.get("aandachtsgeluid"), bool):
        errors.append("'aandachtsgeluid' moet aan of uit zijn.")
    if config.get("lampje") not in LAMPJE:
        errors.append("Statuslampje: kies normaal, discreet of uit.")
    _validate_profiles(config, errors)
    tijden = config.get("tijden")
    if not isinstance(tijden, dict):
        errors.append("Tijden ontbreken.")
    else:
        for key, (low, high) in _LIMITS.items():
            value = tijden.get(key)
            if not isinstance(value, int) or not low <= value <= high:
                errors.append(f"Tijd '{key}' moet tussen {low} en {high} liggen.")
    teksten = config.get("teksten", {})
    if not isinstance(teksten, dict) or any(
        k not in DEFAULT_TEXTS or not isinstance(v, str) for k, v in teksten.items()
    ):
        errors.append("Eigen teksten bevatten een onbekende sleutel of geen tekst.")

    activities = config.get("activiteiten")
    ids = set()
    if not isinstance(activities, list) or not activities:
        errors.append("Voeg minstens één activiteit toe.")
        activities = []
    for index, act in enumerate(activities, start=1):
        if not isinstance(act, dict):
            errors.append(f"Activiteit {index} is ongeldig.")
            continue
        name = act.get("naam") or f"activiteit {index}"
        if not isinstance(act.get("id"), str) or not _ID.match(act["id"]):
            errors.append(f"{name}: ongeldige id (kleine letters, cijfers, - of _).")
        elif act["id"] in ids:
            errors.append(f"{name}: id '{act['id']}' komt dubbel voor.")
        ids.add(act.get("id"))
        if not isinstance(act.get("naam"), str) or not act["naam"].strip():
            errors.append(f"Activiteit {index}: naam ontbreekt.")
        _check_item(act.get("uitnodiging"), f"{name}, uitnodiging", errors)
        steps = act.get("stappen")
        if not isinstance(steps, list) or not steps:
            errors.append(f"{name}: voeg minstens één stap toe.")
        else:
            for n, step in enumerate(steps, start=1):
                _check_item(step, f"{name}, stap {n}", errors)
                _check_short(step, f"{name}, stap {n}", errors)
        if act.get("afsluiting") is not None:
            _check_item(act["afsluiting"], f"{name}, afsluiting", errors, required=False)
        _check_english(act.get("en"), name, errors)

    planning = config.get("planning")
    if not isinstance(planning, list):
        errors.append("Planning moet een lijst zijn.")
        planning = []
    for index, entry in enumerate(planning, start=1):
        where = f"Planningsmoment {index}"
        if not isinstance(entry, dict):
            errors.append(f"{where} is ongeldig.")
            continue
        if entry.get("activiteit") not in ids:
            errors.append(f"{where}: kies een bestaande activiteit.")
        if not isinstance(entry.get("tijd"), str) or not _TIME.match(entry["tijd"]):
            errors.append(f"{where}: tijd moet de vorm UU:MM hebben.")
        dagen = entry.get("dagen")
        if not isinstance(dagen, list) or not dagen or any(d not in range(1, 8) for d in dagen):
            errors.append(f"{where}: kies minstens één dag.")
        if not isinstance(entry.get("actief"), bool):
            errors.append(f"{where}: 'actief' moet aan of uit zijn.")
    _validate_speaker(config.get("speaker"), errors)
    _validate_help(config.get("hulpknop"), errors)
    _validate_cloud(config.get("cloud", DEFAULT_CONFIG["cloud"]), errors)
    return errors


def _validate_cloud(cloud, errors: list[str]) -> None:
    if not isinstance(cloud, dict):
        errors.append("Instellingen van de cloudkoppeling ontbreken.")
        return
    for key in ("actief", "hulpknop_via_cloud", "bluetooth"):
        if not isinstance(cloud.get(key), bool):
            errors.append(f"Cloud: '{key}' moet aan of uit zijn.")
    address = cloud.get("api_adres")
    if not isinstance(address, str) or (address and (len(address) > 200 or not _URL.match(address))):
        errors.append("Cloud: het API-adres moet leeg zijn of beginnen met https:// (of http:// om te ontwikkelen).")
    keys = cloud.get("extra_sleutels")
    if not isinstance(keys, list) or len(keys) > 10:
        errors.append("Cloud: extra sleutels moeten een lijst van hooguit 10 zijn.")
        return
    for index, key in enumerate(keys, start=1):
        if (not isinstance(key, dict) or not isinstance(key.get("key_id"), str) or not _KEY_ID.match(key["key_id"])
                or not isinstance(key.get("public_key"), str) or not _B64URL_KEY.match(key["public_key"])):
            errors.append(f"Cloud: extra sleutel {index} heeft geen geldige key_id en publieke sleutel "
                          "(32 bytes, base64url).")


def _validate_speaker(speaker, errors: list[str]) -> None:
    if not isinstance(speaker, dict):
        errors.append("Instellingen van de speaker ontbreken.")
        return
    if speaker.get("soort") not in ("aux", "bluetooth"):
        errors.append("Speaker: kies de 3,5mm-aansluiting of bluetooth.")
    address = speaker.get("adres")
    if not isinstance(address, str) or (address and not _MAC.match(address)):
        errors.append("Speaker: ongeldig bluetoothadres.")
    elif speaker.get("soort") == "bluetooth" and not address:
        errors.append("Speaker: koppel eerst een bluetoothspeaker (knop Zoeken).")
    if not isinstance(speaker.get("naam"), str) or len(speaker["naam"]) > 80:
        errors.append("Speaker: naam moet tekst zijn van hooguit 80 tekens.")
    if not isinstance(speaker.get("wakker_houden"), bool):
        errors.append("Speaker: 'wakker houden' moet aan of uit zijn.")


def _validate_help(help_cfg, errors: list[str]) -> None:
    if not isinstance(help_cfg, dict):
        errors.append("Instellingen van de hulpknop ontbreken.")
        return
    for key in ("actief", "alleen_zdr", "geheugen_bijwerken", "gesprekken_bewaren", "samenvatting_maken",
                "cache_opwarmen"):
        if not isinstance(help_cfg.get(key), bool):
            errors.append(f"Hulpknop: '{key}' moet aan of uit zijn.")
    turns = help_cfg.get("geheugen_min_beurten")
    if isinstance(turns, bool) or not isinstance(turns, int) or not 0 <= turns <= 10:
        errors.append("Hulpknop: 'geheugen_min_beurten' moet een geheel getal van 0 tot en met 10 zijn.")
    fillers = help_cfg.get("opvulzinnen")
    if not isinstance(fillers, dict) or not isinstance(fillers.get("actief"), bool):
        errors.append("Hulpknop: opvulzinnen moeten aan of uit staan.")
    else:
        delay = fillers.get("na_s")
        if isinstance(delay, bool) or not isinstance(delay, (int, float)) or not 0.5 <= delay <= 5:
            errors.append("Hulpknop: opvulzin na zoveel seconden moet tussen 0.5 en 5 liggen.")
    for key in ("model", "transcriptiemodel", "stemmodel", "geheugenmodel"):
        if not isinstance(help_cfg.get(key), str) or not _MODEL.match(help_cfg[key]):
            errors.append(f"Hulpknop: '{key}' is geen geldige modelnaam.")
    if help_cfg.get("denkniveau") not in ("minimal", "low", "medium", "high"):
        errors.append("Hulpknop: kies een denkniveau.")
    if help_cfg.get("stembron") not in ("online", "lokaal"):
        errors.append("Hulpknop: kies een online of lokale stem.")
    if not isinstance(help_cfg.get("online_stem"), str) or not help_cfg["online_stem"].isalpha():
        errors.append("Hulpknop: kies een online stem.")
    numbers = {"spreeksnelheid": (0.6, 1.3), "spreekpauze_s": (0.6, 5), "stilte_s": (4, 60),
               "gesprek_max_min": (2, 60), "bewaartermijn_dagen": (1, 90)}
    for key, (low, high) in numbers.items():
        value = help_cfg.get(key)
        if isinstance(value, bool) or not isinstance(value, (int, float)) or not low <= value <= high:
            errors.append(f"Hulpknop: '{key}' moet tussen {low} en {high} liggen.")
    user = help_cfg.get("gebruiker")
    if not isinstance(user, dict):
        errors.append("Hulpknop: gegevens van de gebruiker ontbreken.")
    else:
        for key, limit in (("naam", 60), ("over", 3000), ("noodplan", 500)):
            if not isinstance(user.get(key), str) or len(user[key]) > limit:
                errors.append(f"Hulpknop: '{key}' moet tekst zijn van hooguit {limit} tekens.")
        if user.get("aanspreekvorm") not in ("je", "u"):
            errors.append("Hulpknop: aanspreekvorm moet 'je' of 'u' zijn.")
    caretaker = help_cfg.get("begeleider")
    if not isinstance(caretaker, dict):
        errors.append("Hulpknop: gegevens van de begeleider ontbreken.")
        return
    for key in ("naam", "relatie"):
        if not isinstance(caretaker.get(key), str) or len(caretaker[key]) > 60:
            errors.append(f"Begeleider: '{key}' moet tekst zijn van hooguit 60 tekens.")
    if not isinstance(caretaker.get("bereikbaar"), bool):
        errors.append("Begeleider: 'bereikbaar' moet aan of uit zijn.")
    windows = caretaker.get("tijden")
    if not isinstance(windows, list):
        errors.append("Begeleider: bereikbare tijden moeten een lijst zijn.")
        windows = []
    for index, window in enumerate(windows, start=1):
        where = f"Begeleider, tijdvak {index}"
        if not isinstance(window, dict):
            errors.append(f"{where} is ongeldig.")
            continue
        for key in ("van", "tot"):
            if not isinstance(window.get(key), str) or not _TIME.match(window[key]):
                errors.append(f"{where}: '{key}' moet de vorm UU:MM hebben.")
        if window.get("van") == window.get("tot"):
            errors.append(f"{where}: begin en einde zijn gelijk.")
        dagen = window.get("dagen")
        if not isinstance(dagen, list) or not dagen or any(d not in range(1, 8) for d in dagen):
            errors.append(f"{where}: kies minstens één dag.")
    push = caretaker.get("pushmelding")
    if not isinstance(push, dict) or not isinstance(push.get("actief"), bool):
        errors.append("Begeleider: pushmelding is ongeldig.")
    elif push["actief"]:
        if not isinstance(push.get("server"), str) or not push["server"].startswith("https://"):
            errors.append("Pushmelding: de server moet met https:// beginnen.")
        if not isinstance(push.get("onderwerp"), str) or not _TOPIC.match(push["onderwerp"]):
            errors.append("Pushmelding: het onderwerp mag alleen letters, cijfers, - en _ bevatten.")


def _merge_defaults(target: dict, defaults: dict) -> None:
    """Vult ontbrekende (geneste) instellingen aan zonder bestaande waarden te veranderen."""
    for key, value in defaults.items():
        if key not in target:
            target[key] = copy.deepcopy(value)
        elif isinstance(value, dict) and isinstance(target[key], dict) and key != "teksten":
            _merge_defaults(target[key], value)


class ConfigStore:
    """Thread-veilige toegang tot de configuratie op de microSD-kaart."""

    def __init__(self, path: Path):
        self.path = Path(path)
        self._lock = threading.Lock()
        self._config = self._load()

    def _load(self) -> dict:
        if not self.path.exists():
            self._write(DEFAULT_CONFIG)
            return copy.deepcopy(DEFAULT_CONFIG)
        with self.path.open(encoding="utf-8") as handle:
            config = json.load(handle)
        migrate(config)
        # Nieuwe instellingen uit een latere softwareversie krijgen hun standaardwaarde.
        _merge_defaults(config, DEFAULT_CONFIG)
        return config

    def _write(self, config: dict) -> None:
        self.path.parent.mkdir(parents=True, exist_ok=True)
        tmp = self.path.with_suffix(".tmp")
        with tmp.open("w", encoding="utf-8") as handle:
            json.dump(config, handle, ensure_ascii=False, indent=2)
            handle.flush()
            os.fsync(handle.fileno())
        # Atomair vervangen: bij stroomuitval blijft de vorige versie intact.
        os.replace(tmp, self.path)

    def get(self) -> dict:
        with self._lock:
            return copy.deepcopy(self._config)

    def save(self, config: dict) -> None:
        errors = validate(config)
        if errors:
            raise ConfigError(errors)
        with self._lock:
            self._write(config)
            self._config = copy.deepcopy(config)

    def update(self, change) -> dict:
        """Past één onderdeel van de opgeslagen instellingen aan (bijvoorbeeld het volume tijdens een sessie)."""
        with self._lock:
            config = copy.deepcopy(self._config)
            change(config)
            errors = validate(config)
            if errors:
                raise ConfigError(errors)
            self._write(config)
            self._config = config
            return copy.deepcopy(config)

    def activity(self, activity_id: str) -> dict | None:
        with self._lock:
            for act in self._config["activiteiten"]:
                if act.get("id") == activity_id:
                    return copy.deepcopy(act)
        return None
