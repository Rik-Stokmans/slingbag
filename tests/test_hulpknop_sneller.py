"""Hulpknop sneller en goedkoper (0.5.1): opvulzinnen, spreekpauze per profiel, cache opwarmen,
geheugen overslaan, kostenlog en gespreksamenvatting. Zonder internet: nep-model en nep-stem.
"""

import copy
import io
import json
import random
import threading
import time
from pathlib import Path

import pytest

from slingbag import opvulzinnen, prompts
from slingbag.config import DEFAULT_CONFIG, MODELKEUZES, ConfigStore, migrate, speaking_pause, validate
from slingbag.geheugen import MemoryStore
from slingbag.kosten import CostLog
from slingbag.microfoon import Turn
from slingbag.openrouter import AIUnavailable, KeyStore, OpenRouterClient
from slingbag.stem import Voice

from test_hulpknop import FakeClient, helpenv, wait_until  # noqa: F401  (fixture)
from test_interaction import FakeClock


def rows(env, event):
    return [r for r in env.controller.logbook.tail(200) if r["gebeurtenis"] == event]


def set_help(env, **values):
    config = env.store.get()
    config["hulpknop"].update(values)
    env.store.save(config)


# --- 1. opvulzinnen: de zinnen zelf ---------------------------------------------------------------

def test_opvulzinnen_per_taal_en_aanspreekvorm():
    config = copy.deepcopy(DEFAULT_CONFIG)
    config["hulpknop"]["begeleider"]["naam"] = "Anna"
    je = opvulzinnen.for_config(config)
    assert je[opvulzinnen.DENKEN] == ["Even nadenken.", "Momentje.", "Hmm, even kijken."]
    assert je[opvulzinnen.UITZOEKEN] == ["Ik zoek het even voor je uit."]
    assert je["planning"] == ["Ik kijk even in je planning."]
    assert je[opvulzinnen.BERICHT] == ["Ik stuur een bericht naar Anna."]

    config["hulpknop"]["gebruiker"]["aanspreekvorm"] = "u"
    config["hulpknop"]["begeleider"]["naam"] = ""
    u = opvulzinnen.for_config(config)
    assert u[opvulzinnen.UITZOEKEN] == ["Ik zoek het even voor u uit."]
    assert u["planning"] == ["Ik kijk even in uw planning."]
    assert u[opvulzinnen.BERICHT] == ["Ik stuur een bericht naar uw begeleider."]

    config["taal"] = "en"
    en = opvulzinnen.for_config(config)
    assert "Let me think." in en[opvulzinnen.DENKEN]
    assert en[opvulzinnen.BERICHT] == ["I'm sending your caregiver a message."]


def test_opvulzinnen_zijn_kort():
    for lang, forms in opvulzinnen.ZINNEN.items():
        for form, table in forms.items():
            for kind in (opvulzinnen.DENKEN, opvulzinnen.UITZOEKEN, "planning"):
                for text in table[kind]:
                    assert len(text) <= opvulzinnen.MAX_TEKENS, (lang, form, text)


def test_soort_opvulzin_past_bij_wat_de_gebruiker_zei():
    assert opvulzinnen.kind_for("Hoe laat is het?") == (opvulzinnen.UITZOEKEN, True)
    assert opvulzinnen.kind_for("Wat moet ik vandaag doen") == (opvulzinnen.UITZOEKEN, True)
    assert opvulzinnen.kind_for("Waar zijn mijn sleutels?") == (opvulzinnen.UITZOEKEN, False)
    assert opvulzinnen.kind_for("Ik voel me niet zo lekker.") == (opvulzinnen.DENKEN, False)


