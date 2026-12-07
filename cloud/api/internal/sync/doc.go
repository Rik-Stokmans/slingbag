// Package sync maakt de instellingenpakketten voor slingbags en ontvangt hun gebeurtenissen,
// rechtstreeks of doorgegeven door de telefoon (docs/protocol.md, paragraaf 5 en 6).
//
// Routes (tag "sync"):
//
//	GET   /v1/device/settings                     nieuwste ondertekende pakket (apparaat; 204/304 als niet nieuwer)
//	POST  /v1/device/settings/ack                 apparaat meldt toegepast of geweigerd
//	POST  /v1/device/events                       gebeurtenissenbatch (apparaat)
//	GET   /v1/clients/{clientId}/settings-preview payload die nu gemaakt zou worden, met validatiefouten
//	GET   /v1/devices/{deviceId}/settings         uitgegeven versies
//	POST  /v1/devices/{deviceId}/settings         pakket publiceren (201 nieuw, 200 als er niets veranderd is)
//	GET   /v1/devices/{deviceId}/settings/latest  nieuwste pakket, voor relay via bluetooth
//	GET   /v1/devices/{deviceId}/events           gebeurtenissen, nieuwste eerst (cursor = seq)
//	GET   /v1/clients/{clientId}/conversations    gesprekssamenvattingen (nooit transcripties)
//	POST  /v1/relay/devices/{deviceId}/events     door de telefoon doorgegeven, apparaat-ondertekende batch
//	POST  /v1/relay/devices/{deviceId}/settings-ack
//	POST  /v1/devices/{deviceId}/relay-token      relaytoken (scope log, 5 minuten)
//
// Instellingenpakket:
//   - BuildPayload volgt de mappingtabel in docs/protocol.md 5.3. Activiteiten zijn de vastgepinde
//     sjabloonversie met per veld de overrides eroverheen; opname is altijd null. Ontbrekende
//     velden van hulpknop.gebruiker en hulpknop.begeleider krijgen de standaard van de Pi, omdat
//     de Pi die subobjecten in hun geheel vervangt. Een cliënt zonder profielen krijgt het
//     standaardprofiel van de Pi.
//   - ValidatePayload voert dezelfde controles uit als config.validate() op de Pi; een payload
//     met fouten wordt nooit ondertekend.
//   - Een nieuwe versie komt er alleen als de canonieke payload verschilt van die in het nieuwste
//     pakket. De apparaatrij wordt daarbij vergrendeld (FOR UPDATE), zodat versies strikt oplopen.
//     Het ondertekende pakket wordt als canonieke tekst bewaard en precies zo geleverd.
//   - Pakketten worden gemaakt bij MarkDirty (voor internal/clients), bij publiceren, bij een
//     cliëntwissel en anders lui wanneer het apparaat (of de telefoon) het pakket ophaalt. Een nieuw
//     pakket wordt via de live-hub als settings_available aan het apparaat gemeld.
//
// Gebeurtenissen:
//   - Streng gelezen (onbekende velden, ook in summary, worden geweigerd), hooguit 500 per batch
//     en 256 KiB. INSERT … ON CONFLICT (device_id, seq) DO NOTHING; ack_seq is de hoogste seq
//     zonder gat. gesprek_samenvatting gaat ook naar conversation_summaries, hulpvraag (met
//     help_request: categorie, korte reden zonder namen, spoed, uitkomst, tijdstip) naar
//     help_requests.
//   - Bevestigingen van pakketten zijn ondertekende apparaatrapporten (settings_result), ook
//     rechtstreeks. Relay-routes en het relaytoken zijn alleen voor admin en begeleider.
//   - Een batch met een dubbele seq wordt helemaal geweigerd (422).
//   - Opt-in transcripties (transcripts.go): alleen als transcripten_delen bij de cliënt aan
//     staat bij ontvangst; lezen alleen door admin en begeleider, met een auditregel bij elk
//     lezen; verwijderd na de bewaartermijn van de organisatie (planner, niet in API_ENV=test).
//   - Relay vereist de handtekening van het apparaat; rechtstreeks wordt een meegestuurde
//     handtekening ook gecontroleerd.
package sync
