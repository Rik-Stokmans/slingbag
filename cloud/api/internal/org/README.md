# internal/org: organisatie, medewerkers en auditlog

Dit pakket beheert de eigen organisatie, de locaties, de medewerkers met hun rol en het auditlog. De subpakketten `req` (hulpmiddelen voor handlers) en `orgtest` (een complete test-API op een wegwerp-PostgreSQL) gebruiken ook `templates` en `clients`.

## Rollen

| Rol | Mag |
|---|---|
| `admin` | alles, plus organisatie, locaties, medewerkers en het auditlog beheren |
| `begeleider` | sjablonen, cliënten, activiteiten, profielen en planning wijzigen |
| `alleen_lezen` | alles lezen wat medewerkers mogen zien, niets wijzigen |

De rol komt bij elk verzoek uit de database (`memberships`), ook bij ontwikkeltokens. Een gewijzigde rol of een verwijderde medewerker geldt dus meteen, niet pas als het token verloopt.

## Uitnodigen en de eerste login

Een admin nodigt een medewerker uit met een e-mailadres en een rol (`POST /v1/staff`). Er komt dan:

- een rij in `users` met `oidc_issuer = 'uitnodiging'`, een willekeurig subject en het e-mailadres;
- een gewoon lidmaatschap met de gekozen rol (en eventueel een locatie).

Zolang niemand met dat e-mailadres heeft ingelogd, staat de medewerker in de lijst met `invited: true`.

Bij elke login met OIDC (Entra External ID) roept de API eerst de databasefunctie `slingbag_claim_invitations(issuer, subject, e-mail)` aan (migratie `0020`). Dat gebeurt alleen met een e-mailadres dat zeker geverifieerd is: het token heeft `email_verified` uitdrukkelijk op `true`, of de issuer staat in `OIDC_TRUST_EMAIL_ISSUERS`. Alleen de claim `email` telt; de lijst `emails` wordt nooit gebruikt.

- Bestaat de OIDC-identiteit nog niet, dan wordt de uitnodiging de echte medewerker: issuer en subject worden ingevuld en het lidmaatschap blijft gewoon staan.
- Bestaat de identiteit al (bijvoorbeeld als lid van een andere organisatie), dan verhuizen de lidmaatschappen van de uitnodiging naar die medewerker en verdwijnt de uitnodigingsrij.

Per organisatie komt er een auditregel `staff.invitation_accepted`. Met de ontwikkel-login gebeurt hetzelfde, met het e-mailadres als subject.

De keuze voor koppelen op e-mailadres hangt af van de aanbieder. Stuurt de aanbieder geen `email_verified` mee maar controleert hij het adres wel bij het aanmelden (zoals Entra External ID bij lokale accounts), zet dan de issuer in `OIDC_TRUST_EMAIL_ISSUERS`. Zonder die instelling en zonder `email_verified: true` blijft de uitnodiging openstaan en krijgt de medewerker `403`.

## De laatste beheerder

Een organisatie houdt altijd minstens één admin die al heeft ingelogd. Uitgenodigde admins tellen niet mee. Het wijzigen van de rol of het verwijderen van zo'n laatste admin geeft `409`. De admin-lidmaatschappen worden daarbij vergrendeld, zodat twee gelijktijdige verzoeken elkaar niet kunnen passeren.

## Auditlog

`org.Audit(ctx, tx, action, entityType, entityID, details)` schrijft een regel binnen dezelfde transactie als de wijziging, met organisatie, actor (medewerker of apparaat) en request-id. Ook het lezen van cliëntgegevens komt erin (`client.viewed`, `client.activities_viewed`, …). In `details` staan nooit namen of andere persoonsgegevens van cliënten: alleen id's, codes en welke velden zijn gewijzigd. Het auditlog is alleen toevoegen (een trigger weigert wijzigen en wissen).

`GET /v1/audit-log` (admin) geeft de nieuwste regels eerst, met `limit` (1–200) en `cursor` (het id van de laatste regel van de vorige pagina), en optioneel `entity_type` en `entity_id`.

## Locaties

Een locatie wordt gearchiveerd in plaats van verwijderd (`DELETE` zet `archived_at`). Cliënten en medewerkers houden hun verwijzing; een gearchiveerde locatie kan alleen niet meer worden gekozen. `GET /v1/locations?include_archived=true` toont ook de gearchiveerde.