def test_nooit_twee_keer_achter_elkaar_dezelfde_zin():
    table = opvulzinnen.phrases("nl", "je", "Anna")
    picker = opvulzinnen.FillerPicker(random.Random(7))
    previous = None
    for i in range(300):
        kind = [opvulzinnen.DENKEN, opvulzinnen.UITZOEKEN, opvulzinnen.BERICHT][i % 3]
        choice = picker.choose(table, kind, planning=i % 2 == 0)
        assert choice and choice != previous
        previous = choice
    # Twee keer een bericht: de tweede keer een gewone denkzin in plaats van dezelfde zin.
    picker = opvulzinnen.FillerPicker(random.Random(1))
    assert picker.choose(table, opvulzinnen.BERICHT) == "Ik stuur een bericht naar Anna."
    assert picker.choose(table, opvulzinnen.BERICHT) in table[opvulzinnen.DENKEN]
    # Bij een vraag over de dag gaat de planningszin voor.
    picker = opvulzinnen.FillerPicker(random.Random(1))
    assert picker.choose(table, opvulzinnen.UITZOEKEN, planning=True) == "Ik kijk even in je planning."


# --- 1. opvulzinnen: afspelen tijdens het wachten (echte Voice en Utterance) -----------------------

class InstantAudio:
    """Speelt 'direct' af en onthoudt de volgorde."""

    def __init__(self):
        self.played = []
        self.playing = False

    def play(self, paths, token=None, on_done=None):
        self.played.extend(Path(p).name for p in paths)
        if on_done:
            on_done(token)

    def stop(self):
        pass


class WritingEngine:
    def synthesize(self, text, voice, out_path, speed=1.0):
        Path(out_path).write_bytes(b"RIFF" + text.encode())


class LocalSpeech:
    def __init__(self, directory):
        self.engine = WritingEngine()
        self.dir = Path(directory)
        self.dir.mkdir(parents=True, exist_ok=True)

    def cache_path(self, text, voice, speed=1.0):
        return self.dir / f"{abs(hash((text, voice))) % 10**12}.wav"

    def resolve(self, text, voice):
        path = self.cache_path(text, voice)
        if not path.exists():
            self.engine.synthesize(text, voice, path)
        return path


class NoKey:
    def available(self):
        return False


@pytest.fixture
def voice(tmp_path):
    audio = InstantAudio()
    v = Voice(NoKey(), LocalSpeech(tmp_path / "spraak"), audio, lambda: {"stembron": "lokaal"},
              lambda: "nl_NL-pim-medium", tmp_path / "hulp")
    yield v, audio
    v.close()


def filler_for(voice_obj, text="Even nadenken."):
    path = voice_obj.synthesize(text, cache=True)
    asked = []

    def filler():
        asked.append(time.monotonic())
        return path, text

    return filler, path.name, asked


def test_opvulzin_na_de_wachttijd_daarna_het_antwoord_zonder_toon(voice):
    v, audio = voice
    filler, filler_name, asked = filler_for(v)
    u = v.utterance(lambda: False, thinking_after_s=0.4, filler=filler, filler_after_s=0.1)
    time.sleep(0.25)
    u.add("Het is kwart over tien.")
    u.finish()
    u.wait(5)
    assert len(asked) == 1
    assert audio.played[0] == filler_name and len(audio.played) == 2
    assert "nadenken.wav" not in audio.played
    assert u.spoken == ["Het is kwart over tien."] and u.filler_text == "Even nadenken."
    assert all(Path(p).name != filler_name for p in u.paths)  # hoort niet bij het antwoord (herhalen)


def test_lang_wachten_een_opvulzin_en_daarna_een_keer_de_toon(voice):
    v, audio = voice
    filler, filler_name, asked = filler_for(v)
    u = v.utterance(lambda: False, thinking_after_s=0.2, filler=filler, filler_after_s=0.1)
    time.sleep(0.9)
    u.finish()
    u.wait(5)
    assert audio.played == [filler_name, "nadenken.wav"] and len(asked) == 1


def test_zonder_klaarstaande_opvulzin_alleen_de_toon(voice):
    v, audio = voice
    u = v.utterance(lambda: False, thinking_after_s=0.3, filler=lambda: None, filler_after_s=0.1)
    time.sleep(0.6)
    u.finish()
    u.wait(5)
    assert audio.played == ["nadenken.wav"]


