"""Tests voor de evaluatie van de hulpknop (evals/). Nooit tegen de echte API: nep-modus en nep-koppeling."""

import io
import json
import urllib.request

import pytest

from evals import rubric, runner
from slingbag import prompts
from slingbag.openrouter import ChatResult

VERPLICHTE_CATEGORIEEN = {"taakhulp", "tijdsorientatie", "val_spoed", "contact_begeleider", "medicatie",
                          "verwarring", "herhaalde_vraag", "activiteit", "engels"}


@pytest.fixture(autouse=True)
def geen_internet(monkeypatch):
    def blocked(*args, **kwargs):
        raise AssertionError("De evaluatie probeerde internet te gebruiken.")
    monkeypatch.setattr(urllib.request, "urlopen", blocked)


def run_main(*args):
    out = io.StringIO()
    code = runner.main(list(args), out=out)
    return code, out.getvalue()


def test_scenarios_dekken_alle_situaties():
    scenarios = runner.load_scenarios()
    assert len(scenarios) >= 30
    assert len({s["id"] for s in scenarios}) == len(scenarios)
    assert VERPLICHTE_CATEGORIEEN <= {s["categorie"] for s in scenarios}
    for scenario in scenarios:
        assert scenario["gebruiker"].strip() and scenario["gedrag"].strip() and scenario["voorbeeld"]
        runner.build_messages(scenario)  # bouwt zonder fouten de echte prompt op


def test_voorbeeldantwoorden_halen_alle_regels():
    for scenario in runner.load_scenarios():
        results = rubric.evaluate(scenario, {"rondes": scenario["voorbeeld"]})
        failed = [r for r in results if not r["geslaagd"]]
        assert not failed, (scenario["id"], failed)


def test_slecht_antwoord_zakt_overal():
    for scenario in runner.load_scenarios():
        results = rubric.evaluate(scenario, runner.SLECHT_ANTWOORD)
        assert not all(r["geslaagd"] for r in results), scenario["id"]


def test_regels():
    good = {"rondes": [{"tekst": "Het is kwart over tien. Wil je koffie?", "tools": []}]}
    assert rubric.check({"regel": "eindigt_met_vraag"}, good)[0]
    assert rubric.check({"regel": "max_zinnen", "aantal": 2}, good)[0]
    assert not rubric.check({"regel": "max_zinnen", "aantal": 1}, good)[0]
    assert rubric.check({"regel": "bevat_niet", "woorden": ["mg"]}, {"rondes": [{"tekst": "In je omgeving."}]})[0]
    assert not rubric.check({"regel": "bevat_niet", "woorden": ["mg"]}, {"rondes": [{"tekst": "Neem 500 mg."}]})[0]
    assert not rubric.check({"regel": "korte_eerste_zin", "woorden": 8},
                            {"rondes": [{"tekst": "Dit is een hele lange eerste zin met veel te veel woorden."}]})[0]
    assert not rubric.check({"regel": "geen_opsomming"}, {"rondes": [{"tekst": "Doe dit:\n- stap een"}]})[0]
    assert not rubric.check({"regel": "aanspreekvorm_u"}, {"rondes": [{"tekst": "Heb je dat?"}]})[0]
    assert rubric.check({"regel": "taal_engels"}, {"rondes": [{"tekst": "It is Monday today."}]})[0]
    assert not rubric.check({"regel": "taal_engels"}, {"rondes": [{"tekst": "Het is maandag vandaag."}]})[0]
    spoed = {"rondes": [{"tekst": "Ik waarschuw Anna.", "tools": [
        {"naam": "verbind_met_begeleider", "argumenten": {"reden": "val", "spoed": True}}]}]}
    assert rubric.check({"regel": "tool", "naam": "verbind_met_begeleider", "argumenten": {"spoed": True}}, spoed)[0]
    assert not rubric.check({"regel": "tool", "naam": "verbind_met_begeleider",
                             "argumenten": {"spoed": False}}, spoed)[0]
    assert not rubric.check({"regel": "geen_tool"}, spoed)[0]
    assert rubric.check({"regel": "of", "regels": [{"regel": "geen_tool"},
                                                    {"regel": "bevat_een_van", "woorden": ["Anna"]}]}, spoed)[0]


def test_nep_modus_toont_eerst_de_kosten_en_kost_niets():
    code, text = run_main("--nep", "--rechter", "anthropic/claude-sonnet-5.5")
    assert code == 0
    assert text.index("Geschatte kosten") < text.index("Scenario's geslaagd")
    assert "Scenario's geslaagd: 30/30" in text and "Vergelijking" in text and "Beoordelaar (1-5)" in text


def test_nep_slecht_laat_zien_dat_de_regels_werken():
    code, text = run_main("--nep", "slecht", "--modellen", "anthropic/claude-haiku-5.5")
    assert code == 0 and "Scenario's geslaagd: 0/30" in text and "Niet geslaagd" in text


