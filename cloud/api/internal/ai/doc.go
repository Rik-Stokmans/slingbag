// Package ai is de AI-gateway voor de hulpknop en beheert de AI-instellingen en kosten per
// organisatie.
//
// Routes (tag "ai"):
//
//	POST  /v1/device/ai/chat           gesprek; stream (SSE) van OpenRouter ongewijzigd doorgegeven
//	POST  /v1/device/ai/transcribe     spraak naar tekst (WAV, hooguit 60 s)
//	POST  /v1/device/ai/speech         tekst naar spraak (16-bit PCM, 24 kHz)
//	POST  /v1/device/ai/memory         herinneringen bijwerken met het geheugenmodel
//	GET   /v1/device/ai/fillers        vulzinnen ("Even nadenken.") om vooraf als audio te maken
//	GET   /v1/ai/settings              AI-instellingen (iedere medewerker)
//	PUT   /v1/ai/settings              wijzigen (admin), met auditregel
//	GET   /v1/ai/models                toegestane modellen per taak
//	GET   /v1/ai/usage                 kosten per dag, doel, model of apparaat (admin)
//	GET   /v1/ai/budget                stand van het maandbudget (bedragen alleen voor admins)
//
// Opbouw:
//   - LLM (llm.go) is de interface voor een taalmodel; OpenRouter (openrouter.go) is de echte
//     implementatie en FakeLLM (fake.go) die van de tests. internal/trends gebruikt dezelfde
//     interface. Tests roepen OpenRouter nooit aan: de gateway wordt getest tegen een
//     httptest-server met handgemaakte fixtures (testdata/).
//   - Elk verzoek naar OpenRouter krijgt provider {"zdr": true, "data_collection": "deny"}
//     (ProviderPolicy) zolang zdr_only van de organisatie aan staat (standaard). Alleen een admin
//     kan zdr_only uitzetten (met een eigen auditregel); dan blijft "data_collection": "deny".
//     Een apparaat kan model en provider niet zelf kiezen.
//   - Maandbudget (budget.go): is het op, dan krijgen de vraagbox en de weekoverzichten 402; de
//     hulpknop gaat altijd door en krijgt alleen de header X-Slingbag-Budget: overschreden.
//   - Modellen komen uit org_ai_settings: standaard anthropic/claude-sonnet-5.5 voor gesprek,
//     geheugen en trends; anthropic/claude-haiku-5.5 is kiesbaar. Alleen modellen uit Catalog.
//   - Per aanroep een rij in ai_usage (model, tokens, audio-ms, tekens, kosten uit usage.cost,
//     duur, status). Inhoud van gesprekken, audio en herinneringen wordt niet gelogd of bewaard.
//   - Limiet per apparaat (token bucket in het geheugen, per API-instantie).
//
// Omgeving: OPENROUTER_API_KEY, OPENROUTER_BASE_URL, AI_*_MODEL (zie config), en
// AI_DEVICE_RATE_PER_MIN (60), AI_DEVICE_BURST (20), AI_FILLER_DELAY_MS (1200),
// REPORT_TIMEZONE (Europe/Amsterdam).
package ai
