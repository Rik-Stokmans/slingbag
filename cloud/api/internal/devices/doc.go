// Package devices regelt het koppelen van slingbags, de apparaat-authenticatie en het beheer
// van apparaten (docs/protocol.md, paragraaf 3 en 4).
//
// Routes (tag "devices"):
//
//	POST       /v1/clients/{clientId}/pairing-codes   koppelcode maken (admin, begeleider)
//	POST       /v1/pairing/claim                      apparaat claimt de code met zijn publieke sleutel
//	POST       /v1/device/auth/challenge              uitdaging ophalen (apparaat, zonder token)
//	POST       /v1/device/auth/token                  ondertekende uitdaging inwisselen voor een apparaattoken
//	GET        /v1/devices                            apparaten van de organisatie (met online)
//	GET/PATCH  /v1/devices/{deviceId}                 naam, cliënt (bij een andere cliënt meteen een nieuw pakket)
//	POST       /v1/devices/{deviceId}/revoke          ontkoppelen (sluit ook de WebSocket)
//	POST       /v1/device/unpair                      apparaat ontkoppelt zichzelf (apparaattoken)
//
// Hoe het werkt:
//   - Koppelcode: 8 tekens uit signing.PairingAlphabet (XXXX-XXXX), PAIRING_CODE_TTL geldig en
//     eenmalig. Alleen SHA-256 van de genormaliseerde code staat in pairing_codes.
//   - Claim: slingbag_pairing_lookup_v2 zoekt de code op (ook een gebruikte, niet een verlopen
//     of verbrande); daarna wordt het bewijs (signing.VerifyPairingClaim) gecontroleerd. Binnen
//     de organisatie wordt de code met FOR UPDATE vergrendeld, als gebruikt gemarkeerd en het
//     apparaat aangemaakt. Een herhaald verzoek met dezelfde code en sleutel krijgt hetzelfde
//     antwoord; elk ander hergebruik 409. Mislukte pogingen per code (fout bewijs, hergebruik)
//     telt de database (slingbag_pairing_failed); na 5 is de code verbrand.
//   - Ontkoppelen vervangt de publieke sleutel door een waarde die bij geen privésleutel hoort
//     (tombstoneKey). Zo kan dezelfde slingbag later met dezelfde sleutel opnieuw koppelen en
//     krijgt hij een nieuw device_id (met een nieuwe seq-reeks), terwijl de oude gebeurtenissen
//     bij het oude apparaat blijven.
//   - Uitdaging en token: de uitdaging is door de cloud ondertekend en wordt niet bewaard; een
//     gebruikte nonce wordt tot de vervaltijd onthouden (per instantie) tegen herhalen.
//   - Pogingen per IP-adres zijn begrensd (claim 10, uitdaging en token 30 per minuut, per
//     instantie). Achter een proxy: TRUST_PROXY_HEADERS=1; het IP-adres is dan de meest rechtse
//     waarde van X-Forwarded-For min TRUSTED_PROXY_HOPS (standaard 1). api_base in het
//     koppelantwoord komt uit API_PUBLIC_URL of anders uit het verzoek.
//
// devicestest bevat de testopbouw (database, gevulde organisatie, gekoppelde slingbag) die ook
// sync en live gebruiken.
package devices
