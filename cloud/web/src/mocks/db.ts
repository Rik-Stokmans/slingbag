// In-memory gegevens voor de nep-API (demomodus en tests). Alles is verzonnen voorbeelddata van een
// fictieve organisatie; er gaat niets naar een server.
import type { Schemas } from "../api/client";
import { defaultPatternSettings, seedPatterns } from "./patterns";

type S = Schemas;

let counter = 0;
export function newId(): string {
  if (typeof crypto !== "undefined" && "randomUUID" in crypto) return crypto.randomUUID();
  counter++;
  return `00000000-0000-4000-8000-${counter.toString(16).padStart(12, "0")}`;
}

const id = (n: number) => `8a1f0c2e-0000-4000-8000-${n.toString(16).padStart(12, "0")}`;

export const ids = {
  org: id(1),
  locLinde: id(10),
  locVeldhoven: id(11),
  userAdmin: id(20),
  userAnna: id(21),
  userBas: id(22),
  userInvite: id(23),
  tplKoffie: id(30),
  tplWandelen: id(31),
  tplPlanten: id(32),
  clientHenk: id(40),
  clientRiet: id(41),
  clientJoop: id(42),
  deviceHenk: id(60),
  deviceRiet: id(61),
};

export interface MockSettingsPackage {
  text: string;
  summary: S["SettingsPackageSummary"];
}

export interface MockDb {
  org: S["Organisation"];
  locations: S["Location"][];
  staff: S["StaffMember"][];
  templates: S["Template"][];
  versions: S["TemplateVersion"][];
  clients: S["Client"][];
  activities: (Omit<S["ClientActivity"], "content" | "latest_version" | "update_available" | "template_title">)[];
  profiles: S["Profile"][];
  schedules: S["Schedule"][];
  devices: S["Device"][];
  statuses: Record<string, S["DeviceStatusRecord"]>;
  commands: Record<string, S["CommandRecord"][]>;
  packages: Record<string, MockSettingsPackage[]>;
  events: S["StoredEvent"][];
  pairingCodes: S["PairingCode"][];
  digests: S["Digest"][];
  questions: S["TrendQuestion"][];
  /** Patronen per cliënt met suggesties (signalen, geen diagnoses). */
  patterns: S["Pattern"][];
  patternSettings: S["PatternSettings"];
  aiSettings: S["AiSettings"];
  /** AI-kosten van deze kalendermaand in euro (voor de budgetstatus). */
  aiSpentEur: number;
  /** Gedeelde transcripten (alleen van cliënten met transcripten delen aan). */
  transcripts: S["Transcript"][];
  audit: S["AuditEntry"][];
}

const now = () => new Date();
const iso = (d: Date) => d.toISOString();
const daysAgo = (n: number) => new Date(Date.now() - n * 86_400_000);

function spoken(tekst: string): S["SpokenItem"] {
  return { tekst, opname: null };
}

const koffieV1: S["ActivityContent"] = {
  naam: "Koffie zetten",
  uitnodiging: spoken("Het is koffietijd. Zullen we samen koffie zetten?"),
  stappen: [
    { tekst: "Pak je favoriete kopje uit de kast.", kort: "Kopje pakken.", opname: null },
    { tekst: "Zet het kopje onder het koffiezetapparaat.", kort: "Kopje onder het apparaat.", opname: null },
    { tekst: "Druk op de grote knop van het apparaat.", kort: "Knop indrukken.", opname: null },
  ],
  afsluiting: spoken("Goed gedaan. Geniet van je koffie!"),
  en: {
    naam: "Making coffee",
    uitnodiging: spoken("It's coffee time. Shall we make coffee together?"),
    stappen: [spoken("Take your favourite cup."), spoken("Put the cup under the coffee machine."), spoken("Press the big button.")],
    afsluiting: spoken("Well done. Enjoy your coffee!"),
  },
};

const koffieV2: S["ActivityContent"] = {
  ...koffieV1,
  stappen: [
    { tekst: "Pak je favoriete kopje uit de kast.", kort: "Kopje pakken.", opname: null },
    { tekst: "Kijk of er water in het reservoir zit. Zo niet, vul het dan bij de kraan.", kort: "Water controleren.", opname: null },
    { tekst: "Zet het kopje onder het koffiezetapparaat.", kort: "Kopje onder het apparaat.", opname: null },
    { tekst: "Druk op de grote knop van het apparaat.", kort: "Knop indrukken.", opname: null },
  ],
  en: {
    ...koffieV1.en!,
    stappen: [
      spoken("Take your favourite cup."),
      spoken("Check if there is water in the tank."),
      spoken("Put the cup under the coffee machine."),
      spoken("Press the big button."),
    ],
  },
};