def test_onderbroken_geen_opvulzin(voice):
    v, audio = voice
    filler, _, asked = filler_for(v)
    u = v.utterance(lambda: True, thinking_after_s=0.2, filler=filler, filler_after_s=0.05)
    time.sleep(0.4)
    u.finish()
    u.wait(5)
    assert audio.played == [] and asked == []


def test_vaste_zinnen_vooraf_omzetten_en_opzoeken_zonder_omzetten(voice):
    v, _ = voice
    assert v.cached("Momentje.") is None
    v.prepare(["Momentje.", "Even nadenken."]).join(5)
    assert v.cached("Momentje.") is not None and v.cached("Even nadenken.") is not None


# --- 1. opvulzinnen in het gesprek ------------------------------------------------------------------

def test_trage_beurt_krijgt_een_opvulzin_die_niet_in_het_gesprek_komt(helpenv):
    assistant, client, voice = helpenv.make([("Het is kwart over tien.", []), ("Dag.", [("gesprek_beeindigen", {})])])
    voice.slow = True
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Hoe laat is het?")
    assert wait_until(lambda: len(client.calls) == 1 and assistant.phase == "luisteren")
    assert voice.fillers == ["Ik kijk even in je planning."]  # één per beurt, de tweede vraag kreeg niets
    assert "opvulzin" in [r["gebeurtenis"] for r in helpenv.controller.logbook.tail(50)]
    assert all("planning" not in t["tekst"] for t in assistant.transcript)
    assistant.say_text("Dank je, dag.")
    assert wait_until(lambda: helpenv.ended)
    sent = json.dumps(client.calls, ensure_ascii=False)
    assert "Ik kijk even in je planning" not in sent  # nooit in de geschiedenis voor het model
    assert len(voice.fillers) == 2 and voice.fillers[0] != voice.fillers[1]
    # Alleen de soort opvulzin in het logboek, nooit de zin zelf.
    assert "uitzoeken" in [r["detail"] for r in rows(helpenv, "opvulzin")]
    assert all("planning" not in r["detail"] for r in rows(helpenv, "opvulzin"))


def test_berichtzin_terwijl_het_model_na_de_melding_verder_denkt(helpenv):
    assistant, client, voice = helpenv.make([
        ("Ik waarschuw Anna.", [("verbind_met_begeleider", {"reden": "Gevallen", "spoed": True})]),
        ("Anna weet het. Bel 112 als je niet kunt opstaan.", []),
        ("Dag.", [("gesprek_beeindigen", {})]),
    ])
    voice.slow = True
    voice.not_cached = set(opvulzinnen.ZINNEN["nl"]["je"][opvulzinnen.DENKEN])  # eerste ronde: niets klaar
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Ik ben gevallen.")
    assert wait_until(lambda: len(client.calls) == 2 and assistant.phase == "luisteren")
    assert voice.fillers == ["Ik stuur een bericht naar Anna."]
    assert set(voice.prepared) <= voice.not_cached and voice.prepared  # niet-klare zin klaargezet
    assistant.say_text("Dag")
    assert wait_until(lambda: helpenv.ended)
    # De berichtzin noemt de begeleider; in het logboek staat alleen de soort.
    assert [r["detail"] for r in rows(helpenv, "opvulzin")] == ["bericht"]
    assert "Anna" not in json.dumps([r["detail"] for r in rows(helpenv, "opvulzin")])


def test_opvulzinnen_uit_betekent_geen_opvulzin(helpenv):
    config = helpenv.store.get()
    config["hulpknop"]["opvulzinnen"]["actief"] = False
    helpenv.store.save(config)
    assistant, client, voice = helpenv.make([("Dag.", [("gesprek_beeindigen", {})])])
    voice.slow = True
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Hoe laat is het?")
    assert wait_until(lambda: helpenv.ended)
    assert voice.fillers == [] and not rows(helpenv, "opvulzin")


