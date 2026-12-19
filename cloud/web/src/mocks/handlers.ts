// Nep-API met MSW: dezelfde routes en vormen als cloud/api/openapi.yaml, met de gegevens uit db.ts.
// Bedoeld voor de demomodus (VITE_API_MODE=mock) en voor tests. Handtekeningen zijn hier nep: de
// echte API ondertekent met Ed25519 (docs/protocol.md).
import { http, HttpResponse, type HttpResponseResolver } from "msw";
import type { Identity, Schemas } from "../api/client";
import { normalizePairingCode } from "../bluetooth/protocol";
import { addDays, db, mondayOf, newId } from "./db";
import { mockLive } from "./live";
import { mockEffect } from "./patterns";
import { bucketSeries, computeSeries, inRange, sumSeries } from "./trends";

type S = Schemas;
const API = "*/v1";

/** Wachttijd voor nagebootste reacties van een slingbag (ms). Tests zetten dit op 0. */
export const mockTiming = { deviceReplyMs: 700, digestMs: 1500 };

const iso = (d = new Date()) => d.toISOString();
const isoSeconds = (d = new Date()) => d.toISOString().replace(/\.\d+Z$/, "Z");

function apiError(status: number, code: string, message: string, fields?: Record<string, string>) {
  return HttpResponse.json(
    { error: { code, message, request_id: `demo-${Math.random().toString(36).slice(2, 10)}`, ...(fields ? { details: { fields } } : {}) } },
    { status },
  );
}

const notFound = (what = "Dit item") => apiError(404, "niet_gevonden", `${what} bestaat niet.`);
const invalid = (fields: Record<string, string>) => apiError(422, "validatie", "Niet alle velden zijn goed ingevuld.", fields);
const noContent = () => new HttpResponse(null, { status: 204 });

// ------------------------------------------------------------------ inloggen

export function encodeToken(identity: Identity): string {
  return `demo.${btoa(unescape(encodeURIComponent(JSON.stringify(identity))))}`;
}

function identityOf(request: Request): Identity | null {
  const header = request.headers.get("Authorization") ?? "";
  const match = /^Bearer demo\.(.+)$/.exec(header);
  if (!match) return null;
  try {
    return JSON.parse(decodeURIComponent(escape(atob(match[1]!)))) as Identity;
  } catch {
    return null;
  }
}

type Level = "lezen" | "wijzigen" | "admin";

type Resolver = (args: {
  request: Request;
  params: Record<string, string>;
  me: Identity;
  body: () => Promise<Record<string, unknown>>;
}) => Response | Promise<Response>;

function route(level: Level, resolver: Resolver): HttpResponseResolver {
  return async ({ request, params }) => {
    const me = identityOf(request);
    if (!me) return apiError(401, "niet_ingelogd", "Log eerst in.");
    if (level === "wijzigen" && me.role === "alleen_lezen") {
      return apiError(403, "geen_toegang", "Met de rol 'alleen lezen' kun je niets wijzigen.");
    }
    if (level === "admin" && me.role !== "admin") {
      return apiError(403, "geen_toegang", "Alleen een beheerder mag dit.");
    }
    const body = async () => {
      try {
        return ((await request.clone().json()) ?? {}) as Record<string, unknown>;
      } catch {
        return {};
      }
    };
    return resolver({ request, params: params as Record<string, string>, me, body });
  };
}

function audit(me: Identity, action: string, entityType: string, entityId: string | null, details: Record<string, unknown> = {}) {
  db.audit.unshift({
    id: db.audit.length + 1,
    actor_user_id: me.user_id ?? null,
    actor_device_id: null,
    action,
    entity_type: entityType,
    entity_id: entityId,
    details,
    request_id: null,
    created_at: iso(),
  });
}

function page<T>(items: T[], request: Request) {
  const url = new URL(request.url);
  const limit = Math.min(200, Math.max(1, Number(url.searchParams.get("limit") ?? 50)));
  const offset = Number(url.searchParams.get("cursor") ?? 0) || 0;
  const slice = items.slice(offset, offset + limit);
  return { items: slice, next_cursor: offset + limit < items.length ? String(offset + limit) : null };
}

const KEY_RE = /^[a-z0-9][a-z0-9_-]{0,39}$/;
const TIME_RE = /^([01][0-9]|2[0-3]):[0-5][0-9]$/;

function slugify(text: string): string {
  const s = text
    .toLowerCase()
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32);
  return s || "item";
}

function uniqueKey(base: string, taken: string[]): string {
  let key = slugify(base).slice(0, 36);
  let n = 2;
  while (taken.includes(key)) key = `${slugify(base).slice(0, 34)}-${n++}`;
  return key;
}

// ------------------------------------------------------------------ inhoud

function validateContent(content: unknown, prefix = "content"): Record<string, string> {
  const errors: Record<string, string> = {};
  const c = content as Partial<S["ActivityContent"]> | undefined;
  if (!c || typeof c !== "object") return { [prefix]: "Inhoud ontbreekt." };
  if (!c.naam?.trim()) errors[`${prefix}.naam`] = "Geef de activiteit een naam.";
  if (!c.uitnodiging?.tekst?.trim()) errors[`${prefix}.uitnodiging`] = "Schrijf een uitnodiging.";
  if (!Array.isArray(c.stappen) || c.stappen.length === 0) errors[`${prefix}.stappen`] = "Voeg minstens één stap toe.";
  else if (c.stappen.length > 40) errors[`${prefix}.stappen`] = "Hooguit 40 stappen.";
  c.stappen?.forEach((step, i) => {
    if (!step.tekst?.trim()) errors[`${prefix}.stappen.${i}.tekst`] = `Stap ${i + 1} heeft geen tekst.`;
    else if (step.tekst.length > 500) errors[`${prefix}.stappen.${i}.tekst`] = `Stap ${i + 1} is langer dan 500 tekens.`;
    if (step.kort && step.kort.length > 200) errors[`${prefix}.stappen.${i}.kort`] = `De korte versie van stap ${i + 1} is langer dan 200 tekens.`;
  });
  return errors;
}

function versionContent(templateId: string, version: number): S["ActivityContent"] | undefined {
  return db.versions.find((v) => v.template_id === templateId && v.version === version)?.content;
}

function mergeContent(base: S["ActivityContent"], overrides: S["ActivityOverrides"]): S["ActivityContent"] {
  return { ...base, ...overrides } as S["ActivityContent"];
}

function fullActivity(a: MockActivity): S["ClientActivity"] {
  const template = db.templates.find((t) => t.id === a.template_id);
  const base = versionContent(a.template_id, a.template_version)!;
  const latest = template?.latest_version ?? a.template_version;
  return {
    ...a,
    template_title: template?.title ?? "",
    latest_version: latest,
    update_available: a.template_version < latest,
    content: mergeContent(base, a.overrides),
  };
}

type MockActivity = (typeof db.activities)[number];

// ------------------------------------------------------------------ instellingenpakket

export function buildPayload(clientId: string): { payload: S["SettingsPayload"]; errors: string[] } {
  const c = db.clients.find((x) => x.id === clientId)!;
  const profiles = db.profiles.filter((p) => p.client_id === clientId);
  const activities = db.activities.filter((a) => a.client_id === clientId && a.enabled).map(fullActivity);
  const errors: string[] = [];
  if (!activities.length) errors.push("Er staat geen enkele activiteit aan; de slingbag heeft er minstens één nodig.");
  const active = profiles.find((p) => p.id === c.active_profile_id) ?? profiles[0];
  const payload: S["SettingsPayload"] = {
    taal: c.language,
    volume: c.volume,
    lampje: c.led_mode,
    profiel: active?.key ?? "standaard",
    profielen: profiles.map((p) => ({
      id: p.key,
      naam: p.name,
      spreeksnelheid: p.speech_rate,
      antwoord_wachttijd_s: p.answer_wait_s,
      knopuitleg: p.button_explanation,
      korte_stappen: p.short_steps,
    })),
    tijden: c.timing,
    activiteiten: activities.map((a) => ({ id: a.key, ...a.content })),
    planning: db.schedules
      .filter((s) => s.client_id === clientId)
      .flatMap((s) => {
        const act = activities.find((a) => a.id === s.client_activity_id);
        return act ? [{ id: s.key, activiteit: act.key, tijd: s.time, dagen: s.days, actief: s.active }] : [];
      }),
    hulpknop: {
      ...c.help_settings,
      gebruiker: { ...c.help_profile, naam: c.display_name },
      begeleider: c.caretaker,
    },
  };
  return { payload, errors };
}

// ------------------------------------------------------------------ apparaten (nagebootst)

function setStatus(deviceId: string, patch: Partial<S["DeviceStatus"]>, via: "direct" | "relay" = "direct") {
  const record = db.statuses[deviceId];
  const device = db.devices.find((d) => d.id === deviceId);
  if (!record || !device) return;
  const base: S["DeviceStatus"] = record.status ?? { ts: iso(), toestand: "rust", settings_version: device.applied_version };
  record.status = { ...base, ...patch, ts: iso() };
  record.last_seen_at = iso();
  record.last_seen_via = via;
  device.last_seen_at = record.last_seen_at;
  device.last_seen_via = via;
  mockLive.emit({ t: "device_status", device_id: deviceId, online: record.online, status: record.status });
}