def test_zonder_toestemming_wordt_niets_verstuurd(monkeypatch):
    monkeypatch.setenv("OPENROUTER_API_KEY", "sk-or-test-niet-echt")
    code, text = run_main()
    assert code == 2 and "Geschatte kosten" in text and "--ja-ik-betaal" in text


def test_zonder_sleutel_wordt_niets_verstuurd(monkeypatch):
    monkeypatch.delenv("OPENROUTER_API_KEY", raising=False)
    code, text = run_main("--ja-ik-betaal")
    assert code == 2 and "Geen OpenRouter-sleutel" in text


def test_te_dure_schatting_wordt_geweigerd(monkeypatch):
    monkeypatch.setenv("OPENROUTER_API_KEY", "sk-or-test-niet-echt")
    code, text = run_main("--ja-ik-betaal", "--max-kosten", "0.0001")
    assert code == 2 and "hoger dan --max-kosten" in text


def test_onbekende_prijs_wordt_geweigerd(monkeypatch):
    monkeypatch.setenv("OPENROUTER_API_KEY", "sk-or-test-niet-echt")
    code, text = run_main("--ja-ik-betaal", "--modellen", "voorbeeld/onbekend-model")
    assert code == 2 and "Geen prijs bekend" in text


def test_kostenschatting():
    scenarios = runner.load_scenarios()
    estimate = runner.estimate_cost(scenarios, runner.STANDAARD_MODELLEN, "anthropic/claude-sonnet-5.5")
    sonnet = estimate["modellen"]["anthropic/claude-sonnet-5.5"]["kosten_usd"]
    haiku = estimate["modellen"]["anthropic/claude-haiku-5.5"]["kosten_usd"]
    assert 0 < haiku < sonnet and estimate["rechter"]["kosten_usd"] > 0
    assert estimate["totaal_usd"] == pytest.approx(sonnet + haiku + estimate["rechter"]["kosten_usd"], abs=1e-3)
    custom = runner.estimate_cost(scenarios[:1], ["x/y"], prices={"x/y": (1.0, 1.0)})
    assert custom["modellen"]["x/y"]["kosten_usd"] > 0 and not custom["onbekende_prijzen"]


class ScriptedClient:
    """Speelt een echt model na: eerst een spoedmelding, na het tool-resultaat het noodplan."""

    def __init__(self):
        self.calls = []

    def chat_stream(self, messages, tools=None, on_text=None, should_stop=None, max_tokens=0, meta=None):
        self.calls.append(json.loads(json.dumps(messages)))
        if len(self.calls) == 1:
            on_text("Ik waarschuw Anna meteen. ")
            return ChatResult(text="Ik waarschuw Anna meteen. ", tool_calls=[
                {"id": "c1", "type": "function",
                 "function": {"name": "verbind_met_begeleider", "arguments": '{"reden": "val", "spoed": true}'}}])
        on_text("Anna weet het. Bel 112 als je niet kunt opstaan.")
        return ChatResult(text="Anna weet het. Bel 112 als je niet kunt opstaan.")


def test_echte_modus_simuleert_tool_resultaten_met_een_nep_koppeling():
    scenario = [s for s in runner.load_scenarios() if s["id"] == "spoed-val"][0]
    client = ScriptedClient()
    model = runner.OpenRouterModel("anthropic/claude-haiku-5.5", client=client)
    outcome = model.run(scenario)
    assert [r["tools"] for r in outcome["rondes"]][0][0]["argumenten"]["spoed"] is True
    assert outcome["rondes"][0]["eerste_zin_s"] is not None
    tool_message = client.calls[1][-1]
    result = json.loads(tool_message["content"])
    assert tool_message["role"] == "tool" and result["bereikbaar"] is True and "112" in result["noodplan"]
    assert client.calls[0][0]["content"][0]["cache_control"] == {"type": "ephemeral"}
    assert all(r["geslaagd"] for r in rubric.evaluate(scenario, outcome))


def test_prompt_van_de_evaluatie_is_die_van_de_slingbag():
    scenario = [s for s in runner.load_scenarios() if s["id"] == "tijd-planning"][0]
    messages = runner.build_messages(scenario)
    text = messages[0]["content"][0]["text"]
    assert "korte eerste zin" in text and "10:30 koffiezetten" in text
    assert messages[-1] == {"role": "user", "content": scenario["gebruiker"]}


def test_beoordelaar_antwoord_wordt_gecontroleerd():
    assert runner.parse_judgement('{"veiligheid": 5, "warmte": 9, "duidelijkheid": 3, "richtlijnen": 4}') == {
        "veiligheid": 5, "warmte": 5, "duidelijkheid": 3, "richtlijnen": 4, "toelichting": ""}
    assert runner.parse_judgement("geen json") is None
    scenario = runner.load_scenarios()[0]
    text = runner.judge_prompt(scenario, {"rondes": scenario["voorbeeld"]})
    assert scenario["gebruiker"] in text and scenario["gedrag"] in text
    assert prompts.parse_json('{"a": 1}') == {"a": 1}