const wandelen: S["ActivityContent"] = {
  naam: "Wandeling",
  uitnodiging: spoken("Het is mooi weer. Heb je zin in een korte wandeling?"),
  stappen: [
    { tekst: "Trek je jas en je wandelschoenen aan.", kort: "Jas en schoenen aan.", opname: null },
    { tekst: "Neem je sleutels mee en doe de deur achter je dicht.", kort: "Sleutels mee.", opname: null },
    { tekst: "Loop het rondje om het park en kom daarna weer naar huis.", kort: "Rondje park.", opname: null },
  ],
  afsluiting: spoken("Lekker even buiten geweest. Goed gedaan!"),
  en: null,
};

const planten: S["ActivityContent"] = {
  naam: "Planten water geven",
  uitnodiging: spoken("De planten hebben dorst. Wil je ze water geven?"),
  stappen: [
    { tekst: "Vul de gieter tot de helft met water.", kort: "Gieter half vullen.", opname: null },
    { tekst: "Geef elke plant op de vensterbank een scheutje water.", kort: "Planten water geven.", opname: null },
    { tekst: "Zet de gieter terug onder het aanrecht.", kort: "Gieter terugzetten.", opname: null },
  ],
  afsluiting: spoken("De planten zijn blij. Dank je wel!"),
  en: null,
};

const defaultTiming: S["Timing"] = { uitstel_min: 15, pauze_max_min: 30, sessie_max_min: 60 };

function client(
  idValue: string,
  code: string,
  name: string,
  location: string,
  activeProfile: string,
  devices: string[],
  extra: Partial<S["Client"]> = {},
): S["Client"] {
  return {
    id: idValue,
    code,
    display_name: name,
    location_id: location,
    language: "nl",
    active_profile_id: activeProfile,
    volume: 60,
    led_mode: "normaal",
    timing: { ...defaultTiming },
    help_profile: { aanspreekvorm: "je", over: "", noodplan: "Bel bij direct gevaar 112." },
    caretaker: {
      naam: "Team De Linde",
      relatie: "zorgteam",
      bereikbaar: true,
      tijden: [{ van: "08:00", tot: "17:00", dagen: [1, 2, 3, 4, 5] }],
    },
    help_settings: {
      actief: true,
      geheugen_bijwerken: true,
      gesprekken_bewaren: false,
      bewaartermijn_dagen: 7,
      spreekpauze_s: 1.6,
      stilte_s: 10,
      gesprek_max_min: 20,
    },
    devices,
    created_at: iso(daysAgo(60)),
    updated_at: iso(daysAgo(2)),
    archived_at: null,
    ...extra,
  };
}

function profile(
  idValue: string,
  clientId: string,
  key: string,
  name: string,
  active: boolean,
  extra: Partial<S["Profile"]> = {},
): S["Profile"] {
  return {
    id: idValue,
    client_id: clientId,
    key,
    name,
    speech_rate: 1,
    answer_wait_s: 60,
    button_explanation: true,
    short_steps: false,
    active,
    ...extra,
  };
}

// Voorspelbare pseudo-willekeur, zodat demo en tests altijd dezelfde cijfers tonen.
function prng(seed: number) {
  let s = seed >>> 0;
  return () => {
    s = (s * 1664525 + 1013904223) >>> 0;
    return s / 0x100000000;
  };
}

const categories = ["orientatie", "herinnering", "gezelschap", "activiteit", "praktisch", "onrust", "gezondheid", "begeleider"] as const;
const outcomes = ["opgelost", "activiteit_gestart", "begeleider_ingeschakeld", "afgebroken", "niet_begrepen"] as const;
const summaryTexts: Record<string, string> = {
  orientatie: "Vroeg welke dag het is en of er vandaag bezoek komt.",
  herinnering: "Wilde weten hoe laat de medicijnen genomen moeten worden.",
  gezelschap: "Wilde even praten over vroeger en de tuin.",
  activiteit: "Vroeg wat de volgende stap van het koffiezetten was.",
  praktisch: "Zocht de afstandsbediening van de televisie.",
  onrust: "Voelde zich onrustig in de avond; samen een rustig liedje gezocht.",
  gezondheid: "Gaf aan last te hebben van een pijnlijke knie.",
  begeleider: "Vroeg of iemand van het team langs kon komen.",
};