function applyCommand(deviceId: string, record: S["CommandRecord"]) {
  const status = db.statuses[deviceId]?.status;
  const args = record.args as Record<string, unknown>;
  switch (record.command) {
    case "volume": {
      const current = status?.volume ?? 60;
      const next = Math.max(0, Math.min(100, typeof args.volume === "number" ? args.volume : current + Number(args.stap ?? 0)));
      setStatus(deviceId, { volume: next });
      // Het volume van de cliënt gaat mee, zodat het volgende instellingenpakket het nieuwe volume houdt.
      const owner = db.clients.find((c) => c.id === db.devices.find((d) => d.id === deviceId)?.client_id);
      if (owner) owner.volume = next;
      break;
    }
    case "profiel":
      setStatus(deviceId, { profiel: String(args.profiel) });
      break;
    case "uitnodigen":
      setStatus(deviceId, { toestand: "uitnodiging", activiteit: String(args.activiteit), stap: null, stappen: null });
      break;
    case "stop":
      setStatus(deviceId, { toestand: "rust", activiteit: null, stap: null, stappen: null });
      break;
    case "hulp_begeleider": {
      const device = db.devices.find((d) => d.id === deviceId)!;
      const seq = Math.max(0, ...db.events.filter((e) => e.device_id === deviceId).map((e) => e.seq)) + 1;
      db.events.push({
        seq,
        ts: iso(),
        type: "hulp_begeleider",
        session: status?.sessie ?? "",
        state: status?.toestand ?? "rust",
        activity: status?.activiteit ?? "",
        step: status?.stap ?? null,
        detail: String(args.soort),
        device_id: deviceId,
        client_id: device.client_id ?? null,
        received_at: iso(),
        via: "direct",
      });
      setStatus(deviceId, {});
      break;
    }
  }
}

function validateCommand(body: Record<string, unknown>, deviceId: string): Record<string, string> | null {
  const args = (body.args ?? {}) as Record<string, unknown>;
  const device = db.devices.find((d) => d.id === deviceId)!;
  switch (body.command) {
    case "volume": {
      const hasVolume = typeof args.volume === "number";
      const hasStep = typeof args.stap === "number";
      if (hasVolume === hasStep) return { args: "Geef precies één van volume of stap." };
      return null;
    }
    case "hulp_begeleider":
      return ["aanwijzing", "voorgedaan", "overgenomen"].includes(String(args.soort)) ? null : { "args.soort": "Kies een soort hulp." };
    case "profiel":
      return db.profiles.some((p) => p.client_id === device.client_id && p.key === args.profiel)
        ? null
        : { "args.profiel": "Dit profiel bestaat niet bij deze cliënt." };
    case "uitnodigen":
      return db.activities.some((a) => a.client_id === device.client_id && a.key === args.activiteit)
        ? null
        : { "args.activiteit": "Deze activiteit bestaat niet bij deze cliënt." };
    case "stop":
      return null;
    default:
      return { command: "Onbekende opdracht." };
  }
}

const fakeSignature = (what: string) => `demo-niet-ondertekend-${what}`;

/**
 * Ondertekend apparaatrapport (docs/protocol.md 7.4): {device_id, kind, body, ts, signature}, los of in
 * een envelop {"t":…,"report":{…}}. De echte API controleert de Ed25519-handtekening van het apparaat;
 * de nep-API kijkt alleen of het rapport ondertekend is, van dit apparaat komt en van het juiste soort is.
 * Geeft de body terug, of null als het rapport niet klopt.
 */
function signedReportBody<T>(raw: unknown, deviceId: string, kind: S["DeviceReport"]["kind"]): T | null {
  const outer = raw as { report?: unknown } | null;
  const report = (outer && typeof outer.report === "object" && outer.report !== null ? outer.report : raw) as Partial<S["DeviceReport"]> | null;
  if (!report || typeof report !== "object") return null;
  if (typeof report.signature !== "string" || !report.signature || report.device_id !== deviceId || report.kind !== kind) return null;
  if (typeof report.ts !== "string" || !report.body || typeof report.body !== "object") return null;
  return report.body as T;
}

const unsignedReport = () =>
  apiError(400, "ongeldig", "Dit rapport moet door de slingbag ondertekend zijn (domein slingbag/device-report/v1) en de handtekening moet kloppen.");

function budgetStatus(admin = true): S["AiBudgetStatus"] {
  const budget = db.aiSettings.monthly_budget_eur ?? null;
  const exceeded = budget !== null && db.aiSpentEur >= budget;
  const spent = Math.round(db.aiSpentEur * 100) / 100;
  return {
    month: new Date().toISOString().slice(0, 7),
    limit_eur: budget,
    spent_eur: admin ? spent : null,
    spent_usd: admin ? Math.round((spent / 0.92) * 100) / 100 : null,
    usd_eur_rate: 0.92,
    exceeded,
    paused_features: exceeded ? ["trends_vraag", "trends_overzicht", "trends_suggestie"] : [],
    help_button: "De hulpknop werkt altijd door, ook als het budget bereikt is.",
    ...(exceeded ? { message: "Het AI-budget van deze maand is bereikt. De vraagbox, de automatische weekoverzichten en nieuwe suggesties bij patronen staan stil." } : {}),
  };
}

const budgetOp = () =>
  apiError(402, "budget_bereikt", "Het AI-budget van deze maand is op. De vraagbox en de weekoverzichten staan stil; de hulpknop werkt door.");

function makeDigestSummary(series: S["TrendSeries"], name: string): Pick<S["Digest"], "summary" | "signals"> {
  const topCategory = Object.entries(series.by_category ?? {}).sort((a, b) => b[1] - a[1])[0];
  const evening = (series.by_hour ?? []).slice(19, 23).reduce((a, b) => a + b, 0);
  const signals: S["Signal"][] = [];
  if (evening > series.help_conversations / 3) {
    signals.push({ kind: "aandacht", text: "Relatief veel hulpvragen in de avond.", evidence: [`19–23 uur: ${evening} van ${series.help_conversations} gesprekken`] });
  }
  if (topCategory) {
    signals.push({ kind: "meer", text: `De meeste vragen gingen over ${topCategory[0]}.`, evidence: [`${topCategory[0]}: ${topCategory[1]} gesprekken`] });
  }
  if ((series.caretaker_help ?? 0) === 0 && series.activities_started > 0) {
    signals.push({ kind: "positief", text: "Activiteiten liepen zonder hulp van een begeleider.", evidence: [`${series.activities_started} keer gestart, 0 keer begeleiderhulp`] });
  }
  return {
    summary: `${name} voerde deze week ${series.help_conversations} hulpknopgesprekken en startte ${series.activities_started} activiteiten (${series.activities_completed} afgerond). Dit overzicht is gemaakt door de demo-omgeving zonder AI.`,
    signals,
  };
}

function answerQuestion(question: string, clientId: string | null): Pick<S["TrendQuestion"], "answer" | "tool_calls"> {
  const to = new Date();
  const from = new Date(to.getTime() - 28 * 86_400_000);
  const events = inRange(
    db.events.filter((e) => !clientId || e.client_id === clientId),
    from,
    to,
  );
  const series = computeSeries(events, from.toISOString().slice(0, 10));
  const who = clientId ? db.clients.find((c) => c.id === clientId)?.display_name ?? "deze cliënt" : "de organisatie";
  const q = question.toLowerCase();
  const args = { ...(clientId ? { client_id: clientId } : {}), dagen: 28 };
  let answer: string;
  let tool: string;
  if (/tijd|uur|avond|ochtend|nacht|wanneer/.test(q)) {
    tool = "hulpknop_per_uur";
    const hours = series.by_hour ?? [];
    const max = Math.max(...hours);
    const peak = hours.indexOf(max);
    answer = `Bij ${who} lag het drukste uur in de afgelopen 28 dagen tussen ${peak} en ${peak + 1} uur (${max} van ${series.help_conversations} gesprekken).`;
  } else if (/begeleider|stap|hulp bij|voorgedaan|overgenomen/.test(q)) {
    tool = "begeleiderhulp_per_stap";
    const top = series.caretaker_help_by_step?.[0];
    answer = top
      ? `Bij ${who} was begeleiderhulp het vaakst nodig bij ${top.activity}, stap ${(top.step ?? 0) + 1} (${top.count} keer in 28 dagen).`
      : `Bij ${who} is in de afgelopen 28 dagen geen begeleiderhulp gemarkeerd.`;
  } else if (/waarover|categor|soort|onderwerp|herhaal|vaak dezelfde/.test(q)) {
    tool = "categorieen";
    const sorted = Object.entries(series.by_category ?? {}).sort((a, b) => b[1] - a[1]).slice(0, 3);
    answer = `De meest voorkomende onderwerpen bij ${who} waren ${sorted.map(([k, v]) => `${k} (${v})`).join(", ") || "nog onbekend"}.`;
  } else {
    tool = "hulpknop_per_dag";
    answer = `${who[0]!.toUpperCase()}${who.slice(1)} had in de afgelopen 28 dagen ${series.help_conversations} hulpknopgesprekken, waarvan ${series.urgent} met spoed.`;
  }
  return {
    answer: `${answer} Dit is een signaal uit gebruikscijfers, geen diagnose. (Demo-omgeving: antwoord zonder AI berekend.)`,
    tool_calls: [{ tool, arguments: args }],
  };
}

