#!/usr/bin/env node
// Vult de demo-organisatie (demo-zorg) met voorbeeldgegevens via de API zelf: een locatie, twee
// sjablonen, drie cliënten met activiteiten, een profiel en een planning. Draait na het starten van
// de API (de medewerkers maakt de API zelf bij DEMO_SEED=1). Veilig om opnieuw te draaien: staan er
// al cliënten, dan gebeurt er niets.
//
// Gebruik (setup.sh doet dit al):
//   DEMO_PASSWORD=... node seed-demo.mjs [http://127.0.0.1:8180]
//
// Het wachtwoord komt alleen uit de omgeving en wordt nooit getoond.
const base = (process.argv[2] ?? process.env.SLINGBAG_API_URL ?? "http://127.0.0.1:8180").replace(/\/$/, "");
const password = process.env.DEMO_PASSWORD;
if (!password) {
  console.error("FOUT: zet DEMO_PASSWORD in de omgeving.");
  process.exit(1);
}

async function call(method, path, body, token) {
  const res = await fetch(base + path, {
    method,
    headers: { "Content-Type": "application/json", ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = text;
  }
  if (!res.ok) throw new Error(`${method} ${path} gaf ${res.status}: ${text.slice(0, 300)}`);
  return data;
}

const list = (x) => (Array.isArray(x) ? x : (x?.items ?? []));

async function login(email, role) {
  const r = await call("POST", "/v1/auth/dev/login", { email, org_slug: "demo-zorg", role, password });
  return r.token;
}

const admin = await login("beheerder@demozorg.example", "admin");

if (list(await call("GET", "/v1/clients", undefined, admin)).length > 0) {
  console.log("Demo-gegevens staan er al; niets gedaan.");
  process.exit(0);
}

await call("PATCH", "/v1/org", { name: "Demo Zorg" }, admin);
const location = await call("POST", "/v1/locations", { name: "De Linde" }, admin);

const content = (naam, uitnodiging, stappen, afsluiting) => ({
  naam,
  uitnodiging: { tekst: uitnodiging, opname: null },
  stappen: stappen.map(([tekst, kort]) => ({ tekst, opname: null, ...(kort ? { kort } : {}) })),
  afsluiting: { tekst: afsluiting, opname: null },
});

const koffie = await call(
  "POST",
  "/v1/templates",
  {
    slug: "koffie",
    title: "Koffie zetten",
    category: "huishouden",
    content: content(
      "Koffie zetten",
      "Zullen we samen koffie zetten?",
      [
        ["Pak een kopje uit de kast.", "Pak een kopje."],
        ["Zet het kopje onder de machine en druk op de knop.", "Druk op de knop."],
      ],
      "Goed gedaan, geniet van je koffie.",
    ),
  },
  admin,
);
const wandelen = await call(
  "POST",
  "/v1/templates",
  {
    slug: "wandelen",
    title: "Een stukje wandelen",
    category: "bewegen",
    content: content(
      "Een stukje wandelen",
      "Zin om even een stukje te wandelen?",
      [
        ["Trek je jas en je schoenen aan.", "Jas en schoenen."],
        ["Loop samen een rondje door de tuin.", null],
      ],
      "Fijn dat je even naar buiten bent geweest.",
    ),
  },
  admin,
);

const clients = [
  { code: "C-0001", display_name: "Mevrouw Jansen", template: koffie, key: "koffie", time: "10:30" },
  { code: "C-0002", display_name: "Meneer Pieters", template: wandelen, key: "wandelen", time: "14:00" },
  { code: "C-0003", display_name: "Mevrouw De Vries", template: koffie, key: "koffie", time: "15:00" },
];

for (const c of clients) {
  const client = await call(
    "POST",
    "/v1/clients",
    { code: c.code, display_name: c.display_name, location_id: location.id, language: "nl" },
    admin,
  );
  const activity = await call(
    "POST",
    `/v1/clients/${client.id}/activities`,
    { template_id: c.template.id, key: c.key },
    admin,
  );
  const profile = await call(
    "POST",
    `/v1/clients/${client.id}/profiles`,
    {
      key: "rustig",
      name: "Rustig",
      speech_rate: 0.9,
      answer_wait_s: 90,
      button_explanation: true,
      short_steps: true,
      speech_pause_s: 2.0,
    },
    admin,
  );
  await call("PATCH", `/v1/clients/${client.id}`, { active_profile_id: profile.id, volume: 60 }, admin);
  await call(
    "POST",
    `/v1/clients/${client.id}/schedules`,
    { client_activity_id: activity.id, key: `${c.key}-dagelijks`, time: c.time, days: [1, 2, 3, 4, 5] },
    admin,
  );
  console.log(`  cliënt ${c.display_name} aangemaakt`);
}
console.log("Demo-gegevens klaar: 1 locatie, 2 sjablonen, 3 cliënten.");