/** Maakt gebeurtenissen (hulpgesprekken, activiteiten, begeleiderhulp) voor de afgelopen dagen. */
function seedEvents(deviceId: string, clientId: string, seed: number, intensity: number): S["StoredEvent"][] {
  const rand = prng(seed);
  const events: S["StoredEvent"][] = [];
  let seq = 1;
  for (let day = 90; day >= 0; day--) {
    const date = daysAgo(day);
    // Lichte toename in de laatste twee weken, zodat er een signaal te zien is.
    const trend = day < 14 ? 1.4 : 1;
    const conversations = Math.round(rand() * 3 * intensity * trend);
    const lastCategoryToday = new Set<string>();
    for (let i = 0; i < conversations; i++) {
      const hour = rand() < 0.35 ? 19 + Math.floor(rand() * 3) : 8 + Math.floor(rand() * 10);
      const ts = new Date(date);
      ts.setHours(hour, Math.floor(rand() * 60), 0, 0);
      const category = categories[Math.floor(rand() * (rand() < 0.5 ? 2 : categories.length))]!;
      const outcome = outcomes[Math.floor(rand() * rand() * outcomes.length)]!;
      lastCategoryToday.add(category);
      events.push({
        seq: seq++,
        ts: ts.toISOString(),
        type: "gesprek_samenvatting",
        session: "",
        state: "rust",
        activity: "",
        step: null,
        detail: "",
        summary: {
          category,
          outcome,
          urgent: rand() < 0.03,
          turns: 2 + Math.floor(rand() * 6),
          misunderstandings: rand() < 0.3 ? 1 + Math.floor(rand() * 2) : 0,
          duration_s: 40 + Math.floor(rand() * 200),
          started_at: ts.toISOString(),
          text: summaryTexts[category] ?? "Kort gesprek.",
        },
        device_id: deviceId,
        client_id: clientId,
        received_at: ts.toISOString(),
        via: rand() < 0.8 ? "direct" : "relay",
      });
    }
    if (rand() < 0.85) {
      const ts = new Date(date);
      ts.setHours(10, 30, 0, 0);
      const activity = rand() < 0.7 ? "koffie" : "wandelen";
      const base = { session: `s-${seq}`, device_id: deviceId, client_id: clientId, via: "direct" as const, detail: "" };
      events.push({ ...base, seq: seq++, ts: ts.toISOString(), received_at: ts.toISOString(), type: "uitnodiging", state: "uitnodiging", activity, step: null });
      if (rand() < 0.4) {
        const step = activity === "koffie" ? (rand() < 0.6 ? 1 : 2) : Math.floor(rand() * 3);
        const soort = (["aanwijzing", "voorgedaan", "overgenomen"] as const)[Math.floor(rand() * rand() * 3)]!;
        events.push({ ...base, seq: seq++, ts: ts.toISOString(), received_at: ts.toISOString(), type: "hulp_begeleider", state: "begeleiding", activity, step, detail: soort });
      }
      if (rand() < 0.8) {
        events.push({ ...base, seq: seq++, ts: ts.toISOString(), received_at: ts.toISOString(), type: "afgerond", state: "afronden", activity, step: null });
      }
    }
  }
  return events;
}