// ------------------------------------------------------------------ routes

export const handlers = [
  http.post(`${API}/auth/dev/login`, async ({ request }) => {
    const body = (await request.json()) as S["DevLoginRequest"];
    const fields: Record<string, string> = {};
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(body.email ?? "")) fields.email = "Vul een geldig e-mailadres in.";
    if (!/^[a-z0-9][a-z0-9-]{1,62}$/.test(body.org_slug ?? "")) fields.org_slug = "Gebruik kleine letters, cijfers en streepjes.";
    if (!["admin", "begeleider", "alleen_lezen"].includes(body.role)) fields.role = "Kies een rol.";
    if (Object.keys(fields).length) return invalid(fields);
    let member = db.staff.find((s) => s.email === body.email);
    if (!member) {
      member = { user_id: newId(), email: body.email, display_name: body.name ?? "", role: body.role, location_id: null, invited: false };
      db.staff.push(member);
    } else {
      member.role = body.role;
      member.invited = false;
    }
    const identity: Identity = {
      kind: "medewerker",
      user_id: member.user_id,
      org_id: db.org.id,
      role: body.role,
      email: body.email,
      ...(member.display_name ? { name: member.display_name } : {}),
    };
    return HttpResponse.json({ token: encodeToken(identity), expires_at: iso(new Date(Date.now() + 8 * 3600_000)), identity });
  }),
  http.get(`${API}/auth/me`, route("lezen", ({ me }) => HttpResponse.json(me))),

  // ---------------------------------------------------------------- org
  http.get(`${API}/org`, route("lezen", () => HttpResponse.json(db.org))),
  http.patch(
    `${API}/org`,
    route("admin", async ({ body, me }) => {
      const b = (await body()) as S["OrganisationUpdate"];
      if (b.name !== undefined && !b.name.trim()) return invalid({ name: "Vul een naam in." });
      const days = b.transcript_bewaartermijn_dagen;
      if (days !== undefined && (!Number.isInteger(days) || days < 1 || days > 90)) {
        return invalid({ transcript_bewaartermijn_dagen: "Kies een bewaartermijn van 1 tot en met 90 dagen." });
      }
      if (b.name) db.org.name = b.name.trim();
      const before = db.org.transcript_bewaartermijn_dagen;
      if (days !== undefined) db.org.transcript_bewaartermijn_dagen = days;
      audit(me, "org.updated", "organisation", db.org.id, days !== undefined && days !== before ? { transcript_bewaartermijn_dagen: [before, days] } : {});
      return HttpResponse.json(db.org);
    }),
  ),
  http.get(`${API}/locations`, route("lezen", () => HttpResponse.json({ items: db.locations.filter((l) => !l.archived_at) }))),
  http.post(
    `${API}/locations`,
    route("admin", async ({ body, me }) => {
      const b = (await body()) as S["LocationInput"];
      if (!b.name?.trim()) return invalid({ name: "Vul een naam in." });
      const location: S["Location"] = { id: newId(), name: b.name.trim(), address: b.address ?? null, created_at: iso(), archived_at: null };
      db.locations.push(location);
      audit(me, "location.created", "location", location.id);
      return HttpResponse.json(location, { status: 201 });
    }),
  ),
  http.get(
    `${API}/locations/:locationId`,
    route("lezen", ({ params }) => {
      const l = db.locations.find((x) => x.id === params.locationId);
      return l ? HttpResponse.json(l) : notFound("Deze locatie");
    }),
  ),
  http.patch(
    `${API}/locations/:locationId`,
    route("admin", async ({ params, body }) => {
      const l = db.locations.find((x) => x.id === params.locationId);
      if (!l) return notFound("Deze locatie");
      const b = (await body()) as S["LocationInput"];
      if (!b.name?.trim()) return invalid({ name: "Vul een naam in." });
      l.name = b.name.trim();
      l.address = b.address ?? null;
      return HttpResponse.json(l);
    }),
  ),
  http.delete(
    `${API}/locations/:locationId`,
    route("admin", ({ params }) => {
      const l = db.locations.find((x) => x.id === params.locationId);
      if (!l) return notFound("Deze locatie");
      l.archived_at = iso();
      return noContent();
    }),
  ),
  http.get(`${API}/staff`, route("lezen", () => HttpResponse.json({ items: db.staff }))),
  http.post(
    `${API}/staff`,
    route("admin", async ({ body, me }) => {
      const b = (await body()) as S["StaffInput"];
      const fields: Record<string, string> = {};
      if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(b.email ?? "")) fields.email = "Vul een geldig e-mailadres in.";
      if (!["admin", "begeleider", "alleen_lezen"].includes(b.role)) fields.role = "Kies een rol.";
      if (Object.keys(fields).length) return invalid(fields);
      if (db.staff.some((s) => s.email?.toLowerCase() === b.email.toLowerCase())) {
        return apiError(409, "bestaat_al", "Deze medewerker hoort al bij de organisatie.");
      }
      const member: S["StaffMember"] = {
        user_id: newId(),
        email: b.email,
        display_name: b.display_name ?? "",
        role: b.role,
        location_id: b.location_id ?? null,
        invited: true,
      };
      db.staff.push(member);
      audit(me, "staff.invited", "user", member.user_id, { role: b.role });
      return HttpResponse.json(member, { status: 201 });
    }),
  ),
  http.patch(
    `${API}/staff/:userId`,
    route("admin", async ({ params, body, me }) => {
      const member = db.staff.find((s) => s.user_id === params.userId);
      if (!member) return notFound("Deze medewerker");
      const b = (await body()) as S["StaffUpdate"];
      if (b.role && b.role !== "admin" && member.role === "admin" && db.staff.filter((s) => s.role === "admin").length === 1) {
        return apiError(409, "laatste_beheerder", "De organisatie moet minstens één beheerder houden.");
      }
      if (b.role) member.role = b.role;
      if (b.location_id !== undefined) member.location_id = b.location_id;
      audit(me, "staff.updated", "user", member.user_id, { ...b });
      return HttpResponse.json(member);
    }),
  ),
  http.delete(
    `${API}/staff/:userId`,
    route("admin", ({ params, me }) => {
      const member = db.staff.find((s) => s.user_id === params.userId);
      if (!member) return notFound("Deze medewerker");
      if (member.user_id === me.user_id) return apiError(409, "jezelf", "Je kunt jezelf niet verwijderen.");
      if (member.role === "admin" && db.staff.filter((s) => s.role === "admin").length === 1) {
        return apiError(409, "laatste_beheerder", "De organisatie moet minstens één beheerder houden.");
      }
      db.staff = db.staff.filter((s) => s !== member);
      return noContent();
    }),
  ),
  http.get(`${API}/audit-log`, route("admin", ({ request }) => HttpResponse.json(page(db.audit, request)))),

  // ---------------------------------------------------------------- templates
  http.get(
    `${API}/templates`,
    route("lezen", ({ request }) => {
      const url = new URL(request.url);
      const archived = url.searchParams.get("include_archived") === "true";
      const category = url.searchParams.get("category");
      const items = db.templates.filter((t) => (archived || !t.archived_at) && (!category || t.category === category));
      return HttpResponse.json({ items });
    }),
  ),
  http.post(
    `${API}/templates`,
    route("wijzigen", async ({ body, me }) => {
      const b = (await body()) as unknown as S["TemplateInput"];
      const fields: Record<string, string> = { ...validateContent(b.content) };
      if (!/^[a-z0-9][a-z0-9_-]{0,31}$/.test(b.slug ?? "")) fields.slug = "Gebruik kleine letters, cijfers, - of _ (hooguit 32 tekens).";
      if (!b.title?.trim()) fields.title = "Geef het sjabloon een titel.";
      if (Object.keys(fields).length) return invalid(fields);
      if (db.templates.some((t) => t.slug === b.slug)) return apiError(409, "bestaat_al", "Er is al een sjabloon met deze korte naam.");
      const template: S["Template"] = {
        id: newId(),
        slug: b.slug,
        title: b.title.trim(),
        description: b.description ?? "",
        category: b.category ?? "",
        latest_version: 1,
        created_at: iso(),
        archived_at: null,
      };
      db.templates.push(template);
      db.versions.push({ id: newId(), template_id: template.id, version: 1, content: b.content, change_note: "Eerste versie.", created_by: me.user_id ?? null, created_at: iso() });
      audit(me, "template.created", "template", template.id);
      return HttpResponse.json(template, { status: 201 });
    }),
  ),
  http.get(
    `${API}/templates/:templateId`,
    route("lezen", ({ params }) => {
      const t = db.templates.find((x) => x.id === params.templateId);
      if (!t) return notFound("Dit sjabloon");
      const latest = db.versions.find((v) => v.template_id === t.id && v.version === t.latest_version)!;
      return HttpResponse.json({ ...t, latest, clients_using: db.activities.filter((a) => a.template_id === t.id).length });
    }),
  ),
  http.patch(
    `${API}/templates/:templateId`,
    route("wijzigen", async ({ params, body }) => {
      const t = db.templates.find((x) => x.id === params.templateId);
      if (!t) return notFound("Dit sjabloon");
      const b = (await body()) as S["TemplateUpdate"];
      if (b.title !== undefined && !b.title.trim()) return invalid({ title: "Geef het sjabloon een titel." });
      Object.assign(t, b);
      return HttpResponse.json(t);
    }),
  ),
  http.post(
    `${API}/templates/:templateId/archive`,
    route("wijzigen", ({ params }) => {
      const t = db.templates.find((x) => x.id === params.templateId);
      if (!t) return notFound("Dit sjabloon");
      t.archived_at = iso();
      return HttpResponse.json(t);
    }),
  ),
  http.get(
    `${API}/templates/:templateId/versions`,
    route("lezen", ({ params }) => {
      if (!db.templates.some((x) => x.id === params.templateId)) return notFound("Dit sjabloon");
      const items = db.versions.filter((v) => v.template_id === params.templateId).sort((a, b) => b.version - a.version);
      return HttpResponse.json({ items });
    }),
  ),
  http.post(
    `${API}/templates/:templateId/versions`,
    route("wijzigen", async ({ params, body, me }) => {
      const t = db.templates.find((x) => x.id === params.templateId);
      if (!t) return notFound("Dit sjabloon");
      const b = (await body()) as unknown as S["TemplateVersionInput"];
      const fields = validateContent(b.content);
      if (Object.keys(fields).length) return invalid(fields);
      t.latest_version++;
      const version: S["TemplateVersion"] = {
        id: newId(),
        template_id: t.id,
        version: t.latest_version,
        content: b.content,
        change_note: b.change_note ?? "",
        created_by: me.user_id ?? null,
        created_at: iso(),
      };
      db.versions.push(version);
      audit(me, "template.version_created", "template", t.id, { version: version.version });
      return HttpResponse.json(version, { status: 201 });
    }),
  ),
  http.get(
    `${API}/templates/:templateId/versions/:version`,
    route("lezen", ({ params }) => {
      const v = db.versions.find((x) => x.template_id === params.templateId && x.version === Number(params.version));
      return v ? HttpResponse.json(v) : notFound("Deze versie");
    }),
  ),

  // ---------------------------------------------------------------- clients
  http.get(
    `${API}/clients`,
    route("lezen", ({ request }) => {
      const url = new URL(request.url);
      const q = url.searchParams.get("q")?.toLowerCase() ?? "";
      const location = url.searchParams.get("location_id");
      const archived = url.searchParams.get("include_archived") === "true";
      const items = db.clients.filter(
        (c) =>
          (archived || !c.archived_at) &&
          (!location || c.location_id === location) &&
          (!q || c.code.toLowerCase().includes(q) || c.display_name.toLowerCase().includes(q)),
      );
      return HttpResponse.json({ items });
    }),
  ),
  http.post(
    `${API}/clients`,
    route("wijzigen", async ({ body, me }) => {
      const b = (await body()) as unknown as S["ClientInput"];
      const fields: Record<string, string> = {};
      if (!/^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$/.test(b.code ?? "")) fields.code = "Gebruik letters, cijfers, - of _ (bijvoorbeeld C-0042).";
      if (!b.display_name?.trim()) fields.display_name = "Vul een naam in.";
      if (Object.keys(fields).length) return invalid(fields);
      if (db.clients.some((c) => c.code === b.code)) return apiError(409, "bestaat_al", "Er is al een cliënt met deze code.");
      const profileId = newId();
      const c: S["Client"] = {
        id: newId(),
        code: b.code,
        display_name: b.display_name.trim(),
        location_id: b.location_id ?? null,
        language: b.language ?? "nl",
        active_profile_id: profileId,
        volume: 60,
        led_mode: "normaal",
        timing: { uitstel_min: 15, pauze_max_min: 30, sessie_max_min: 60 },
        help_profile: { aanspreekvorm: "je" },
        caretaker: {},
        help_settings: { actief: true, spreekpauze_s: 1.6 },
        devices: [],
        created_at: iso(),
        updated_at: iso(),
        archived_at: null,
      };
      db.clients.push(c);
      db.profiles.push({ id: profileId, client_id: c.id, key: "standaard", name: "Standaard", speech_rate: 1, answer_wait_s: 60, button_explanation: true, short_steps: false, active: true });
      audit(me, "client.created", "client", c.id);
      return HttpResponse.json(c, { status: 201 });
    }),
  ),
  http.get(
    `${API}/clients/:clientId`,
    route("lezen", ({ params }) => {
      const c = db.clients.find((x) => x.id === params.clientId);
      return c ? HttpResponse.json(c) : notFound("Deze cliënt");
    }),
  ),
  http.patch(
    `${API}/clients/:clientId`,
    route("wijzigen", async ({ params, body, me }) => {
      const c = db.clients.find((x) => x.id === params.clientId);
      if (!c) return notFound("Deze cliënt");
      const b = (await body()) as S["ClientUpdate"];
      if (b.transcripten_delen !== undefined && me.role !== "admin") {
        return apiError(403, "geen_toegang", "Alleen een beheerder mag transcripten delen aan- of uitzetten.");
      }
      const fields: Record<string, string> = {};
      if (b.display_name !== undefined && !b.display_name.trim()) fields.display_name = "Vul een naam in.";
      if (b.volume !== undefined && (b.volume < 0 || b.volume > 100)) fields.volume = "Volume moet tussen 0 en 100 liggen.";
      const sp = b.help_settings?.spreekpauze_s;
      if (sp !== undefined && (sp < 0.6 || sp > 5)) fields["help_settings.spreekpauze_s"] = "Spreekpauze moet tussen 0,6 en 5 seconden liggen.";
      if (b.active_profile_id && !db.profiles.some((p) => p.id === b.active_profile_id && p.client_id === c.id)) {
        fields.active_profile_id = "Dit profiel hoort niet bij deze cliënt.";
      }
      if (Object.keys(fields).length) return invalid(fields);
      if (b.transcripten_delen !== undefined && b.transcripten_delen !== Boolean(c.transcripten_delen)) {
        audit(me, b.transcripten_delen ? "client.transcripten_delen_aan" : "client.transcripten_delen_uit", "client", c.id);
      }
      Object.assign(c, b, { updated_at: iso() });
      if (b.active_profile_id) for (const p of db.profiles.filter((p) => p.client_id === c.id)) p.active = p.id === b.active_profile_id;
      return HttpResponse.json(c);
    }),
  ),
  http.post(
    `${API}/clients/:clientId/archive`,
    route("wijzigen", ({ params }) => {
      const c = db.clients.find((x) => x.id === params.clientId);
      if (!c) return notFound("Deze cliënt");
      c.archived_at = iso();
      return HttpResponse.json(c);
    }),
  ),
  http.get(
    `${API}/clients/:clientId/activities`,
    route("lezen", ({ params }) => {
      if (!db.clients.some((c) => c.id === params.clientId)) return notFound("Deze cliënt");
      return HttpResponse.json({ items: db.activities.filter((a) => a.client_id === params.clientId).map(fullActivity) });
    }),
  ),
  http.post(
    `${API}/clients/:clientId/activities`,
    route("wijzigen", async ({ params, body }) => {
      if (!db.clients.some((c) => c.id === params.clientId)) return notFound("Deze cliënt");
      const b = (await body()) as unknown as S["ClientActivityInput"];
      const t = db.templates.find((x) => x.id === b.template_id && !x.archived_at);
      if (!t) return invalid({ template_id: "Kies een sjabloon." });
      const taken = db.activities.filter((a) => a.client_id === params.clientId).map((a) => a.key);
      if (b.key && !KEY_RE.test(b.key)) return invalid({ key: "Gebruik kleine letters, cijfers, - of _." });
      if (b.key && taken.includes(b.key)) return apiError(409, "bestaat_al", "Deze cliënt heeft al een activiteit met deze sleutel.");
      const version = b.version ?? t.latest_version;
      if (!versionContent(t.id, version)) return invalid({ version: "Deze versie bestaat niet." });
      const activity: MockActivity = {
        id: newId(),
        client_id: params.clientId!,
        key: b.key ?? uniqueKey(t.slug, taken),
        template_id: t.id,
        template_version: version,
        enabled: b.enabled ?? true,
        overrides: b.overrides ?? {},
        updated_at: iso(),
      };
      db.activities.push(activity);
      return HttpResponse.json(fullActivity(activity), { status: 201 });
    }),
  ),
  http.get(
    `${API}/clients/:clientId/activities/:activityId`,
    route("lezen", ({ params }) => {
      const a = db.activities.find((x) => x.id === params.activityId && x.client_id === params.clientId);
      return a ? HttpResponse.json(fullActivity(a)) : notFound("Deze activiteit");
    }),
  ),
  http.patch(
    `${API}/clients/:clientId/activities/:activityId`,
    route("wijzigen", async ({ params, body }) => {
      const a = db.activities.find((x) => x.id === params.activityId && x.client_id === params.clientId);
      if (!a) return notFound("Deze activiteit");
      const b = (await body()) as S["ClientActivityUpdate"];
      if (b.overrides) {
        const base = versionContent(a.template_id, a.template_version)!;
        const fields = validateContent(mergeContent(base, b.overrides), "overrides");
        if (Object.keys(fields).length) return invalid(fields);
        a.overrides = b.overrides;
      }
      if (b.enabled !== undefined) a.enabled = b.enabled;
      a.updated_at = iso();
      return HttpResponse.json(fullActivity(a));
    }),
  ),
  http.delete(
    `${API}/clients/:clientId/activities/:activityId`,
    route("wijzigen", ({ params }) => {
      const a = db.activities.find((x) => x.id === params.activityId && x.client_id === params.clientId);
      if (!a) return notFound("Deze activiteit");
      db.activities = db.activities.filter((x) => x !== a);
      db.schedules = db.schedules.filter((s) => s.client_activity_id !== a.id);
      return noContent();
    }),
  ),
  http.post(
    `${API}/clients/:clientId/activities/:activityId/upgrade`,
    route("wijzigen", async ({ params, body }) => {
      const a = db.activities.find((x) => x.id === params.activityId && x.client_id === params.clientId);
      if (!a) return notFound("Deze activiteit");
      const b = (await body()) as { version?: number; keep_overrides?: boolean };
      const t = db.templates.find((x) => x.id === a.template_id)!;
      const version = b.version ?? t.latest_version;
      if (!versionContent(t.id, version)) return invalid({ version: "Deze versie bestaat niet." });
      a.template_version = version;
      if (b.keep_overrides === false) a.overrides = {};
      a.updated_at = iso();
      return HttpResponse.json(fullActivity(a));
    }),
  ),
  http.get(
    `${API}/clients/:clientId/profiles`,
    route("lezen", ({ params }) => HttpResponse.json({ items: db.profiles.filter((p) => p.client_id === params.clientId) })),
  ),
  http.post(
    `${API}/clients/:clientId/profiles`,
    route("wijzigen", async ({ params, body }) => {
      const c = db.clients.find((x) => x.id === params.clientId);
      if (!c) return notFound("Deze cliënt");
      const b = (await body()) as unknown as S["ProfileInput"];
      const fields = validateProfile(b);
      if (!b.name?.trim()) fields.name = "Geef het profiel een naam.";
      if (Object.keys(fields).length) return invalid(fields);
      const taken = db.profiles.filter((p) => p.client_id === c.id).map((p) => p.key);
      if (b.key && taken.includes(b.key)) return apiError(409, "bestaat_al", "Er is al een profiel met deze sleutel.");
      const p: S["Profile"] = {
        id: newId(),
        client_id: c.id,
        key: b.key ?? uniqueKey(b.name, taken),
        name: b.name.trim(),
        speech_rate: b.speech_rate ?? 1,
        answer_wait_s: b.answer_wait_s ?? 60,
        button_explanation: b.button_explanation ?? true,
        short_steps: b.short_steps ?? false,
        active: false,
      };
      db.profiles.push(p);
      return HttpResponse.json(p, { status: 201 });
    }),
  ),
  http.patch(
    `${API}/clients/:clientId/profiles/:profileId`,
    route("wijzigen", async ({ params, body }) => {
      const p = db.profiles.find((x) => x.id === params.profileId && x.client_id === params.clientId);
      if (!p) return notFound("Dit profiel");
      const b = (await body()) as S["ProfileUpdate"];
      const fields = validateProfile(b);
      if (b.name !== undefined && !b.name.trim()) fields.name = "Geef het profiel een naam.";
      if (Object.keys(fields).length) return invalid(fields);
      Object.assign(p, b);
      return HttpResponse.json(p);
    }),
  ),
  http.delete(
    `${API}/clients/:clientId/profiles/:profileId`,
    route("wijzigen", ({ params }) => {
      const p = db.profiles.find((x) => x.id === params.profileId && x.client_id === params.clientId);
      if (!p) return notFound("Dit profiel");
      if (p.active) return apiError(409, "actief_profiel", "Het actieve profiel kun je niet verwijderen. Kies eerst een ander profiel.");
      if (db.profiles.filter((x) => x.client_id === p.client_id).length === 1) {
        return apiError(409, "laatste_profiel", "Een cliënt heeft minstens één profiel nodig.");
      }
      db.profiles = db.profiles.filter((x) => x !== p);
      return noContent();
    }),
  ),
  http.get(
    `${API}/clients/:clientId/schedules`,
    route("lezen", ({ params }) => HttpResponse.json({ items: db.schedules.filter((s) => s.client_id === params.clientId) })),
  ),
  http.post(
    `${API}/clients/:clientId/schedules`,
    route("wijzigen", async ({ params, body }) => {
      const b = (await body()) as unknown as S["ScheduleInput"];
      const fields = validateSchedule(b, params.clientId!);
      if (Object.keys(fields).length) return invalid(fields);
      const activity = db.activities.find((a) => a.id === b.client_activity_id)!;
      const taken = db.schedules.filter((s) => s.client_id === params.clientId).map((s) => s.key);
      const s: S["Schedule"] = {
        id: newId(),
        client_id: params.clientId!,
        client_activity_id: b.client_activity_id,
        key: b.key ?? uniqueKey(`p-${activity.key}`, taken),
        time: b.time,
        days: [...b.days].sort(),
        active: b.active ?? true,
      };
      db.schedules.push(s);
      return HttpResponse.json(s, { status: 201 });
    }),
  ),
  http.patch(
    `${API}/clients/:clientId/schedules/:scheduleId`,
    route("wijzigen", async ({ params, body }) => {
      const s = db.schedules.find((x) => x.id === params.scheduleId && x.client_id === params.clientId);
      if (!s) return notFound("Dit planningsmoment");
      const b = (await body()) as S["ScheduleUpdate"];
      const fields = validateSchedule({ ...s, ...b }, params.clientId!);
      if (Object.keys(fields).length) return invalid(fields);
      Object.assign(s, b);
      if (b.days) s.days = [...b.days].sort();
      return HttpResponse.json(s);
    }),
  ),
  http.delete(
    `${API}/clients/:clientId/schedules/:scheduleId`,
    route("wijzigen", ({ params }) => {
      const before = db.schedules.length;
      db.schedules = db.schedules.filter((x) => !(x.id === params.scheduleId && x.client_id === params.clientId));
      return before === db.schedules.length ? notFound("Dit planningsmoment") : noContent();
    }),
  ),

  // ---------------------------------------------------------------- devices
  http.post(
    `${API}/clients/:clientId/pairing-codes`,
    route("wijzigen", ({ params, me }) => {
      if (!db.clients.some((c) => c.id === params.clientId)) return notFound("Deze cliënt");
      const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
      const pick = () => Array.from({ length: 4 }, () => alphabet[Math.floor(Math.random() * alphabet.length)]).join("");
      const code: S["PairingCode"] = { code: `${pick()}-${pick()}`, expires_at: iso(new Date(Date.now() + 15 * 60_000)), client_id: params.clientId! };
      db.pairingCodes.push(code);
      audit(me, "pairing_code.created", "client", params.clientId!);
      return HttpResponse.json(code, { status: 201 });
    }),
  ),
  http.post(`${API}/pairing/claim`, async ({ request }) => {
    const b = (await request.json()) as S["PairingClaim"];
    const normalized = normalizePairingCode(b.code ?? "");
    const code = db.pairingCodes.find((c) => normalizePairingCode(c.code) === normalized && Date.parse(c.expires_at) > Date.now());
    if (!code) return apiError(404, "niet_gevonden", "Deze koppelcode bestaat niet of is verlopen.");
    if (!b.public_key || !b.proof) return apiError(400, "ongeldig", "Het bezitsbewijs klopt niet.");
    db.pairingCodes = db.pairingCodes.filter((c) => c !== code);
    const device: S["Device"] = {
      id: newId(),
      name: `Slingbag ${db.clients.find((c) => c.id === code.client_id)?.display_name ?? ""}`.trim(),
      client_id: code.client_id,
      key_fingerprint: Array.from({ length: 16 }, () => "0123456789abcdef"[Math.floor(Math.random() * 16)]).join(""),
      software_version: b.device_info?.software ?? null,
      last_seen_at: iso(),
      last_seen_via: "relay",
      online: false,
      settings_version: 0,
      applied_version: 0,
      paired_at: iso(),
      revoked_at: null,
    };
    db.devices.push(device);
    db.clients.find((c) => c.id === code.client_id)?.devices?.push(device.id);
    db.statuses[device.id] = { device_id: device.id, online: false, last_seen_at: iso(), last_seen_via: "relay", status: null };
    db.commands[device.id] = [];
    db.packages[device.id] = [];
    const result: S["PairingClaimResult"] = {
      device_id: device.id,
      org_id: db.org.id,
      client_id: code.client_id,
      cloud_keys: [{ key_id: "cloud-demo-1", alg: "Ed25519", public_key: "demo", fingerprint: "0000000000000000", current: true }],
      api_base: typeof location !== "undefined" ? location.origin : "http://localhost",
    };
    return HttpResponse.json(result, { status: 201 });
  }),
  http.get(
    `${API}/devices`,
    route("lezen", ({ request }) => {
      const url = new URL(request.url);
      const clientId = url.searchParams.get("client_id");
      const revoked = url.searchParams.get("include_revoked") === "true";
      return HttpResponse.json({ items: db.devices.filter((d) => (revoked || !d.revoked_at) && (!clientId || d.client_id === clientId)) });
    }),
  ),
  http.get(
    `${API}/devices/:deviceId`,
    route("lezen", ({ params }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      return d ? HttpResponse.json(d) : notFound("Dit apparaat");
    }),
  ),
  http.patch(
    `${API}/devices/:deviceId`,
    route("wijzigen", async ({ params, body }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      if (!d) return notFound("Dit apparaat");
      const b = (await body()) as S["DeviceUpdate"];
      if (b.name !== undefined && !b.name.trim()) return invalid({ name: "Geef het apparaat een naam." });
      if (b.client_id && !db.clients.some((c) => c.id === b.client_id)) return invalid({ client_id: "Kies een cliënt." });
      if (b.name) d.name = b.name.trim();
      if (b.client_id) d.client_id = b.client_id;
      return HttpResponse.json(d);
    }),
  ),
  http.post(
    `${API}/devices/:deviceId/revoke`,
    route("wijzigen", ({ params, me }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      if (!d) return notFound("Dit apparaat");
      d.revoked_at = iso();
      d.online = false;
      audit(me, "device.revoked", "device", d.id);
      return HttpResponse.json(d);
    }),
  ),

  // ---------------------------------------------------------------- sync
  http.get(
    `${API}/clients/:clientId/settings-preview`,
    route("lezen", ({ params }) => {
      if (!db.clients.some((c) => c.id === params.clientId)) return notFound("Deze cliënt");
      return HttpResponse.json(buildPayload(params.clientId!));
    }),
  ),
  http.get(
    `${API}/devices/:deviceId/settings`,
    route("lezen", ({ params }) => {
      const list = db.packages[params.deviceId!];
      if (!list) return notFound("Dit apparaat");
      return HttpResponse.json({ items: [...list].reverse().map((p) => p.summary) });
    }),
  ),
  http.post(
    `${API}/devices/:deviceId/settings`,
    route("wijzigen", ({ params, me }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      if (!d || d.revoked_at) return notFound("Dit apparaat");
      if (!d.client_id) return invalid({ client_id: "Dit apparaat hoort nog niet bij een cliënt." });
      const { payload, errors } = buildPayload(d.client_id);
      if (errors.length) return invalid({ payload: errors.join(" ") });
      const version = d.settings_version + 1;
      const issued = isoSeconds();
      const pkg = { device_id: d.id, version, issued_at: issued, payload, key_id: "cloud-demo-1", signature: fakeSignature(`v${version}`) };
      const summary: S["SettingsPackageSummary"] = { version, issued_at: issued, key_id: "cloud-demo-1", created_by: me.user_id ?? null, acknowledged_at: null, rejected_reason: null };
      db.packages[d.id]!.push({ text: JSON.stringify(pkg), summary });
      d.settings_version = version;
      if (d.online) {
        // Verbonden slingbag haalt het pakket meteen op en past het toe.
        setTimeout(() => {
          summary.acknowledged_at = iso();
          d.applied_version = version;
          setStatus(d.id, { settings_version: version, volume: payload.volume, profiel: payload.profiel });
        }, mockTiming.deviceReplyMs);
      }
      return HttpResponse.json(summary, { status: 201 });
    }),
  ),
  http.get(
    `${API}/devices/:deviceId/settings/latest`,
    route("lezen", ({ params }) => {
      const latest = db.packages[params.deviceId!]?.at(-1);
      if (!latest) return apiError(404, "niet_gevonden", "Er is nog geen instellingenpakket voor dit apparaat.");
      return new HttpResponse(latest.text, { headers: { "Content-Type": "application/json" } });
    }),
  ),
  http.get(
    `${API}/devices/:deviceId/events`,
    route("lezen", ({ params, request }) => {
      if (!db.devices.some((d) => d.id === params.deviceId)) return notFound("Dit apparaat");
      const url = new URL(request.url);
      const type = url.searchParams.get("type");
      const items = db.events.filter((e) => e.device_id === params.deviceId && (!type || e.type === type)).sort((a, b) => b.seq - a.seq);
      return HttpResponse.json(page(items, request));
    }),
  ),
  http.get(
    `${API}/clients/:clientId/conversations`,
    route("lezen", ({ params, request }) => {
      const items: S["StoredConversationSummary"][] = db.events
        .filter((e) => e.client_id === params.clientId && e.summary)
        .sort((a, b) => Date.parse(b.ts) - Date.parse(a.ts))
        .map((e) => ({ ...e.summary!, id: `${e.device_id.slice(0, 8)}-0000-4000-8000-${String(e.seq).padStart(12, "0")}`, device_id: e.device_id, client_id: e.client_id ?? null, seq: e.seq }));
      return HttpResponse.json(page(items, request));
    }),
  ),
  http.post(
    `${API}/relay/devices/:deviceId/events`,
    route("wijzigen", async ({ params, request }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      if (!d) return notFound("Dit apparaat");
      const b = (await request.json()) as S["SignedEventBatch"];
      if (!b.signature || b.device_id !== d.id) return apiError(400, "ongeldig", "De batch is niet door dit apparaat ondertekend.");
      let accepted = 0;
      let duplicates = 0;
      const seen = new Set(db.events.filter((e) => e.device_id === d.id).map((e) => e.seq));
      for (const e of b.events) {
        if (seen.has(e.seq)) {
          duplicates++;
          continue;
        }
        seen.add(e.seq);
        accepted++;
        db.events.push({ ...e, device_id: d.id, client_id: d.client_id ?? null, received_at: iso(), via: "relay" });
      }
      let ack = 0;
      while (seen.has(ack + 1)) ack++;
      d.last_seen_at = iso();
      d.last_seen_via = "relay";
      const signed: S["EventAck"] = {
        device_id: d.id,
        ack_seq: ack,
        ts: isoSeconds(),
        key_id: "demo-cloud",
        signature: `demo-ack-${d.id}-${ack}`,
      };
      return HttpResponse.json({ accepted, duplicates, ack_seq: ack, ack: signed });
    }),
  ),
  http.post(
    `${API}/relay/devices/:deviceId/settings-ack`,
    route("wijzigen", async ({ params, body }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      if (!d) return notFound("Dit apparaat");
      const b = signedReportBody<S["SettingsAck"]>(await body(), d.id, "settings_result");
      if (!b) return unsignedReport();
      const pkg = db.packages[d.id]?.find((p) => p.summary.version === b.version);
      if (!pkg) return notFound("Dit pakket");
      if (b.result === "toegepast") {
        pkg.summary.acknowledged_at = iso();
        d.applied_version = Math.max(d.applied_version, b.version);
      } else {
        pkg.summary.rejected_reason = (b.errors ?? []).join(" ") || "Geweigerd door de slingbag.";
      }
      return noContent();
    }),
  ),
  http.post(
    `${API}/devices/:deviceId/relay-token`,
    route("wijzigen", ({ params }) => {
      if (!db.devices.some((d) => d.id === params.deviceId)) return notFound("Dit apparaat");
      const token: S["RelayToken"] = {
        device_id: params.deviceId!,
        scope: ["log"],
        issued_at: isoSeconds(),
        expires_at: isoSeconds(new Date(Date.now() + 5 * 60_000)),
        key_id: "cloud-demo-1",
        signature: fakeSignature("relay"),
      };
      return HttpResponse.json(token, { status: 201 });
    }),
  ),

  // ---------------------------------------------------------------- live
  http.get(
    `${API}/devices/:deviceId/commands`,
    route("lezen", ({ params }) => {
      const list = db.commands[params.deviceId!];
      return list ? HttpResponse.json({ items: [...list].sort((a, b) => Date.parse(b.issued_at) - Date.parse(a.issued_at)) }) : notFound("Dit apparaat");
    }),
  ),
  http.post(
    `${API}/devices/:deviceId/commands`,
    route("wijzigen", async ({ params, body, me }) => {
      const d = db.devices.find((x) => x.id === params.deviceId);
      if (!d || d.revoked_at) return notFound("Dit apparaat");
      const b = await body();
      const fields = validateCommand(b, d.id);
      if (fields) return invalid(fields);
      const issued = new Date();
      const token: S["CommandToken"] = {
        cmd_id: newId(),
        device_id: d.id,
        command: b.command as S["Command"],
        args: (b.args ?? {}) as Record<string, unknown>,
        issued_at: isoSeconds(issued),
        expires_at: isoSeconds(new Date(issued.getTime() + 60_000)),
        key_id: "cloud-demo-1",
        signature: fakeSignature("opdracht"),
      };
      const delivery = d.online ? "websocket" : "relay_nodig";
      const record: S["CommandRecord"] = {
        cmd_id: token.cmd_id,
        command: token.command,
        args: token.args,
        issued_by: me.user_id ?? null,
        issued_at: iso(issued),
        expires_at: iso(new Date(issued.getTime() + 60_000)),
        delivered_via: d.online ? "websocket" : null,
        acked_at: null,
        result: null,
        message: null,
      };
      db.commands[d.id]!.unshift(record);
      if (d.online) {
        setTimeout(() => {
          record.acked_at = iso();
          record.result = "ok";
          record.message = "Uitgevoerd.";
          applyCommand(d.id, record);
          mockLive.emit({ t: "command_result", device_id: d.id, cmd_id: record.cmd_id, result: "ok", message: "Uitgevoerd." });
        }, mockTiming.deviceReplyMs);
      }
      return HttpResponse.json({ token, delivery }, { status: 201 });
    }),
  ),
  http.get(
    `${API}/devices/:deviceId/status`,
    route("lezen", ({ params }) => {
      const s = db.statuses[params.deviceId!];
      return s ? HttpResponse.json(s) : notFound("Dit apparaat");
    }),
  ),
  http.post(
    `${API}/relay/devices/:deviceId/status`,
    route("wijzigen", async ({ params, body }) => {
      if (!db.statuses[params.deviceId!]) return notFound("Dit apparaat");
      const b = signedReportBody<S["DeviceStatus"] & { t?: string }>(await body(), params.deviceId!, "status");
      if (!b) return unsignedReport();
      const { t: _t, ...status } = b;
      setStatus(params.deviceId!, status, "relay");
      return noContent();
    }),
  ),
  http.post(
    `${API}/relay/devices/:deviceId/command-acks`,
    route("wijzigen", async ({ params, body }) => {
      const list = db.commands[params.deviceId!];
      if (!list) return notFound("Dit apparaat");
      const b = signedReportBody<S["CommandAck"]>(await body(), params.deviceId!, "command_ack");
      if (!b) return unsignedReport();
      const record = list.find((c) => c.cmd_id === b.cmd_id);
      if (!record) return notFound("Deze opdracht");
      if (!record.acked_at) {
        record.acked_at = iso();
        record.result = b.result;
        record.message = b.message ?? null;
        record.delivered_via = record.delivered_via ?? "relay";
        if (b.result === "ok") applyCommand(params.deviceId!, record);
      }
      mockLive.emit({ t: "command_result", device_id: params.deviceId!, cmd_id: b.cmd_id, result: b.result, ...(b.message ? { message: b.message } : {}) });
      return noContent();
    }),
  ),

  // ---------------------------------------------------------------- patronen en suggesties
  http.get(
    `${API}/trends/patterns/settings`,
    route("lezen", () => HttpResponse.json(db.patternSettings satisfies S["PatternSettings"])),
  ),
  http.put(
    `${API}/trends/patterns/settings`,
    route("admin", async ({ me, body }) => {
      const b = (await body()) as Partial<S["PatternSettings"]>;
      const fields: Record<string, string> = {};
      if (!Number.isInteger(b.min_count) || b.min_count! < 2 || b.min_count! > 20) fields.min_count = "Kies 2 tot en met 20 keer.";
      if (!Number.isInteger(b.window_days) || b.window_days! < 7 || b.window_days! > 90) fields.window_days = "Kies 7 tot en met 90 dagen.";
      if (Object.keys(fields).length) return invalid(fields);
      db.patternSettings = { min_count: b.min_count!, window_days: b.window_days! };
      audit(me, "pattern_settings.updated", "organisation", db.org.id, { ...db.patternSettings });
      return HttpResponse.json(db.patternSettings);
    }),
  ),
  http.get(
    `${API}/trends/patterns`,
    route("lezen", ({ request, me }) => {
      const status = new URL(request.url).searchParams.get("status") ?? "actief";
      const items = db.patterns
        .filter((p) => status === "alle" || p.status === status)
        .map((p) => ({ ...p, client_name: db.clients.find((c) => c.id === p.client_id)?.display_name ?? p.client_code }));
      audit(me, "pattern.list_viewed", "organisation", db.org.id, { count: items.length });
      return HttpResponse.json({ items, settings: db.patternSettings } satisfies S["PatternList"]);
    }),
  ),
  http.get(
    `${API}/trends/clients/:clientId/patterns`,
    route("lezen", ({ params, me }) => {
      if (!db.clients.some((c) => c.id === params.clientId)) return notFound("Deze cliënt");
      const items = db.patterns.filter((p) => p.client_id === params.clientId);
      audit(me, "client.patterns_viewed", "client", params.clientId!, { count: items.length });
      return HttpResponse.json({ items, settings: db.patternSettings } satisfies S["PatternList"]);
    }),
  ),
  http.post(
    `${API}/trends/patterns/analyse`,
    route("wijzigen", ({ me }) => {
      // De demo heeft geen echte gegevens om te groeperen: de bestaande patronen blijven staan.
      audit(me, "pattern.analysed", "organisation", db.org.id, {});
      return HttpResponse.json({
        analysed_clients: db.clients.filter((c) => !c.archived_at).length,
        new_patterns: 0,
        updated_patterns: db.patterns.length,
        decreased_patterns: 0,
        suggestions_created: 0,
        pending_suggestions: 0,
        budget_exceeded: budgetStatus().exceeded,
      } satisfies S["PatternAnalysis"]);
    }),
  ),
  http.post(
    `${API}/trends/suggestions/:suggestionId/feedback`,
    route("wijzigen", async ({ params, me, body }) => {
      const pattern = db.patterns.find((p) => p.suggestions.some((s) => s.id === params.suggestionId));
      const suggestion = pattern?.suggestions.find((s) => s.id === params.suggestionId);
      if (!pattern || !suggestion) return notFound("Deze suggestie");
      const b = (await body()) as { status?: string; note?: string | null };
      if (b.status !== "gedaan" && b.status !== "niet_nuttig") return invalid({ status: "Kies gedaan of niet_nuttig." });
      const note = (b.note ?? "").trim();
      if (note.length > 500) return invalid({ note: "Hooguit 500 tekens." });
      const now = iso();
      const doneAt = b.status === "gedaan" ? (suggestion.status === "gedaan" && suggestion.done_at ? suggestion.done_at : now) : null;
      Object.assign(suggestion, { status: b.status, note: note || null, done_at: doneAt, acted_by: me.user_id, acted_at: now });
      if (doneAt) suggestion.effect = mockEffect(doneAt, pattern.occurrences, 0, pattern.window_days);
      else delete suggestion.effect;
      audit(me, "pattern_suggestion.feedback", "pattern_suggestion", suggestion.id, { status: b.status, pattern_id: pattern.id });
      return HttpResponse.json(suggestion satisfies S["PatternSuggestion"]);
    }),
  ),

  // ---------------------------------------------------------------- trends
  http.get(
    `${API}/trends/overview`,
    route("lezen", ({ request }) => {
      const { from, to } = range(request);
      const location = new URL(request.url).searchParams.get("location_id");
      const clients = db.clients.filter((c) => !c.archived_at && (!location || c.location_id === location));
      const length = to.getTime() - from.getTime();
      const prevFrom = new Date(from.getTime() - length);
      const clientIds = new Set(clients.map((c) => c.id));
      const totals = computeSeries(inRange(db.events.filter((e) => e.client_id && clientIds.has(e.client_id)), from, to), from.toISOString().slice(0, 10));
      return HttpResponse.json({
        from: iso(from),
        to: iso(to),
        totals,
        clients: clients.map((c) => {
          const mine = db.events.filter((e) => e.client_id === c.id);
          const now = computeSeries(inRange(mine, from, to), "");
          const prev = computeSeries(inRange(mine, prevFrom, from), "");
          return {
            client_id: c.id,
            code: c.code,
            display_name: c.display_name,
            help_conversations: now.help_conversations,
            urgent: now.urgent,
            change_pct: prev.help_conversations ? Math.round(((now.help_conversations - prev.help_conversations) / prev.help_conversations) * 100) : null,
          };
        }),
      } satisfies S["TrendOverview"]);
    }),
  ),
  http.get(
    `${API}/trends/clients/:clientId/aggregates`,
    route("lezen", ({ params, request }) => {
      if (!db.clients.some((c) => c.id === params.clientId)) return notFound("Deze cliënt");
      const { from, to } = range(request);
      const granularity = new URL(request.url).searchParams.get("granularity") === "week" ? "week" : "dag";
      const series = bucketSeries(db.events.filter((e) => e.client_id === params.clientId), from, to, granularity);
      return HttpResponse.json({ client_id: params.clientId!, granularity, series } satisfies S["TrendAggregates"]);
    }),
  ),
  http.get(
    `${API}/trends/clients/:clientId/digests`,
    route("lezen", ({ params }) =>
      HttpResponse.json({ items: db.digests.filter((d) => d.client_id === params.clientId).sort((a, b) => b.period_start.localeCompare(a.period_start)) }),
    ),
  ),
  http.post(
    `${API}/trends/clients/:clientId/digests`,
    route("wijzigen", async ({ params, body }) => {
      const c = db.clients.find((x) => x.id === params.clientId);
      if (!c) return notFound("Deze cliënt");
      if (budgetStatus().exceeded) return budgetOp();
      const b = (await body()) as { period_start?: string };
      if (!b.period_start || !/^\d{4}-\d{2}-\d{2}$/.test(b.period_start)) return invalid({ period_start: "Kies een week." });
      const start = mondayOf(new Date(`${b.period_start}T12:00:00`));
      db.digests = db.digests.filter((d) => !(d.client_id === c.id && d.period_start === start));
      const digest: S["Digest"] = { id: newId(), client_id: c.id, period_start: start, period_end: addDays(start, 6), status: "bezig", model: null, summary: null, signals: [], created_at: iso() };
      db.digests.push(digest);
      setTimeout(() => {
        const from = new Date(`${start}T00:00:00`);
        const to = new Date(from.getTime() + 7 * 86_400_000);
        const figures = sumSeries(bucketSeries(db.events.filter((e) => e.client_id === c.id), from, to, "dag"), start);
        Object.assign(digest, { status: "klaar", model: "demo (geen AI)", figures, ...makeDigestSummary(figures, c.display_name) });
      }, mockTiming.digestMs);
      return HttpResponse.json(digest, { status: 202 });
    }),
  ),
  http.get(
    `${API}/trends/digests/:digestId`,
    route("lezen", ({ params }) => {
      const d = db.digests.find((x) => x.id === params.digestId);
      return d ? HttpResponse.json(d) : notFound("Dit weekoverzicht");
    }),
  ),
  http.get(
    `${API}/trends/questions`,
    route("lezen", ({ request }) =>
      HttpResponse.json(page([...db.questions].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at)), request)),
    ),
  ),
  http.post(
    `${API}/trends/questions`,
    route("lezen", async ({ body }) => {
      if (budgetStatus().exceeded) return budgetOp();
      const b = (await body()) as { question?: string; client_id?: string };
      const question = (b.question ?? "").trim();
      if (!question) return invalid({ question: "Stel een vraag." });
      if (question.length > 1000) return invalid({ question: "Hooguit 1000 tekens." });
      const q: S["TrendQuestion"] = {
        id: newId(),
        question,
        client_id: b.client_id ?? null,
        model: "demo (geen AI)",
        created_at: iso(),
        ...answerQuestion(question, b.client_id ?? null),
      };
      db.questions.push(q);
      return HttpResponse.json(q);
    }),
  ),

  // ---------------------------------------------------------------- ai
  http.get(`${API}/ai/settings`, route("lezen", () => HttpResponse.json(db.aiSettings))),
  http.put(
    `${API}/ai/settings`,
    route("admin", async ({ body, me }) => {
      const b = (await body()) as S["AiSettingsInput"];
      if (b.monthly_budget_eur != null && b.monthly_budget_eur < 0) return invalid({ monthly_budget_eur: "Het budget kan niet negatief zijn." });
      if (b.zdr_only !== undefined && b.zdr_only !== db.aiSettings.zdr_only) {
        audit(me, b.zdr_only ? "ai.zdr_only.aan" : "ai.zdr_only.uit", "ai_settings", null);
      }
      Object.assign(db.aiSettings, b, { updated_at: iso() });
      return HttpResponse.json(db.aiSettings);
    }),
  ),
  http.get(`${API}/ai/budget`, route("lezen", ({ me }) => HttpResponse.json(budgetStatus(me.role === "admin")))),

  // ---------------------------------------------------------------- transcripten
  // Alleen beheerder en begeleider; elke keer dat een transcript wordt geopend, komt dat in het auditlog.
  http.get(
    `${API}/clients/:clientId/transcripts`,
    route("wijzigen", ({ params, request, me }) => {
      const client = db.clients.find((c) => c.id === params.clientId);
      if (!client) return notFound("Deze cliënt");
      const now = Date.now();
      const limit = Number(new URL(request.url).searchParams.get("limit") ?? 50);
      const items: S["TranscriptSummary"][] = db.transcripts
        .filter((t) => t.client_id === params.clientId && Date.parse(t.expires_at) > now)
        .sort((a, b) => Date.parse(b.started_at) - Date.parse(a.started_at))
        .slice(0, limit)
        .map(({ content: _content, ...summary }) => summary);
      audit(me, "transcript.listed", "client", client.id, { count: items.length });
      return HttpResponse.json({ items, transcripten_delen: Boolean(client.transcripten_delen) });
    }),
  ),
  http.get(
    `${API}/transcripts/:transcriptId`,
    route("wijzigen", ({ params, me }) => {
      const t = db.transcripts.find((x) => x.id === params.transcriptId && Date.parse(x.expires_at) > Date.now());
      if (!t) return notFound("Dit transcript");
      audit(me, "transcript.viewed", "conversation_transcript", t.id, { client_id: t.client_id });
      return HttpResponse.json(t);
    }),
  ),
  http.get(
    `${API}/ai/models`,
    route("lezen", () =>
      HttpResponse.json({
        items: [
          { id: "anthropic/claude-sonnet-5.5", label: "Claude Sonnet 5.5", tasks: ["gesprek", "geheugen", "trends"], default_for: ["gesprek", "geheugen", "trends"] },
          { id: "anthropic/claude-haiku-5.5", label: "Claude Haiku 5.5", tasks: ["gesprek", "geheugen", "trends"], note: "Sneller en goedkoper; kwaliteit nog niet vergeleken." },
          { id: "mistralai/voxtral-small", label: "Voxtral", tasks: ["transcriptie"], default_for: ["transcriptie"] },
          { id: "google/gemini-tts", label: "Gemini TTS", tasks: ["spraak"], default_for: ["spraak"] },
        ] satisfies S["AiModel"][],
      }),
    ),
  ),
  http.get(
    `${API}/ai/usage`,
    route("lezen", ({ request }) => {
      const { from, to } = range(request);
      const groupBy = (new URL(request.url).searchParams.get("group_by") ?? "doel") as S["AiUsageReport"]["group_by"];
      const rows = [
        { key: "gesprek", calls: 412, input_tokens: 980_000, output_tokens: 61_000, cost_usd: 3.86, avg_latency_ms: 1450 },
        { key: "transcriptie", calls: 430, audio_ms: 3_100_000, cost_usd: 0.52, avg_latency_ms: 620 },
        { key: "spraak", calls: 455, cost_usd: 0.91, avg_latency_ms: 840 },
        { key: "geheugen", calls: 118, input_tokens: 240_000, output_tokens: 22_000, cost_usd: 1.05, avg_latency_ms: 2100 },
        { key: "trends", calls: 9, input_tokens: 41_000, output_tokens: 5_000, cost_usd: 0.2, avg_latency_ms: 3900 },
      ];
      return HttpResponse.json({
        from: iso(from),
        to: iso(to),
        group_by: groupBy,
        rows,
        total_cost_usd: Math.round(rows.reduce((a, r) => a + r.cost_usd, 0) * 100) / 100,
      } satisfies S["AiUsageReport"]);
    }),
  ),
];

