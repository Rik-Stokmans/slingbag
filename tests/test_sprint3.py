"""Verbeteringen na de gebruikerstest van sprint 3 (versie 0.5.0).

Volume tijdens een sessie, knopuitleg op verzoek, tempo en wachttijd per gebruiker, korte stappen,
hulp van een begeleider in het logboek en een instelbaar statuslampje.
"""

import copy
import csv
import json
from pathlib import Path

import pytest

from slingbag.config import DEFAULT_CONFIG, ConfigError, ConfigStore, active_profile, validate
from slingbag.hardware import SimulatedPanel, lamp_pattern
from slingbag.interaction import BEGELEIDING, KEUZE, PAUZE, RUST, InteractionController, session_items
from slingbag.logbook import Logbook
from slingbag.speech import SpeechLibrary, length_scale

from test_interaction import FakeAudio, FakeClock, FakePanel


class RecordingSpeech:
    """Zoals FakeSpeech, maar onthoudt met welke snelheid werd gevraagd."""

    chime_path = Path("aandacht.wav")

    def __init__(self):
        self.speeds = []

    def resolve(self, item, voice, generate=True, speed=1.0):
        self.speeds.append(speed)
        return Path(item if isinstance(item, str) else (item.get("tekst") or item.get("opname")))


@pytest.fixture
def env(tmp_path):
    clock = FakeClock()
    audio = FakeAudio()
    audio.volume, audio.output = 70, "bluetooth"
    speech = RecordingSpeech()
    store = ConfigStore(tmp_path / "config.json")
    controller = InteractionController(store, speech, audio, FakePanel(), Logbook(tmp_path / "logboek.csv"),
                                       clock=clock)

    class Env:
        pass

    e = Env()
    e.clock, e.audio, e.speech, e.store, e.c = clock, audio, speech, store, controller

    def press(button):
        clock.advance(1)
        controller.press(button)

    def rows():
        with (tmp_path / "logboek.csv").open() as handle:
            return list(csv.DictReader(handle))

    def set_profile(**values):
        config = store.get()
        config["profielen"][0].update(values)
        store.save(config)

    e.press, e.rows, e.set_profile = press, rows, set_profile
    e.spoken = lambda: audio.played[-1]
    return e


def to_first_step(env):
    env.c.invite("koffie", "app")
    env.press("blauw")  # beginnen met hulp
    assert env.c.state == BEGELEIDING


# --- configuratie --------------------------------------------------------------------

def test_oude_instellingen_worden_omgezet_naar_een_profiel(tmp_path):
    old = copy.deepcopy(DEFAULT_CONFIG)
    del old["profielen"], old["profiel"]
    old["knopuitleg"] = False
    old["tijden"]["antwoord_wachttijd_s"] = 30
    (tmp_path / "config.json").write_text(json.dumps(old))
    config = ConfigStore(tmp_path / "config.json").get()
    assert "knopuitleg" not in config and "antwoord_wachttijd_s" not in config["tijden"]
    profile = active_profile(config)
    assert profile["knopuitleg"] is False and profile["antwoord_wachttijd_s"] == 30
    assert profile["spreeksnelheid"] == 1.0
    assert validate(config) == []


def test_ongeldige_profielen_en_lampje_worden_geweigerd():
    config = copy.deepcopy(DEFAULT_CONFIG)
    config["lampje"] = "feest"
    config["profielen"][0]["spreeksnelheid"] = 2.0
    config["profielen"].append(dict(config["profielen"][0], naam="Dubbel"))  # zelfde id
    config["activiteiten"][0]["stappen"][0]["kort"] = "x" * 201
    errors = validate(config)
    assert any("Statuslampje" in e for e in errors)
    assert any("spreeksnelheid" in e for e in errors)
    assert any("dubbel" in e for e in errors)
    assert any("korte versie" in e for e in errors)
    config = copy.deepcopy(DEFAULT_CONFIG)
    config["profiel"] = "bestaat-niet"
    assert validate(config) == ["Kies een bestaand gebruikersprofiel."]


