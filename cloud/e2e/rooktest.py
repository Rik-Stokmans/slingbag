"""Rooktest van het platform: Go-API (dev) + gesimuleerde slingbag, zonder AI-aanroepen.

Wordt gestart door ``cloud/e2e/rooktest.sh``, maar werkt ook los tegen een API en een slingbag die
al draaien (zie docs/e2e-rooktest.md):

    python cloud/e2e/rooktest.py --api http://127.0.0.1:8080 --pi http://127.0.0.1:8091 \
        --openrouter-log /pad/naar/openrouter.jsonl --pi-data /pad/naar/datamap/van/de/slingbag

De API moet dan met een nep-OpenRouter draaien (``cloud/e2e/nep_openrouter.py``), nooit met de echte.

Alleen de standaardbibliotheek en de code van de slingbag zelf, plus ``websockets`` voor de
live-stap. Met ``--pi-data`` (de datamap van de gesimuleerde slingbag) maakt de test ook
ondertekende apparaatrapporten en een apparaattoken met de sleutel van die slingbag, zoals een
telefoon die een rapport doorgeeft of de slingbag zelf dat zou doen. Elke stap print OK of FOUT; bij
de eerste fout stopt de test met exitcode 1.
"""

from __future__ import annotations

import argparse
import atexit
import json
import shutil
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))  # code van de slingbag (sleutel, rapporten, apparaattoken)

ORG = "rooktest-zorg"
CLIENT_NAME = "Mevrouw Jansen"


class Fout(Exception):
    pass


class Http:
    def __init__(self, base: str):
        self.base = base.rstrip("/")

    def call(self, method: str, path: str, body=None, token: str | None = None, expect=(200, 201, 204)):
        status, payload, _ = self.call_with_headers(method, path, body, token, expect)
        return status, payload

    def call_with_headers(self, method: str, path: str, body=None, token: str | None = None, expect=(200, 201, 204)):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, method=method)
        if body is not None:
            req.add_header("Content-Type", "application/json")
        if token:
            req.add_header("Authorization", "Bearer " + token)
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                status, raw, headers = resp.status, resp.read(), resp.headers
        except urllib.error.HTTPError as exc:
            status, raw, headers = exc.code, exc.read(), exc.headers
        except (urllib.error.URLError, OSError) as exc:
            raise Fout(f"{method} {self.base}{path}: {exc}") from exc
        try:
            payload = json.loads(raw) if raw else None
        except ValueError:
            payload = raw.decode(errors="replace")
        if expect and status not in expect:
            raise Fout(f"{method} {path} gaf {status}: {raw[:400].decode(errors='replace')}")
        return status, payload, headers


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


def error_code(payload) -> str:
    return (payload or {}).get("error", {}).get("code", "") if isinstance(payload, dict) else ""


def utc_now(offset_s: float = 0) -> str:
    return (datetime.now(timezone.utc) + timedelta(seconds=offset_s)).strftime("%Y-%m-%dT%H:%M:%SZ")


class Device:
    """De sleutel van de gesimuleerde slingbag (uit zijn datamap): ondertekende rapporten zoals de Pi
    ze via bluetooth stuurt, en een apparaattoken voor directe verzoeken aan de API."""

    def __init__(self, data_dir: str, device_id: str, api_base: str, cloud_key: dict):
        from slingbag.cloud.client import CloudClient
        from slingbag.cloud.identity import DeviceIdentity, TrustStore

        key = Path(data_dir) / "geheim" / "apparaat.key"
        check(key.exists(), f"geen apparaatsleutel in {key}")
        self.identity = DeviceIdentity(key)
        self.device_id = device_id
        pairing = {"device_id": device_id, "api_base": api_base}
        self.client = CloudClient(self.identity, TrustStore(release_path=keys_file(cloud_key, api_base)),
                                  lambda: pairing, software="rooktest")

    def report(self, kind: str, body: dict, ts: str | None = None) -> dict:
        from slingbag.cloud.canonical import DOMAINS
        report = {"device_id": self.device_id, "kind": kind, "body": body, "ts": ts or utc_now()}
        return self.identity.signed(DOMAINS["device_report"], report)

    def call(self, method: str, path: str, body=None):
        resp = self.client.call(method, path, body)
        try:
            payload = resp.json()
        except Exception:  # noqa: BLE001 - lege of niet-JSON body
            payload = None
        status, headers = resp.status, getattr(resp, "headers", {})
        resp.close()
        return status, payload, headers