function range(request: Request): { from: Date; to: Date } {
  const url = new URL(request.url);
  const to = url.searchParams.get("to") ? new Date(url.searchParams.get("to")!) : new Date();
  const from = url.searchParams.get("from") ? new Date(url.searchParams.get("from")!) : new Date(to.getTime() - 28 * 86_400_000);
  return { from, to };
}

function validateProfile(b: Partial<S["ProfileInput"]>): Record<string, string> {
  const fields: Record<string, string> = {};
  if (b.key !== undefined && !KEY_RE.test(b.key)) fields.key = "Gebruik kleine letters, cijfers, - of _.";
  if (b.speech_rate !== undefined && (b.speech_rate < 0.7 || b.speech_rate > 1.3)) fields.speech_rate = "Spreeksnelheid moet tussen 0,7 en 1,3 liggen.";
  if (b.answer_wait_s !== undefined && (b.answer_wait_s < 10 || b.answer_wait_s > 600 || !Number.isInteger(b.answer_wait_s))) {
    fields.answer_wait_s = "Wachttijd moet tussen 10 en 600 seconden liggen.";
  }
  if (b.name !== undefined && b.name.length > 40) fields.name = "Hooguit 40 tekens.";
  return fields;
}

function validateSchedule(b: Partial<S["ScheduleInput"]>, clientId: string): Record<string, string> {
  const fields: Record<string, string> = {};
  if (!db.activities.some((a) => a.id === b.client_activity_id && a.client_id === clientId)) fields.client_activity_id = "Kies een activiteit.";
  if (!TIME_RE.test(b.time ?? "")) fields.time = "Vul een tijd in, bijvoorbeeld 10:30.";
  if (!Array.isArray(b.days) || b.days.length === 0) fields.days = "Kies minstens één dag.";
  return fields;
}

