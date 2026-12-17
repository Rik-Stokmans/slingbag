# Slingbag

[![tests](https://github.com/Rik-Stokmans/slingbag/actions/workflows/tests.yml/badge.svg?branch=testing)](https://github.com/Rik-Stokmans/slingbag/actions/workflows/tests.yml)
[![release](https://img.shields.io/github/v/release/Rik-Stokmans/slingbag?label=release)](https://github.com/Rik-Stokmans/slingbag/releases/latest)

Software voor het slingbag-prototype: een activiteitenhulp met hulpknop voor mensen met dementie. De slingbag nodigt op vaste momenten uit tot een dagelijkse activiteit, zoals koffiezetten, en begeleidt die stap voor stap met gesproken aanwijzingen. De gebruiker antwoordt met vier gekleurde knoppen. De begeleider stelt alles in via een web-app op de telefoon die de Pi zelf aanbiedt.

Daarnaast is de blauwe knop een **hulpknop**: in rust start hij een gesproken gesprek met een AI-assistent die rekening houdt met dementie, onthoudt wat belangrijk is en zo nodig de begeleider inschakelt (zie [Hulpknop met AI](#hulpknop-met-ai)).

Het prototype draait op een Raspberry Pi 3B met een breadboard, vier knoppen, een statuslampje en een speaker: een actieve speaker op de 3,5mm-uitgang of een bluetoothspeaker. De spraak is offline (Piper, Nederlandse stemmen) en kan per tekst vervangen worden door een eigen opname. Dit is een studentenproject van Fontys Hogescholen.

**Nieuwste versie:** [laatste release](https://github.com/Rik-Stokmans/slingbag/releases/latest)

## Snel installeren

Op een Raspberry Pi 3B met Raspberry Pi OS Lite (64-bit) en internet (zie [SD-kaart voorbereiden](#eerste-keer-sd-kaart-voorbereiden)):

```sh
ssh rik@slingbag.local
curl -fsSL https://github.com/Rik-Stokmans/slingbag/releases/latest/download/install.sh | bash
```

Hetzelfde commando werkt de software later bij naar de nieuwste release.

## Mappen en C4-componenten

| Pad | C4-component | Requirements |
| --- | --- | --- |
| `slingbag/service.py` | Slingbag-service: gebeurtenislus die alles verbindt | TR-01, TR-05 |
| `slingbag/interaction.py` | Interactiecontroller (toestandsmachine) | FR-02–FR-06, FR-09, TR-05 |
| `slingbag/scheduler.py` | Planner | FR-02, TR-06 |
| `slingbag/hardware.py` | Knoppen- en lampadapter (GPIO) | TR-04 |
| `slingbag/audio.py` | Audiospeler (ALSA, 3,5mm of bluetooth) | FR-01, FR-06, TR-03 |
| `slingbag/bluetooth.py` | Bluetoothspeaker: koppelen, verbinding bewaken, doorlopende geluidsstroom | FR-01, TR-03 |
| `slingbag/speech.py` | Spraakbibliotheek (Piper + eigen opnames) | FR-01, FR-07, TR-02 |
| `slingbag/config.py` | Instellingenopslag en controle | FR-07, FR-09, TR-07, TR-10 |
| `slingbag/logbook.py` | Interactielogboek (CSV) | testen per requirement |
| `slingbag/api.py` | Web-API (HTTP/JSON) | FR-07, TR-07 |
| `slingbag/assistent.py` | Hulpknop-assistent: gespreksverloop, knoppen, tools, terugval naar een mens | hulpknop |
| `slingbag/prompts.py` | Systeemprompt (dementie, veiligheid, escalatie), tools en geheugenprompt | hulpknop |
| `slingbag/openrouter.py` | AI-koppeling: spraak naar tekst, gesprek, tekst naar spraak; alleen aanbieders zonder opslag | hulpknop |
| `slingbag/microfoon.py` | USB-microfoon en eindedetectie (wanneer is de gebruiker klaar met praten) | hulpknop |
| `slingbag/stem.py` | Stem van de assistent (zin voor zin) en geluidjes | hulpknop |
| `slingbag/opvulzinnen.py` | Korte opvulzinnen terwijl het antwoord onderweg is ("Even nadenken.") | hulpknop |
| `slingbag/kosten.py` | Kosten en snelheid per AI-aanroep, met dagtotalen voor de app | hulpknop |
| `slingbag/geheugen.py` | Herinneringen, hulpvragen, gespreksamenvattingen en optionele gesprekken, alleen op de Pi | hulpknop |
| `slingbag/begeleider.py` | Bereikbaarheid van de begeleider en optionele pushmelding | hulpknop |
| `slingbag/cloud/` | Koppeling met het cloudplatform: apparaatsleutel, koppelen, instellingenpakketten, outbox, live-opdrachten (WebSocket), Bluetooth via de telefoon en de AI-gateway (zie [Cloudkoppeling](#cloudkoppeling-060)) | platform |
| `slingbag/cloud_keys.json` | Publieke cloudsleutels en API-adressen die deze softwareversie vertrouwt | platform |
| `docs/` | Syncprotocol tussen slingbag en cloud, met testvectoren voor Go en Python, en de [rooktest](docs/e2e-rooktest.md) van het hele platform | platform |
| `cloud/`, `infra/` | Cloudplatform voor zorgorganisaties (Go-API, web-app, rooktest) en de hosting: nu om te testen op de Mac mini thuis (`cloud/deploy/macmini/`), later Azure als Bicep, nog niet uitgerold (zie [`cloud/README.md`](cloud/README.md)) | platform |
| `web/` | Begeleidersapp (web-app voor de telefoon), plus `koppelen.html` voor de eerste installatie via de hotspot | FR-07 |
| `vendor/` | Piper-engine (Linux arm64) en drie Nederlandse stemmen; niet in de repository, `deploy/download-vendor.sh` haalt ze op en controleert ze met `SHA256SUMS` | FR-01, FR-08 |
| `install.sh` | Installatie vanaf de nieuwste release | — |
| `deploy/` | Installatie op de Pi, deployscript voor ontwikkelen, downloadscript voor de stemmen | — |
| `tests/` | Tests per requirement | — |
| `evals/` | Evaluatie van de hulpknop: 30 scenario's, regels en een vergelijking van twee modellen (zie `evals/README.md`) | hulpknop |

## Wat heb je nodig (ISSD)

| Onderdeel | Aantal | Opmerking |
| --- | --- | --- |
| Raspberry Pi 3B + microSD (≥ 16 GB) | 1 | al aanwezig |
| USB-microSD-kaartlezer | 1 | als je computer geen SD-slot heeft |
| Voeding 5 V / 2,5 A met micro-USB | 1 | officiële Pi 3-voeding; powerbank ≥ 2,4 A voor draagbaar gebruik |
| Breadboard (830 of 400 gaatjes) | 1 | |
| Drukknop (tactile switch 6×6 of 12×12 mm) | 4 | liefst met kapjes groen, geel, blauw en rood; anders gekleurde stickers |
| LED 5 mm (wit of geel) | 1 | statuslampje |
| Weerstand 330 Ω (220–470 Ω mag) | 1 | voor de LED; de knoppen hebben geen weerstand nodig |
| Jumperdraden male-female | 6 | van de Pi-header naar het breadboard |
| Jumperdraden male-male | ±8 | op het breadboard |
| Actieve speaker met 3,5mm-jack **of** bluetoothspeaker | 1 | 3,5mm: met eigen versterker, gevoed via USB of eigen accu (een aux-speakerset werkt ook). Bluetooth: bijvoorbeeld een JBL Go 4; koppelen via de app |
| USB-microfoon | 1 | voor de hulpknop; de Pi 3B heeft zelf geen microfooningang |
| Ethernetkabel (RJ45) | 1 | alleen nodig als de Pi niet via wifi bereikbaar is |

## Aansluiten

Zet de Pi **uit** voordat je iets aansluit. Pinnummers zijn de fysieke pinnen op de 40-pins header (pin 1 is het vierkante soldeereilandje, aan de kant van de microSD-kaart).

| Onderdeel | GPIO (BCM) | Fysieke pin | Naar |
| --- | --- | --- | --- |
| Knop groen (ja / volgende) | GPIO17 | 11 | andere poot knop → GND-rail |
| Knop geel (later / herhaal) | GPIO27 | 13 | andere poot knop → GND-rail |
| Knop blauw (hulp / pauze) | GPIO22 | 15 | andere poot knop → GND-rail |
| Knop rood (nee / stop) | GPIO23 | 16 | andere poot knop → GND-rail |
| Statuslampje | GPIO24 | 18 | 330 Ω → lange poot LED (anode); korte poot (kathode) → GND-rail |
| GND | — | 9 (of 6, 14, 20) | blauwe min-rail van het breadboard |
| Speaker | — | 3,5mm-jack of bluetooth | aux-kabel (speaker heeft eigen voeding) of draadloos, zie [Bluetoothspeaker](#bluetoothspeaker) |
| Microfoon | — | USB-poort | wordt vanzelf gevonden (eerste opname-ingang) |

Plaats elke knop over de middengleuf van het breadboard en gebruik twee **diagonaal tegenover elkaar liggende** pootjes. Dan zit je altijd over het schakelende contact. De software zet de interne pull-up aan: de pin staat hoog tot de knop hem met GND verbindt.

## Eerste keer: SD-kaart voorbereiden

1. Installeer [Raspberry Pi Imager](https://www.raspberrypi.com/software/) (macOS: `brew install --cask raspberry-pi-imager`).
2. Kies **Raspberry Pi 3**, **Raspberry Pi OS Lite (64-bit)** en de microSD-kaart (via de kaartlezer).
3. Stel bij *OS-aanpassingen* in:
   - hostnaam `slingbag`
   - gebruiker `rik` met een eigen wachtwoord
   - wifi: je thuisnetwerk, land **NL** (nodig voor internet bij het installeren)
   - tijdzone `Europe/Amsterdam`
   - **SSH aan**, *alleen publieke sleutel*: de sleutel van je computer (`~/.ssh/id_ed25519.pub`) wordt automatisch voorgesteld
4. Schrijf de kaart, steek hem in de Pi en sluit de voeding aan. Na de eerste opstart (±2 minuten) is de Pi in je wifinetwerk bereikbaar als `slingbag.local`. Daarna volg je [Snel installeren](#snel-installeren).

## Installeren of bijwerken

**Vanaf de nieuwste release** (aanbevolen): voer op de Pi het commando uit [Snel installeren](#snel-installeren) uit.

**Vanaf een werkkopie** (voor ontwikkelen): vanaf je computer kopieert `deploy/deploy.sh` de lokale bestanden naar de Pi en installeert ze.

```sh
./deploy/deploy.sh                       # standaard rik@slingbag.local
PI=rik@192.168.1.50 ./deploy/deploy.sh   # ander adres
JUMP=rik@laptop ./deploy/deploy.sh       # via een laptop waar de Pi met een kabel aan hangt
```

Is de Pi niet via wifi bereikbaar, verbind hem dan met een Ethernetkabel met de router of rechtstreeks met je computer en controleer de verbinding met `ping slingbag.local`.

Beide manieren voeren `deploy/install-pi.sh` uit. Dat installeert de pakketten (Flask, gpiozero, ALSA, ffmpeg), haalt Piper en de stemmen op, maakt de systemd-service `slingbag` en een terugval-wifinetwerk aan. Dat laatste is alleen actief als er geen bekend netwerk in de buurt is: **Slingbag**, wachtwoord `slingbag-demo`. De eerste keer duurt dit ongeveer 10 minuten; bijwerken daarna ongeveer een minuut.

## De app gebruiken

- Thuis: open `http://slingbag.local` op een telefoon in hetzelfde wifinetwerk.
- Onderweg/demo: verbind de telefoon met het wifinetwerk **Slingbag** en open `http://10.42.0.1`.
- Zet de pagina via *Deel → Zet op beginscherm* (iPhone) of *Toevoegen aan startscherm* (Android) op het beginscherm.
- Eigen opname: neem eerst op met *Dictafoon*/*Recorder* en kies het bestand via **🎙 Opname**. Opnemen in de browser zelf vereist HTTPS en werkt daarom niet in dit lokale netwerk.
- De app zet de klok van de Pi gelijk met de telefoon als die meer dan een minuut afwijkt (de Pi 3B heeft geen klokbatterij).
- Uitzetten: knop in de app, of groen + rood samen 5 seconden vasthouden. Wacht 20 seconden voordat je de stroom loskoppelt.

## Afstemmen per gebruiker en tijdens een sessie (0.5.0)

Na de eerste gebruikerstest (koffiezetten, vier deelnemers) zijn deze functies toegevoegd:

| Functie | Waar | Werking |
|---|---|---|
| Gebruikersprofielen | *Instellingen → Gebruikers*, kiezen op *Nu* | Per gebruiker: spreeksnelheid van de stappen (0,7–1,3×), wachten op antwoord, knopuitleg aan/uit en korte stappen. Spraak voor alle profielen wordt vooraf gemaakt; het actieve profiel eerst. Het logboek bewaart alleen de code (`standaard`, `p2` …), geen naam. |
| Korte stappen | *Activiteiten*, veld onder elke stap | Dezelfde stap met minder woorden, bijvoorbeeld *Kopje pakken.* Alleen gebruikt als het profiel *korte stappen* aan heeft en de korte versie is ingevuld. |
| Knopuitleg op verzoek | knoppen | Twee keer achter elkaar geel herhaalt de aanwijzing met de uitleg van alleen de knoppen die op dat moment iets doen. In rust legt geel meteen de knoppen uit. Bij de uitnodiging blijft geel *later*. |
| Volume tijdens een sessie | *Nu → Tijdens de sessie* | Zachter/harder in stappen van 10, direct hoorbaar en bewaard. |
| Hulp van een begeleider | *Nu → Ik heb geholpen* | *Iets gezegd*, *Voorgedaan* of *Overgenomen* komt als `hulp_begeleider` in het logboek, bij de huidige sessie en stap. |
| Statuslampje | *Instellingen → Geluid en stem* | *Normaal*, *Discreet* (zwak, knippert niet) of *Uit*. Geldt ook tijdens het hulpgesprek. |

Bij elke uitnodiging legt het logboek ook het profiel, het tempo, het volume en de uitgang (3,5mm of bluetooth) vast. Dat helpt bij het uitzoeken van geluidsproblemen zoals de echo uit de test. Bestaande instellingen worden bij het bijwerken automatisch omgezet: *knopuitleg* en *wachten op antwoord* komen in het profiel *Standaard*.

## Hulpknop sneller en goedkoper (0.5.1)

De hulpknop reageert sneller en kost minder, zonder in te leveren op kwaliteit of geheugen:

| Functie | Waar | Werking |
|---|---|---|
| Opvulzinnen | *Hulpknop → AI en privacy* | Duurt het antwoord langer dan 1,2 seconde, dan zegt de assistent in zijn eigen stem iets korts als *Even nadenken.*, *Ik kijk even in je planning.* of, als hij de begeleider waarschuwt, *Ik stuur een bericht naar Anna.* Hooguit één keer per beurt, nooit twee keer achter elkaar dezelfde zin, en daarna eventueel nog de zachte nadenktoon. De zinnen worden vooraf omgezet en bewaard zoals de andere vaste zinnen, horen niet bij het gesprek en komen als `opvulzin` in het logboek. Aan/uit en de wachttijd zijn instelbaar. |
| Spreekpauze per gebruiker | *Instellingen → Gebruikers* | Hoe lang de microfoon stilte afwacht voordat de beurt klaar is, nu per profiel. Leeg betekent: de waarde van de hulpknop. Bestaande profielen worden automatisch omgezet. |
| Cache opwarmen | *Geavanceerd* | Terwijl de begroeting klinkt, gaat de systeemprompt één keer zonder antwoord naar het model. Zo staat hij al in de cache en begint de eerste echte beurt sneller. Dit gebeurt op de achtergrond en houdt het gesprek nooit op. |
| Korte eerste zin | systeemprompt | Het model begint elk antwoord met een korte eerste zin van hooguit acht woorden, zodat de stem eerder kan beginnen. De richtlijnen voor dementie zijn verder ongewijzigd. |
| Geheugen na korte gesprekken | *AI en privacy* | Bij minder dan twee beurten van de gebruiker (instelbaar) is er geen AI-aanroep voor het geheugen. Het geheugen gebruikt een eigen model (*Model voor geheugen en samenvatting*, standaard Claude Sonnet 5.5). Het gespreksmodel blijft standaard Claude Sonnet 5.5; Claude Haiku 5.5 is te kiezen, met de opmerking dat de kwaliteit nog wordt geëvalueerd. |
| Kosten en snelheid | *Hulpknop → Kosten en snelheid* | Per AI-aanroep worden model, tokens, kosten volgens OpenRouter en de wachttijd (spraak naar tekst, eerste zin van het antwoord, stem) bewaard in `~/slingbag-data/hulp/kosten.jsonl`. De app toont dagtotalen. Alleen getallen, geen tekst. |
| Gespreksoverzichten | *Hulpknop → Gespreksoverzichten* | Dezelfde aanroep die het geheugen bijwerkt, levert ook een korte samenvatting: onderwerp, afloop, spoed, aantal beurten, hoe vaak iets niet werd verstaan en één zin zonder namen. Bekende namen en telefoonnummers worden er nog eens uit gehaald. De gesprekstekst zit er nooit in. Na een kort gesprek maakt de slingbag zelf een eenvoudige samenvatting. De overzichten staan in `~/slingbag-data/hulp/samenvattingen.json` en zijn voorbereid om later naar het zorgplatform te sturen. |
| Evaluatie | `evals/` | 30 scenario's (taakhulp, tijd, val en spoed, contact met de begeleider, medicijnen, verwarring, herhaalde vragen, activiteiten, Engels) om twee modellen te vergelijken. Toont eerst de geschatte kosten en verstuurt alleen iets met `--ja-ik-betaal`. In de nep-modus kost het niets. Een betaalde vergelijking is nog niet uitgevoerd. |

## Cloudkoppeling (0.6.0)

Vanaf 0.6.0 kan de slingbag gekoppeld worden aan het cloudplatform van een zorgorganisatie (map `cloud/` op de branch van het platform). Medewerkers stellen dan activiteiten, planning en profielen in de web-app van de organisatie in en de slingbag haalt ze zelf op. Zonder koppeling werkt alles precies zoals in 0.5; ook gekoppeld blijft de slingbag zelfstandig werken als het internet wegvalt. Hoe slingbag en cloud precies praten, staat in [`docs/protocol.md`](docs/protocol.md); de Python-kant is getest tegen [`docs/protocol-testvectors.json`](docs/protocol-testvectors.json), dezelfde vectoren die de Go-API maakt.

| Onderdeel | Bestand | Werking |
|---|---|---|
| Apparaatsleutel | `cloud/identity.py`, `cloud/ed25519.py` | Bij de eerste start maakt de slingbag een Ed25519-sleutelpaar. De privésleutel staat in `~/slingbag-data/geheim/apparaat.key` (alleen leesbaar voor de dienst). Ondertekenen gaat via `python3-cryptography`, anders PyNaCl, anders een eigen implementatie in Python (trager, maar zonder extra pakketten). |
| Vertrouwde cloudsleutels | `slingbag/cloud_keys.json` | De slingbag accepteert alleen instellingen en opdrachten die zijn ondertekend met een sleutel uit deze lijst. Er staat de sleutel in van de cloud op https://slingbag.rikstokmans.com (ook als enig vertrouwd API-adres); voor ontwikkelen start je de slingbag met `--cloud-ontwikkelsleutels` en een eigen sleutelbestand (zie *Ontwikkelen met de lokale API* hieronder). Via de lokale app of een instellingenpakket kan geen sleutel worden toegevoegd. Sleutels uit een koppelantwoord neemt de slingbag alleen over als ze al in de lijst staan. |
| Cloudflare Access | `cloud/toegang.py`, `/etc/slingbag/cloud-toegang.json` | Staat de cloud achter Cloudflare Access, dan stuurt de slingbag een servicetoken mee (alleen over https). Het token staat alleen op de Pi (`deploy/pi-cloud-toegang.sh`), nooit in de repository. Zie `docs/cloudflare-access.md`. |
| Koppelen | *Instellingen → Cloud*, `/koppelen`, Bluetooth | Een medewerker maakt in de web-app een koppelcode (`K7QM-4R9X`, 15 minuten geldig). Die vul je in op de kaart *Cloud*, op de koppelpagina van de hotspot of via Bluetooth. De slingbag bewijst met zijn sleutel wie hij is; daarna haalt hij steeds zelf een kortlevend apparaattoken op. Op elke route gelden dezelfde regels: alleen in koppelmodus, niet terwijl de slingbag al gekoppeld is (eerst ontkoppelen) en alleen met een cloudadres uit `slingbag/cloud_keys.json`. Een adres uit een koppelantwoord komt nooit op die lijst. |
| Instellingen | `cloud/sync.py` | Het pakket uit de cloud wordt eerst gecontroleerd (handtekening, eigen apparaat, hogere versie), dan samengevoegd met `config.json` en pas opgeslagen als de normale controle slaagt. Stem, speaker, eigen zinnen, pushmelding en de modelkeuzes blijven lokaal. Daarna wordt de spraak voorbereid, net als na opslaan in de app. Met de WebSocket komt een nieuw pakket meteen binnen, anders binnen 15 minuten. |
| Logboek naar de cloud | `cloud/store.py` | Elke logboekregel gaat ook in een outbox (SQLite) met een eigen volgnummer per apparaat. De slingbag verstuurt in batches en haalt pas iets uit de outbox als de cloud het met een eigen handtekening heeft bevestigd (ook als die bevestiging via de telefoon terugkomt; een telefoon kan de outbox dus niet leegmaken zonder af te leveren). Twee keer versturen is veilig. Zonder internet wacht hij met oplopende tussenpozen (2 seconden tot 5 minuten). Regels van vóór het koppelen gaan niet mee. De namen van de gebruiker en de begeleider worden uit elke toelichting gehaald voordat een regel de outbox in gaat; bij een opvulzin staat alleen de soort (bijvoorbeeld `bericht`), nooit de zin zelf. Weigert de cloud een regel (`422`), dan worden de batches kleiner tot die regel alleen gaat; na drie weigeringen gaat hij in een lokale quarantaine en komt er een lege vervanger op zijn plek, zodat de rest gewoon doorgaat. |
| Gespreksoverzichten | `cloud/protocol.py` | Per hulpknopgesprek gaat de korte samenvatting mee als gebeurtenis `gesprek_samenvatting` (onderwerp, afloop, spoed, beurten, niet verstaan, duur en één zin). Het model kiest onderwerp en afloop meteen uit de vaste waarden van het protocol (`orientatie`, `begeleider_ingeschakeld`, ...), dus er is geen omzettabel meer. Bekende namen worden "de gebruiker" en "de begeleider". Opnames en herinneringen blijven op de slingbag. *Gesynchroniseerd* wordt pas waar als de cloud de samenvatting heeft bevestigd. |
| Transcripties (alleen met toestemming) | `cloud/sync.py` | Standaard gaat er geen gesprekstekst naar de cloud. Alleen als een beheerder het in de cloud per cliënt aanzet, staat `transcripten_delen` in het instellingenpakket en zet de slingbag na elk gesprek het transcript klaar voor `POST /v1/device/transcripts`. Dat gaat nooit via het logboek, de outbox met gebeurtenissen of Bluetooth, en komt nooit in een log. De lokale app kan dit niet aanzetten. Gaat de toestemming uit, dan vervalt wat nog wachtte; wat een week niet weg kon, vervalt ook. |
| Live-opdrachten | `cloud/live.py` | Over een WebSocket kan een medewerker het volume aanpassen, hulp van een begeleider vastleggen, van profiel wisselen, uitnodigen en stoppen. Elke opdracht is ondertekend en kort geldig, en wordt hooguit één keer uitgevoerd, ook als hij via WebSocket én Bluetooth aankomt. De slingbag onthoudt uitgevoerde opdrachten op de monotone klok (de looptijd van het token plus een marge, minstens 30 minuten), zodat een verspringende klok niets uitmaakt. Zonder gesynchroniseerde klok weigert hij ook tokens die ouder zijn dan de oudste opdracht die hij nog onthoudt. De slingbag stuurt bij elke verandering een status (zonder namen of gespreksinhoud). Werkt alleen met het pakket `websockets` (11 of nieuwer). |
| Telefoon als Bluetooth-brug | `cloud/ble.py` | De slingbag adverteert als `Slingbag-XXXX`. De web-app op een Android-telefoon of computer (Chrome of Edge) kan instellingen, opdrachten en het logboek doorgeven als de wifi van de slingbag hapert. De telefoon is alleen een doorgeefluik: alles gaat door dezelfde controles als via internet. Wat de telefoon terugbrengt naar de cloud (pakketresultaat, opdrachtbevestiging en status) ondertekent de slingbag met zijn eigen sleutel (`{"device_id","kind","body","ts","signature"}`, domein `slingbag/device-report/v1`), zodat de telefoon niets kan verzinnen of aanpassen. Over de WebSocket (`{"t":"report","report":{…}}`) en bij de pakketbevestiging over HTTPS gaat hetzelfde ondertekende rapport mee. Werkt alleen op de Pi met het pakket `bless`; zonder dat pakket staat dit uit en meldt de app dat. |
| Eerste installatie | Bluetooth of `http://10.42.0.1/koppelen` | In de koppelmodus stuurt de telefoon de thuiswifi en de koppelcode. Een iPhone heeft geen Web Bluetooth en gebruikt daarom het netwerk *Slingbag* (wachtwoord `slingbag-demo`) en de koppelpagina. Koppelmodus staat 10 minuten aan na geel en blauw samen 5 seconden vasthouden, en bij een nieuwe slingbag de eerste 10 minuten na de allereerste start. Niet gekoppeld zijn is op zich geen koppelmodus. Dat kan alleen op de slingbag zelf (in de simulatie zonder knoppen ook met de knop op de kaart *Cloud*). Dezelfde controle geldt voor Bluetooth, de koppelpagina en de lokale app. Het wifiwachtwoord gaat via stdin naar NetworkManager (`nmcli --ask`), nooit op de opdrachtregel. |
| Hulpknop via de cloud | *Instellingen → Cloud* | Zodra de slingbag gekoppeld is, gaan de AI-aanroepen van de hulpknop standaard via de AI-gateway van de cloud. Dan is op de slingbag geen eigen OpenRouter-sleutel nodig en kiest de organisatie model en stem. De gateway geeft de inhoud alleen door en bewaart of logt die niet. Is de gateway onbereikbaar en staat er een eigen sleutel op de slingbag, dan gaat dezelfde aanroep rechtstreeks naar OpenRouter (en de minuut daarna ook); zonder sleutel volgt de gewone terugval naar een mens. In de lokale app kun je het uitzetten. Herinneringen blijven op de slingbag. |
| Ontkoppelen | *Instellingen → Cloud* | Alleen in koppelmodus (geel en blauw 5 seconden), zodat niemand op het netwerk de slingbag kan ontkoppelen en aan een eigen server koppelen. Heeft de cloud de slingbag al ingetrokken, dan kan het ook zonder. Met internet meldt de slingbag het ontkoppelen ook aan de cloud (`POST /v1/device/unpair`); zonder internet ontkoppelt hij alleen lokaal. |

**Installeren.** `deploy/install-pi.sh` installeert de optionele pakketten `python3-cryptography`, `python3-websockets` (of via pip) en `bless` (via pip). Lukt een pakket niet, dan meldt het script dat en werkt de rest gewoon. Het script zet ook een polkit-regel neer, zodat de dienst via NetworkManager de wifi mag instellen.

**Ontwikkelen met de lokale API.** Start de API uit `cloud/api` (`make run`, poort 8080). Vraag de publieke sleutel op met `curl http://localhost:8080/v1/cloud-keys` en zet die met het adres in een bestand op de Pi, bijvoorbeeld `/etc/slingbag/ontwikkelsleutels.json` met `{"keys": [{"key_id": "…", "public_key": "…"}], "api_bases": ["http://<ip-van-je-computer>:8080"]}`. Het bestand moet van root of van de dienstgebruiker zijn en `chmod 600` hebben; anders negeert de slingbag het. Start de slingbag met `--cloud-ontwikkelsleutels /etc/slingbag/ontwikkelsleutels.json`. Er is bewust geen instelling of omgevingsvariabele voor: de lokale app (`PUT /api/config`) weigert elk veld over vertrouwde sleutels, en een instellingenpakket uit de cloud kan het vertrouwen ook niet veranderen. Zet daarna de koppelmodus aan (geel en blauw 5 seconden), maak in de web-app een koppelcode en vul die in bij *Koppelen*. Met `--cloud-ontwikkelen` telt daarnaast het adres op de kaart *Cloud → Ontwikkelen* mee.

**Nog niet op echte hardware getest.** De Bluetooth-GATT-server (via `bless` en BlueZ), het instellen van de wifi via NetworkManager (ook het wachtwoord via `nmcli --ask` op stdin) en het knopgebaar voor de koppelmodus zijn gebouwd volgens het protocol, maar nog niet op de Pi zelf geprobeerd. De framing en alle logica erachter zijn wel met tests gedekt.

## Bluetoothspeaker

1. Zet de speaker in koppelmodus (bij een JBL: bluetoothknop ingedrukt houden tot het lampje knippert).
2. App → *Instellingen → Speaker* → *Geluid via: Bluetoothspeaker* → **Bluetoothspeaker zoeken**.
3. Tik bij de speaker op **Koppel**. Het geluid gaat daarna meteen via de speaker; dit is direct opgeslagen.
4. Terug naar de 3,5mm-uitgang: *Geluid via: 3,5mm-aansluiting* en **Opslaan**. De koppeling blijft bewaard.

Wat de software doet:

- **Geen weggevallen eerste woord:** vóór het eerste geluid gaat 0,8 s stilte over de verbinding, en tussen zinnen blijft de verbinding open (tot 20 s na het laatste geluid).
- **Opnieuw verbinden:** is de speaker uit of buiten bereik, dan probeert de slingbag elke 30 seconden opnieuw en vlak voor elk geluid. De app (tab *Nu*) waarschuwt zolang hij niet verbonden is.
- **Wakker houden** (standaard aan): elke 4 minuten zonder geluid een onhoorbaar zacht signaal, zodat de speaker zichzelf niet uitschakelt. Of dit genoeg is, verschilt per speaker: test het.
- **Volume:** de schuif in de app werkt ook voor bluetooth. Zet de speaker zelf op een vaste, ruime stand.
- **Hulpknop:** pas als het geluid echt uit is, gaat de microfoon luisteren. Bluetooth heeft wat vertraging; daar is rekening mee gehouden.

Werkt alleen op Raspberry Pi OS **Lite** (bluez-alsa). De installatie zet bluetooth zelf klaar. Op de Pi 3B delen wifi en bluetooth één antenne; hapert het geluid, houd de speaker dan dicht bij de Pi.

## Hulpknop met AI

Druk in rust op **blauw**. De slingbag speelt een helder *ping*-geluid (verbonden), begroet de gebruiker en luistert. Het gesprek voelt als een spraakassistent: de gebruiker praat gewoon, een kort tikje laat horen dat het is gehoord, en het antwoord begint al terwijl de AI nog verder denkt. Daarna luistert de slingbag weer. Bij een langere stilte vraagt hij één keer of de gebruiker er nog is en sluit hij daarna rustig af.

| Knop tijdens het gesprek | Betekenis |
| --- | --- |
| Blauw of groen | Nu wil ik praten (onderbreekt de stem), of: ik ben klaar met praten |
| Groen zonder iets te zeggen | Ja |
| Geel | Herhaal het laatste antwoord |
| Rood | Stop het gesprek |

Het statuslampje brandt tijdens luisteren en spreken en pulseert tijdens het nadenken.

**Wat de assistent doet.** De systeemprompt (`slingbag/prompts.py`) legt uit dat de gebruiker dementie heeft: korte zinnen, één vraag en één stap tegelijk, geduldig herhalen zonder "zoals ik al zei", niet overhoren, ingaan op het gevoel bij verwarring of onrust, en nooit feiten of beloftes verzinnen. Hij helpt bij taken stap voor stap, kan een ingestelde activiteit van de slingbag starten en kent de dag, de tijd, de planning, het profiel en de herinneringen.

**Wanneer een mens nodig is.** Bij gevaar (val, pijn op de borst, brand- of gaslucht, verdacht bezoek), medicijnen, geld, sterke onrust, als de gebruiker om een mens vraagt of als de AI niet verder komt, roept het model `verbind_met_begeleider` aan. De hulpvraag verschijnt direct in de app (rode balk, trillen) en eventueel als pushmelding. De assistent zegt eerlijk of de begeleider nu bereikbaar is en wanneer wel, en noemt bij gevaar het noodplan (standaard: bel 112). De begeleider kan in de app reageren met *Ik kom eraan*, *Ik bel je zo* of een eigen bericht; de slingbag leest dat voor. Werkt de AI niet (geen internet, geen sleutel, geen microfoon), dan maakt de slingbag zelf een hulpvraag aan en zegt dat eerlijk.

**Instellen** (tab *Hulpknop* in de app):

1. Sluit de USB-microfoon aan.
2. Vul de OpenRouter-sleutel in en druk op *Test verbinding*. De sleutel staat daarna alleen in `~/slingbag-data/geheim/openrouter.key` op de Pi en wordt nooit teruggestuurd naar de app.
3. Vul in *Over de gebruiker* de naam, aanspreekvorm (je/u), wat de assistent moet weten en het noodplan in.
4. Vul de begeleider in met bereikbare tijden. Wil je meldingen buiten de deur: installeer de app *ntfy*, abonneer je op een lang, moeilijk te raden onderwerp en vul dat in.
5. Druk op *Opslaan* en daarna op *Laat horen op de slingbag*.

Sleutel meteen meegeven bij het installeren kan ook: `SLINGBAG_OPENROUTER_KEY=sk-or-... ./deploy/deploy.sh`.

**Privacy.** Alles wat bewaard wordt, staat op de Pi:

| Gegeven | Waar | Hoe lang |
| --- | --- | --- |
| Opname van de stem | alleen in het werkgeheugen | tot de spraakherkenning klaar is; nooit op de kaart |
| Gesproken antwoorden | `/dev/shm` (werkgeheugen) | tot het einde van het gesprek |
| Herinneringen | `~/slingbag-data/hulp/herinneringen.json` | tot de begeleider ze wist (maximaal 150) |
| Hulpvragen | `~/slingbag-data/hulp/hulpvragen.json` | laatste 100 |
| Gespreksoverzichten | `~/slingbag-data/hulp/samenvattingen.json` | laatste 500; alleen vaste velden en één zin zonder namen, nooit de gesprekstekst |
| Kosten en snelheid | `~/slingbag-data/hulp/kosten.jsonl` | alleen getallen per AI-aanroep; tot de begeleider het wist |
| Volledige gesprekken | `~/slingbag-data/hulp/gesprekken/` | alleen als *Gesprekken tonen en bewaren* aan staat; standaard 7 dagen |
| Logboek | `logboek.csv` | alleen tijdstip, duur en soort gebeurtenis, geen inhoud |

Voor de verwerking gaan de opname, het gesprek en het antwoord wel via internet naar OpenRouter en de aanbieder van het model. Elk verzoek vraagt OpenRouter om alleen aanbieders te gebruiken met *zero data retention* (`zdr`) die niet met de gegevens trainen (`data_collection: deny`). Zet in je OpenRouter-account onder *Settings → Privacy* ook het bewaren van prompts uit. Wie helemaal niets naar buiten wil sturen, kan de stem op *Piper* zetten; spraakherkenning en het gesprek zelf hebben dan nog steeds internet nodig.

**Modellen** (aanpasbaar onder *Geavanceerd*; gekozen op snelheid en kwaliteit bij een test op 2 november 2026):

| Taak | Model | Gemeten |
| --- | --- | --- |
| Spraak naar tekst | `mistralai/voxtral-mini-transcribe-3-0` | ±0,6 s voor een zin |
| Gesprek | `anthropic/claude-sonnet-5.5`, nadenken op *laag* | eerste woorden na ±1 s |
| Stem | `google/gemini-3.8-flash-lite-tts`, stem *Achird*, snelheid 0,9 | ±1,2 s per zin |

Na het einde van een zin duurt het zo ongeveer 3 seconden tot de slingbag begint te praten.

**Wat het niet is.** Geen alarmknop of noodvoorziening: de slingbag belt zelf geen 112 en zonder internet is er geen gesprek. Bereikbaarheid van de begeleider wordt alleen beloofd als die in de app bereikbaar staat, en ook dan alleen als bericht, niet als verbinding. Of mensen met dementie dit begrijpen en prettig vinden, moeten we nog testen.

## Ontwikkelen en testen

```sh
python3 -m venv .venv && .venv/bin/pip install -r requirements-dev.txt
.venv/bin/python -m pytest -q                          # tests per requirement
.venv/bin/python -m slingbag --simulatie --poort 8080  # open http://localhost:8080
.venv/bin/python -m evals.runner --nep                 # evaluatie van de hulpknop, zonder kosten
```

De tests van de cloudkoppeling gebruiken een nepcloud (`tests/cloud_fake.py`) en maken geen verbinding met internet. Met `cryptography` en `websockets` in de venv (`.venv/bin/pip install cryptography websockets`) lopen ook de tests voor die snellere handtekeningen en een echte WebSocket-verbinding mee; zonder die pakketten worden ze overgeslagen.

In de simulatie komen knopdrukken uit het testpaneel van de app en speelt de computer het geluid af (macOS: `afplay`). De hulpknop test je zonder microfoon met `--microfoon geen`: typ in de tab *Hulpknop* wat de gebruiker zegt. Geef de sleutel mee met `OPENROUTER_API_KEY=sk-or-... .venv/bin/python -m slingbag --simulatie --microfoon geen`. Met `SLINGBAG_DEBUG_STREAM=1` zie je het antwoord van het model binnenkomen; `journalctl -u slingbag -f` toont op de Pi per beurt hoe lang elk onderdeel duurt. Voor spraak in de simulatie haal je eerst de stemmen op met `./deploy/download-vendor.sh`.

## Branches, versies en releases

| Branch | Doel | Regels | Release |
| --- | --- | --- | --- |
| `testing` | Ontwikkelen en testen | Direct committen mag. | Elke push: tests, daarna pre-release `v<versie>-beta.<n>` |
| `main` | Vrijgegeven versie | Alleen via een pull request vanuit `testing`; de checks `tests`, `bronbranch` en `versie` moeten slagen. | Elke merge: tests, daarna release `v<versie>` als *latest* |

Versienummers volgen [Semantic Versioning](https://semver.org/lang/nl/): `MAJOR.MINOR.PATCH` in `slingbag/__init__.py`.

- **PATCH** (0.2.0 → 0.2.1): foutherstel zonder gedragsverandering voor de gebruiker.
- **MINOR** (0.2.0 → 0.3.0): nieuwe functie of ander knopgedrag; bestaande instellingen blijven werken.
- **MAJOR** (0.x → 1.0.0): instellingenbestand of API verandert zo dat oude instellingen niet meer werken. Zolang de versie met 0 begint, is de software nog in ontwikkeling.

Werkwijze:

```sh
git switch testing
# Eerste wijziging na een release: versie ophogen in slingbag/__init__.py
# wijzigen, testen, committen
git push                                    # → v0.3.0-beta.1, v0.3.0-beta.2, ...
gh pr create --base main --head testing --fill
gh pr merge --merge                         # → v0.3.0 (latest)
```

Een beta proberen op de Pi:

```sh
curl -fsSL https://github.com/Rik-Stokmans/slingbag/releases/latest/download/install.sh | SLINGBAG_VERSIE=beta bash
```

`SLINGBAG_VERSIE=v0.2.0` installeert een vaste versie, bijvoorbeeld om terug te gaan.

## Problemen oplossen

| Probleem | Oplossing |
| --- | --- |
| `slingbag.local` niet gevonden | Wacht 2 minuten na opstarten; controleer kabel en `ping slingbag.local`. Het IP-adres staat ook in je router. |
| Geen geluid | Speaker aan en volume omhoog? `ssh rik@slingbag.local 'aplay -l'` moet *Headphones* tonen. Test via *Instellingen → Laat horen*. |
| Geen geluid via bluetooth | Speaker aan en verbonden (tab *Nu* toont anders een waarschuwing)? `bluetoothctl info <adres>` moet *Connected: yes* tonen. Logboek: `journalctl -u slingbag -f`. Koppel eventueel opnieuw via *Instellingen → Speaker*. |
| Bluetoothspeaker niet gevonden bij zoeken | Staat hij in koppelmodus en niet verbonden met een telefoon? Zet bluetooth op de telefoon even uit. |
| Knop reageert niet | Controleer of de twee gebruikte pootjes diagonaal liggen en of de GND-rail met pin 9 is verbonden. Logboek: `journalctl -u slingbag -f`. |
| Melding te lage spanning | Gebruik een voeding of powerbank van minstens 2,5 A en een korte, dikke USB-kabel. |
| Lampje knippert snel | Instellingen of audio onvolledig: zie de foutmelding in de app (tab *Nu*). |
| Blauw doet niets in rust | Hulpknop staat uit (tab *Hulpknop*). |
| Hulpknop hoort niets | `arecord -l` moet de USB-microfoon tonen. Opnameniveau: `alsamixer` → F6 → microfoon → F4. Praat hij te vroeg terug, verhoog dan *Na zoveel seconden stilte*. |
| "Ik kan je nu niet goed helpen" | Geen internet, geen sleutel of geen tegoed. *Test verbinding* in de app laat zien welke. |

## AI-gebruik

<img src="https://mmmlabel.tech/wp-content/themes/mmmlabel/icons/color/128px/cyborg/cyborg.svg" alt="MMM-label Cyborg" width="64" align="left">

**MMM-label: Cyborg** — gemaakt samen met generatieve AI ([Me & My Machine-labels](https://mmmlabel.tech)). Deze software en de documentatie zijn gemaakt in samenwerking met AI-assistenten (Claude Code en Codex). Ik bepaalde de eisen, het ontwerp en de keuzes en gaf daarvoor uitgebreide opdrachten; de AI schreef en herschreef code, tests en documentatie, en voerde de tests uit. Ik controleer het resultaat, kan elke keuze toelichten en blijf volledig verantwoordelijk voor de software.

<br clear="left">

## Externe onderdelen

- [Piper](https://github.com/rhasspy/piper) (MIT-licentie), release 2023.11.14-2 voor Linux arm64.
- Nederlandse stemmen *pim*, *ronnie* en *mls* (medium) uit [piper-voices](https://huggingface.co/rhasspy/piper-voices); de licentie staat per stem in de bijbehorende modelkaart.
- Op de Pi: Flask, Waitress en gpiozero uit de Raspberry Pi OS-pakketbron.