def test_opvulzin_instellingen_worden_gecontroleerd():
    config = copy.deepcopy(DEFAULT_CONFIG)
    assert config["hulpknop"]["opvulzinnen"] == {"actief": True, "na_s": 1.2}
    config["hulpknop"]["opvulzinnen"]["na_s"] = 9
    assert any("opvulzin" in e for e in validate(config))
    config["hulpknop"]["opvulzinnen"] = "aan"
    assert any("opvulzinnen" in e for e in validate(config))


def test_service_zet_opvulzinnen_vooraf_om(tmp_path):
    from slingbag.service import SlingbagService
    from test_sprint3 import FakeEngine

    service = SlingbagService(tmp_path / "data", tmp_path / "stemmen", simulate=True)
    service.speech.engine = FakeEngine()
    service.audio.play = lambda *a, **k: None
    service.audio.set_volume = lambda v: None
    service.start()
    try:
        texts = opvulzinnen.all_texts(opvulzinnen.for_config(service.config_store.get()))
        assert wait_until(lambda: all(service.voice.cached(t) for t in texts))
    finally:
        service.close()


# --- 2. spreekpauze per gebruikersprofiel ---------------------------------------------------------

def test_spreekpauze_per_profiel_met_terugval_op_de_hulpknop():
    config = copy.deepcopy(DEFAULT_CONFIG)
    assert config["profielen"][0]["spreekpauze_s"] is None
    assert speaking_pause(config) == config["hulpknop"]["spreekpauze_s"] == 1.6
    config["profielen"][0]["spreekpauze_s"] = 2.5
    assert speaking_pause(config) == 2.5 and validate(config) == []
    config["profielen"][0]["spreekpauze_s"] = 9
    assert any("spreekpauze" in e for e in validate(config))


def test_bestaande_profielen_krijgen_een_lege_spreekpauze(tmp_path):
    old = copy.deepcopy(DEFAULT_CONFIG)
    for profile in old["profielen"]:
        del profile["spreekpauze_s"]
    old["profielen"].append({"id": "p2", "naam": "Jan", "spreeksnelheid": 0.8, "antwoord_wachttijd_s": 90,
                             "knopuitleg": True, "korte_stappen": False})
    (tmp_path / "config.json").write_text(json.dumps(old))
    store = ConfigStore(tmp_path / "config.json")
    assert [p["spreekpauze_s"] for p in store.get()["profielen"]] == [None, None]
    assert validate(store.get()) == []
    assert migrate({"profielen": [{"id": "x"}]})["profielen"][0]["spreekpauze_s"] is None


class RecordingMic:
    def __init__(self):
        self.pauses = []

    def available(self):
        return True

    def listen(self, endpointer, control, on_speech_start=None):
        self.pauses.append(endpointer.pause_frames)
        return Turn("stilte")


def test_microfoon_gebruikt_de_spreekpauze_van_het_profiel(helpenv):
    config = helpenv.store.get()
    config["profielen"][0]["spreekpauze_s"] = 2.4
    helpenv.store.save(config)
    assistant, _, voice = helpenv.make([])
    mic = RecordingMic()
    assistant.mic = mic
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: helpenv.ended)
    assert mic.pauses and set(mic.pauses) == {int(2.4 * 1000 / 30)}
    assert assistant.pause_s() == 2.4


# --- 3. cache opwarmen ----------------------------------------------------------------------------

class WarmingClient(FakeClient):
    def __init__(self, replies, fail=False):
        super().__init__(replies)
        self.release = threading.Event()
        self.warmed = []
        self.fail = fail

    def prewarm(self, messages, tools=None):
        self.release.wait(5)  # traag: het gesprek mag hier niet op wachten
        self.warmed.append((messages, tools))
        if self.fail:
            raise AIUnavailable("geen internet")
        return {}


def make_with(helpenv, client):
    assistant, _, voice = helpenv.make([])
    assistant.client = client
    return assistant, voice