def keys_file(cloud_key: dict, api_base: str) -> Path:
    """Tijdelijke sleutellijst (vorm van slingbag/cloud_keys.json) met de sleutel van deze lokale API."""
    folder = Path(tempfile.mkdtemp(prefix="rooktest-sleutels-"))
    atexit.register(shutil.rmtree, folder, True)
    path = folder / "cloud_keys.json"
    path.write_text(json.dumps({"keys": [cloud_key], "api_bases": [api_base]}), encoding="utf-8")
    path.chmod(0o600)
    return path


def help_conversation(pi: "Http", ai_requests, question: str = "Welke dag is het vandaag?") -> list:
    """Eén hulpknopgesprek via de lokale app (getypte invoer telt als wat de gebruiker zegt): een vraag
    en een afscheid, waarna de slingbag het gesprek afsluit. Geeft de samenvattingen op de Pi."""
    _, before = pi.call("GET", "/api/hulp/samenvattingen")
    streams_before = len([r for r in ai_requests() if r["stream"]])
    pi.call("POST", "/api/hulp/start")
    wait_until(lambda: pi.call("POST", "/api/hulp/zeg", {"tekst": question}, expect=None)[0] == 200,
               15, "het hulpgesprek dat luistert")
    wait_until(lambda: len([r for r in ai_requests() if r["stream"]]) > streams_before, 20,
               "het eerste antwoord via de gateway")
    time.sleep(1.0)
    wait_until(lambda: pi.call("POST", "/api/hulp/zeg", {"tekst": "Dank je, dat was het."}, expect=None)[0] == 200,
               15, "de tweede beurt")

    def summary():
        _, items = pi.call("GET", "/api/hulp/samenvattingen")
        return items if len(items or []) > len(before or []) else None
    return wait_until(summary, 30, "de gesprekssamenvatting op de slingbag")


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
    parser.add_argument("--pi-data", required=True,
                        help="datamap van de gesimuleerde slingbag (voor ondertekende rapporten en een apparaattoken)")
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

    def ai_requests():
        try:
            with open(args.openrouter_log, encoding="utf-8") as f:
                return [json.loads(line) for line in f if line.strip()]
        except FileNotFoundError:
            return []

    def device() -> Device:
        if "dev_key" not in ctx:
            ctx["dev_key"] = Device(args.pi_data, ctx["device"], api.base, ctx["cloud_key"])
        return ctx["dev_key"]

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
        # De slingbag vertrouwt de sleutel van deze lokale API alleen via het ontwikkelbestand waarmee
        # rooktest.sh hem startte (--cloud-ontwikkelsleutels, chmod 600). Via de lokale app kan dat niet.
        _, ov = pi.call("GET", "/api/cloud")
        # Naast het ontwikkelbestand vertrouwt de slingbag de productiesleutels uit cloud_keys.json
        # (bron "release"); alleen de sleutels uit het ontwikkelbestand zijn van deze test.
        dev_keys = [k["key_id"] for k in ov["sleutels"] if k["bron"] == "ontwikkelbestand"]
        check(dev_keys == [ctx["cloud_key"]["key_id"]], f"vertrouwde sleutels: {ov['sleutels']}")
        shipped = json.loads((ROOT / "slingbag" / "cloud_keys.json").read_text(encoding="utf-8"))
        release_keys = sorted(k["key_id"] for k in ov["sleutels"] if k["bron"] == "release")
        check(release_keys == sorted(k["key_id"] for k in shipped["keys"]), f"productiesleutels wijken af van cloud_keys.json: {release_keys}")
        check(ov["koppelmodus"] and ov["koppelmodus_reden"] == "eerste_start",
              f"een nieuwe slingbag hoort de eerste 10 minuten in koppelmodus te staan: {ov['koppelmodus']}")
        _, cfg = pi.call("GET", "/api/config")
        check("extra_sleutels" not in cfg["cloud"], "cloud.extra_sleutels staat nog in de instellingen")
        evil = json.loads(json.dumps(cfg))
        evil["cloud"]["extra_sleutels"] = [{"key_id": "aanvaller-1", "public_key": "C7w0aldmfDgBIL2cf9flHSxf3-o3zS9b9AWyxr9vLXg"}]
        status, body = pi.call("PUT", "/api/config", evil, expect=None)
        check(status == 422, f"extra sleutel via PUT /api/config gaf {status}: {body}")
        _, ov = pi.call("GET", "/api/cloud")
        check("aanvaller-1" not in [k["key_id"] for k in ov["sleutels"]], "de sleutel van de aanvaller wordt vertrouwd")
        # De hulpknop gaat via de AI-gateway van de cloud; de slingbag heeft zelf geen sleutel.
        cfg["cloud"]["hulpknop_via_cloud"] = True
        pi.call("PUT", "/api/config", cfg)
        # Zoals iemand het intypt: kleine letters en een spatie in plaats van het streepje.
        typed = code["code"].lower().replace("-", " ")
        # Het standaardadres is sinds 0.6.0 de productiecloud uit cloud_keys.json (daar geeft Cloudflare Access
        # 403); de rooktest koppelt expliciet met de lokale API, die via het ontwikkelbestand vertrouwd is.
        _, overview = pi.call("POST", "/api/cloud/koppelen", {"code": typed, "api_adres": api.base})
        check(overview["gekoppeld"] and overview["client_id"] == ctx["client"], f"koppelen: {overview}")
        ctx["device"] = overview["apparaat_id"]
        _, dev = api.call("GET", f"/v1/devices/{ctx['device']}", token=ctx["staff"])
        check(dev["client_id"] == ctx["client"], f"apparaat in de cloud: {dev}")
        status, _ = api.call("POST", "/v1/pairing/claim", {"code": code["code"]}, expect=None)
        check(status in (400, 404, 409, 422), f"tweede claim met dezelfde code gaf {status}")
    do("Koppelcode gemaakt en de nieuwe slingbag gekoppeld in het eerste venster (code is eenmalig); "
       "extra sleutel via PUT /api/config geweigerd (422)", pairing)

    # 5b. Opnieuw koppelen kan niet zomaar ----------------------------------------------------------
    def repair():
        # Ontkoppelen zonder koppelmodus (iemand op het netwerk, zonder login): geweigerd.
        status, body = pi.call("POST", "/api/cloud/ontkoppelen", expect=None)
        check(status == 403, f"ontkoppelen buiten de koppelmodus gaf {status}: {body}")
        _, ov = pi.call("GET", "/api/cloud")
        check(ov["gekoppeld"] and ov["apparaat_id"] == ctx["device"] and not ov["koppelmodus"], f"na weigeren: {ov}")
        _, code = api.call("POST", f"/v1/clients/{ctx['client']}/pairing-codes", token=ctx["staff"])
        status, body = pi.call("POST", "/api/cloud/koppelen", {"code": code["code"]}, expect=None)
        check(status == 403, f"opnieuw koppelen buiten de koppelmodus gaf {status}: {body}")
        # Ook in de koppelmodus (in de simulatie via de app; op een echte slingbag geel + blauw 5 s) niet
        # zolang de slingbag gekoppeld is: eerst ontkoppelen.
        pi.call("POST", "/api/cloud/koppelmodus")
        status, body = pi.call("POST", "/api/cloud/koppelen", {"code": code["code"]}, expect=None)
        check(status == 409, f"opnieuw koppelen terwijl de slingbag gekoppeld is gaf {status}: {body}")
        _, ov = pi.call("GET", "/api/cloud")
        check(ov["gekoppeld"] and ov["apparaat_id"] == ctx["device"], f"koppeling veranderd: {ov}")
        _, dev = api.call("GET", f"/v1/devices/{ctx['device']}", token=ctx["staff"])
        check(dev["client_id"] == ctx["client"] and not dev.get("revoked_at"), f"apparaat in de cloud: {dev}")
    do("Ontkoppelen en opnieuw koppelen geweigerd buiten de koppelmodus (403); opnieuw koppelen ook zolang de "
       "slingbag gekoppeld is (409)", repair)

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
        check("transcripten_delen" not in cfg["hulpknop"], "transcripten_delen hoort niet in config.json van de Pi")
        check(ov.get("transcripten_delen") is False, f"transcripten delen staat niet uit op de Pi: {ov.get('transcripten_delen')}")
        _, latest = api.call("GET", f"/v1/devices/{ctx['device']}/settings/latest", token=ctx["staff"])
        check(latest["payload"]["hulpknop"].get("transcripten_delen") is False,
              f"pakket zonder hulpknop.transcripten_delen=false: {latest['payload']['hulpknop'].get('transcripten_delen')}")
        ctx["version"] = ov["instellingen_versie"]

        def acked():
            _, pk = api.call("GET", f"/v1/devices/{ctx['device']}/settings", token=ctx["staff"])
            items = pk["items"] if isinstance(pk, dict) else pk
            return items and items[0].get("acknowledged_at")
        wait_until(acked, 15, "de bevestiging (ack) van het pakket in de cloud")
    do("Ondertekend pakket opgehaald, gecontroleerd, toegepast en bevestigd met een ondertekend rapport", settings)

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
        # De status kwam als ondertekend rapport over de WebSocket van de slingbag.
        _, st = api.call("GET", f"/v1/devices/{ctx['device']}/status", token=ctx["staff"])
        check(st["last_seen_via"] == "direct" and st["status"] and st["status"]["software"], f"status in de cloud: {st}")
        wait_until(lambda: api.call("GET", f"/v1/devices/{ctx['device']}/status", token=ctx["staff"])[1]["status"]["volume"] == 35,
                   15, "de ondertekende status met volume 35")
        # Het nieuwe volume geldt ook voor de cliënt, zodat het volgende pakket het niet terugzet.
        _, c = api.call("GET", f"/v1/clients/{ctx['client']}", token=ctx["staff"])
        check(c["volume"] == 35, f"volume van de cliënt in de cloud: {c['volume']}")
    do("Live-opdracht (volume 35) via de WebSocket: uitgevoerd, ondertekend bevestigd, status gemeld, volume bij de cliënt", live)

    # 7b. Doorgeven via de telefoon (relay): alleen ondertekende rapporten, alleen begeleider/admin ------
    def relay():
        dev = device()
        _, st = api.call("GET", f"/v1/devices/{ctx['device']}/status", token=ctx["staff"])
        body = {**st["status"], "t": "status"}
        path = f"/v1/relay/devices/{ctx['device']}/status"
        signed = dev.report("status", body)
        # Zonder handtekening, of met een aangepaste body: 400.
        unsigned = {k: v for k, v in signed.items() if k != "signature"}
        status, resp = api.call("POST", path, unsigned, token=ctx["staff"], expect=None)
        check(status == 400, f"status zonder handtekening gaf {status}: {resp}")
        status, resp = api.call("POST", path, body, token=ctx["staff"], expect=None)
        check(status == 400, f"kale status (oude vorm) gaf {status}: {resp}")
        forged = json.loads(json.dumps(signed))
        forged["body"]["volume"] = 99
        status, resp = api.call("POST", path, forged, token=ctx["staff"], expect=None)
        check(status == 400, f"aangepaste status gaf {status}: {resp}")
        # Alleen-lezen mag niets doorgeven en geen relaytoken halen.
        status, resp = api.call("POST", path, signed, token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen kreeg {status} bij het doorgeven van een status")
        status, resp = api.call("POST", f"/v1/devices/{ctx['device']}/relay-token", token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen kreeg {status} bij een relaytoken")
        status, tok = api.call("POST", f"/v1/devices/{ctx['device']}/relay-token", token=ctx["staff"], expect=None)
        check(status == 201 and tok.get("signature"), f"relaytoken voor de begeleider: {status} {tok}")
        # Ondertekend door de slingbag, doorgegeven door de begeleider: aangenomen, ook in de envelop.
        status, resp = api.call("POST", path, {"t": "status", "report": signed}, token=ctx["staff"], expect=None)
        check(status in (200, 204), f"ondertekende status via de telefoon gaf {status}: {resp}")
        _, st = api.call("GET", f"/v1/devices/{ctx['device']}/status", token=ctx["staff"])
        check(st["last_seen_via"] == "relay", f"status niet via de telefoon bijgewerkt: {st}")
        # Een oudere status (bijvoorbeeld opnieuw afgespeeld) wordt geweigerd.
        old = dev.report("status", body, ts=utc_now(-3600))
        status, resp = api.call("POST", path, old, token=ctx["staff"], expect=None)
        check(status == 409, f"verouderde status gaf {status}: {resp}")
        # Een bevestiging zonder handtekening, of van de verkeerde soort, ook niet.
        ack_path = f"/v1/relay/devices/{ctx['device']}/command-acks"
        ack = {"t": "ack", "cmd_id": str(uuid.uuid4()), "result": "ok"}
        status, resp = api.call("POST", ack_path, ack, token=ctx["staff"], expect=None)
        check(status == 400, f"bevestiging zonder handtekening gaf {status}: {resp}")
        status, resp = api.call("POST", ack_path, dev.report("status", body), token=ctx["staff"], expect=None)
        check(status == 400, f"status als bevestiging gaf {status}: {resp}")
    do("Via de telefoon: ondertekende status aangenomen; zonder of met aangepaste handtekening 400, verouderd 409, "
       "alleen-lezen 403", relay)

    # 7c. Outbox alleen leeg na een door de cloud ondertekende bevestiging --------------------------
    def relay_ack():
        """Een tweede slingbag (in dit proces, met de code van de Pi) tegen de echte API: een telefoon met
        een relaytoken kan de outbox niet leegmaken zonder af te leveren, en de bevestiging die de Go-API
        ondertekent, haalt de afgeleverde gebeurtenissen wel weg."""
        from slingbag.cloud.protocol import ProtocolError
        from slingbag.cloud.sync import CloudSync

        _, c2 = api.call("POST", "/v1/clients", {"code": "C-0002", "display_name": "Meneer Pieters",
                                                 "location_id": ctx["location"], "language": "nl"}, token=ctx["staff"])
        _, code = api.call("POST", f"/v1/clients/{c2['id']}/pairing-codes", token=ctx["staff"])

        class Stub:  # CloudSync heeft voor koppelen en het logboek geen echte service nodig
            class logbook:  # noqa: N801 - zelfde naam als het attribuut van de echte service
                write = staticmethod(lambda *args, **kwargs: None)

            class controller:  # noqa: N801
                state = "rust"

        folder = Path(tempfile.mkdtemp(prefix="rooktest-tweede-slingbag-"))
        atexit.register(shutil.rmtree, folder, True)
        sync = CloudSync(Stub(), folder, lambda: {"actief": True},
                         release_keys=keys_file(ctx["cloud_key"], api.base), clock_synced=lambda: True)
        try:
            check(sync.pairing_mode(), "de tweede slingbag staat bij de eerste start niet in koppelmodus")
            sync.pair(code["code"])
            device_id = sync.store.device_id()
            for i in range(3):
                sync.on_log(datetime.now(), "s-rook", "stap", "begeleiding", "koffie", str(i), f"stap {i}")
            pending = [e["seq"] for e in sync.store.pending()]
            check(len(pending) >= 3, f"outbox van de tweede slingbag: {pending}")
            _, tok = api.call("POST", f"/v1/devices/{device_id}/relay-token", token=ctx["staff"])
            # Aanval: een hoge cursor zonder bevestiging van de cloud.
            sync.relay_batch(10_000, 200, tok)
            check([e["seq"] for e in sync.store.pending()] == pending,
                  "een doorgegeven ronde zonder ondertekende bevestiging maakte de outbox leeg")
            batch = sync.relay_batch(0, 200, tok)
            _, res = api.call("POST", f"/v1/relay/devices/{device_id}/events", batch, token=ctx["staff"])
            ack = res.get("ack") or {}
            check(ack.get("signature") and ack.get("ack_seq") == res["ack_seq"] == pending[-1],
                  f"antwoord van de API zonder ondertekende bevestiging: {res}")
            try:
                sync.relay_batch(0, 200, tok, {**ack, "ack_seq": ack["ack_seq"] + 100})
                raise Fout("een aangepaste bevestiging werd geaccepteerd")
            except ProtocolError:
                pass
            check([e["seq"] for e in sync.store.pending()] == pending, "outbox veranderd door een aangepaste bevestiging")
            sync.relay_batch(res["ack_seq"], 200, tok, ack)
            check(sync.store.pending_count() == 0 and int(sync.store.get("ack_seq")) == pending[-1],
                  f"outbox na de echte bevestiging: {sync.store.pending_count()} wachtend")
            api.call("POST", f"/v1/devices/{device_id}/revoke", token=ctx["staff"])
        finally:
            sync.close()
    do("Doorgegeven batch zonder ondertekende bevestiging maakt de outbox niet leeg; de bevestiging van de Go-API wel",
       relay_ack)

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
        items = help_conversation(pi, ai_requests)
        check(items[0].get("bron") == "ai", f"samenvatting niet van het geheugenmodel: {items[0]}")
        # De samenvatting gebruikt de waarden van het protocol rechtstreeks.
        check(items[0].get("categorie") == "orientatie" and items[0].get("uitkomst") == "opgelost",
              f"categorie/uitkomst op de Pi: {items[0].get('categorie')} {items[0].get('uitkomst')}")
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
    do("Gebeurtenissen en gesprekssamenvatting (zonder namen of gesprekstekst) in de cloud", events)

    # 10b. Transcripten: standaard uit, per cliënt aan te zetten door een admin ---------------------
    def transcripts():
        tpath = f"/v1/clients/{ctx['client']}/transcripts"
        # Uit (standaard): de slingbag stuurde na het eerste gesprek niets, en de cloud weigert een upload.
        _, lst = api.call("GET", tpath, token=ctx["staff"])
        check(lst["transcripten_delen"] is False and lst["items"] == [], f"transcripten terwijl delen uit staat: {lst}")
        upload = {"started_at": datetime.now().astimezone().isoformat(timespec="seconds"),
                  "turns": [{"role": "gebruiker", "text": "Welke dag is het vandaag?"},
                            {"role": "assistent", "text": "Vandaag is het maandag."}]}
        status, resp, _ = device().call("PUT", f"/v1/device/conversations/rooktest-{uuid.uuid4().hex[:12]}/transcript", upload)
        check(status == 403, f"upload terwijl delen uit staat gaf {status}: {resp}")
        # Alleen een admin zet het aan; een begeleider niet.
        status, resp = api.call("PATCH", f"/v1/clients/{ctx['client']}", {"transcripten_delen": True}, token=ctx["staff"], expect=None)
        check(status == 403, f"begeleider kreeg {status} bij transcripten_delen")
        before = ctx["version"]
        _, c = api.call("PATCH", f"/v1/clients/{ctx['client']}", {"transcripten_delen": True}, token=ctx["admin"])
        check(c["transcripten_delen"] is True, f"cliënt na aanzetten: {c.get('transcripten_delen')}")

        def sharing():
            _, ov = pi.call("GET", "/api/cloud")
            return ov if ov["instellingen_versie"] > before and ov.get("transcripten_delen") is True else None
        ov = wait_until(sharing, 30, "het nieuwe pakket met transcripten_delen=true op de slingbag")
        ctx["version"] = ov["instellingen_versie"]
        # Nu stuurt de slingbag het transcript van het volgende gesprek.
        help_conversation(pi, ai_requests, "Welke dag is het morgen?")
        pi.call("POST", "/api/cloud/sync")

        def listed():
            _, lst = api.call("GET", tpath, token=ctx["staff"])
            return lst["items"] or None
        items = wait_until(listed, 30, "het transcript in de cloud", interval=1)
        check(len(items) == 1 and items[0]["turns"] >= 2, f"transcripten in de cloud: {items}")
        check("content" not in items[0], "de lijst bevat de gesprekstekst")
        _, t = api.call("GET", f"/v1/transcripts/{items[0]['id']}", token=ctx["staff"])
        roles = [turn["role"] for turn in t["content"]]
        # De slingbag begint met een begroeting; daarna wisselen gebruiker en assistent.
        check(set(roles) == {"gebruiker", "assistent"}, f"rollen in het transcript: {roles}")
        check(any("morgen" in turn["text"] for turn in t["content"] if turn["role"] == "gebruiker"),
              f"vraag niet in het transcript: {t['content']}")
        # Alleen admin en begeleider; elke keer lezen staat in het auditlog.
        status, _ = api.call("GET", tpath, token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen kreeg {status} op de transcripten")
        status, _ = api.call("GET", f"/v1/transcripts/{items[0]['id']}", token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen kreeg {status} op een transcript")
        _, audit = api.call("GET", "/v1/audit-log?limit=200", token=ctx["admin"])
        actions = [a["action"] for a in audit["items"]]
        for action in ("client.transcripten_delen_aan", "transcript.received", "transcript.listed", "transcript.viewed"):
            check(action in actions, f"{action} ontbreekt in het auditlog")
        # De samenvatting in de cloud blijft zonder gesprekstekst.
        _, conv = api.call("GET", f"/v1/clients/{ctx['client']}/conversations", token=ctx["staff"])
        check("morgen" not in json.dumps(conv), "gesprekstekst in de samenvattingen")
        # Zet de admin delen weer uit, dan verdwijnt ook wat al in de cloud staat (met een auditregel).
        api.call("PATCH", f"/v1/clients/{ctx['client']}", {"transcripten_delen": False}, token=ctx["admin"])
        _, lst = api.call("GET", tpath, token=ctx["staff"])
        check(lst["transcripten_delen"] is False and lst["items"] == [], f"transcripten na uitzetten: {lst}")
        status, _ = api.call("GET", f"/v1/transcripts/{items[0]['id']}", token=ctx["staff"], expect=None)
        check(status == 404, f"transcript na uitzetten gaf {status}")
        _, audit = api.call("GET", "/v1/audit-log?limit=200", token=ctx["admin"])
        check("client.transcripten_verwijderd" in [a["action"] for a in audit["items"]],
              "client.transcripten_verwijderd ontbreekt in het auditlog")
    do("Transcripten: uit = niets gestuurd en upload geweigerd (403); na aanzetten door de admin komt het transcript, "
       "alleen admin/begeleider leest het, met auditregel; weer uitzetten verwijdert het", transcripts)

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

    # 11a. Patronen: drie keer "waar staan de borden" wordt een patroon met suggesties -------------
    def patterns():
        before = len(pi.call("GET", "/api/hulp/hulpvragen")[1] or [])
        for _ in range(3):
            help_conversation(pi, ai_requests, "Waar staan de borden?")
        _, local = pi.call("GET", "/api/hulp/hulpvragen")
        check(len(local) >= before + 3, f"hulpvragen op de slingbag: {len(local)} (was {before})")
        pi.call("POST", "/api/cloud/sync")

        def arrived():
            pi.call("POST", "/api/cloud/sync", expect=None)
            _, ev = api.call("GET", f"/v1/devices/{ctx['device']}/events?type=hulpvraag&limit=50", token=ctx["staff"])
            items = [e for e in ev["items"] if (e.get("help_request") or {}).get("category") == "praktisch"]
            return items if len(items) >= 3 else None
        items = wait_until(arrived, 40, "drie hulpvragen in de cloud", interval=1)
        text = json.dumps(items)
        check("Jansen" not in text and "borden" in text, f"hulpvraag in de cloud (naam vervangen?): {items[0]}")
        check(set(items[0]["help_request"]) <= {"category", "reason", "urgent", "outcome", "requested_at"},
              f"onverwachte velden in help_request: {items[0]['help_request']}")
        # Alleen-lezen mag niet analyseren; een begeleider wel.
        status, _ = api.call("POST", "/v1/trends/patterns/analyse", {"client_id": ctx["client"]}, token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen analyseerde patronen ({status})")
        _, res = api.call("POST", "/v1/trends/patterns/analyse", {"client_id": ctx["client"]}, token=ctx["staff"])
        check(res["new_patterns"] >= 1 and res["suggestions_created"] >= 1 and not res["budget_exceeded"], f"analyse: {res}")
        _, lst = api.call("GET", f"/v1/trends/clients/{ctx['client']}/patterns", token=ctx["reader"])
        plates = [p for p in lst["items"] if "borden" in p["keywords"]]
        check(plates, f"geen patroon over de borden: {lst}")
        p = plates[0]
        check(p["category"] == "praktisch" and p["occurrences"] >= 3 and p["is_new"] and p["status"] == "actief", f"patroon: {p}")
        check("Jansen" not in json.dumps(p), f"naam in het patroon: {p}")
        check(1 <= len(p["suggestions"]) <= 3 and p["suggestions"][0]["source"] == "ai", f"suggesties: {p['suggestions']}")
        check(any(r["model"] for r in ai_requests() if not r["stream"]), "geen modelaanroep voor de suggesties")
        _, usage = api.call("GET", "/v1/ai/usage?group_by=doel", token=ctx["admin"])
        check(any(row["key"] == "trends_suggestie" for row in usage["rows"]), f"kosten van suggesties niet gelogd: {usage}")
        # Gedaan markeren: alleen-lezen niet, de begeleider wel; de datum wordt vastgelegd.
        sid = p["suggestions"][0]["id"]
        status, _ = api.call("POST", f"/v1/trends/suggestions/{sid}/feedback", {"status": "gedaan"}, token=ctx["reader"], expect=None)
        check(status == 403, f"alleen-lezen markeerde een suggestie ({status})")
        _, s = api.call("POST", f"/v1/trends/suggestions/{sid}/feedback",
                        {"status": "gedaan", "note": "Foto op de kastdeur geplakt."}, token=ctx["staff"])
        check(s["status"] == "gedaan" and s["done_at"] and s["note"] == "Foto op de kastdeur geplakt.", f"gedaan: {s}")
        check(s.get("effect") and s["effect"]["before"] >= 3 and s["effect"]["change"] == "te_vroeg", f"vóór en na: {s}")
        _, lst = api.call("GET", "/v1/trends/patterns", token=ctx["reader"])
        mine = [x for x in lst["items"] if x["id"] == p["id"]]
        check(mine and mine[0]["suggestions"][0]["status"] == "gedaan" and mine[0]["client_name"] == CLIENT_NAME,
              f"organisatieoverzicht: {lst}")
        _, audit = api.call("GET", "/v1/audit-log?limit=200", token=ctx["admin"])
        actions = {a["action"] for a in audit["items"]}
        check({"client.patterns_viewed", "pattern.analysed", "pattern_suggestion.feedback", "pattern.list_viewed"} <= actions,
              f"auditregels voor patronen ontbreken: {sorted(actions)}")
        # Een andere organisatie ziet de patronen niet.
        _, other = api.call("POST", "/v1/auth/dev/login", {"email": "x@ander.example", "org_slug": "andere-zorg", "role": "admin"})
        status, _ = api.call("GET", f"/v1/trends/clients/{ctx['client']}/patterns", token=other["token"], expect=None)
        check(status == 404, f"andere organisatie kreeg {status} op de patronen van deze cliënt")
        status, _ = api.call("POST", f"/v1/trends/suggestions/{sid}/feedback", {"status": "niet_nuttig"}, token=other["token"], expect=None)
        check(status == 404, f"andere organisatie kreeg {status} op een suggestie van deze cliënt")
    do("Patronen: drie hulpvragen 'waar staan de borden' worden een patroon met suggesties (zonder naam), "
       "gedaan markeren legt de datum vast; alleen-lezen en een andere organisatie mogen niets", patterns)

    # 11b. AI-budget op: alleen de vraagbox en de weekoverzichten stoppen, de hulpknop niet -----------
    def budget():
        api.call("PUT", "/v1/ai/settings", {"monthly_budget_eur": 0}, token=ctx["admin"])
        _, b = api.call("GET", "/v1/ai/budget", token=ctx["admin"])
        check(b["exceeded"] is True and set(b["paused_features"]) == {"trends_vraag", "trends_overzicht", "trends_suggestie"}, f"budget: {b}")
        check(b.get("spent_eur") is not None and b.get("message"), f"admin ziet geen bedrag of waarschuwing: {b}")
        _, b = api.call("GET", "/v1/ai/budget", token=ctx["reader"])
        check(b["exceeded"] is True and b.get("spent_eur") is None, f"budget voor alleen-lezen: {b}")
        status, resp = api.call("POST", "/v1/trends/questions", {"question": "Hoe vaak werd de hulpknop gebruikt?"},
                                token=ctx["reader"], expect=None)
        check(status == 402 and error_code(resp) == "budget_bereikt", f"vraagbox met budget op gaf {status}: {resp}")
        monday = (datetime.now() - timedelta(days=datetime.now().weekday() + 7)).strftime("%Y-%m-%d")
        status, resp = api.call("POST", f"/v1/trends/clients/{ctx['client']}/digests", {"period_start": monday},
                                token=ctx["staff"], expect=None)
        check(status == 402 and error_code(resp) == "budget_bereikt", f"weekoverzicht met budget op gaf {status}: {resp}")
        # De hulpknop werkt door: een heel gesprek via de gateway, met een samenvatting.
        streams = len([r for r in ai_requests() if r["stream"]])
        items = help_conversation(pi, ai_requests, "Hoe laat is het?")
        check(items[0].get("bron") == "ai", f"hulpknop met budget op: {items[0]}")
        check(len([r for r in ai_requests() if r["stream"]]) >= streams + 2, "geen gespreksbeurten via de gateway")
        # Direct aan de gateway: gewoon antwoord, alleen een waarschuwing in de header.
        status, resp, headers = device().call("POST", "/v1/device/ai/chat",
                                              {"messages": [{"role": "user", "content": "Hallo"}], "stream": False})
        check(status == 200, f"gateway met budget op gaf {status}: {resp}")
        check(headers.get("x-slingbag-budget") == "overschreden", f"header X-Slingbag-Budget: {headers}")
    do("AI-budget op: vraagbox en weekoverzicht 402, admin ziet de waarschuwing, de hulpknop werkt door", budget)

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
