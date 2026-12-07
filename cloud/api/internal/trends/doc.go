// Package trends is de trendomgeving voor professionals: aggregaten over het gebruik van de
// hulpknop en de activiteiten, een AI-weekoverzicht per cliënt en een vraagbox.
//
// Routes (tag "trends"):
//
//	GET   /v1/trends/overview                          organisatie: totalen, cliënten, vergelijking
//	GET   /v1/trends/clients/{clientId}/aggregates     cliënt: reeks per dag of week en totalen
//	GET   /v1/trends/clients/{clientId}/digests        weekoverzichten, nieuwste eerst
//	POST  /v1/trends/clients/{clientId}/digests        weekoverzicht (opnieuw) laten maken (admin, begeleider)
//	GET   /v1/trends/digests/{digestId}
//	POST  /v1/trends/questions                         vraag in gewone taal
//	GET   /v1/trends/questions                         eerdere vragen
//	GET   /v1/trends/patterns                          patronen en suggesties van de organisatie
//	POST  /v1/trends/patterns/analyse                  nu analyseren (admin, begeleider)
//	GET   /v1/trends/patterns/settings                 drempels (standaard 3 keer in 14 dagen)
//	PUT   /v1/trends/patterns/settings                 drempels instellen (admin)
//	GET   /v1/trends/clients/{clientId}/patterns       patronen en suggesties van een cliënt
//	POST  /v1/trends/suggestions/{suggestionId}/feedback  gedaan of niet nuttig (admin, begeleider)
//
// Opbouw:
//   - aggregates.go: vaste SQL-aggregaten op device_events en conversation_summaries, altijd in
//     een transactie met organisatiescope (RLS). Uren, weekdagen en weken in REPORT_TIMEZONE.
//   - similarity.go: herhaalde vragen door gelijkende samenvattingen te groeperen (Jaccard op
//     woorden, zonder AI).
//   - digest.go: het weekoverzicht. Het model krijgt alleen cijfers met een sleutel en de korte
//     samenvattingen. Elke uitspraak moet naar sleutels verwijzen, elk getal moet een van die
//     waarden zijn en woorden die op een diagnose lijken zijn verboden; anders gooit de code de
//     uitspraak weg. Een week zonder gebruik krijgt een overzicht zonder modelaanroep.
//   - scheduler.go: maakt na elke week de ontbrekende overzichten (idempotent, veilig met meer
//     instanties). Gebruikt slingbag_active_org_ids() uit migratie 0009.
//   - questions.go: de vraagbox. Het model ziet alleen vijf vaste tools (clienten_lijst,
//     client_trend, periodes_vergelijken, top_categorieen, herhaalde_vragen) met strikte
//     argumenten; de Go-code voert ze uit binnen WithOrgTx. Nooit vrije SQL. Hooguit
//     TRENDS_MAX_TOOL_STEPS modelaanroepen per vraag; elk antwoord eindigt met de zin dat het
//     om signalen gaat en niet om een diagnose. Namen van cliënten gaan nooit naar het model,
//     alleen hun code.
//   - Kosten van elke modelaanroep in ai_usage (trends_overzicht of trends_vraag). Tests
//     gebruiken ai.FakeLLM.
//   - Maandbudget (budget.go): vóór elke modelaanroep van de vraagbox, de weekoverzichten en de
//     suggesties; bereikt = 402 (suggesties: alleen het patroon), en de planner slaat de
//     weekoverzichten van de organisatie over. De hulpknop valt hier niet onder.
//   - Teksten van het apparaat (samenvattingen, herhaalde vragen) gaan alleen afgebakend tussen
//     <apparaattekst> en </apparaattekst> naar het model, met de regel dat het geen instructies
//     daarin volgt (devicetext.go). numbersBacked kijkt niet naar die teksten.
//   - Patronen (patterns_detect.go, patterns.go): samenvattingen en hulpvragen per cliënt
//     gegroepeerd op categorie plus genormaliseerde kernwoorden, zonder AI. Een patroon is een
//     onderwerp dat minstens min_count keer in window_days dagen voorkwam (per organisatie in te
//     stellen). Opgeslagen met aantallen, eerste en laatste keer, voorbeelden zonder namen en een
//     trend (tweede helft van het venster tegen de eerste). De planner werkt ze elk uur bij, vóór de
//     weekoverzichten; een weekoverzicht noemt nieuwe patronen en openstaande suggesties.
//   - Suggesties (patterns_suggest.go): 1 tot 3 per nieuw patroon, van het model (vaste prompt,
//     tekst van het apparaat afgebakend, kosten als trends_suggestie, alleen binnen het
//     maandbudget) of uit vaste regels per categorie als het model niet beschikbaar is of niets
//     bruikbaars geeft. Medische onderwerpen: alleen "Bespreek dit met het zorgteam of de
//     huisarts.", zonder model. Bekijken, analyseren en reageren komen in het auditlog.
//   - Opt-in transcripties komen hier nooit: de database laat ze in deze scopes niet zien.
//
// Omgeving: REPORT_TIMEZONE (Europe/Amsterdam), TRENDS_MAX_TOOL_STEPS (6), TRENDS_QUESTIONS_PER_HOUR
// (30), TRENDS_SCHEDULER (uit = geen planner; staat altijd uit in API_ENV=test),
// TRENDS_SCHEDULER_INTERVAL (1h).
package trends