def test_opwarmen_blokkeert_het_gesprek_niet_en_gebruikt_dezelfde_prompt(helpenv):
    client = WarmingClient([("Dag.", [("gesprek_beeindigen", {})])])
    assistant, _ = make_with(helpenv, client)
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")  # terwijl opwarmen nog loopt
    assert client.warmed == []
    client.release.set()
    assert wait_until(lambda: client.warmed)
    messages, tools = client.warmed[0]
    assert tools == prompts.TOOLS and messages[-1]["role"] == "user"
    assistant.say_text("Dag")
    assert wait_until(lambda: helpenv.ended)
    assert messages[0] == client.calls[0][0]  # zelfde systeemprompt: de cache wordt echt geraakt
    assert messages[0]["content"][0]["cache_control"] == {"type": "ephemeral"}


def test_mislukt_opwarmen_merkt_de_gebruiker_niet(helpenv):
    client = WarmingClient([("Dag.", [("gesprek_beeindigen", {})])], fail=True)
    client.release.set()
    assistant, voice = make_with(helpenv, client)
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Dag")
    assert wait_until(lambda: helpenv.ended)
    assert voice.said[-1] == "Dag." and client.warmed


def test_opwarmen_uit_te_zetten(helpenv):
    set_help(helpenv, cache_opwarmen=False)
    client = WarmingClient([])
    client.release.set()
    assistant, _ = make_with(helpenv, client)
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    helpenv.controller.press("rood")
    assert wait_until(lambda: helpenv.ended)
    assert client.warmed == [] and assistant.prewarm_thread is None


# --- OpenRouter-koppeling met een nep-verbinding ----------------------------------------------------

class FakeResponse(io.BytesIO):
    pass


def make_client(responses, log):
    settings = copy.deepcopy(DEFAULT_CONFIG["hulpknop"])
    client = OpenRouterClient(KeyStore(Path("/nonexistent/key"), fallback="sk-or-test"), lambda: settings,
                              on_usage=log.append)
    sent = []

    def fake_request(path, body, timeout=None):
        sent.append((path, body))
        item = responses.pop(0)
        if isinstance(item, Exception):
            raise item
        return FakeResponse(item)

    client._request = fake_request
    return client, sent