def test_update_verandert_alleen_het_gevraagde_onderdeel(tmp_path):
    store = ConfigStore(tmp_path / "config.json")
    store.update(lambda c: c.update(volume=40))
    assert json.loads((tmp_path / "config.json").read_text())["volume"] == 40
    with pytest.raises(ConfigError):
        store.update(lambda c: c.update(volume=400))
    assert store.get()["volume"] == 40


# --- tempo en wachttijd per gebruiker ----------------------------------------------------

def test_spreeksnelheid_en_wachttijd_komen_uit_het_profiel(env):
    env.set_profile(spreeksnelheid=1.2, antwoord_wachttijd_s=20)
    env.c.invite("koffie", "planning")
    assert set(env.speech.speeds) == {1.2}
    env.c.audio_finished(env.audio.last_token)
    env.clock.advance(21)
    env.c.tick()
    assert env.c.state == RUST  # na 20 in plaats van 60 seconden
    detail = next(r["detail"] for r in env.rows() if r["gebeurtenis"] == "uitnodiging")
    assert "profiel: standaard" in detail and "tempo 1.2x" in detail
    assert "volume 70" in detail and "geluid via bluetooth" in detail


def test_korte_stappen_gebruiken_de_korte_versie(env):
    config = env.store.get()
    config["activiteiten"][0]["stappen"][0]["kort"] = "Kopje pakken."
    config["profielen"][0].update(korte_stappen=True, knopuitleg=False)
    env.store.save(config)
    to_first_step(env)
    assert env.spoken() == ["Kopje pakken."]
    env.press("groen")  # stap 2 heeft geen korte versie: de gewone tekst
    assert env.spoken() == ["Zet het kopje onder het koffiezetapparaat."]


def test_zonder_knopuitleg_in_profiel_geen_uitleg_bij_de_eerste_stap(env):
    env.set_profile(knopuitleg=False)
    env.c.invite("koffie", "app")
    assert len(env.spoken()) == 2  # geluidje + uitnodiging
    env.press("blauw")
    assert env.spoken() == ["Pak je favoriete kopje."]


def test_sessie_bevat_spraak_voor_het_profiel():
    config = copy.deepcopy(DEFAULT_CONFIG)
    config["activiteiten"][0]["stappen"][0]["kort"] = "Kopje pakken."
    profile = dict(config["profielen"][0], korte_stappen=True)
    texts = [i if isinstance(i, str) else i["tekst"] for i in session_items(config, config["activiteiten"][0], profile)]
    assert "Kopje pakken." in texts and "Pak je favoriete kopje." not in texts
    assert "Blauw of groen is verder gaan. Rood is stoppen." in texts


# --- knopuitleg op verzoek -------------------------------------------------------------------

def test_tweede_keer_geel_herhaalt_met_knopuitleg(env):
    to_first_step(env)
    env.press("geel")
    assert env.spoken() == ["Pak je favoriete kopje."]  # eerste keer: alleen herhalen
    env.press("geel")
    assert env.spoken()[-1].startswith("Groen is de volgende stap.")
    assert env.c.step == 0
    events = [(r["gebeurtenis"], r["detail"]) for r in env.rows()]
    assert ("herhaal", "met knopuitleg") in events


def test_andere_knop_tussendoor_begint_opnieuw_te_tellen(env):
    to_first_step(env)
    env.press("geel")
    env.press("groen")
    env.press("geel")
    assert not env.spoken()[-1].startswith("Groen is")


def test_knopuitleg_noemt_alleen_de_knoppen_van_die_toestand(env):
    env.c.invite("koffie", "app")
    env.press("groen")
    assert env.c.state == KEUZE
    env.press("geel")
    env.press("geel")
    assert env.spoken()[-1].startswith("Groen is zelf doen.")
    env.press("blauw")
    env.press("blauw")  # pauze
    assert env.c.state == PAUZE
    env.press("geel")
    env.press("geel")
    assert env.spoken()[-1] == "Blauw of groen is verder gaan. Rood is stoppen."


def test_geel_in_rust_legt_de_knoppen_uit(env):
    env.press("geel")
    assert env.c.state == RUST
    assert env.spoken() == ["Groen is een activiteit beginnen."]  # zonder hulpknop geen uitleg van blauw
    assert env.rows()[-1]["gebeurtenis"] == "knopuitleg"


