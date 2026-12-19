// Package live verzorgt de live-verbinding met slingbags en medewerkers: opdrachten, status en
// meldingen via WebSocket (docs/protocol.md, paragraaf 7), ook over meer API-instanties.
//
// Routes (tag "live"):
//
//	GET   /v1/device/ws                              WebSocket van het apparaat (apparaattoken, subprotocol slingbag.v1)
//	POST  /v1/devices/{deviceId}/commands            opdracht geven: volume, hulp_begeleider, profiel, uitnodigen, stop
//	GET   /v1/devices/{deviceId}/commands            recente opdrachten met resultaat
//	GET   /v1/devices/{deviceId}/status              laatst bekende status en of het apparaat online is
//	GET   /v1/live/ws                                WebSocket voor medewerkers (subprotocollen slingbag.v1 en bearer.<token>)
//	POST  /v1/relay/devices/{deviceId}/status        status doorgegeven door de telefoon (admin, begeleider)
//	POST  /v1/relay/devices/{deviceId}/command-acks  bevestiging doorgegeven door de telefoon (admin, begeleider)
//
// Status en bevestigingen zijn altijd door het apparaat ondertekend (signing.DeviceReport,
// domein slingbag/device-report/v1), via de WebSocket ({"t":"report","report":{…}}) en via de
// telefoon. Een oudere status overschrijft geen nieuwere (devices.last_status_report_at).
// Een volume-opdracht past ook clients.volume aan, zodat het volgende pakket dat volume houdt.
//
// Opbouw (bibliotheek: github.com/coder/websocket):
//   - Hub houdt per instantie de verbonden apparaten en medewerkers bij. Elke verbinding heeft een
//     eigen schrijf-goroutine met een wachtrij; wie niet bijhoudt, wordt afgesloten. Een apparaat
//     dat 75 seconden niets stuurt, wordt gesloten.
//   - Tussen instanties loopt alles via LISTEN/NOTIFY op kanaal slingbag_live (bus.go). Berichten
//     bevatten alleen id's; de ontvanger leest de rest binnen de juiste organisatie uit de database.
//   - Opdracht: de rij in device_commands en de NOTIFY gaan in dezelfde transactie. Het token wordt
//     niet bewaard: Ed25519 is deterministisch, dus de instantie met de WebSocket maakt uit de rij
//     precies hetzelfde token. Is het apparaat hier verbonden, dan gaat het token meteen weg; is het
//     elders verbonden, dan wacht de API kort op de melding "afgeleverd" van die instantie;
//     anders is het antwoord delivery = relay_nodig. Nog geldige, onbezorgde opdrachten gaan alsnog
//     weg zodra het apparaat verbindt.
//   - Aanwezigheid: bij verbinden en verbreken een presence-bericht en elke 30 seconden een
//     hartslag met de verbonden apparaten; zo weet elke instantie wie online is. De nieuwste
//     verbinding van een apparaat wint, ook als die bij een andere instantie binnenkomt.
//   - Ontkoppelen (devices) sluit de WebSocket op elke instantie met code 4003.
//
// devices en sync gebruiken de hub via HubFor(d).
package live