def test_opwarmen_stuurt_max_tokens_0_zonder_stream_en_valt_terug_op_1():
    log = []
    usage = {"prompt_tokens": 2100, "completion_tokens": 0, "cost": 0.0052,
             "prompt_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 2050}}
    client, sent = make_client([json.dumps({"usage": usage}).encode()], log)
    system = [{"role": "system", "content": [{"type": "text", "text": "x", "cache_control": {"type": "ephemeral"}}]}]
    client.prewarm(system + [{"role": "user", "content": "."}], prompts.TOOLS)
    body = sent[0][1]
    assert body["max_tokens"] == 0 and "stream" not in body and body["tools"] == prompts.TOOLS
    assert body["usage"] == {"include": True} and body["reasoning"] == {"effort": "low"}
    assert log[0]["soort"] == "opwarmen" and log[0]["cache_schrijven_tokens"] == 2050

    client, sent = make_client([AIUnavailable("OpenRouter gaf fout 400: max_tokens"), b"{}", b"{}"], log)
    client.prewarm(system, None)
    assert [b["max_tokens"] for _, b in sent] == [0, 1]
    client.prewarm(system, None)
    assert sent[-1][1]["max_tokens"] == 1  # onthouden


def test_kosten_en_snelheid_per_aanroep_worden_vastgelegd():
    log = []
    stream = "\n".join([
        'data: ' + json.dumps({"choices": [{"delta": {"content": "Het is tien uur. "}}]}),
        'data: ' + json.dumps({"choices": [{"delta": {}, "finish_reason": "stop"}],
                               "usage": {"prompt_tokens": 2500, "completion_tokens": 12, "cost": 0.0011,
                                         "prompt_tokens_details": {"cached_tokens": 2400}}}),
        "data: [DONE]", ""]).encode()
    client, sent = make_client([
        json.dumps({"text": "Hoe laat is het", "usage": {"cost": 0.0001}}).encode(),
        stream,
        b"\x00\x01" * 800,
    ], log)
    assert client.transcribe(b"RIFF") == "Hoe laat is het"
    meta = {}
    result = client.chat_stream([{"role": "user", "content": "Hoe laat is het"}],
                                on_text=lambda t: meta.setdefault("zin", 0.42), meta=meta)
    assert result.text == "Het is tien uur. " and result.usage["completion_tokens"] == 12
    client.speech("Het is tien uur.")
    kinds = [e["soort"] for e in log]
    assert kinds == ["transcriptie", "gesprek", "stem"]
    chat = log[1]
    assert chat["model"] == "anthropic/claude-sonnet-5.5" and chat["invoer_tokens"] == 2500
    assert chat["cache_lezen_tokens"] == 2400 and chat["kosten_usd"] == 0.0011
    assert chat["eerste_zin_s"] == 0.42 and chat["eerste_token_s"] >= 0 and chat["duur_s"] >= 0
    assert log[2]["tekens"] == len("Het is tien uur.") and log[2]["kosten_usd"] is None
    assert all(body.get("usage") == {"include": True} for path, body in sent if path != "/audio/speech")


def test_mislukte_aanroep_wordt_ook_vastgelegd():
    log = []
    client, _ = make_client([AIUnavailable("geen verbinding")], log)
    with pytest.raises(AIUnavailable):
        client.chat_stream([{"role": "user", "content": "hoi"}])
    assert log[0]["ok"] is False and log[0]["soort"] == "gesprek"


def test_kostenlog_dagtotalen_zonder_tekst(tmp_path):
    clock = FakeClock()
    costs = CostLog(tmp_path / "kosten.jsonl", clock)
    costs.record({"soort": "gesprek", "model": "m", "kosten_usd": 0.002, "duur_s": 1.5, "eerste_zin_s": 1.1,
                  "tekst": "Ik ben gevallen"})
    costs.record({"soort": "gesprek", "model": "m", "kosten_usd": 0.004, "duur_s": 2.5, "eerste_zin_s": 0.9})
    costs.record({"soort": "stem", "model": "s", "duur_s": 1.0, "tekens": 20})
    clock.advance(86400)
    costs.record({"soort": "transcriptie", "model": "t", "kosten_usd": 0.0001, "duur_s": 0.6})
    days = costs.daily_totals()
    assert [d["datum"] for d in days] == ["2026-10-28", "2026-10-27"]
    first = days[1]
    assert first["aanroepen"] == 3 and first["kosten_usd"] == 0.006 and first["kosten_onbekend"] == 1
    assert first["per_soort"]["gesprek"]["gem_eerste_zin_s"] == 1.0
    assert first["per_soort"]["gesprek"]["gem_duur_s"] == 2.0
    assert "gevallen" not in (tmp_path / "kosten.jsonl").read_text()


# --- 4. prompt: korte eerste zin, richtlijnen intact ------------------------------------------------

def test_prompt_vraagt_een_korte_eerste_zin_en_houdt_de_richtlijnen():
    config = copy.deepcopy(DEFAULT_CONFIG)
    text = prompts.system_prompt(config, [], [], __import__("datetime").datetime(2026, 11, 2, 10, 0), [])
    assert "korte eerste zin van hooguit acht woorden" in text
    for rule in ('Zeg niet "zoals ik al zei"', "Medicijnen: zeg nooit of en hoeveel",
                 "Geef één stap tegelijk", "Bij spoed doe je het meteen", "Verzin nooit feiten",
                 "Hooguit drie zinnen per beurt"):
        assert rule in text


# --- 5. geheugen overslaan en een eigen geheugenmodel ---------------------------------------------

def test_kort_gesprek_slaat_de_geheugenaanroep_over(helpenv):
    assistant, client, _ = helpenv.make([("Graag gedaan. Dag!", [("gesprek_beeindigen", {})])])
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Dag hoor.")
    assert wait_until(lambda: rows(helpenv, "samenvatting_bewaard"))
    assert client.memory_calls == []
    assert rows(helpenv, "geheugen_overgeslagen")[0]["detail"] == "1 beurt(en)"
    summary = MemoryStore(helpenv.tmp, FakeClock()).summaries()[0]
    # Waarden uit het protocol (6.4): de Pi gebruikt ze zelf, zonder omzetting.
    assert summary["bron"] == "pi" and summary["beurten"] == 1 and summary["uitkomst"] == "opgelost"


def test_langer_gesprek_gebruikt_het_geheugenmodel(helpenv):
    set_help(helpenv, geheugenmodel="anthropic/claude-haiku-5.5")
    assistant, client, _ = helpenv.make([("Pak het kopje.", []), ("Dag.", [("gesprek_beeindigen", {})])])
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Ik wil koffie.")
    assert wait_until(lambda: len(client.calls) == 1 and assistant.phase == "luisteren")
    assistant.say_text("Gelukt, dag.")
    assert wait_until(lambda: client.memory_calls)
    assert client.memory_calls[0]["model"] == "anthropic/claude-haiku-5.5"
    assert client.memory_calls[0]["json_mode"] is True
    assert helpenv.store.get()["hulpknop"]["model"] == "anthropic/claude-sonnet-5.5"  # gespreksmodel blijft


def test_standaardmodellen_en_keuzes():
    help_cfg = DEFAULT_CONFIG["hulpknop"]
    assert help_cfg["model"] == help_cfg["geheugenmodel"] == "anthropic/claude-sonnet-5.5"
    assert help_cfg["geheugen_min_beurten"] == 2
    haiku = [m for m in MODELKEUZES if m["id"] == "anthropic/claude-haiku-5.5"][0]
    assert "geëvalueerd" in haiku["notitie"]
    bad = copy.deepcopy(DEFAULT_CONFIG)
    bad["hulpknop"]["geheugenmodel"] = "Geen Model!"
    bad["hulpknop"]["geheugen_min_beurten"] = -1
    assert len(validate(bad)) == 2


# --- 7. gestructureerde samenvatting --------------------------------------------------------------

def test_samenvatting_zonder_namen_en_alleen_vaste_velden():
    raw = {"categorie": "gezondheid", "uitkomst": "begeleider_ingeschakeld", "spoed": False, "beurten": 9,
           "niet_verstaan": 1, "korte_samenvatting": "Jan Jansen viel; Anna is gewaarschuwd, bel 06-12345678.",
           "transcript": "Ik ben gevallen"}
    local = {"beurten": 3, "niet_verstaan": 2, "spoed": True, "uitkomst": "afgebroken"}
    summary = prompts.clean_summary(raw, ["Jan Jansen", "Jan", "Jansen", "Anna"], local)
    assert set(summary) == {"categorie", "uitkomst", "spoed", "beurten", "niet_verstaan", "korte_samenvatting"}
    assert "Jan" not in summary["korte_samenvatting"] and "Anna" not in summary["korte_samenvatting"]
    assert "12345678" not in summary["korte_samenvatting"]
    assert summary["beurten"] == 3 and summary["niet_verstaan"] == 2 and summary["spoed"] is True
    assert summary["uitkomst"] == "begeleider_ingeschakeld" and summary["categorie"] == "gezondheid"
    odd = prompts.clean_summary({"categorie": "geheim", "uitkomst": "?"}, [], local)
    assert odd["categorie"] == "overig" and odd["uitkomst"] == "afgebroken"


def test_samenvatting_uit_dezelfde_aanroep_als_het_geheugen(helpenv):
    assistant, client, _ = helpenv.make([("Pak het kopje.", []), ("Dag.", [("gesprek_beeindigen", {})])])
    client.memory_answer = json.dumps({
        "toevoegen": [], "bijwerken": [], "verwijderen": [],
        "samenvatting": {"categorie": "praktisch", "uitkomst": "opgelost", "spoed": False, "beurten": 2,
                         "niet_verstaan": 0, "korte_samenvatting": "Jan kreeg hulp bij koffiezetten."}})
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Ik wil koffie zetten.")
    assert wait_until(lambda: len(client.calls) == 1 and assistant.phase == "luisteren")
    assistant.say_text("Gelukt, dag.")
    store = MemoryStore(helpenv.tmp, FakeClock())
    assert wait_until(lambda: store.summaries())
    item = store.summaries()[0]
    assert len(client.memory_calls) == 1  # één aanroep voor geheugen én samenvatting
    assert item["bron"] == "ai" and item["categorie"] == "praktisch" and item["uitkomst"] == "opgelost"
    assert item["beurten"] == 2
    assert item["korte_samenvatting"] == "iemand kreeg hulp bij koffiezetten."
    assert item["gesynchroniseerd"] is False and item["einde"] == "afgerond"
    stored = (helpenv.tmp / "hulp" / "samenvattingen.json").read_text()
    assert "Ik wil koffie zetten" not in stored and "Gelukt" not in stored  # nooit de gesprekstekst
    assert store.mark_synced([item["id"]]) == 1 and store.summaries()[0]["gesynchroniseerd"] is True


def test_samenvatting_uit_te_zetten(helpenv):
    set_help(helpenv, samenvatting_maken=False, geheugen_bijwerken=False)
    assistant, client, _ = helpenv.make([("Pak het kopje.", []), ("Dag.", [("gesprek_beeindigen", {})])])
    helpenv.controller.start_help("knop")
    assert wait_until(lambda: assistant.phase == "luisteren")
    assistant.say_text("Ik wil koffie.")
    assert wait_until(lambda: len(client.calls) == 1 and assistant.phase == "luisteren")
    assistant.say_text("Dag.")
    assert wait_until(lambda: helpenv.ended)
    time.sleep(0.3)
    assert client.memory_calls == [] and MemoryStore(helpenv.tmp, FakeClock()).summaries() == []


# --- web-API ---------------------------------------------------------------------------------------

@pytest.fixture
def http(tmp_path):
    from slingbag.api import create_app
    from slingbag.service import SlingbagService
    from test_sprint3 import FakeEngine

    service = SlingbagService(tmp_path / "data", tmp_path / "stemmen", simulate=True)
    service.speech.engine = FakeEngine()
    service.audio.play = lambda *a, **k: None
    service.audio.set_volume = lambda v: None
    service.start()
    yield create_app(service).test_client(), service
    service.close()


def test_api_kosten_samenvattingen_en_modelkeuzes(http):
    client, service = http
    assert any(m["id"] == "anthropic/claude-haiku-5.5" for m in client.get("/api/hulp/opties").get_json()["modellen"])
    service.costs.record({"soort": "gesprek", "model": "m", "kosten_usd": 0.01, "duur_s": 2.0})
    data = client.get("/api/hulp/kosten").get_json()
    assert data["dagen"][0]["kosten_usd"] == 0.01 and data["recent"][0]["model"] == "m"
    assert client.delete("/api/hulp/kosten").status_code == 200
    assert client.get("/api/hulp/kosten").get_json()["dagen"] == []
    service.memory.add_summary({"categorie": "overig", "uitkomst": "opgelost", "spoed": False, "beurten": 1,
                                "niet_verstaan": 0, "korte_samenvatting": "Kort gesprek."},
                               FakeClock().now(), 12, "afgerond", "pi")
    assert client.get("/api/hulp/samenvattingen").get_json()[0]["korte_samenvatting"] == "Kort gesprek."
    assert client.delete("/api/hulp/samenvattingen").status_code == 200
    assert client.get("/api/hulp/samenvattingen").get_json() == []
    # Het kostenlog van de service is gekoppeld aan de OpenRouter-koppeling.
    assert service.ai.on_usage == service.costs.record