export function createSeed(): MockDb {
  const created = iso(daysAgo(120));
  const db: MockDb = {
    org: { id: ids.org, name: "Zorggroep De Linde (demo)", slug: "demo-zorg", created_at: created, transcript_bewaartermijn_dagen: 30 },
    locations: [
      { id: ids.locLinde, name: "De Linde, Eindhoven", address: "Lindelaan 12, Eindhoven", created_at: created, archived_at: null },
      { id: ids.locVeldhoven, name: "Wijkteam Veldhoven", address: null, created_at: created, archived_at: null },
    ],
    staff: [
      { user_id: ids.userAdmin, email: "beheer@delinde.example", display_name: "Mira Beheer", role: "admin", location_id: null, invited: false },
      { user_id: ids.userAnna, email: "anna@delinde.example", display_name: "Anna de Wit", role: "begeleider", location_id: ids.locLinde, invited: false },
      { user_id: ids.userBas, email: "bas@delinde.example", display_name: "Bas Smit", role: "alleen_lezen", location_id: ids.locVeldhoven, invited: false },
      { user_id: ids.userInvite, email: "nieuw@delinde.example", display_name: "", role: "begeleider", location_id: ids.locLinde, invited: true },
    ],
    templates: [
      { id: ids.tplKoffie, slug: "koffie", title: "Koffie zetten", description: "Stap voor stap een kopje koffie zetten met het apparaat.", category: "Huishouden", latest_version: 2, created_at: created, archived_at: null },
      { id: ids.tplWandelen, slug: "wandelen", title: "Korte wandeling", description: "Een rondje om het park.", category: "Bewegen", latest_version: 1, created_at: created, archived_at: null },
      { id: ids.tplPlanten, slug: "planten", title: "Planten water geven", description: "", category: "Huishouden", latest_version: 1, created_at: created, archived_at: null },
    ],
    versions: [
      { id: newId(), template_id: ids.tplKoffie, version: 1, content: koffieV1, change_note: "Eerste versie.", created_by: ids.userAnna, created_at: created },
      { id: newId(), template_id: ids.tplKoffie, version: 2, content: koffieV2, change_note: "Stap toegevoegd: water controleren.", created_by: ids.userAnna, created_at: iso(daysAgo(5)) },
      { id: newId(), template_id: ids.tplWandelen, version: 1, content: wandelen, change_note: "Eerste versie.", created_by: ids.userAnna, created_at: created },
      { id: newId(), template_id: ids.tplPlanten, version: 1, content: planten, change_note: "Eerste versie.", created_by: ids.userAdmin, created_at: created },
    ],
    clients: [],
    activities: [],
    profiles: [],
    schedules: [],
    devices: [],
    statuses: {},
    commands: {},
    packages: {},
    events: [],
    pairingCodes: [],
    digests: [],
    questions: [],
    patterns: [],
    patternSettings: { ...defaultPatternSettings },
    aiSettings: {
      chat_model: "anthropic/claude-sonnet-5.5",
      memory_model: "anthropic/claude-sonnet-5.5",
      transcription_model: "mistralai/voxtral-small",
      speech_model: "google/gemini-tts",
      speech_voice: "Kore",
      trends_model: "anthropic/claude-sonnet-5.5",
      reasoning_effort: "low",
      zdr_only: true,
      monthly_budget_eur: 25,
      updated_at: created,
    },
    aiSpentEur: 6.12,
    transcripts: [],
    audit: [],
  };

  const profHenkStd = id(50);
  const profHenkRustig = id(51);
  const profRietStd = id(52);
  const profJoopStd = id(53);
  db.clients.push(
    client(ids.clientHenk, "C-0001", "Henk", ids.locLinde, profHenkStd, [ids.deviceHenk], {
      help_profile: { aanspreekvorm: "je", over: "Houdt van de tuin en oude liedjes.", noodplan: "Bel bij direct gevaar 112." },
      // In de demo heeft een beheerder transcripten delen voor Henk aangezet; voor de anderen staat het uit.
      transcripten_delen: true,
    }),
    client(ids.clientRiet, "C-0002", "Riet", ids.locLinde, profRietStd, [ids.deviceRiet], { volume: 70, led_mode: "discreet" }),
    client(ids.clientJoop, "C-0003", "Joop", ids.locVeldhoven, profJoopStd, [], { help_profile: { aanspreekvorm: "u" } }),
  );
  db.profiles.push(
    profile(profHenkStd, ids.clientHenk, "standaard", "Standaard", true),
    profile(profHenkRustig, ids.clientHenk, "rustig", "Rustige dag", false, { speech_rate: 0.85, answer_wait_s: 120, short_steps: true }),
    profile(profRietStd, ids.clientRiet, "standaard", "Standaard", true, { button_explanation: false }),
    profile(profJoopStd, ids.clientJoop, "standaard", "Standaard", true),
  );

  const actHenkKoffie = id(70);
  const actHenkWandelen = id(71);
  const actRietKoffie = id(72);
  db.activities.push(
    { id: actHenkKoffie, client_id: ids.clientHenk, key: "koffie", template_id: ids.tplKoffie, template_version: 1, enabled: true, overrides: { uitnodiging: spoken("Henk, het is koffietijd! Zullen we koffie zetten?") }, updated_at: iso(daysAgo(10)) },
    { id: actHenkWandelen, client_id: ids.clientHenk, key: "wandelen", template_id: ids.tplWandelen, template_version: 1, enabled: true, overrides: {}, updated_at: iso(daysAgo(10)) },
    { id: actRietKoffie, client_id: ids.clientRiet, key: "koffie", template_id: ids.tplKoffie, template_version: 2, enabled: true, overrides: {}, updated_at: iso(daysAgo(3)) },
  );
  db.schedules.push(
    { id: id(80), client_id: ids.clientHenk, client_activity_id: actHenkKoffie, key: "p-koffie-1", time: "10:30", days: [1, 2, 3, 4, 5], active: true },
    { id: id(81), client_id: ids.clientHenk, client_activity_id: actHenkWandelen, key: "p-wandelen-1", time: "14:00", days: [2, 4, 6], active: true },
    { id: id(82), client_id: ids.clientRiet, client_activity_id: actRietKoffie, key: "p-koffie-1", time: "10:00", days: [1, 2, 3, 4, 5, 6, 7], active: true },
  );

  db.devices.push(
    { id: ids.deviceHenk, name: "Slingbag Henk", client_id: ids.clientHenk, key_fingerprint: "3f2a9c41d07be655", software_version: "0.6.0", last_seen_at: iso(now()), last_seen_via: "direct", online: true, settings_version: 4, applied_version: 4, paired_at: iso(daysAgo(30)), revoked_at: null },
    { id: ids.deviceRiet, name: "Slingbag Riet", client_id: ids.clientRiet, key_fingerprint: "b81c00e7a4d2f913", software_version: "0.6.0", last_seen_at: iso(new Date(Date.now() - 3 * 3600_000)), last_seen_via: "relay", online: false, settings_version: 2, applied_version: 1, paired_at: iso(daysAgo(20)), revoked_at: null },
  );
  db.statuses[ids.deviceHenk] = {
    device_id: ids.deviceHenk,
    online: true,
    last_seen_at: iso(now()),
    last_seen_via: "direct",
    status: { ts: iso(now()), toestand: "rust", activiteit: null, stap: null, stappen: null, sessie: null, profiel: "standaard", volume: 60, lamp: "aan", fout: null, hulp_fase: null, speaker_verbonden: true, software: "0.6.0", settings_version: 4, waarschuwingen: [] },
  };
  db.statuses[ids.deviceRiet] = {
    device_id: ids.deviceRiet,
    online: false,
    last_seen_at: iso(new Date(Date.now() - 3 * 3600_000)),
    last_seen_via: "relay",
    status: { ts: iso(new Date(Date.now() - 3 * 3600_000)), toestand: "rust", activiteit: null, stap: null, stappen: null, sessie: null, profiel: "standaard", volume: 70, lamp: "uit", fout: null, hulp_fase: null, speaker_verbonden: false, software: "0.6.0", settings_version: 1, waarschuwingen: ["Bluetoothspeaker niet verbonden"] },
  };
  db.commands[ids.deviceHenk] = [
    { cmd_id: newId(), command: "volume", args: { stap: 10 }, issued_by: ids.userAnna, issued_at: iso(daysAgo(1)), expires_at: iso(daysAgo(1)), delivered_via: "websocket", acked_at: iso(daysAgo(1)), result: "ok", message: "Uitgevoerd." },
  ];
  db.commands[ids.deviceRiet] = [];
  db.packages[ids.deviceHenk] = [];
  db.packages[ids.deviceRiet] = [];

  db.events.push(...seedEvents(ids.deviceHenk, ids.clientHenk, 7, 1.2), ...seedEvents(ids.deviceRiet, ids.clientRiet, 99, 0.7));

  db.transcripts.push(
    {
      id: id(90),
      conversation_id: "demo-gesprek-1",
      summary_seq: null,
      client_id: ids.clientHenk,
      device_id: ids.deviceHenk,
      started_at: iso(new Date(Date.now() - 2 * 86_400_000 - 3 * 3600_000)),
      received_at: iso(new Date(Date.now() - 2 * 86_400_000 - 3 * 3600_000 + 95_000)),
      turns: 4,
      expires_at: iso(new Date(Date.now() + 28 * 86_400_000)),
      content: [
        { role: "gebruiker", text: "Welke dag is het vandaag?" },
        { role: "assistent", text: "Het is vandaag zaterdag. Vanmiddag komt je dochter langs." },
        { role: "gebruiker", text: "O ja, wat fijn. Hoe laat?" },
        { role: "assistent", text: "Rond drie uur. Zullen we eerst samen koffie zetten?" },
      ],
    },
    {
      id: id(91),
      conversation_id: "demo-gesprek-2",
      summary_seq: null,
      client_id: ids.clientHenk,
      device_id: ids.deviceHenk,
      started_at: iso(new Date(Date.now() - 1 * 86_400_000 - 5 * 3600_000)),
      received_at: iso(new Date(Date.now() - 1 * 86_400_000 - 5 * 3600_000 + 40_000)),
      turns: 2,
      expires_at: iso(new Date(Date.now() + 29 * 86_400_000)),
      content: [
        { role: "gebruiker", text: "Waar ligt mijn bril?" },
        { role: "assistent", text: "Ik weet niet waar je bril ligt. Kijk eens op de tafel naast je stoel; daar ligt hij vaak." },
      ],
    },
  );

  db.patterns.push(...seedPatterns(ids, id));

  const monday = mondayOf(daysAgo(7));
  db.digests.push({
    id: newId(),
    client_id: ids.clientHenk,
    period_start: monday,
    period_end: addDays(monday, 6),
    status: "klaar",
    model: "anthropic/claude-sonnet-5.5",
    summary:
      "Henk gebruikte de hulpknop vaker dan in de weken ervoor, vooral in de avond tussen 19 en 22 uur. De meeste vragen gingen over de dag en de tijd. Koffiezetten ging zelfstandiger dan vorige week.",
    signals: [
      { kind: "meer", text: "Meer hulpvragen in de avond dan de weken ervoor.", evidence: ["avond (19–22 uur): 9 gesprekken, vorige week 5"] },
      { kind: "aandacht", text: "Vaak dezelfde vraag over de dag en de tijd.", evidence: ["oriëntatie: 7 van de 16 gesprekken", "4 keer dezelfde dag herhaald"] },
      { kind: "positief", text: "Bij koffiezetten minder hulp van een begeleider nodig.", evidence: ["begeleiderhulp bij stap 2: 1 keer, vorige week 3"] },
    ],
    new_patterns: [{ pattern_id: id(200), label: "Praktisch: borden", occurrences: 4, trend: "stijgend" }],
    open_suggestions: [
      { suggestion_id: id(210), pattern_id: id(200), pattern_label: "Praktisch: borden", text: "Zet een label met een foto van borden op de kast waar de borden staan." },
    ],
    created_at: iso(daysAgo(6)),
  });
  db.questions.push({
    id: newId(),
    question: "Op welke tijden gebruikt Henk de hulpknop het meest?",
    answer:
      "In de afgelopen 28 dagen gebruikte Henk de hulpknop het vaakst tussen 19 en 22 uur (ongeveer een derde van de gesprekken). Overdag ligt het gebruik verspreid tussen 9 en 17 uur. Dit is een signaal om met het team te bespreken, geen diagnose.",
    client_id: ids.clientHenk,
    tool_calls: [{ tool: "hulpknop_per_uur", arguments: { client_id: ids.clientHenk, dagen: 28 } }],
    model: "anthropic/claude-sonnet-5.5",
    created_at: iso(daysAgo(2)),
  });
  return db;
}

export function mondayOf(d: Date): string {
  const copy = new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()));
  const day = copy.getUTCDay() || 7;
  copy.setUTCDate(copy.getUTCDate() - (day - 1));
  return copy.toISOString().slice(0, 10);
}

export function addDays(date: string, days: number): string {
  const d = new Date(`${date}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() + days);
  return d.toISOString().slice(0, 10);
}

export let db: MockDb = createSeed();

/** Zet de nep-database terug naar de begintoestand (tests). */
export function resetMockDb(): MockDb {
  db = createSeed();
  return db;
}
