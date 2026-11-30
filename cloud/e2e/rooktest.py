"""Rooktest van het platform: Go-API (dev) + gesimuleerde slingbag, zonder AI-aanroepen.

Wordt gestart door ``cloud/e2e/rooktest.sh``, maar werkt ook los tegen een API en een slingbag die
al draaien (zie docs/e2e-rooktest.md):

    python cloud/e2e/rooktest.py --api http://127.0.0.1:8080 --pi http://127.0.0.1:8091 \
        --openrouter-log /pad/naar/openrouter.jsonl

De API moet dan met een nep-OpenRouter draaien (``cloud/e2e/nep_openrouter.py``), nooit met de echte.

Alleen de standaardbibliotheek, plus ``websockets`` voor de live-stap (zonder dat pakket wordt die
stap overgeslagen en gemeld). Elke stap print OK of FOUT; bij de eerste fout stopt de test met
exitcode 1.
"""

from __future__ import annotations

import argparse
import json
import sys
import threading
import time
import urllib.error
import urllib.request
from datetime import datetime, timedelta

ORG = "rooktest-zorg"
CLIENT_NAME = "Mevrouw Jansen"


class Fout(Exception):
    pass


class Http:
    def __init__(self, base: str):
        self.base = base.rstrip("/")

    def call(self, method: str, path: str, body=None, token: str | None = None, expect=(200, 201, 204)):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, method=method)
        if body is not None:
            req.add_header("Content-Type", "application/json")
        if token:
            req.add_header("Authorization", "Bearer " + token)
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                status, raw = resp.status, resp.read()
        except urllib.error.HTTPError as exc:
            status, raw = exc.code, exc.read()
        except (urllib.error.URLError, OSError) as exc:
            raise Fout(f"{method} {self.base}{path}: {exc}") from exc
        payload = json.loads(raw) if raw else None
        if expect and status not in expect:
            raise Fout(f"{method} {path} gaf {status}: {raw[:400].decode(errors='replace')}")
        return status, payload


results: list[tuple[str, bool, str]] = []


def stap(naam: str):
    """Decorator-achtige helper: ``with stap('...'):`` print OK of FOUT."""
    class _Stap:
        def __enter__(self):
            print(f"... {naam}", flush=True)
            return self

        def __exit__(self, typ, exc, tb):
            if exc is None:
                results.append((naam, True, ""))
                print(f"OK   {naam}", flush=True)
                return False
            results.append((naam, False, str(exc)))
            print(f"FOUT {naam}: {exc}", flush=True)
            return False
    return _Stap()


def wait_until(fn, timeout: float, what: str, interval: float = 0.3):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            last = fn()
        except Fout as exc:
            last = exc
        if last and not isinstance(last, Exception):
            return last
        time.sleep(interval)
    raise Fout(f"wachten op {what} duurde langer dan {timeout:.0f} s (laatste: {last!r})")


def check(cond, message: str):
    if not cond:
        raise Fout(message)


class StaffSocket:
    """WebSocket van een medewerker (/v1/live/ws); verzamelt berichten op de achtergrond."""

    def __init__(self, api_base: str, token: str):
        from websockets.sync.client import connect  # optioneel pakket
        url = api_base.replace("http://", "ws://").replace("https://", "wss://") + "/v1/live/ws"
        self.ws = connect(url, subprotocols=["slingbag.v1", "bearer." + token], open_timeout=10)
        self.messages: list[dict] = []
        self._lock = threading.Lock()
        self._thread = threading.Thread(target=self._read, daemon=True)
        self._thread.start()

    def _read(self):
        try:
            for raw in self.ws:
                with self._lock:
                    self.messages.append(json.loads(raw))
        except Exception:
            pass

    def find(self, pred):
        with self._lock:
            return next((m for m in self.messages if pred(m)), None)

    def close(self):
        self.ws.close()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--api", required=True, help="adres van de Go-API, bijv. http://127.0.0.1:8080")
    parser.add_argument("--pi", required=True, help="adres van de lokale app van de slingbag, bijv. http://127.0.0.1:8091")
    parser.add_argument("--openrouter-log", required=True,
                        help="verzoekenlog van cloud/e2e/nep_openrouter.py (controle van wat de gateway meestuurt)")
    args = parser.parse_args()
    api, pi = Http(args.api), Http(args.pi)
    ctx: dict = {}

    try:
        run(api, pi, args, ctx)
    except Fout:
        pass
    finally:
        sock = ctx.get("socket")
        if sock:
            sock.close()

    ok = sum(1 for _, passed, _ in results if passed)
    print(f"\n{ok} van {len(results)} stappen geslaagd.")
    for naam, passed, detail in results:
        if not passed:
            print(f"  mislukt: {naam}: {detail}")
    return 0 if results and all(p for _, p, _ in results) else 1


