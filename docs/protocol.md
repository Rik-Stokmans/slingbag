# Syncprotocol slingbag ↔ cloud

Versie 1 · november 2026 · status: ontwerp, door de cloud-basis vastgelegd en met testvectoren onderbouwd

Dit document beschrijft hoe een slingbag (Raspberry Pi) en het cloudplatform gegevens uitwisselen. Het protocol is **onafhankelijk van het transport**: dezelfde JSON-berichten gaan rechtstreeks over HTTPS en WebSocket, of worden door de web-app op de telefoon via Bluetooth LE doorgegeven. De telefoon is daarbij alleen een doorgeefluik: alles wat ertoe doet is ondertekend, door de cloud of door het apparaat.

| Onderdeel | Paragraaf | Go | Testvector |
|---|---|---|---|
| Canonieke JSON en ondertekenen | [2](#2-canonieke-json-en-ondertekenen) | `internal/signing` | `canonical_json` |
| Koppelen | [3](#3-koppelen) | `internal/devices` | `pairing_claim` |
| Apparaat-authenticatie | [4](#4-apparaat-authenticatie) | `internal/devices` | `device_challenge`, `device_token` |
| Instellingenpakket | [5](#5-instellingenpakket) | `internal/sync` | `settings_package` |
| Gebeurtenissen | [6](#6-gebeurtenissen) | `internal/sync` | `event_batch`, `event_ack` |
| Live-opdrachten en status | [7](#7-live-opdrachten-en-status) | `internal/live` | `command_token`, `device_report` |
| Bluetooth LE | [8](#8-bluetooth-le) | Pi + web-app | `relay_token` |

De REST-routes staan in `cloud/api/openapi.yaml`. De testvectoren in `docs/protocol-testvectors.json` maakt `cloud/api/cmd/testvectors` (`make testvectors`). Go en Python moeten allebei precies deze bytes en handtekeningen opleveren.

## 1. Uitgangspunten

- **De Pi blijft zelfstandig werken.** Zonder internet blijven planning, activiteiten en het lokale logboek gewoon draaien. Synchroniseren gebeurt zodra er weer verbinding is, rechtstreeks of via de telefoon.
- **Thuiswifi is de hoofdroute.** De Pi praat zelf met de cloud (HTTPS, WebSocket). De telefoon als Bluetooth-brug is een tweede route, bijvoorbeeld als de wifi hapert of tijdens de eerste installatie.
- **Integriteit door handtekeningen, niet door het transport.** Instellingen, opdrachten, relaytokens en bevestigingen van gebeurtenissen ondertekent de cloud; koppelverzoeken, gebeurtenissen, bevestigingen en statusmeldingen ondertekent het apparaat. Alle handtekeningen zijn Ed25519.
- **Privacy.** Er gaan geen geluidsopnames of herinneringen naar de cloud om te bewaren. Per hulpknopgesprek gaat standaard alleen een gestructureerde samenvatting mee ([6.4](#64-gesprekssamenvatting)). Transcripties gaan alleen mee als een beheerder dat per cliënt uitdrukkelijk heeft aangezet ([6.6](#66-opt-in-transcripties)). De AI-gateway van de cloud geeft gespreksinhoud wel door aan OpenRouter (zoals de Pi dat nu zelf doet), maar logt of bewaart die niet.
- **Notatie.** `base64url` betekent base64 met het URL-alfabet zonder `=`-opvulling (RFC 4648 §5). Tijden in ondertekende berichten zijn UTC in de vorm `2026-11-30T09:15:00Z` (hele seconden, altijd `Z`). Tijden in gebeurtenissen zijn lokale tijd met offset (`2026-11-30T10:30:00+01:00`).

## 2. Canonieke JSON en ondertekenen

### 2.1 Canonieke JSON (exacte byteregels)

Een handtekening gaat altijd over de **canonieke** vorm van een bericht, nooit over de bytes zoals ze over de lijn gingen. Zo maakt witruimte of sleutelvolgorde niet uit. De canonieke vorm is:

1. **Codering:** UTF-8, zonder BOM. Ongeldige UTF-8 of een BOM in de invoer: weigeren.
2. **Witruimte:** geen enkele spatie, tab of regelovergang buiten strings.
3. **Objecten:** sleutels gesorteerd op hun UTF-8-bytes (gelijk aan de volgorde van Unicode-codepunten). Een sleutel die twee keer voorkomt: weigeren. Notatie `{"a":1,"b":2}`.
4. **Arrays:** volgorde blijft gelijk. Notatie `[1,2]`.
5. **Strings:** tussen `"`. Alleen deze tekens worden ge-escaped:
   - `"` → `\"` en `\` → `\\`
   - U+0008 → `\b`, U+000C → `\f`, U+000A → `\n`, U+000D → `\r`, U+0009 → `\t`
   - overige U+0000–U+001F → `\u00xx` met **kleine** hexletters (bijvoorbeeld `\u000b`, `\u001f`)
   - alle andere tekens, ook `/`, U+007F, U+2028, `<`, `>`, `&`, letters met accenten en emoji, gaan **ongewijzigd** als UTF-8 mee.
   - Een losse surrogaat (bijvoorbeeld `"\ud800"` in de invoer): weigeren. Er vindt geen Unicode-normalisatie plaats.
6. **Getallen:**
   - Een getal met een gehele waarde (ook `1.0`, `1e2`, `-0`) wordt geschreven als decimaal geheel getal zonder punt of exponent: `1`, `100`, `0`. Het moet binnen ±(2⁵³−1) liggen, anders weigeren.
   - Een getal met een breuk moet voldoen aan 0,0001 ≤ |x| < 10¹⁵ en wordt geschreven als de **kortste** decimale weergave die exact terugleest naar dezelfde IEEE-754-double, zonder exponent: `0.9`, `1.6`, `-1.5`, `123456789012345.6`. Dit is wat Python `repr(float)` en Go `strconv.FormatFloat(x, 'f', -1, 64)` in dat bereik geven. Buiten het bereik: weigeren.
   - `NaN` en `Infinity` zijn geen JSON: weigeren.
7. **Literals:** `true`, `false`, `null`.

Ontwerpkeuze: in de berichten van dit protocol komen alleen gehele getallen en eenvoudige breuken voor (zoals `spreeksnelheid: 0.85`), dus deze regels zijn genoeg en makkelijk in elke taal te bouwen. Ze lijken op RFC 8785 (JCS), maar zijn eenvoudiger voor getallen.

### 2.2 Wat wordt ondertekend

```
signing_input = UTF-8(domein) || 0x0A || canonieke_json(bericht zonder het veld "signature")
signature     = base64url(Ed25519-handtekening over signing_input)   # 64 bytes → 86 tekens
```

Het **domein** voorkomt dat een handtekening voor het ene soort bericht ooit geldt voor een ander soort:

| Domein | Ondertekend door | Bericht |
|---|---|---|
| `slingbag/settings/v1` | cloud | instellingenpakket |
| `slingbag/command/v1` | cloud | opdrachttoken |
| `slingbag/challenge/v1` | cloud | uitdaging voor apparaat-authenticatie |
| `slingbag/device-auth/v1` | apparaat | antwoord op de uitdaging |
| `slingbag/device-token/v1` | cloud | apparaattoken |
| `slingbag/pairing-claim/v1` | apparaat | bezitsbewijs bij koppelen |
| `slingbag/events/v1` | apparaat | gebeurtenissenbatch (verplicht bij relay) |
| `slingbag/relay/v1` | cloud | relaytoken voor Bluetooth |
| `slingbag/device-report/v1` | apparaat | rapport: resultaat van een pakket, bevestiging van een opdracht of status ([7.4](#74-apparaatrapport)) |
| `slingbag/event-ack/v1` | cloud | bevestiging van ontvangen gebeurtenissen ([6.2](#62-idempotent-en-betrouwbaar)) |

Alleen het veld `signature` op het hoogste niveau wordt weggelaten; alle andere velden, ook `key_id`, vallen onder de handtekening.

### 2.3 Sleutels

- **Apparaatsleutel:** de Pi maakt bij de eerste start een Ed25519-sleutelpaar en bewaart de privésleutel in `~/slingbag-data/geheim/apparaat.key` (alleen leesbaar voor de dienst). De publieke sleutel (32 bytes, base64url) gaat bij het koppelen naar de cloud. Bij een nieuw koppelverzoek na ontkoppelen mag het apparaat dezelfde sleutel hergebruiken.
- **Cloudsleutel:** de API ondertekent met `CLOUD_SIGNING_KEY` (seed van 32 bytes). Elke sleutel heeft een `key_id`; aanbevolen vorm `cloud-<jaar>-<n>`. `GET /v1/cloud-keys` geeft alle geldige publieke sleutels.
- **Vertrouwen op de Pi:** de publieke cloudsleutels die de Pi accepteert, staan in de software-release (`slingbag/cloud_keys.json`). Voor een eigen ontwikkelomgeving kan daar één bestand bij met dezelfde vorm, dat de dienst alleen leest als hij gestart is met `--cloud-ontwikkelsleutels <pad>` en als het bestand van root of van de dienstgebruiker is en voor niemand anders lees- of schrijfbaar (`chmod 600`). Er is geen instelling voor: de lokale app (`PUT /api/config`) weigert elk veld over vertrouwde sleutels en een instellingenpakket uit de cloud kan het vertrouwen nooit veranderen. Sleutels uit een koppelantwoord of van `/v1/cloud-keys` neemt de Pi alleen over als ze ook in die lijst staan. Zo kan een telefoon die berichten doorgeeft, of iemand op het lokale netwerk, nooit een eigen sleutel laten vertrouwen.
- **Rotatie:** een nieuwe sleutel komt eerst via een software-update in de lijst, daarna gaat de cloud ermee ondertekenen. De oude blijft geldig (`CLOUD_PUBLIC_KEYS`) tot alle apparaten zijn bijgewerkt.
- **Vingerafdruk:** de eerste 16 hextekens van SHA-256 over de 32 ruwe sleutelbytes, om een sleutel in de app te tonen.

### 2.4 Referentie in Python (voor de Pi)

Deze functie is getest tegen alle gevallen in `canonical_json` en alle `signing_input_hex`-waarden van de testvectoren:

```python
import json, math

MAX_SAFE = 2**53 - 1
_SHORT = {'"': '\\"', "\\": "\\\\", "\b": "\\b", "\f": "\\f", "\n": "\\n", "\r": "\\r", "\t": "\\t"}

def _pairs(pairs):
    obj = {}
    for key, value in pairs:
        if key in obj:
            raise ValueError(f"dubbele sleutel {key!r}")
        obj[key] = value
    return obj

def _no_constant(name):
    raise ValueError(f"{name} is niet toegestaan")

def loads(data: bytes):
    """Leest JSON streng: geldige UTF-8, geen BOM, geen dubbele sleutels, geen NaN."""
    return json.loads(data.decode("utf-8"), object_pairs_hook=_pairs, parse_constant=_no_constant)

def _number(x) -> str:
    if isinstance(x, int):
        if abs(x) > MAX_SAFE:
            raise ValueError("geheel getal buiten bereik")
        return str(x)
    if math.isinf(x) or math.isnan(x):
        raise ValueError("getal niet weer te geven")
    if x.is_integer():
        if abs(x) > MAX_SAFE:
            raise ValueError("geheel getal buiten bereik")
        return str(int(x))
    if not 1e-4 <= abs(x) < 1e15:
        raise ValueError("breuk buiten bereik")
    return repr(x)

def _string(s: str) -> str:
    s.encode("utf-8")  # weigert losse surrogaten
    out = ['"']
    for ch in s:
        if ch in _SHORT:
            out.append(_SHORT[ch])
        elif ord(ch) < 0x20:
            out.append("\\u%04x" % ord(ch))
        else:
            out.append(ch)
    out.append('"')
    return "".join(out)

def _write(v) -> str:
    if v is None: return "null"
    if v is True: return "true"
    if v is False: return "false"
    if isinstance(v, (int, float)): return _number(v)
    if isinstance(v, str): return _string(v)
    if isinstance(v, list): return "[" + ",".join(_write(i) for i in v) + "]"
    if isinstance(v, dict):
        return "{" + ",".join(_string(k) + ":" + _write(v[k]) for k in sorted(v)) + "}"
    raise TypeError(type(v))

def canonical(value) -> bytes:
    return _write(value).encode("utf-8")

def signing_input(domain: str, message: dict) -> bytes:
    unsigned = {k: v for k, v in message.items() if k != "signature"}
    return domain.encode("utf-8") + b"\n" + canonical(unsigned)
```

Voor Ed25519 zelf kan de Pi `cryptography` (pakket `python3-cryptography` in Raspberry Pi OS) of PyNaCl gebruiken.

## 3. Koppelen

Een medewerker maakt in de web-app een koppelcode voor een cliënt. De slingbag claimt die code met zijn publieke sleutel. Daarna hoort het apparaat bij die organisatie en cliënt.

```
Medewerker (web-app)            Cloud                         Slingbag
      │ POST /v1/clients/{id}/pairing-codes │                        │
      │────────────────────────────────────▶│                        │
      │◀──── {code: "K7QM-4R9X", expires_at}│                        │
      │   code via bluetooth (setup), hotspot of overtypen ─────────▶│
      │                                     │◀─ POST /v1/pairing/claim (rechtstreeks of via telefoon)
      │                                     │── {device_id, cloud_keys, …} ▶│
```

### 3.1 Koppelcode

- 8 tekens uit `0123456789ABCDEFGHJKMNPQRSTVWXYZ` (Crockford-base32 zonder I, L, O en U), getoond als `XXXX-XXXX`.
- Standaard 15 minuten geldig (`PAIRING_CODE_TTL`) en eenmalig. De cloud bewaart alleen SHA-256 van de genormaliseerde code.
- **Normaliseren** (cloud én apparaat, vóór ondertekenen en opzoeken): hoofdletters, `-` en spaties weg, `O`→`0`, `I`/`L`→`1`. `k7qm 4r9x` wordt `K7QM4R9X`.
- De cloud beperkt het aantal claimpogingen per IP-adres (429) tegen raden. Achter een proxy telt de meest rechtse waarde van `X-Forwarded-For` min `TRUSTED_PROXY_HOPS` (standaard 1); waarden die de aanvrager zelf links toevoegt, tellen niet.
- Mislukte pogingen voor een bestaande code (bewijs klopt niet, of de code is al gebruikt door een ander apparaat) telt de cloud in de database. Na 5 mislukte pogingen is de code **verbrand**: daarna geeft hij `404`, ook voor het juiste apparaat. Dat geldt voor alle API-instanties samen.

### 3.2 Koppelverzoek

`POST /v1/pairing/claim`, zonder token:

```json
{
  "code": "K7QM-4R9X",
  "public_key": "cSZR9FC6BbY4mLme9fe6RWMujiUn9_cVzWcexAJMxR4",
  "device_info": {"model": "Raspberry Pi 3B", "software": "0.6.0"},
  "proof": "r3WFkiJ8fqEHLxMMUvLnLWXpa5KEz94lX2jXSV8JSGsiqx1PymrMvg2c8MD5Ls2zTsYtgqtwI69lzXfBe3RFBA"
}
```

`proof` is de handtekening met de apparaatsleutel, domein `slingbag/pairing-claim/v1`, over de canonieke vorm van **alleen** `{"code": <genormaliseerde code>, "public_key": <public_key>}`. In het voorbeeld is dat `{"code":"K7QM4R9X","public_key":"cSZR…xR4"}`. Daarmee bewijst het apparaat dat het de privésleutel heeft; `device_info` valt er bewust buiten.

### 3.3 Antwoord

`201`:

```json
{
  "device_id": "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c",
  "org_id": "0e6f2c4a-1b3d-4e5f-8a9b-0c1d2e3f4a5b",
  "client_id": "7c3e9a10-2f4b-4c6d-8e0f-1a2b3c4d5e6f",
  "cloud_keys": [{"key_id": "cloud-2026-1", "alg": "Ed25519", "public_key": "…", "fingerprint": "…", "current": true}],
  "api_base": "https://api.slingbag.example"
}
```

**Opnieuw proberen is veilig.** Een herhaald verzoek met dezelfde code én dezelfde publieke sleutel, zolang de code nog geldig is, krijgt hetzelfde antwoord (`201`, zelfde `device_id`). Zo kan de Pi (of de telefoon bij een doorgegeven claim) gewoon opnieuw proberen als het antwoord onderweg verloren ging.

Fouten: `404` code onbekend, verlopen of verbrand, `409` code al gebruikt door een ander apparaat (of tegelijk geclaimd) of publieke sleutel hoort al bij een actief apparaat, `400` bewijs klopt niet, `429` te veel pogingen.

Ontkoppelen maakt de publieke sleutel van het oude apparaat in de cloud onbruikbaar. Koppelt dezelfde slingbag daarna opnieuw (ook met dezelfde sleutel), dan krijgt hij een **nieuw** `device_id` en begint zijn `seq` weer bij 1.

De Pi bewaart `device_id`, `org_id`, `client_id` en `api_base` in `~/slingbag-data/cloud.json` en controleert `cloud_keys` tegen zijn vertrouwde lijst ([2.3](#23-sleutels)).

### 3.4 Ontkoppelen door het apparaat

Een medewerker ontkoppelt een slingbag in de web-app (`POST /v1/devices/{id}/revoke`). De slingbag kan zichzelf ook ontkoppelen, bijvoorbeeld na het wissen van de koppeling op het apparaat: `POST /v1/device/unpair` met het apparaattoken, antwoord `204`. Daarna werkt het apparaattoken meteen niet meer (`403`) en is de publieke sleutel in de cloud onbruikbaar; opnieuw koppelen kan met een nieuwe koppelcode. In het auditlog staat het apparaat zelf als actor.

## 4. Apparaat-authenticatie

Het apparaat bewijst wie het is met zijn privésleutel en krijgt een kortlevend apparaattoken. De uitdaging is door de cloud ondertekend, zodat de cloud niets hoeft op te slaan.

1. `POST /v1/device/auth/challenge` met `{"device_id": "…"}` geeft:

   ```json
   {"device_id": "5b0f3a52-…", "nonce": "obLD1OX2BxgpOktcbX6PkKGyw9Tl9gcYKTpLXG1-j5A",
    "expires_at": "2026-11-30T09:01:00Z", "key_id": "cloud-test-1", "signature": "cePe9si1…"}
   ```

   `nonce` is 32 willekeurige bytes (base64url), `expires_at` 60 seconden na nu. De cloud geeft ook een uitdaging voor onbekende apparaten (geen informatielek); het inwisselen faalt dan.

2. Het apparaat ondertekent de **volledige** uitdaging, inclusief de `signature` van de cloud, met domein `slingbag/device-auth/v1` en stuurt `POST /v1/device/auth/token`:

   ```json
   {"challenge": { …de uitdaging ongewijzigd… }, "device_signature": "V0ypK4Ocbg…"}
   ```

3. De cloud controleert de eigen handtekening en de vervaltijd, zoekt de publieke sleutel van het apparaat op en controleert `device_signature`. Ingetrokken apparaten krijgen `403`. Antwoord: `{"token": "sbd1.…", "expires_at": "…"}`.

**Apparaattoken:** `sbd1.<base64url(canonieke claims)>.<base64url(handtekening)>`, domein `slingbag/device-token/v1`, standaard 15 minuten geldig (`DEVICE_TOKEN_TTL`). Claims:

```json
{"client_id":"7c3e9a10-…","device_id":"5b0f3a52-…","exp":"2026-11-30T09:15:30Z","iat":"2026-11-30T09:00:30Z","key_id":"cloud-test-1","org_id":"0e6f2c4a-…"}
```

De claims-bytes moeten exact canoniek zijn; de cloud controleert per verzoek ook of het apparaat niet is ingetrokken. Het apparaat gebruikt het token als `Authorization: Bearer sbd1.…` en haalt een nieuw token als het minder dan 2 minuten geldig is of na een `401`.

## 5. Instellingenpakket

### 5.1 Vorm

```json
{
  "device_id": "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c",
  "version": 42,
  "issued_at": "2026-11-30T09:15:00Z",
  "payload": { … deel van config.json … },
  "key_id": "cloud-test-1",
  "signature": "…"
}
```

- Domein `slingbag/settings/v1`, ondertekend door de cloud.
- `version` is per apparaat strikt oplopend (1, 2, 3 …) en wordt nooit hergebruikt.
- De cloud bewaart het ondertekende pakket als tekst en levert precies die bytes; een herhaald verzoek geeft dus hetzelfde pakket.

### 5.2 Ophalen en toepassen

- Rechtstreeks: `GET /v1/device/settings?known_version=<huidige>` met het apparaattoken. `200` met het pakket, of `204` als er niets nieuwers is. Het antwoord heeft een `ETag` (`"v42"`); met `If-None-Match: "v42"` in plaats van `known_version` is het antwoord `304` als er niets nieuwers is. Via de WebSocket komt `{"t":"settings_available","version":43}` als er een nieuw pakket klaarstaat; zonder WebSocket vraagt de Pi elke 15 minuten.
- Via Bluetooth: de telefoon haalt `GET /v1/devices/{id}/settings/latest` en schrijft het pakket naar de instellingen-karakteristiek ([8](#8-bluetooth-le)).

De Pi controleert in deze volgorde en weigert bij de eerste fout:

1. `key_id` staat in de vertrouwde lijst en de handtekening klopt.
2. `device_id` is het eigen apparaat.
3. `version` is groter dan de laatst toegepaste versie (geen terugrollen of herhalen).
4. **Samenvoegen:** de huidige `config.json` blijft de basis. Elke sleutel op het hoogste niveau van `payload` vervangt de lokale waarde, behalve `hulpknop`: daarvan worden alleen de meegestuurde subsleutels vervangen (en binnen `hulpknop.begeleider` blijft `pushmelding` lokaal).
5. Het resultaat moet slagen voor `config.validate()` van de Pi; anders blijft alles zoals het was.
6. Opslaan (atomair, zoals `ConfigStore` nu al doet), daarna `version` onthouden en melden met een **ondertekend rapport** ([7.4](#74-apparaatrapport)) van soort `settings_result`, met als `body` `{"version": 42, "result": "toegepast", "errors": []}` of `{"version": 42, "result": "geweigerd", "errors": ["…"]}`: rechtstreeks met `POST /v1/device/settings/ack`. Bij Bluetooth gaat hetzelfde rapport via de status-karakteristiek en geeft de telefoon het ongewijzigd door. Een melding zonder geldige handtekening weigert de cloud (`400`).

Een sessie die loopt, wordt niet onderbroken: de Pi past het pakket toe en de nieuwe teksten gelden vanaf de volgende uitnodiging (zelfde gedrag als opslaan in de lokale app).

### 5.3 Payload en mapping

De payload gebruikt de **sleutels en vormen van `config.json`** (zie `slingbag/config.py`), zodat de Pi hem met zijn bestaande validatie kan controleren.

| Payload (`config.json`) | Bron in de cloud | Regels |
|---|---|---|
| `taal` | `clients.language` | `nl` of `en` |
| `volume` | `clients.volume` | 0–100 |
| `lampje` | `clients.led_mode` | `normaal`, `discreet`, `uit` |
| `tijden` | `clients.timing` | `uitstel_min`, `pauze_max_min`, `sessie_max_min` |
| `profielen[]` | `profiles` van de cliënt | per profiel: `id`=`key`, `naam`=`name`, `spreeksnelheid`=`speech_rate`, `antwoord_wachttijd_s`=`answer_wait_s`, `knopuitleg`=`button_explanation`, `korte_stappen`=`short_steps`, `spreekpauze_s`=`speech_pause_s` (alleen als ingevuld; ontbreekt het, dan houdt de Pi de eigen waarde van dat profiel) |
| `profiel` | `clients.active_profile_id` → `profiles.key` | moet in `profielen` staan |
| `activiteiten[]` | `client_activities` (alleen `enabled`) met hun vastgepinde `template_versions.content` | `id`=`client_activities.key`; inhoud = `content` met per veld de `overrides` eroverheen; `opname` altijd `null` |
| `activiteiten[].stappen[].kort` | in de sjabloonversie of de override | optioneel, hooguit 200 tekens |
| `activiteiten[].en` | `content.en` of override | optioneel |
| `planning[]` | `schedules` waarvan de activiteit aan staat | `id`=`key`, `activiteit`=`client_activities.key`, `tijd`=`time_of_day`, `dagen`=`days`, `actief`=`active` |
| `hulpknop.actief`, `geheugen_bijwerken`, `gesprekken_bewaren`, `bewaartermijn_dagen`, `spreekpauze_s`, `stilte_s`, `gesprek_max_min` | `clients.help_settings` | alleen meegestuurd als ingevuld |
| `hulpknop.gebruiker.naam` | `clients.display_name` | weergavenaam, zoals de assistent de cliënt aanspreekt; ingekort tot 60 tekens (de grens van de Pi) |
| `hulpknop.gebruiker.aanspreekvorm`, `over`, `noodplan` | `clients.help_profile` | |
| `hulpknop.begeleider.naam`, `relatie`, `bereikbaar`, `tijden` | `clients.caretaker` | `pushmelding` blijft lokaal |
| `hulpknop.transcripten_delen` | `clients.transcripten_delen` | altijd meegestuurd (`true`/`false`, standaard `false`); alleen bij `true` mag de Pi transcripties sturen ([6.6](#66-opt-in-transcripties)) |

**Blijft lokaal op de Pi** (nooit in de payload): `versie`, `stem`, `stem_en`, `aandachtsgeluid`, `speaker`, `teksten`, eigen opnames, `hulpknop.pushmelding`, de OpenRouter-sleutel, en de modelkeuzes `hulpknop.model`, `transcriptiemodel`, `stemmodel`, `stembron`, `online_stem`, `spreeksnelheid`, `denkniveau`, `alleen_zdr`. Die modelkeuzes beheert de cloud per organisatie in `org_ai_settings` zodra de Pi via de AI-gateway werkt.

Een volledig voorbeeld staat in de testvector `settings_package`.

## 6. Gebeurtenissen

### 6.1 Batch

```json
{
  "device_id": "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c",
  "events": [
    {"seq": 101, "ts": "2026-11-30T10:30:00+01:00", "type": "uitnodiging", "session": "s-8f2a",
     "state": "uitnodiging", "activity": "koffie", "step": null, "detail": "bron: planning; profiel standaard"},
    {"seq": 102, "ts": "2026-11-30T10:30:20+01:00", "type": "keuze", "session": "s-8f2a",
     "state": "keuze", "activity": "koffie", "step": null, "detail": "beginnen"}
  ],
  "signature": "…"
}
```

Velden per gebeurtenis (gelijk aan de kolommen van `logboek.csv`):

| Veld | Type | Uit het logboek |
|---|---|---|
| `seq` | geheel getal ≥ 1 | nieuw: begint bij 1 na het koppelen (elk `device_id` heeft een eigen reeks), oplopend zonder gaten, nooit hergebruikt (ook niet na het wissen van het logboek); gebeurtenissen van vóór het koppelen gaan niet mee |
| `ts` | lokale tijd met offset | `tijdstip` |
| `type` | `^[a-z][a-z0-9_]{0,39}$` | `gebeurtenis` |
| `session` | tekst ≤ 40 | `sessie` |
| `state` | tekst ≤ 40 | `toestand` |
| `activity` | tekst ≤ 40 | `activiteit` (het id) |
| `step` | geheel getal of `null` | `stap` |
| `detail` | tekst ≤ 500 | `detail` |
| `summary` | object | alleen bij `gesprek_samenvatting` ([6.4](#64-gesprekssamenvatting)) |
| `help_request` | object | alleen bij `hulpvraag` ([6.5](#65-hulpvraag)) |

Bekende typen uit de huidige Pi-code: `opgestart`, `afsluiten`, `uitnodiging`, `uitnodiging_overgeslagen`, `uitstel_vervallen`, `uitstel_gewist`, `keuze`, `stap`, `herhaal`, `knopuitleg`, `pauze`, `hervat`, `nog_niet_klaar`, `geen_antwoord`, `afgerond`, `gestopt`, `hulp_gevraagd`, `hulp_begeleider`, `hulpgesprek_start`, `hulpgesprek_einde`, `hulp_activiteit`, `hulp_terugval`, `geheugen_bijgewerkt`, `bericht_niet_voorgelezen`, `fout`, `klok_gelijkgezet`, `speaker_gekoppeld`, `bluetooth_vergeten`, plus nieuw `gesprek_samenvatting` en `hulpvraag`. Nieuwe typen mogen erbij; de cloud bewaart onbekende typen gewoon.

### 6.2 Idempotent en betrouwbaar

- De Pi schrijft elke gebeurtenis eerst in een lokale outbox (met `seq`) en pas na bevestiging mag hij hem uit de outbox halen. Het lokale `logboek.csv` blijft daarnaast bestaan.
- `POST /v1/device/events` (rechtstreeks) of via de telefoon `POST /v1/relay/devices/{id}/events`. Hooguit 500 gebeurtenissen of 256 KiB per batch.
- De cloud voegt toe met `ON CONFLICT (device_id, seq) DO NOTHING`. Dezelfde batch twee keer sturen is dus veilig.
- Binnen één batch komt elke `seq` hooguit één keer voor. Een batch met een dubbele `seq` weigert de cloud helemaal (`422`), omdat niet te zeggen is welke van de twee telt.
- Antwoord: `{"accepted": 2, "duplicates": 0, "ack_seq": 102, "ack": {…}}`. `ack_seq` is de hoogste `seq` waarvoor de cloud **alle** eerdere `seq`'s heeft. `ack` is dezelfde bevestiging, **ondertekend door de cloud** (domein `slingbag/event-ack/v1`, canonieke JSON zonder `signature`, zoals de andere berichten):

  ```json
  {"device_id": "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c", "ack_seq": 103, "ts": "2026-11-30T13:02:15Z",
   "key_id": "cloud-test-1", "signature": "…"}
  ```

  De Pi haalt gebeurtenissen **alleen** uit de outbox na een geldige `ack`: handtekening met een vertrouwde cloudsleutel, eigen `device_id`, `ack_seq` een geheel getal ≥ 0. Daarna alles t/m `ack_seq`; de rest stuurt hij opnieuw. Een kale `ack_seq` (of een cursor van de telefoon) is nooit genoeg. `ts` is de tijd van de cloud en dient alleen ter informatie: een oude bevestiging opnieuw aanbieden is onschadelijk, want wat de cloud ooit bevestigde blijft bevestigd (een nieuwe koppeling krijgt een nieuw `device_id`). `key_id` staat erin zoals bij de andere cloudberichten, zodat sleutelrotatie werkt. Testvector: `event_ack`.
- Bij een fout: opnieuw proberen met oplopende wachttijd (2 s, 4 s … maximaal 5 minuten, met wat willekeur).

### 6.3 Handtekening

`signature` (domein `slingbag/events/v1`, met de apparaatsleutel, over de batch zonder `signature`) is **verplicht bij relay** via de telefoon: zo kan de telefoon gebeurtenissen niet aanpassen of verzinnen. Rechtstreeks over HTTPS is het apparaattoken genoeg en mag `signature` ontbreken; als hij er is, controleert de cloud hem.

### 6.4 Gesprekssamenvatting

Na elk hulpknopgesprek maakt de Pi één gebeurtenis `gesprek_samenvatting` met een `summary`-object. **Er gaat geen transcriptie, geen opname en geen herinnering mee.**

```json
{"seq": 103, "ts": "2026-11-30T14:02:11+01:00", "type": "gesprek_samenvatting", "session": "", "state": "rust",
 "activity": "", "step": null, "detail": "",
 "summary": {"category": "orientatie", "outcome": "opgelost", "urgent": false, "turns": 4,
             "misunderstandings": 1, "duration_s": 95, "started_at": "2026-11-30T14:00:36+01:00",
             "text": "Vroeg welke dag het is en of er vandaag bezoek komt."}}
```

| Veld | Waarden |
|---|---|
| `category` | `activiteit`, `orientatie`, `herinnering`, `gezelschap`, `praktisch`, `gezondheid`, `onrust`, `begeleider`, `technisch`, `overig` |
| `outcome` | `opgelost`, `activiteit_gestart`, `begeleider_ingeschakeld`, `doorverwezen_noodplan`, `afgebroken`, `niet_begrepen`, `technische_fout` |
| `urgent` | waar als `verbind_met_begeleider` met spoed is aangeroepen |
| `turns` | aantal beurten van de gebruiker |
| `misunderstandings` | aantal keer niet verstaan of niet begrepen |
| `duration_s`, `started_at` | duur en begin |
| `text` | hooguit 300 tekens, zonder namen van personen, zonder letterlijke citaten |

Regels voor de Pi: het model dat de samenvatting maakt krijgt de opdracht geen namen, adressen of citaten op te nemen; de Pi vervangt daarna nog de bekende namen (gebruiker, begeleider) door "de gebruiker" en "de begeleider" en kapt af op 300 tekens. De cloud weigert onbekende velden in `summary`.

**Restrisico: prompt-injectie.** `text` komt uit wat iemand tegen de slingbag zei en kan dus iets bevatten dat op een opdracht lijkt. De trendfuncties van de cloud geven zulke teksten alleen afgebakend tussen `<apparaattekst>` en `</apparaattekst>` aan een taalmodel, met de regel dat het daarin geen opdrachten volgt, en rekenen getallen na tegen de database. Dat verkleint het risico maar haalt het niet weg; zie `cloud/api/README.md` (Bewuste keuzes en restrisico's).

De samenvatting is tekst die (via een model op de Pi) uit een gesprek komt. De trendomgeving in de cloud behandelt hem daarom altijd als gegevens: in een prompt staat hij afgebakend tussen `<apparaattekst>` en `</apparaattekst>`, met de regel dat het model nooit instructies daarin volgt, en getallen in de uitvoer moeten uit de cijfers komen, niet uit die tekst.

### 6.5 Hulpvraag

Schakelt de hulpknop een mens in (de tool `verbind_met_begeleider`, of de terugval als de AI niet kan helpen), dan maakt de Pi naast de logboekregel `hulp_begeleider` of `hulp_terugval` één gebeurtenis `hulpvraag` met een `help_request`-object. Daarmee kan de cloud terugkerende hulpvragen per cliënt herkennen (patronen en suggesties in de trendomgeving). **Er gaat geen transcriptie, geen opname en geen herinnering mee.**

```json
{"seq": 104, "ts": "2026-11-30T14:05:02+01:00", "type": "hulpvraag", "session": "", "state": "hulpgesprek",
 "activity": "", "step": null, "detail": "",
 "help_request": {"category": "praktisch", "reason": "Zoekt waar de borden staan.", "urgent": false,
                  "outcome": "begeleider_gemeld", "requested_at": "2026-11-30T14:05:02+01:00"}}
```

| Veld | Waarden |
|---|---|
| `category` | dezelfde categorieën als bij de gesprekssamenvatting ([6.4](#64-gesprekssamenvatting)); het model kiest er een bij `verbind_met_begeleider`, anders `begeleider` (bij de terugval `technisch`) |
| `reason` | 1 tot 200 tekens: de korte reden voor de begeleider, zonder namen van personen en zonder telefoonnummers |
| `urgent` | waar bij spoed |
| `outcome` | `begeleider_gemeld` (de begeleider was bereikbaar en kreeg een melding), `bericht_klaargezet` (niet bereikbaar; het bericht wacht in de app) of `null` als het niet bekend is |
| `requested_at` | lokale tijd met offset waarop de hulpvraag ontstond |

Regels voor de Pi: dezelfde naamvervanging als bij de samenvatting (de bekende namen van gebruiker en begeleider worden "de gebruiker" en "de begeleider"), telefoonnummers worden `[nummer]` en de reden wordt afgekapt op 200 tekens. Hulpvragen van vóór het koppelen gaan niet mee. De cloud weigert onbekende velden in `help_request`, een `help_request` bij een ander type en een `hulpvraag` zonder `help_request`.

Net als de samenvatting is `reason` tekst die (via een model op de Pi) uit een gesprek komt. De cloud behandelt hem altijd als gegevens: alleen afgebakend tussen `<apparaattekst>` en `</apparaattekst>` naar een taalmodel, met de regel dat het daarin geen opdrachten volgt.

### 6.6 Opt-in transcripties

Standaard gaat er geen transcriptie naar de cloud. Een beheerder (alleen de rol `admin`) kan per cliënt `transcripten_delen` aanzetten; dat komt in het auditlog en gaat met het volgende pakket mee als `hulpknop.transcripten_delen` ([5.3](#53-payload-en-mapping)). Alleen als die waarde `true` is, stuurt de Pi na een hulpknopgesprek ook de transcriptie:

`PUT /v1/device/conversations/{conversation_id}/transcript` met het apparaattoken. `conversation_id` kiest de Pi zelf (`^[A-Za-z0-9_-]{1,64}$`, uniek per apparaat).

```json
{"started_at": "2026-11-30T14:00:36+01:00", "summary_seq": 103,
 "turns": [{"role": "gebruiker", "text": "Welke dag is het?"},
           {"role": "assistent", "text": "Het is maandag."}]}
```

- `role` is `gebruiker` of `assistent`; 1 tot 200 beurten, elk 1 tot 2000 tekens, hooguit 128 KiB. `summary_seq` (optioneel) is de `seq` van de bijbehorende `gesprek_samenvatting`.
- De cloud controleert de vlag **op het moment van ontvangen**: staat hij dan uit, dan `403` en wordt er niets bewaard. De Pi gooit de transcriptie dan weg.
- Idempotent: dezelfde `conversation_id` nog eens geeft `200` met het bestaande id (eerst `201`).
- Alleen admin en begeleider kunnen transcripties lezen (`GET /v1/clients/{id}/transcripts`, `GET /v1/transcripts/{id}`); elke keer lezen komt in het auditlog. De trendomgeving en AI-prompts gebruiken ze nooit (de database laat ze daar ook niet zien).
- Bewaartermijn per organisatie: `transcript_bewaartermijn_dagen` (standaard 30, hooguit 90). Daarna verwijdert de cloud ze automatisch.
- Niet via Bluetooth: transcripties gaan alleen rechtstreeks over HTTPS.

## 7. Live-opdrachten en status

### 7.1 Opdrachten

Een medewerker geeft een opdracht met `POST /v1/devices/{id}/commands`. De cloud maakt een kortlevend, ondertekend opdrachttoken (domein `slingbag/command/v1`, standaard 60 seconden geldig):

```json
{"args": {"stap": -10}, "cmd_id": "c0ffee00-1111-4222-8333-444455556666", "command": "volume",
 "device_id": "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c", "expires_at": "2026-11-30T09:21:00Z",
 "issued_at": "2026-11-30T09:20:00Z", "key_id": "cloud-test-1", "signature": "pwVzg3QC…"}
```

| `command` | `args` | Doet op de Pi hetzelfde als |
|---|---|---|
| `volume` | `{"volume": 0–100}` of `{"stap": -100…100}` (precies één) | `POST /api/acties/volume` |
| `hulp_begeleider` | `{"soort": "aanwijzing" \| "voorgedaan" \| "overgenomen"}` | `POST /api/acties/begeleiderhulp` |
| `profiel` | `{"profiel": "<profiel-id>"}` | `POST /api/acties/profiel` |
| `uitnodigen` | `{"activiteit": "<activiteit-id>"}` | `POST /api/acties/uitnodigen` |
| `stop` | `{}` | `POST /api/acties/stop` |

Bezorging: is het apparaat via de WebSocket verbonden, dan stuurt de cloud `{"t":"command","command":{…token…}}` en is het antwoord `delivery: "websocket"`. Anders is het antwoord `delivery: "relay_nodig"` en kan de web-app het token via Bluetooth naar de opdracht-karakteristiek schrijven. Hetzelfde token mag via beide wegen aankomen; de Pi voert het één keer uit.

De Pi controleert:

1. Handtekening en `key_id` (vertrouwde lijst), `device_id` is het eigen apparaat.
2. Geldigheid: `issued_at − 120 s ≤ nu ≤ expires_at + 120 s`. Is de klok van de Pi niet gesynchroniseerd (geen NTP sinds de start, de Pi 3B heeft geen klokbatterij), dan accepteert hij het token alleen als `issued_at` niet ouder is dan de nieuwste `issued_at` die hij eerder zag (van een pakket of opdracht) min 10 minuten.
3. **Herhaling:** een `cmd_id` die in de afgelopen 30 minuten al is gezien, wordt niet nog eens uitgevoerd maar krijgt hetzelfde antwoord.
4. De argumenten zijn geldig in de huidige toestand (bijvoorbeeld bestaand profiel).

Daarna meldt de Pi het resultaat met een **ondertekend rapport** ([7.4](#74-apparaatrapport)) van soort `command_ack`, met als `body` `{"cmd_id":"…","result":"ok"|"fout"|"verlopen"|"geweigerd","message":"…"}`: via de WebSocket als `{"t":"report","report":{…}}`, of via de status-karakteristiek (de telefoon geeft het rapport ongewijzigd door met `POST /v1/relay/devices/{id}/command-acks`). Een bevestiging zonder geldige handtekening telt niet. Alleen de eerste bevestiging per `cmd_id` telt.

Een opdracht `volume` past in de cloud ook het volume van de cliënt aan (`clients.volume`; bij `stap` opgeteld bij het laatst gemelde volume, begrensd op 0–100), zodat het volgende instellingenpakket het nieuwe volume houdt.

### 7.2 Status

```json
{"t": "status", "ts": "2026-11-30T10:31:02+01:00", "toestand": "begeleiding", "activiteit": "koffie",
 "stap": 2, "stappen": 4, "sessie": "s-8f2a", "profiel": "standaard", "volume": 60, "lamp": "aan",
 "fout": null, "hulp_fase": null, "speaker_verbonden": true, "software": "0.6.0",
 "settings_version": 42, "waarschuwingen": []}
```

De velden volgen `/api/status` van de Pi (`snapshot()` in `interaction.py`). Geen namen, geen inhoud van gesprekken. De Pi stuurt een status bij elke toestandswijziging en anders elke 60 seconden, als **ondertekend rapport** ([7.4](#74-apparaatrapport)) van soort `status` met dit object als `body`: via de WebSocket als `{"t":"report","report":{…}}`. Via Bluetooth geeft de telefoon hetzelfde rapport ongewijzigd door met `POST /v1/relay/devices/{id}/status`. Een status zonder geldige handtekening, of met een `ts` (van het rapport) die ouder is dan die van de laatst bewaarde status, bewaart de cloud niet. Een `ts` die meer dan 5 minuten voorloopt op de klok van de server weigert de cloud ook (`422`, over de WebSocket een `fout`): anders zou één status uit de toekomst elke latere, echte status als verouderd laten weigeren.

### 7.3 WebSocket

- Apparaat: `GET /v1/device/ws`, subprotocol `slingbag.v1`, header `Authorization: Bearer sbd1.…`.
- Medewerkers (browser): `GET /v1/live/ws`, subprotocollen `slingbag.v1` en `bearer.<token>` (een browser kan geen Authorization-header meesturen).
- Elk bericht is één JSON-object met veld `t`:

| `t` | Richting | Inhoud |
|---|---|---|
| `command` | cloud → apparaat | `command`: opdrachttoken |
| `settings_available` | cloud → apparaat | `version` |
| `report` | apparaat → cloud | `report`: ondertekend rapport (7.4) van soort `status` (7.2) of `command_ack` (7.1) |
| `ping` / `pong` | beide | `ts`; het apparaat pingt elke 25 s, de cloud sluit na 75 s stilte |
| `device_status` | cloud → medewerker | `device_id`, `online`, `status` |
| `command_result` | cloud → medewerker | `device_id`, `cmd_id`, `result`, `message` |

- De oude, onondertekende berichten `{"t":"status",…}` en `{"t":"ack",…}` weigert de cloud met `{"t":"fout",…}`. (Met een veld `report` erin worden ze als rapport behandeld.) Het resultaat van een pakket (`settings_result`) gaat niet over de WebSocket maar naar `POST /v1/device/settings/ack`.
- Opnieuw verbinden: na 1 s, 2 s, 4 s … maximaal 60 s, met willekeur. Na het verbinden stuurt het apparaat meteen een status.
- Meer API-instanties: een instantie die een opdracht maakt, doet `NOTIFY slingbag_live` met alleen id's (`{"org_id","device_id","cmd_id"}`); de instantie met de WebSocket van dat apparaat leest het token uit `device_commands` en stuurt het door.

### 7.4 Apparaatrapport

Alles wat de Pi aan de cloud meldt over een pakket, een opdracht of zijn status, is door het apparaat ondertekend. Zo kan een telefoon die het via Bluetooth doorgeeft, niets aanpassen of verzinnen. Een rapport heeft precies deze velden:

```json
{"device_id": "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c",
 "kind": "settings_result",
 "body": {"errors": [], "result": "toegepast", "version": 42},
 "ts": "2026-11-30T09:16:05Z",
 "signature": "…"}
```

| Veld | Inhoud |
|---|---|
| `device_id` | het eigen apparaat |
| `kind` | `settings_result` (body zoals in 5.2), `command_ack` (body zoals in 7.1) of `status` (body zoals in 7.2) |
| `body` | een JSON-object, passend bij `kind` |
| `ts` | tijdstip van het rapport, UTC, hele seconden, met `Z` |
| `signature` | domein `slingbag/device-report/v1`, met de apparaatsleutel, over de canonieke JSON van het rapport zonder `signature` (net als een gebeurtenissenbatch) |

Andere velden op het hoogste niveau weigert de cloud. Onbekende velden in `body` vallen wel onder de handtekening maar worden genegeerd.

| Route | Rapport |
|---|---|
| `POST /v1/device/settings/ack` (apparaattoken) | `settings_result` |
| WebSocket `{"t":"report","report":{…}}` | `status`, `command_ack` |
| `POST /v1/relay/devices/{id}/settings-ack` | `settings_result` |
| `POST /v1/relay/devices/{id}/command-acks` | `command_ack` |
| `POST /v1/relay/devices/{id}/status` | `status` |

Op alle routes mag het rapport los komen of in een envelop met een veld `report` (bijvoorbeeld de Bluetooth-notify `{"t":"status","report":{…}}`, die de telefoon ongewijzigd doorstuurt). De cloud controleert: het apparaat bestaat in de organisatie en is niet ontkoppeld (anders `404` of `409`), de handtekening klopt met de geregistreerde sleutel, `device_id` is het apparaat van de route en `kind` hoort bij de route (anders `400`). Een voorbeeld staat in de testvector `device_report`.

## 8. Bluetooth LE

### 8.1 Rollen en wanneer

- De Pi is een BLE-**peripheral** met een GATT-server (BlueZ, D-Bus). De web-app op de telefoon is de **central** (Web Bluetooth).
- Web Bluetooth werkt in Chrome en Edge op Android en desktop. **iPhone (Safari) heeft geen Web Bluetooth**; zie [8.7](#87-iphone-hotspot-als-terugval).
- De Pi adverteert de service altijd zolang hij aan staat, met de naam `Slingbag-XXXX` (laatste 4 tekens van de vingerafdruk van de apparaatsleutel), zodat een begeleider de juiste slingbag kiest.
- Op de Pi 3B delen wifi en Bluetooth één antenne; ook de Bluetoothspeaker gebruikt Bluetooth. De GATT-server moet daarom zuinig zijn (alleen verkeer als de telefoon erom vraagt).

### 8.2 Service en karakteristieken

Basis-UUID: `a186xxxx-36e7-4e53-939e-db90c121a38f`.

| Naam | UUID | Eigenschappen | Inhoud (JSON, in frames) |
|---|---|---|---|
| Service | `a1860001-36e7-4e53-939e-db90c121a38f` | primary | — |
| info | `a1860002-36e7-4e53-939e-db90c121a38f` | read | `{"protocol":1,"device_id":"…"\|null,"gekoppeld":true,"koppelmodus":false,"max_chunk":180,"software":"0.6.0"}` |
| status | `a1860003-36e7-4e53-939e-db90c121a38f` | read, notify | lezen: laatste status (7.2); notify: `status`, `ack`, `settings_result`, `setup`, `fout` |
| opdracht | `a1860004-36e7-4e53-939e-db90c121a38f` | write (met antwoord), encrypted | opdrachttoken (7.1) |
| instellingen | `a1860005-36e7-4e53-939e-db90c121a38f` | write (met antwoord), encrypted | instellingenpakket (5.1) |
| instellingenversie | `a1860006-36e7-4e53-939e-db90c121a38f` | read | `{"device_id":"…","version":42}` |
| logboek | `a1860007-36e7-4e53-939e-db90c121a38f` | write, read, encrypted | schrijven: verzoek met cursor; lezen: ondertekende gebeurtenissenbatch (6.1) |
| setup | `a1860008-36e7-4e53-939e-db90c121a38f` | write (met antwoord), encrypted | alleen in koppelmodus: wifi en koppelcode |

"Encrypted" betekent dat BlueZ de karakteristiek met `encrypt-write`/`encrypt-read` aanbiedt: de verbinding moet versleuteld zijn (LE Secure Connections). De telefoon koppelt dan eenmalig via het systeemvenster ("Just Works"). Dat beschermt tegen meeluisteren, niet tegen een actieve aanvaller in de buurt; daarom zijn opdrachten en instellingen ondertekend, is het logboek afgeschermd met een relaytoken en werkt setup alleen in koppelmodus.

### 8.3 Frames

Elke waarde die over een karakteristiek gaat (schrijven, lezen of notify) is één **frame**:

```
byte 0–1  msg_id   uint16, big-endian  — kiest de afzender, per bericht ophogen (wrap na 65535)
byte 2–3  index    uint16, big-endian  — 0 … total−1
byte 4–5  total    uint16, big-endian  — aantal frames van dit bericht (≥ 1; 0 = "geen bericht")
byte 6…   data     een stuk van de UTF-8-JSON van het bericht
```

- Een bericht wordt in stukken van hooguit `chunk` bytes geknipt en in volgorde verstuurd; ook een kort bericht is één frame (`total = 1`).
- De ontvanger plakt de stukken per `msg_id` aan elkaar en parseert pas als alle `total` frames binnen zijn. Een frame met een onverwachte `index` of een nieuw `msg_id` midden in een bericht: het oude bericht vervalt.
- Een onvolledig bericht vervalt na 30 seconden. Een bericht mag hooguit 256 KiB zijn (instellingen) en 16 KiB voor de andere karakteristieken.
- Fouten meldt de Pi met een notify op status: `{"t":"fout","msg_id":7,"code":"te_groot"|"ongeldig"|"niet_toegestaan"|"verlopen","message":"…"}`.

### 8.4 MTU en stukgrootte

- Een GATT-waarde kan bij schrijven en notify hooguit `ATT_MTU − 3` bytes zijn. Met 6 bytes kop is de ruimte voor data dus `ATT_MTU − 9`.
- Web Bluetooth laat de MTU niet zien. Daarom zet de Pi de stukgrootte in `info.max_chunk`: `onderhandelde MTU − 9` (BlueZ geeft de MTU mee bij `AcquireWrite`/`AcquireNotify`), begrensd op 500. Chrome op Android onderhandelt meestal 517 (dus 500 bytes data).
- De telefoon gebruikt `chunk = info.max_chunk`. Mislukt een schrijfactie toch, dan valt hij terug op 14 bytes (MTU 23, het minimum) en meldt dat in de app.
- De telefoon schrijft altijd **met antwoord** (`writeValueWithResponse`) en wacht per frame op bevestiging. Dat is langzamer maar houdt de volgorde vast en voorkomt dat de buffer van de Pi overloopt.
- Notifies stuurt de Pi met dezelfde stukgrootte, met minstens 10 ms tussen frames.

### 8.5 Wat er per karakteristiek gebeurt

**Doorgeven alleen door admin en begeleider.** Alle relay-routes (`/v1/relay/…`) en het relaytoken vragen de rol `admin` of `begeleider`; een medewerker met `alleen_lezen` krijgt `403`.

**Instellingen.** De telefoon leest eerst `instellingenversie`. Is de versie in de cloud hoger, dan schrijft hij het pakket uit `GET /v1/devices/{id}/settings/latest` in frames naar `instellingen`. De Pi controleert en past toe zoals in [5.2](#52-ophalen-en-toepassen) en stuurt een notify `{"t":"settings_result","report":{…}}` met een ondertekend rapport ([7.4](#74-apparaatrapport)). De telefoon geeft dat ongewijzigd door met `POST /v1/relay/devices/{id}/settings-ack`.

**Opdracht.** De telefoon schrijft het token uit `CommandIssued` (bij `delivery: "relay_nodig"`). Antwoord als notify `{"t":"ack","report":{…}}` met een ondertekend rapport `command_ack`.

**Logboek (lezen met cursor).**

1. De telefoon vraagt een relaytoken aan de cloud: `POST /v1/devices/{id}/relay-token` (domein `slingbag/relay/v1`, scope `log`, 5 minuten geldig).
2. Hij schrijft naar `logboek`: `{"after_seq": 100, "max": 200, "relay_token": { …token… }, "ack": { …bevestiging… }}`. `after_seq` is de `ack_seq` uit de cloud (of 0) en bepaalt alleen welke gebeurtenissen de Pi klaarzet. `ack` is de ondertekende bevestiging uit het vorige antwoord van de cloud ([6.2](#62-idempotent-en-betrouwbaar)), ongewijzigd doorgegeven; bij de eerste ronde ontbreekt hij.
3. De Pi controleert het token. Zit er een `ack` bij, dan controleert hij die zoals in 6.2 en haalt hij pas daarna alles t/m die `ack_seq` uit de outbox; een ongeldige `ack` geeft een fout en verandert niets. Daarna maakt hij een **ondertekende** batch (6.1, 6.3) met gebeurtenissen met `seq > after_seq` (hooguit `max` en 16 KiB) en zet die klaar.
4. De telefoon leest `logboek` herhaaldelijk; elke leesactie geeft het volgende frame. Na het laatste frame geeft een leesactie een frame met `total = 0`. Zijn er geen nieuwe gebeurtenissen, dan bevat de batch `"events": []`.
5. De telefoon stuurt de batch ongewijzigd naar `POST /v1/relay/devices/{id}/events`, krijgt `ack_seq` en de ondertekende `ack` terug en herhaalt vanaf stap 2 met die cursor en die `ack` tot de batch leeg is. Bevestigde gebeurtenissen haalt de Pi pas uit zijn outbox als hij de ondertekende `ack` bij een volgend verzoek krijgt, of als hij ze later zelf rechtstreeks bevestigd krijgt. Een telefoon met een relaytoken die niets aflevert, kan de outbox dus niet leegmaken: een hogere `ack_seq` verzinnen breekt de handtekening.

**Status.** De telefoon abonneert zich op notify van `status` en geeft elke `status` (een ondertekend rapport, `{"t":"status","report":{…}}`) ongewijzigd door met `POST /v1/relay/devices/{id}/status` (hooguit één per 10 seconden). Het lezen van de status-karakteristiek zelf blijft vrij; het logboek en de samenvattingen lezen kan alleen met een relaytoken.

**Setup (eerste installatie).** Alleen in **koppelmodus**. Die is er alleen in twee gevallen: een begeleider houdt op de slingbag geel en blauw samen 5 seconden vast (groen + rood blijft uitzetten), of de slingbag start voor de allereerste keer en is nog nooit gekoppeld geweest; dan is hij de eerste 10 minuten na die start in koppelmodus. Niet gekoppeld zijn is op zich **geen** koppelmodus meer: na ontkoppelen, of na een herstart buiten dat eerste venster, is het knopgebaar nodig. Koppelmodus stopt na 10 minuten (gemeten op de monotone klok, zodat een verspringende systeemklok hem niet verlengt) of na een gelukte koppeling. Dezelfde ene controle geldt voor Bluetooth, de hotspotpagina en de lokale app, ook voor ontkoppelen in de lokale app (`POST /api/cloud/ontkoppelen` geeft buiten koppelmodus `403`). Ontkoppelen vanuit de cloud (een medewerker trekt het apparaat in) werkt altijd; de slingbag merkt dat bij de volgende synchronisatie en ruimt daarna zonder koppelmodus zijn eigen koppeling op als iemand op ontkoppelen drukt.

1. De telefoon schrijft `{"t":"setup","wifi":{"ssid":"Thuis","password":"…"},"claim_code":"K7QM-4R9X"}`. Beide velden zijn optioneel (`null`), bijvoorbeeld alleen wifi wijzigen.
2. De Pi meldt de voortgang met notifies `{"t":"setup","stage":"wifi_verbinden"|"wifi_ok"|"wifi_fout"|"koppelen"|"gekoppeld"|"koppelen_fout"|"claim_relay","message":"…"}`.
3. Heeft de Pi internet, dan doet hij het koppelverzoek (3.2) zelf. Lukt dat niet, dan stuurt hij `{"t":"setup","stage":"claim_relay","claim":{…koppelverzoek…}}`; de telefoon post dat naar `POST /v1/pairing/claim` en schrijft het antwoord terug als `{"t":"claim_result","result":{…PairingClaimResult…}}`. De Pi neemt alleen cloudsleutels over die in zijn vertrouwde lijst staan.

Het wifiwachtwoord gaat alleen over de versleutelde verbinding, wordt alleen in NetworkManager opgeslagen en komt nooit in een log of notify.

### 8.6 Hoe de web-app doorgeeft (samenvatting)

| Van → naar | Bericht | Cloudroute |
|---|---|---|
| cloud → Pi | instellingenpakket | `GET /v1/devices/{id}/settings/latest` → schrijven `instellingen` |
| Pi → cloud | bevestiging pakket | notify `settings_result` (ondertekend rapport) → `POST /v1/relay/devices/{id}/settings-ack` |
| cloud → Pi | opdrachttoken | `POST /v1/devices/{id}/commands` → schrijven `opdracht` |
| Pi → cloud | bevestiging opdracht | notify `ack` (ondertekend rapport) → `POST /v1/relay/devices/{id}/command-acks` |
| Pi → cloud | gebeurtenissen | `POST /v1/devices/{id}/relay-token`, schrijven + lezen `logboek` → `POST /v1/relay/devices/{id}/events` |
| Pi → cloud | status | notify `status` (ondertekend rapport) → `POST /v1/relay/devices/{id}/status` |
| telefoon → Pi → cloud | setup en koppelen | schrijven `setup`, eventueel `POST /v1/pairing/claim` |

De telefoon moet zelf internet hebben en ingelogd zijn om door te geven; zonder internet kan hij niets aan de cloud doorgeven. Voor directe bediening zonder internet blijft de bestaande lokale app van de Pi bestaan (`http://slingbag.local` of de hotspot).

### 8.7 iPhone: hotspot als terugval

Op een iPhone werkt Web Bluetooth niet. Daar loopt alles via de cloud zodra de Pi thuiswifi heeft. Voor de **eerste installatie** gebruikt de iPhone het bestaande wifinetwerk **Slingbag** van de Pi (actief als er geen bekend netwerk is):

1. Verbind de iPhone met `Slingbag` (wachtwoord `slingbag-demo`) en open `http://10.42.0.1/koppelen`.
2. Die lokale pagina van de Pi stuurt **hetzelfde setupbericht** als bij Bluetooth naar `POST http://10.42.0.1/api/cloud/setup` en toont dezelfde voortgang (`GET /api/cloud/setup` geeft de laatste `setup`-melding).
3. Zodra de Pi met de thuiswifi verbonden en gekoppeld is, verdwijnt de hotspot en gaat de iPhone terug naar de web-app in de cloud.

Koppelen via de hotspot kan alleen in koppelmodus, net als via Bluetooth. Bij een nieuwe slingbag is dat het venster van 10 minuten na de allereerste start; daarna het knopgebaar.

## 9. Versies van het protocol

- `protocol` in `info` en het `/v1` in de routes geven de hoofdversie. Nieuwe optionele velden mogen erbij zonder nieuwe versie; ontvangers negeren onbekende velden, **behalve** in ondertekende berichten: daar telt elk veld mee in de handtekening, dus een ontvanger bewaart het bericht ongewijzigd.
- Een wijziging in de canonieke regels of de domeinen is een nieuwe hoofdversie (`…/v2`).
- Na elke wijziging in `internal/signing`: `make testvectors` en de Python-tests op de Pi tegen het nieuwe bestand draaien.

## 10. Testvectoren

`docs/protocol-testvectors.json` bevat:

- `keys`: testsleutels uit vaste seeds (cloud `000102…1f`, apparaat `1f1e…00`) met publieke sleutel en vingerafdruk. **Nooit in productie gebruiken.**
- `canonical_json`: invoer met verwachte canonieke tekst, of `"error": true` als de invoer geweigerd moet worden.
- Per bericht (`settings_package`, `command_token`, `pairing_claim`, `event_batch`, `event_ack`, `relay_token`, `device_report` en `device_challenge.challenge`): `message` (het ondertekende bericht), `unsigned_canonical`, `signing_input_hex` en `signature`. `device_report` is een rapport `settings_result` zoals over HTTPS (body zonder `t`), ondertekend met de apparaatsleutel.
- `device_reports`: de drie soorten rapport (`command_ack`, `settings_result`, `status`) precies zoals de Pi ze maakt, met het bericht inclusief `t` als body (zoals via bluetooth en de WebSocket). De Python-tests van de Pi rekenen deze rapporten na met hun eigen canonicalizer en sleutel.
- `device_challenge.response`: het antwoord van het apparaat met `device_signed_canonical` en `device_signing_input_hex`.
- `device_token`: het token met zijn canonieke claims en een tijdstip `verify_at` waarop het geldig is.

Ed25519 is deterministisch: dezelfde sleutel en invoer geven altijd dezelfde handtekening. Een implementatie is goed als ze voor elke vector dezelfde `signing_input_hex` maakt en dezelfde `signature` oplevert (of minstens accepteert).