# --- hulp van een begeleider --------------------------------------------------------------------

def test_hulp_van_begeleider_staat_bij_de_stap_in_het_logboek(env):
    to_first_step(env)
    env.press("groen")
    ok, message = env.c.caretaker_helped("voorgedaan")
    assert ok and "stap 2" in message
    row = env.rows()[-1]
    assert row["gebeurtenis"] == "hulp_begeleider" and row["stap"] == "2"
    assert row["detail"].startswith("voorgedaan")
    assert row["sessie"] == env.c.session
    assert env.c.caretaker_helped("onzin") == (False, "Onbekende soort hulp.")


# --- statuslampje ------------------------------------------------------------------------------

def test_lampje_standen():
    assert lamp_pattern("knipperen", "normaal") == "knipperen"
    assert lamp_pattern("knipperen", "discreet") == "gedimd"
    assert lamp_pattern("uit", "discreet") == "uit"
    assert lamp_pattern("fout", "uit") == "uit"
    panel = SimulatedPanel(lambda b: None, lambda: None)
    panel.set_light("pulseren")
    panel.set_mode("discreet")
    assert panel.light == "gedimd"
    panel.set_mode("normaal")
    assert panel.light == "pulseren"  # terug naar het patroon van de toestand


# --- spraak op snelheid -----------------------------------------------------------------------------

class FakeEngine:
    def __init__(self):
        self.calls = []

    def synthesize(self, text, voice, out_path, speed=1.0):
        self.calls.append(speed)
        out_path.write_bytes(b"RIFF")


def test_spraak_per_snelheid_apart_bewaard(tmp_path):
    engine = FakeEngine()
    lib = SpeechLibrary(tmp_path, engine)
    normal = lib.resolve("Pak je kopje.", "stem")
    fast = lib.resolve("Pak je kopje.", "stem", speed=1.2)
    assert normal != fast and engine.calls == [1.0, 1.2]
    assert lib.resolve("Pak je kopje.", "stem", speed=1.2001) == fast  # afgerond: geen nieuw bestand
    assert lib.cache_path("Pak je kopje.", "stem") == normal  # zelfde sleutel als vóór 0.5.0
    assert round(length_scale(1.25), 3) == 0.8


# --- web-API -----------------------------------------------------------------------------------------

@pytest.fixture
def client(tmp_path):
    from slingbag.api import create_app
    from slingbag.service import SlingbagService

    service = SlingbagService(tmp_path / "data", tmp_path / "stemmen", simulate=True)
    service.speech.engine = FakeEngine()
    service.audio.play = lambda *a, **k: None
    service.audio.set_volume = lambda v: setattr(service.audio, "volume", v)
    service.start()
    yield create_app(service).test_client(), service
    service.close()


def test_api_volume_profiel_en_hulp(client):
    http, service = client
    assert http.post("/api/acties/volume", json={"stap": -20}).get_json()["volume"] == 50
    assert service.config_store.get()["volume"] == 50 and service.audio.volume == 50
    assert http.post("/api/acties/volume", json={"volume": 150}).get_json()["volume"] == 100

    assert http.post("/api/acties/profiel", json={"profiel": "p9"}).status_code == 404
    config = service.config_store.get()
    config["profielen"].append(dict(config["profielen"][0], id="p2", naam="Deelnemer 2"))
    service.config_store.save(config)
    assert http.post("/api/acties/profiel", json={"profiel": "p2"}).status_code == 200
    assert service.config_store.get()["profiel"] == "p2"

    res = http.post("/api/acties/begeleiderhulp", json={"soort": "aanwijzing"})
    assert res.status_code == 200 and "geen sessie" in res.get_json()["melding"]
    assert http.post("/api/acties/begeleiderhulp", json={"soort": "x"}).status_code == 400
    service.call(lambda: None)  # wacht tot de gebeurtenislus de meldingen heeft verwerkt
    events = [r["gebeurtenis"] for r in service.logbook.tail(10)]
    assert {"volume", "profiel", "hulp_begeleider"} <= set(events)