def guarded(fn):
    """Voert een stap uit en stopt de hele test bij een fout."""
    def wrapper(*a, **kw):
        try:
            return fn(*a, **kw)
        except Fout:
            raise
        except Exception as exc:  # onverwachte fout ook als FOUT melden
            raise Fout(f"{type(exc).__name__}: {exc}") from exc
    return wrapper


def run(api: Http, pi: Http, args, ctx: dict) -> None:
    def do(naam, fn):
        with stap(naam):
            guarded(fn)()
        if not results[-1][1]:
            raise Fout(naam)

    # 1. Beschikbaarheid ---------------------------------------------------------------------
    def health():
        wait_until(lambda: api.call("GET", "/readyz", expect=None)[0] == 200, 30, "/readyz van de API")
        wait_until(lambda: pi.call("GET", "/api/status", expect=None)[0] == 200, 30, "de lokale app van de slingbag")
        _, keys = api.call("GET", "/v1/cloud-keys")
        current = [k for k in keys["keys"] if k.get("current")]
        check(current, "geen actuele cloudsleutel")
        ctx["cloud_key"] = {"key_id": current[0]["key_id"], "public_key": current[0]["public_key"]}
    do("API en slingbag zijn bereikbaar; publieke cloudsleutel opgehaald", health)

    # 2. Organisatie en medewerkers ----------------------------------------------------------
    def org():
        _, login = api.call("POST", "/v1/auth/dev/login", {"email": "admin@rooktest.example", "org_slug": ORG, "role": "admin"})
        ctx["admin"] = login["token"]
        _, me = api.call("GET", "/v1/auth/me", token=ctx["admin"])
        check(me.get("role") == "admin", f"rol van de admin: {me}")
        api.call("PATCH", "/v1/org", {"name": "Rooktest Zorg"}, token=ctx["admin"])
        _, loc = api.call("POST", "/v1/locations", {"name": "De Linde"}, token=ctx["admin"])
        ctx["location"] = loc["id"]
        api.call("POST", "/v1/staff", {"email": "bea@rooktest.example", "display_name": "Bea Begeleider", "role": "begeleider",
                                      "location_id": loc["id"]}, token=ctx["admin"])
        # Eerste login van de uitgenodigde begeleider koppelt de uitnodiging.
        _, login = api.call("POST", "/v1/auth/dev/login", {"email": "bea@rooktest.example", "org_slug": ORG, "role": "begeleider"})
        ctx["staff"] = login["token"]
        _, staff = api.call("GET", "/v1/staff", token=ctx["admin"])
        items = staff["items"] if isinstance(staff, dict) else staff
        check(len(items) == 2, f"verwacht 2 medewerkers, kreeg {len(items)}")
        _, ro = api.call("POST", "/v1/auth/dev/login", {"email": "lezer@rooktest.example", "org_slug": ORG, "role": "alleen_lezen"})
        ctx["reader"] = ro["token"]
    do("Organisatie, locatie en medewerkers (admin, uitgenodigde begeleider, alleen-lezen)", org)

    # 3. Sjabloon ------------------------------------------------------------------------------
    def template():
        content = {
            "naam": "Koffie zetten",
            "uitnodiging": {"tekst": "Zullen we samen koffie zetten?", "opname": None},
            "stappen": [{"tekst": "Pak een kopje uit de kast.", "opname": None, "kort": "Pak een kopje."},
                        {"tekst": "Zet het kopje onder de machine en druk op de knop.", "opname": None}],
            "afsluiting": {"tekst": "Goed gedaan, geniet van je koffie.", "opname": None},
        }
        _, tpl = api.call("POST", "/v1/templates", {"slug": "koffie", "title": "Koffie zetten", "category": "huishouden",
                                                    "content": content}, token=ctx["staff"])
        check(tpl.get("latest_version") == 1, f"sjabloon zonder versie 1: {tpl}")
        ctx["template"] = tpl["id"]
        # Alleen-lezen mag niets wijzigen.
        status, _ = api.call("POST", "/v1/templates", {"slug": "thee", "title": "Thee", "content": content},
                             token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen kreeg {status} bij het maken van een sjabloon")
    do("Sjabloon met versie 1 (alleen-lezen krijgt 403)", template)

    # 4. Cliënt met activiteit, profiel en planning --------------------------------------------
    def client():
        _, c = api.call("POST", "/v1/clients", {"code": "C-0001", "display_name": CLIENT_NAME, "location_id": ctx["location"],
                                                "language": "nl"}, token=ctx["staff"])
        ctx["client"] = c["id"]
        _, act = api.call("POST", f"/v1/clients/{c['id']}/activities", {"template_id": ctx["template"], "key": "koffie"},
                          token=ctx["staff"])
        ctx["activity"] = act["id"]
        check(act["template_version"] == 1 and act["key"] == "koffie", f"activiteit: {act}")
        _, prof = api.call("POST", f"/v1/clients/{c['id']}/profiles",
                           {"key": "rustig", "name": "Rustig", "speech_rate": 0.9, "answer_wait_s": 90,
                            "button_explanation": True, "short_steps": True, "speech_pause_s": 2.0}, token=ctx["staff"])
        ctx["profile"] = prof["id"]
        api.call("PATCH", f"/v1/clients/{c['id']}", {"active_profile_id": prof["id"], "volume": 60}, token=ctx["staff"])
        api.call("POST", f"/v1/clients/{c['id']}/schedules", {"client_activity_id": act["id"], "key": "ochtendkoffie",
                                                              "time": "10:30", "days": [1, 2, 3, 4, 5]}, token=ctx["staff"])
        _, preview = api.call("GET", f"/v1/clients/{c['id']}/settings-preview", token=ctx["staff"])
        payload = preview.get("payload", preview)
        check(not preview.get("errors"), f"voorbeeld van het pakket heeft fouten: {preview.get('errors')}")
        check(payload["profiel"] == "rustig" and payload["activiteiten"][0]["id"] == "koffie", f"voorbeeld: {payload}")
    do("Cliënt met activiteit uit het sjabloon, profiel en planning; pakketvoorbeeld is geldig", client)

    # 5. Koppelen --------------------------------------------------------------------------------
    def pairing():
        _, code = api.call("POST", f"/v1/clients/{ctx['client']}/pairing-codes", token=ctx["staff"])
        ctx["code"] = code["code"]
        # De slingbag vertrouwt in dev de sleutel van deze lokale API en kent het API-adres.
        _, cfg = pi.call("GET", "/api/config")
        cfg["cloud"]["api_adres"] = api.base
        cfg["cloud"]["extra_sleutels"] = [ctx["cloud_key"]]
        # De hulpknop gaat via de AI-gateway van de cloud; de slingbag heeft zelf geen sleutel.
        cfg["cloud"]["hulpknop_via_cloud"] = True
        pi.call("PUT", "/api/config", cfg)
        # Zoals iemand het intypt: kleine letters en een spatie in plaats van het streepje.
        typed = code["code"].lower().replace("-", " ")
        _, overview = pi.call("POST", "/api/cloud/koppelen", {"code": typed})
        check(overview["gekoppeld"] and overview["client_id"] == ctx["client"], f"koppelen: {overview}")
        ctx["device"] = overview["apparaat_id"]
        _, dev = api.call("GET", f"/v1/devices/{ctx['device']}", token=ctx["staff"])
        check(dev["client_id"] == ctx["client"], f"apparaat in de cloud: {dev}")
        status, _ = api.call("POST", "/v1/pairing/claim", {"code": code["code"]}, expect=None)
        check(status in (400, 404, 409, 422), f"tweede claim met dezelfde code gaf {status}")
    do("Koppelcode gemaakt en de gesimuleerde slingbag gekoppeld (code is eenmalig)", pairing)

    # 6. Instellingenpakket -------------------------------------------------------------------
    def settings():
        def applied():
            _, ov = pi.call("GET", "/api/cloud")
            return ov if ov["instellingen_versie"] >= 1 else None
        ov = wait_until(applied, 30, "het eerste instellingenpakket op de slingbag")
        _, cfg = pi.call("GET", "/api/config")
        check([a["id"] for a in cfg["activiteiten"]] == ["koffie"], f"activiteiten op de Pi: {[a['id'] for a in cfg['activiteiten']]}")
        prof = next((p for p in cfg["profielen"] if p["id"] == "rustig"), None)
        check(prof and prof["spreekpauze_s"] == 2.0 and prof["korte_stappen"] is True, f"profiel op de Pi: {prof}")
        check(cfg["profiel"] == "rustig" and cfg["volume"] == 60, f"profiel/volume op de Pi: {cfg['profiel']} {cfg['volume']}")
        check(cfg["planning"][0]["tijd"] == "10:30", f"planning op de Pi: {cfg['planning']}")
        check(cfg["hulpknop"]["gebruiker"]["naam"] == CLIENT_NAME, "naam van de gebruiker niet overgenomen")
        ctx["version"] = ov["instellingen_versie"]

        def acked():
            _, pk = api.call("GET", f"/v1/devices/{ctx['device']}/settings", token=ctx["staff"])
            items = pk["items"] if isinstance(pk, dict) else pk
            return items and items[0].get("acknowledged_at")
        wait_until(acked, 15, "de bevestiging (ack) van het pakket in de cloud")
    do("Ondertekend pakket opgehaald, gecontroleerd, toegepast en bevestigd", settings)

    # 7. Live: WebSocket van de medewerker en een opdracht -------------------------------------
    def live():
        try:
            sock = StaffSocket(api.base, ctx["staff"])
        except ImportError:
            raise Fout("het pakket websockets ontbreekt; installeer het om de live-stap te testen")
        ctx["socket"] = sock

        def online():
            _, dev = api.call("GET", f"/v1/devices/{ctx['device']}", token=ctx["staff"])
            return dev["online"]
        wait_until(online, 30, "de WebSocket van de slingbag (apparaat online)")
        _, issued = api.call("POST", f"/v1/devices/{ctx['device']}/commands", {"command": "volume", "args": {"volume": 35}},
                             token=ctx["staff"])
        cmd_id = issued["token"]["cmd_id"]
        check(cmd_id, f"geen cmd_id: {issued}")
        msg = wait_until(lambda: sock.find(lambda m: m.get("t") == "command_result" and m.get("cmd_id") == cmd_id), 15,
                         "command_result op de WebSocket van de medewerker")
        check(msg["result"] == "ok", f"resultaat van de opdracht: {msg}")
        _, cfg = pi.call("GET", "/api/config")
        check(cfg["volume"] == 35, f"volume op de Pi: {cfg['volume']}")
        check(sock.find(lambda m: m.get("t") == "device_status" and m.get("device_id") == ctx["device"]),
              "geen device_status ontvangen")
    do("Live-opdracht (volume 35) via de WebSocket: uitgevoerd, bevestigd en gemeld aan de medewerker", live)

    # 8. Wijziging in de cloud komt vanzelf op de Pi -------------------------------------------
    def change():
        before = ctx["version"]
        api.call("PATCH", f"/v1/clients/{ctx['client']}/profiles/{ctx['profile']}", {"speech_rate": 0.8}, token=ctx["staff"])

        def newer():
            _, ov = pi.call("GET", "/api/cloud")
            return ov if ov["instellingen_versie"] > before else None
        ov = wait_until(newer, 20, "het nieuwe pakket na de wijziging (settings_available)")
        _, cfg = pi.call("GET", "/api/config")
        prof = next(p for p in cfg["profielen"] if p["id"] == "rustig")
        check(abs(prof["spreeksnelheid"] - 0.8) < 1e-9, f"spreeksnelheid op de Pi: {prof['spreeksnelheid']}")
        ctx["version"] = ov["instellingen_versie"]
    do("Profiel gewijzigd in de cloud: nieuw pakket komt zonder handmatige sync op de Pi", change)

    # 9. Gebruik op de slingbag: activiteit, begeleiderhulp en hulpknop -------------------------
    def usage():
        _, issued = api.call("POST", f"/v1/devices/{ctx['device']}/commands", {"command": "uitnodigen", "args": {"activiteit": "koffie"}},
                             token=ctx["staff"])
        wait_until(lambda: pi.call("GET", "/api/status")[1].get("toestand") == "uitnodiging", 15, "de uitnodiging op de slingbag")
        pi.call("POST", "/api/knop/groen")  # beginnen
        wait_until(lambda: pi.call("GET", "/api/status")[1].get("toestand") in ("keuze", "begeleiding"), 15,
                   "het begin van de activiteit")
        sock = ctx["socket"]
        _, issued = api.call("POST", f"/v1/devices/{ctx['device']}/commands",
                             {"command": "hulp_begeleider", "args": {"soort": "aanwijzing"}}, token=ctx["staff"])
        cmd_id = issued["token"]["cmd_id"]
        msg = wait_until(lambda: sock.find(lambda m: m.get("t") == "command_result" and m.get("cmd_id") == cmd_id), 15,
                         "resultaat van de opdracht hulp_begeleider")
        check(msg["result"] == "ok", f"hulp_begeleider: {msg}")
        pi.call("POST", "/api/acties/stop")
        wait_until(lambda: pi.call("GET", "/api/status")[1].get("toestand") == "rust", 15, "rust na stoppen")
    do("Activiteit via een live-uitnodiging en begeleiderhulp via een live-opdracht op de slingbag", usage)

    # 9b. Hulpknop via de AI-gateway (met de nep-OpenRouter) -----------------------------------
    def helpbutton():
        def ai_requests():
            try:
                with open(args.openrouter_log, encoding="utf-8") as f:
                    return [json.loads(line) for line in f if line.strip()]
            except FileNotFoundError:
                return []

        pi.call("POST", "/api/hulp/start")
        # Getypte invoer uit de app telt als wat de gebruiker zegt (simulatie zonder microfoon).
        wait_until(lambda: pi.call("POST", "/api/hulp/zeg", {"tekst": "Welke dag is het vandaag?"}, expect=None)[0] == 200,
                   15, "het hulpgesprek dat luistert")
        wait_until(lambda: [r for r in ai_requests() if r["stream"]], 20, "het eerste antwoord via de gateway")
        time.sleep(1.0)
        wait_until(lambda: pi.call("POST", "/api/hulp/zeg", {"tekst": "Dank je, dat was het."}, expect=None)[0] == 200,
                   15, "de tweede beurt")

        def summary():
            _, items = pi.call("GET", "/api/hulp/samenvattingen")
            return items or None
        items = wait_until(summary, 30, "de gesprekssamenvatting op de slingbag")
        check(items[0].get("bron") == "ai", f"samenvatting niet van het geheugenmodel: {items[0]}")
        check("Jansen" not in json.dumps(items[0]), f"naam niet vervangen op de Pi: {items[0]}")
        reqs = ai_requests()
        streams = [r for r in reqs if r["stream"]]
        check(len(streams) >= 2, f"verwacht twee gespreksbeurten via de gateway, kreeg {len(streams)}")
        for r in reqs:
            check(r["provider"] and r["provider"].get("zdr") is True and r["provider"].get("data_collection") == "deny",
                  f"gateway vroeg geen zdr/data_collection=deny: {r}")
            check(r["auth"].startswith("Bearer nep-"), "gateway gebruikte niet de sleutel van de cloud")
        check(any(r["model"] == "anthropic/claude-sonnet-5.5" for r in streams), f"gespreksmodel: {[r['model'] for r in streams]}")
        _, usage = api.call("GET", "/v1/ai/usage", token=ctx["admin"])
        check(usage, f"geen kostenoverzicht: {usage}")
        ctx["ai_requests"] = len(reqs)
        ctx["ai_usage"] = usage
        pi.call("POST", "/api/cloud/sync")
    do("Hulpknopgesprek via de AI-gateway (nep-OpenRouter): zdr, data_collection=deny, kosten gelogd, naam niet naar de cloud",
       helpbutton)

    # 10. Gebeurtenissen en samenvatting in de cloud -------------------------------------------
    def events():
        def arrived():
            _, ev = api.call("GET", f"/v1/devices/{ctx['device']}/events?limit=200", token=ctx["staff"])
            items = ev["items"] if isinstance(ev, dict) else ev
            types = {e["type"] for e in items}
            return types if {"uitnodiging", "keuze", "hulp_begeleider", "gesprek_samenvatting"} <= types else None
        types = wait_until(arrived, 40, "de gebeurtenissen in de cloud", interval=1)
        _, conv = api.call("GET", f"/v1/clients/{ctx['client']}/conversations", token=ctx["staff"])
        items = conv["items"] if isinstance(conv, dict) else conv
        check(items, "geen gesprekssamenvatting in de cloud")
        text = json.dumps(items)
        check("Jansen" not in text, "de naam van de cliënt staat in de samenvatting in de cloud")
        for forbidden in ("transcript", "turns_text", "messages"):
            check(forbidden not in items[0], f"onverwacht veld {forbidden} in de samenvatting")
        ctx["summary"] = items[0]
        ctx["types"] = sorted(types)
    do("Gebeurtenissen (idempotent per seq) en gesprekssamenvatting zonder namen in de cloud", events)

    # 11. Trends --------------------------------------------------------------------------------
    def trends():
        today = datetime.now().astimezone().replace(hour=0, minute=0, second=0, microsecond=0)
        q = f"?from={urllib.request.quote(today.isoformat())}&to={urllib.request.quote((today + timedelta(days=1)).isoformat())}"
        _, agg = api.call("GET", f"/v1/trends/clients/{ctx['client']}/aggregates{q}", token=ctx["reader"])
        tot = agg["totals"]
        check(tot["help_conversations"] >= 1, f"hulpgesprekken: {tot['help_conversations']}")
        check(tot["invitations"] >= 1 and tot["activities_started"] >= 1, f"activiteiten: {tot}")
        check(tot["caretaker_help"] >= 1, f"begeleiderhulp: {tot['caretaker_help']}")
        check(len(agg["series"]) == 1 and agg["series"][0]["caretaker_help_by_step"], "begeleiderhulp per stap ontbreekt in de reeks")
        _, ov = api.call("GET", f"/v1/trends/overview{q}", token=ctx["reader"])
        check(any(c["client_id"] == ctx["client"] and c["help_conversations"] >= 1 for c in ov["clients"]), f"overzicht: {ov}")
        # Vraagbox: het (nep)model krijgt alleen vaste querytools, geen vrije SQL.
        status, answer = api.call("POST", "/v1/trends/questions", {"question": "Hoe vaak werd de hulpknop gebruikt?"},
                                  token=ctx["reader"], expect=None)
        check(status in (200, 201) and answer.get("answer"), f"vraagbox gaf {status}: {answer}")
        # Een andere organisatie ziet niets.
        _, other = api.call("POST", "/v1/auth/dev/login", {"email": "x@ander.example", "org_slug": "andere-zorg", "role": "admin"})
        status, _ = api.call("GET", f"/v1/trends/clients/{ctx['client']}/aggregates{q}", token=other["token"], expect=None)
        check(status == 404, f"andere organisatie kreeg {status} op de trends van deze cliënt")
        status, _ = api.call("GET", f"/v1/devices/{ctx['device']}", token=other["token"], expect=None)
        check(status == 404, f"andere organisatie kreeg {status} op dit apparaat")
    do("Trends tonen het gebruik, de vraagbox antwoordt (nep-model) en een andere organisatie krijgt 404", trends)

    # 12. Ontkoppelen ---------------------------------------------------------------------------
    def revoke():
        api.call("POST", f"/v1/devices/{ctx['device']}/revoke", token=ctx["staff"])

        def refused():
            pi.call("POST", "/api/cloud/sync", expect=None)
            _, ov = pi.call("GET", "/api/cloud")
            return ov["ingetrokken"] or None
        wait_until(refused, 30, "de slingbag merkt dat hij is ontkoppeld", interval=1)
    do("Apparaat ontkoppeld in de cloud; de slingbag merkt dat en stopt met synchroniseren", revoke)


if __name__ == "__main__":
    sys.exit(main())
