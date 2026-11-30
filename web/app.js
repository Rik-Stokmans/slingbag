// Begeleidersapp voor de slingbag: praat via HTTP/JSON met de service op de Raspberry Pi.
"use strict";

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

const STATE_LABELS = {
  rust: "In rust",
  uitnodiging: "Uitnodiging loopt",
  keuze: "Kiest: zelf of met hulp",
  zelfstandig: "Doet de activiteit zelf",
  begeleiding: "Stap voor stap",
  pauze: "Gepauzeerd",
  afronden: "Vraagt of het klaar is",
  hulpgesprek: "Hulpgesprek",
};
const DAYS = ["Ma", "Di", "Wo", "Do", "Vr", "Za", "Zo"];

let config = null;      // bewerkte versie
let savedConfig = null; // laatst opgeslagen versie
let defaultTexts = {};
let clockSynced = false;

// --- hulpfuncties ------------------------------------------------------------------

async function api(path, options = {}) {
  const opts = { ...options };
  if (opts.json !== undefined) {
    opts.body = JSON.stringify(opts.json);
    opts.headers = { "Content-Type": "application/json" };
    delete opts.json;
  }
  const res = await fetch(path, opts);
  const data = res.headers.get("content-type")?.includes("json") ? await res.json() : null;
  if (!res.ok) {
    const err = new Error(data?.fout || `Fout ${res.status}`);
    err.details = data?.fouten;
    throw err;
  }
  return data;
}

let toastTimer;
function toast(message, bad = false) {
  const el = $("#melding");
  el.textContent = message;
  el.classList.toggle("bad", bad);
  el.classList.remove("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add("hidden"), bad ? 6000 : 2500);
}

function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else if (v === true) el.setAttribute(k, "");
    else if (v !== false && v != null) el.setAttribute(k, v);
  }
  for (const c of children.flat()) el.append(c instanceof Node ? c : document.createTextNode(c));
  return el;
}

function slug(text) {
  const base = text.toLowerCase().normalize("NFD").replace(/[̀-ͯ]/g, "")
    .replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 30) || "activiteit";
  let id = base, n = 2;
  while (config.activiteiten.some((a) => a.id === id)) id = `${base}-${n++}`;
  return id;
}

function time(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  const sameDay = d.toDateString() === new Date().toDateString();
  const t = d.toLocaleTimeString("nl-NL", { hour: "2-digit", minute: "2-digit" });
  return sameDay ? t : `${d.toLocaleDateString("nl-NL", { weekday: "short" })} ${t}`;
}

function markDirty() {
  const dirty = JSON.stringify(config) !== JSON.stringify(savedConfig);
  $("#opslaan-balk").classList.toggle("hidden", !dirty);
}

// --- tabs ------------------------------------------------------------------------------

function showTab(name) {
  $$(".tabs button").forEach((b) => b.classList.toggle("active", b.dataset.tab === name));
  $$(".tab").forEach((t) => t.classList.toggle("active", t.id === `tab-${name}`));
  if (name === "logboek") loadLog();
  if (name === "hulp") loadHelp();
  if (name === "instellingen") loadCloud();
  window.scrollTo(0, 0);
}
$$(".tabs button").forEach((btn) => btn.addEventListener("click", () => showTab(btn.dataset.tab)));
$$("[data-goto]").forEach((btn) => btn.addEventListener("click", () => showTab(btn.dataset.goto)));

// --- status ------------------------------------------------------------------------------

async function refreshStatus() {
  try {
    const s = await api("/api/status");
    $("#verbinding").textContent = s.simulatie ? "verbonden · testmodus" : "verbonden";
    $("#verbinding").className = "pill ok";
    $("#toestand").textContent = STATE_LABELS[s.toestand] || s.toestand;
    const detail = [];
    if (s.activiteit) detail.push(s.activiteit);
    if (s.stap) detail.push(`stap ${s.stap} van ${s.stappen}`);
    $("#toestand-detail").textContent = detail.join(" · ");
    $("#lamp").className = `lamp ${s.lamp || ""}`;
    $("#fout").textContent = s.fout || "";
    $("#fout").classList.toggle("hidden", !s.fout);
    $("#waarschuwingen").replaceChildren(...s.waarschuwingen.map((w) => h("div", { class: "alert warn" }, w)));
    const act = (id) => config?.activiteiten.find((a) => a.id === id)?.naam || id;
    $("#volgende").textContent = s.volgende ? `${time(s.volgende.tijd)} · ${act(s.volgende.activiteit)}` : "geen";
    $("#uitstel").textContent = s.uitstel_tot ? time(s.uitstel_tot) : "—";
    const drift = Math.abs(new Date(s.tijd) - new Date()) / 60000;
    if (drift > 1 && !clockSynced) {
      // De Pi heeft geen klokbatterij: neem de tijd van de telefoon over.
      clockSynced = true;
      api("/api/systeem/klok", { method: "POST", json: { tijd_ms: Date.now() } })
        .then((r) => r.gelijkgezet && toast("Klok van de slingbag gelijkgezet")).catch(() => {});
    }
    $("#klok").textContent = new Date(s.tijd).toLocaleTimeString("nl-NL") + (drift > 2 ? " ⚠ wijkt af" : "");
    const p = s.voorbereiding;
    $("#voorbereiding").textContent = !s.spraakengine ? "alleen opnames"
      : p.bezig ? `voorbereiden ${p.klaar}/${p.totaal}` : p.fout ? "fout bij voorbereiden" : "gereed";
    $("#versie").textContent = `Softwareversie ${s.versie}`;
    if (s.speaker) renderSpeakerStatus(s.speaker);
    if (s.hulp) updateHelpStatus(s.hulp);
  } catch {
    $("#verbinding").textContent = "geen verbinding";
    $("#verbinding").className = "pill bad";
  }
}

// --- acties ------------------------------------------------------------------------------

$("#start").addEventListener("click", async () => {
  try {
    await api("/api/acties/uitnodigen", { method: "POST", json: { activiteit: $("#start-activiteit").value } });
    toast("Uitnodiging gestart");
  } catch (e) { toast(e.message, true); }
  refreshStatus();
});
$("#stop").addEventListener("click", async () => {
  await api("/api/acties/stop", { method: "POST" }).catch((e) => toast(e.message, true));
  refreshStatus();
});
$$(".pad").forEach((b) => b.addEventListener("click", async () => {
  await api(`/api/knop/${b.dataset.knop}`, { method: "POST" }).catch((e) => toast(e.message, true));
  setTimeout(refreshStatus, 300);
}));

async function preview(item, extra = {}) {
  try {
    await api("/api/acties/voorbeeld", { method: "POST", json: { ...item, ...extra } });
    toast("Speelt af op de slingbag");
  } catch (e) { toast(e.message, true); }
}

// --- tekst + opname bewerken -----------------------------------------------------------

const ENGLISH_VOICE = () => config.stem_en || "en_US-lessac-medium";

function itemEditor(item, placeholder, extra = {}) {
  const node = $("#tpl-item").content.firstElementChild.cloneNode(true);
  const area = $("textarea", node);
  area.value = item.tekst || "";
  area.placeholder = placeholder;
  area.addEventListener("input", () => { item.tekst = area.value; markDirty(); });
  $(".play", node).addEventListener("click", () => preview(item, extra));
  const rec = $(".rec", node);
  const showRec = () => {
    rec.classList.toggle("hidden", !item.opname);
    if (item.opname) $("audio", rec).src = `/api/opnames/${item.opname}`;
  };
  $("input[type=file]", node).addEventListener("change", async (ev) => {
    const file = ev.target.files[0];
    if (!file) return;
    const form = new FormData();
    form.append("bestand", file);
    toast("Opname omzetten…");
    try {
      const res = await api("/api/opnames", { method: "POST", body: form });
      item.opname = res.id;
      showRec();
      markDirty();
      toast(`Opname toegevoegd (${res.duur_s} s). Deze gaat voor de tekst.`);
    } catch (e) { toast(e.message, true); }
    ev.target.value = "";
  });
  $(".rec-del", node).addEventListener("click", () => { item.opname = null; showRec(); markDirty(); });
  showRec();
  return node;
}

// --- activiteiten -------------------------------------------------------------------------

function renderActivities() {
  const root = $("#activiteiten");
  root.replaceChildren();
  config.activiteiten.forEach((act, ai) => {
    const steps = h("div", { class: "steps" });
    act.stappen.forEach((step, si) => {
      const editor = itemEditor(step, "Bijvoorbeeld: Pak je favoriete kopje.");
      // Korte versie: dezelfde stap met minder woorden, voor gebruikers met "korte stappen" in hun profiel.
      const short = h("input", { type: "text", maxlength: 200, value: step.kort || "",
        placeholder: "Korte versie (optioneel), bijvoorbeeld: Kopje pakken.", "aria-label": "Korte versie van de stap" });
      short.addEventListener("input", () => {
        if (short.value.trim()) step.kort = short.value; else delete step.kort;
        markDirty();
      });
      editor.insertBefore(short, $(".item-tools", editor));
      $(".item-tools", editor).append(
        h("button", { class: "small", title: "Omhoog", disabled: si === 0, onclick: () => { swap(act.stappen, si, si - 1); } }, "↑"),
        h("button", { class: "small", title: "Omlaag", disabled: si === act.stappen.length - 1, onclick: () => { swap(act.stappen, si, si + 1); } }, "↓"),
        h("button", { class: "small danger", title: "Stap verwijderen", disabled: act.stappen.length === 1, onclick: () => { act.stappen.splice(si, 1); changed(); } }, "✕"));
      steps.append(h("div", { class: "step" }, editor));
    });
    if (!act.afsluiting) act.afsluiting = { tekst: "", opname: null };
    const name = h("input", { type: "text", value: act.naam, "aria-label": "Naam activiteit" });
    name.addEventListener("input", () => { act.naam = name.value; markDirty(); });
    root.append(h("div", { class: "card" },
      h("div", { class: "activity-head" }, name),
      h("div", { class: "subhead" }, "Uitnodiging"),
      itemEditor(act.uitnodiging, "Bijvoorbeeld: Het is koffietijd. Wil je koffiezetten?"),
      h("div", { class: "subhead" }, "Stappen (één per keer bij hulp)"),
      steps,
      h("button", { class: "small", onclick: () => { act.stappen.push({ tekst: "", opname: null }); changed(); } }, "+ Stap"),
      h("div", { class: "subhead" }, "Afsluiting"),
      itemEditor(act.afsluiting, defaultTexts.afgerond || "Goed gedaan!"),
      englishEditor(act),
      h("button", {
        class: "danger wide", disabled: config.activiteiten.length === 1,
        onclick: () => {
          if (!confirm(`Activiteit "${act.naam}" verwijderen?`)) return;
          config.activiteiten.splice(ai, 1);
          config.planning = config.planning.filter((p) => p.activiteit !== act.id);
          changed();
        },
      }, "Activiteit verwijderen")));
  });
}

// Engelse versie: wordt pas aan de activiteit toegevoegd zodra er iets is ingevuld.
function englishEditor(act) {
  const en = act.en || {};
  en.naam ??= "";
  en.uitnodiging ??= { tekst: "", opname: null };
  en.afsluiting ??= { tekst: "", opname: null };
  en.stappen ??= [];
  act.stappen.forEach((_, i) => { en.stappen[i] ??= { tekst: "", opname: null }; });
  const voice = { stem: ENGLISH_VOICE() };
  const attach = () => { act.en = en; markDirty(); };
  const name = h("input", { type: "text", value: en.naam, placeholder: "Name, e.g. making coffee", "aria-label": "Engelse naam" });
  name.addEventListener("input", () => { en.naam = name.value; });
  const steps = h("div", { class: "steps" });
  act.stappen.forEach((step, i) => steps.append(h("div", { class: "step" },
    itemEditor(en.stappen[i], step.tekst ? `English for: ${step.tekst}` : `Step ${i + 1}`, voice))));
  const box = h("details", { class: "english" },
    h("summary", { class: "subhead" }, `Engelse versie (English)${act.en?.naam ? `: ${act.en.naam}` : ""}`),
    h("p", { class: "muted small" }, "Wordt gebruikt als de taal op English staat. Lege velden vallen terug op het Nederlands."),
    name,
    h("div", { class: "subhead" }, "Invitation"),
    itemEditor(en.uitnodiging, act.uitnodiging.tekst ? `English for: ${act.uitnodiging.tekst}` : "Invitation", voice),
    h("div", { class: "subhead" }, "Steps"),
    steps,
    h("div", { class: "subhead" }, "Closing"),
    itemEditor(en.afsluiting, "Well done!", voice));
  box.addEventListener("input", attach);
  box.addEventListener("change", attach);
  return box;
}

function swap(list, a, b) { [list[a], list[b]] = [list[b], list[a]]; changed(); }

$("#nieuwe-activiteit").addEventListener("click", () => {
  const naam = prompt("Naam van de activiteit, bijvoorbeeld: planten water geven");
  if (!naam) return;
  config.activiteiten.push({
    id: slug(naam), naam,
    uitnodiging: { tekst: `Wil je ${naam}?`, opname: null },
    stappen: [{ tekst: "", opname: null }],
    afsluiting: { tekst: "", opname: null },
  });
  changed();
});

// --- planning ------------------------------------------------------------------------------

function renderPlanning() {
  const root = $("#planning");
  root.replaceChildren();
  config.planning.forEach((entry, pi) => {
    const select = h("select", { "aria-label": "Activiteit" },
      config.activiteiten.map((a) => h("option", { value: a.id, selected: a.id === entry.activiteit }, a.naam)));
    select.addEventListener("change", () => { entry.activiteit = select.value; markDirty(); });
    const timeInput = h("input", { type: "time", value: entry.tijd, "aria-label": "Tijd" });
    timeInput.addEventListener("change", () => { entry.tijd = timeInput.value; markDirty(); });
    const active = h("input", { type: "checkbox", checked: entry.actief });
    active.addEventListener("change", () => { entry.actief = active.checked; markDirty(); });
    const days = h("div", { class: "days" }, DAYS.map((d, i) => {
      const box = h("input", { type: "checkbox", checked: entry.dagen.includes(i + 1) });
      box.addEventListener("change", () => {
        entry.dagen = box.checked ? [...entry.dagen, i + 1].sort() : entry.dagen.filter((x) => x !== i + 1);
        markDirty();
      });
      return h("label", {}, box, h("span", {}, d));
    }));
    root.append(h("div", { class: "card" },
      h("div", { class: "row" }, timeInput, select),
      days,
      h("label", { class: "switch" }, active, "Aan"),
      h("button", { class: "small danger", onclick: () => { config.planning.splice(pi, 1); changed(); } }, "Verwijder moment")));
  });
}

$("#nieuw-moment").addEventListener("click", () => {
  const n = Math.max(0, ...config.planning.map((p) => parseInt(p.id.slice(1), 10) || 0)) + 1;
  config.planning.push({ id: `p${n}`, activiteit: config.activiteiten[0].id, tijd: "10:00", dagen: [1, 2, 3, 4, 5, 6, 7], actief: true });
  changed();
});

// --- instellingen ---------------------------------------------------------------------------

const TIMES = { "t-uitstel": "uitstel_min", "t-pauze": "pauze_max_min", "t-sessie": "sessie_max_min" };

// --- gebruikersprofielen: tempo, wachttijd en uitleg per gebruiker ---

function renderProfiles() {
  $("#profielen").replaceChildren(...config.profielen.map((p, pi) => {
    const name = h("input", { type: "text", value: p.naam, maxlength: 40, "aria-label": "Naam profiel" });
    name.addEventListener("input", () => { p.naam = name.value; markDirty(); });
    const speedOut = h("output", {}, `${p.spreeksnelheid}×`);
    const speed = h("input", { type: "range", min: 0.7, max: 1.3, step: 0.05, value: p.spreeksnelheid });
    speed.addEventListener("input", () => {
      p.spreeksnelheid = Math.round(parseFloat(speed.value) * 100) / 100;
      speedOut.textContent = `${p.spreeksnelheid}×`;
      markDirty();
    });
    const wait = h("input", { type: "number", min: 10, max: 600, value: p.antwoord_wachttijd_s });
    wait.addEventListener("input", () => { p.antwoord_wachttijd_s = parseInt(wait.value, 10) || 0; markDirty(); });
    // Leeg = de spreekpauze van de hulpknop gebruiken.
    const pause = h("input", {
      type: "number", min: 0.6, max: 5, step: 0.1, value: p.spreekpauze_s ?? "",
      placeholder: `zelfde als hulpknop (${config.hulpknop.spreekpauze_s} s)`,
    });
    pause.addEventListener("input", () => {
      const value = parseFloat(pause.value);
      p.spreekpauze_s = Number.isFinite(value) ? value : null;
      markDirty();
    });
    const toggle = (key, label) => {
      const box = h("input", { type: "checkbox", checked: p[key] });
      box.addEventListener("change", () => { p[key] = box.checked; markDirty(); });
      return h("label", { class: "switch" }, box, label);
    };
    const sample = config.activiteiten[0]?.stappen[0];
    return h("div", { class: "card" },
      h("div", { class: "activity-head" }, name),
      h("label", {}, "Spreeksnelheid van de stappen ", speedOut, speed),
      h("button", { class: "small", onclick: () => preview(
        { tekst: (p.korte_stappen && sample?.kort) || sample?.tekst || "Pak je favoriete kopje." },
        { snelheid: p.spreeksnelheid }) }, "Laat horen op de slingbag"),
      h("label", {}, "Wachten op antwoord (seconden)", wait),
      h("label", {}, "Hulpknop: na zoveel seconden stilte klaar met praten", pause),
      toggle("knopuitleg", "Knoppen uitleggen bij uitnodiging en eerste stap"),
      toggle("korte_stappen", "Korte versie van de stappen gebruiken (als die is ingevuld)"),
      h("button", {
        class: "small danger", disabled: config.profielen.length === 1,
        onclick: () => {
          if (!confirm(`Gebruiker "${p.naam}" verwijderen?`)) return;
          config.profielen.splice(pi, 1);
          if (config.profiel === p.id) config.profiel = config.profielen[0].id;
          renderProfiles();
          markDirty();
        },
      }, "Verwijder gebruiker"));
  }));
}

$("#nieuw-profiel").addEventListener("click", () => {
  const n = Math.max(1, ...config.profielen.map((p) => parseInt(p.id.replace(/^p/, ""), 10) || 1)) + 1;
  config.profielen.push({ id: `p${n}`, naam: `Gebruiker ${n}`, spreeksnelheid: 1, antwoord_wachttijd_s: 60, knopuitleg: true, korte_stappen: false, spreekpauze_s: null });
  renderProfiles();
  markDirty();
});

// --- tijdens de sessie: gebruiker kiezen, volume en hulp van de begeleider ---

function renderLive() {
  const sel = $("#live-profiel");
  // Alleen opgeslagen profielen: de slingbag kent nieuwe profielen pas na Opslaan.
  sel.replaceChildren(...savedConfig.profielen.map((p) => h("option", { value: p.id, selected: p.id === savedConfig.profiel }, p.naam)));
  $("#live-volume").textContent = `${savedConfig.volume}%`;
}

$("#live-profiel").addEventListener("change", async (e) => {
  try {
    await api("/api/acties/profiel", { method: "POST", json: { profiel: e.target.value } });
    savedConfig.profiel = config.profiel = e.target.value;
    markDirty();
    toast("Gebruiker gewisseld. Spraak wordt voorbereid.");
  } catch (err) { toast(err.message, true); renderLive(); }
});

async function stepVolume(delta) {
  try {
    const res = await api("/api/acties/volume", { method: "POST", json: { stap: delta } });
    savedConfig.volume = config.volume = res.volume;
    $("#live-volume").textContent = `${res.volume}%`;
    $("#volume").value = res.volume;
    $("#volume-waarde").textContent = `${res.volume}%`;
    markDirty();
  } catch (err) { toast(err.message, true); }
}
$("#volume-min").addEventListener("click", () => stepVolume(-10));
$("#volume-plus").addEventListener("click", () => stepVolume(10));

$$("[data-hulp]").forEach((b) => b.addEventListener("click", async () => {
  try {
    const res = await api("/api/acties/begeleiderhulp", { method: "POST", json: { soort: b.dataset.hulp } });
    toast(res.melding);
  } catch (err) { toast(err.message, true); }
}));

function renderSettings(voices) {
  $("#volume").value = config.volume;
  $("#volume-waarde").textContent = `${config.volume}%`;
  $("#taal").value = config.taal || "nl";
  $("#stem").replaceChildren(...voices.filter((v) => !v.startsWith("en_") || v === config.stem).map((v) => h("option", { value: v, selected: v === config.stem },
    v.replace(/^nl_NL-/, "").replace(/-medium$/, ""))));
  $("#aandachtsgeluid").checked = config.aandachtsgeluid;
  $("#lampje").value = config.lampje || "normaal";
  renderProfiles();
  for (const [id, key] of Object.entries(TIMES)) $(`#${id}`).value = config.tijden[key];
  $("#teksten").replaceChildren(...Object.entries(defaultTexts).map(([key, text]) => {
    const area = h("textarea", { rows: 2, placeholder: text });
    area.value = config.teksten[key] || "";
    area.addEventListener("input", () => {
      if (area.value.trim()) config.teksten[key] = area.value; else delete config.teksten[key];
      markDirty();
    });
    return h("label", {}, h("span", { class: "small muted" }, key.replace(/_/g, " ")), area);
  }));
}

// --- speaker (3,5mm of bluetooth) ---

function renderSpeaker() {
  const sp = config.speaker;
  $("#speaker-soort").value = sp.soort;
  $("#bt-wakker").checked = sp.wakker_houden;
  $("#bt-blok").classList.toggle("hidden", sp.soort !== "bluetooth");
  if (sp.soort === "bluetooth") loadDevices();
}

function renderDevices(devices) {
  if (!devices.length) {
    $("#bt-lijst").replaceChildren(h("p", { class: "muted small" }, "Geen apparaten. Tik op Zoeken; staat de speaker in koppelmodus?"));
    return;
  }
  const current = config.speaker.adres;
  $("#bt-lijst").replaceChildren(...devices.map((d) => {
    const status = [d.adres === current ? "gekozen speaker" : "", d.verbonden ? "verbonden" : d.gekoppeld ? "gekoppeld" : ""]
      .filter(Boolean).join(" · ");
    return h("div", { class: "item-tools" },
      h("span", {}, d.naam || "Naamloos apparaat"),
      h("span", { class: "muted small" }, [d.adres, status].filter(Boolean).join(" · ")),
      h("button", { class: "small", onclick: (ev) => pairSpeaker(d, ev.target) }, d.gekoppeld ? "Verbind" : "Koppel"),
      ...(d.gekoppeld ? [h("button", { class: "small danger", onclick: () => forgetDevice(d) }, "Vergeet")] : []));
  }));
}

async function loadDevices() {
  try { renderDevices(await api("/api/bluetooth/apparaten")); } catch { /* geen bluetooth: lijst leeg laten */ }
}

async function forgetDevice(device) {
  if (!confirm(`${device.naam || device.adres} vergeten? Daarna moet je opnieuw koppelen.`)) return;
  try {
    const res = await api("/api/bluetooth/vergeten", { method: "POST", json: device });
    savedConfig.speaker = structuredClone(res.speaker);
    config.speaker = structuredClone(res.speaker);
    renderSpeaker();
    markDirty();
    toast("Vergeten");
  } catch (err) { toast(err.message, true); }
}

function renderSpeakerStatus(live) {
  const sp = config?.speaker;
  if (!sp) return;
  let text = "";
  if (sp.soort === "bluetooth") {
    if (!sp.adres) text = "Nog geen speaker gekoppeld.";
    else if (live.soort !== "bluetooth") text = `${sp.naam || sp.adres} · sla op om te gebruiken`;
    else text = `${sp.naam || sp.adres} · ${live.verbonden ? "verbonden" : "niet verbonden"}`;
  }
  $("#bt-status").textContent = text;
}

$("#speaker-soort").addEventListener("change", (e) => { config.speaker.soort = e.target.value; renderSpeaker(); markDirty(); });
$("#bt-wakker").addEventListener("change", (e) => { config.speaker.wakker_houden = e.target.checked; markDirty(); });
$("#bt-zoeken").addEventListener("click", async (e) => {
  e.target.disabled = true;
  $("#bt-lijst").replaceChildren(h("p", { class: "muted small" }, "Zoeken…"));
  try {
    renderDevices(await api("/api/bluetooth/zoeken", { method: "POST" }));
  } catch (err) {
    $("#bt-lijst").replaceChildren();
    toast(err.message, true);
  }
  e.target.disabled = false;
});

async function pairSpeaker(device, button) {
  const label = button.textContent;
  button.disabled = true;
  button.textContent = device.gekoppeld ? "Verbinden…" : "Koppelen… (tot 1 minuut)";
  try {
    const res = await api("/api/bluetooth/koppelen", { method: "POST", json: device });
    // Gekoppeld en meteen opgeslagen op de slingbag; overige openstaande wijzigingen blijven staan.
    savedConfig.speaker = structuredClone(res.speaker);
    config.speaker = structuredClone(res.speaker);
    renderSpeaker();
    markDirty();
    toast(`${res.speaker.naam} verbonden. Het geluid gaat nu via deze speaker.`);
    refreshStatus();
  } catch (err) {
    toast(err.message, true);
    button.disabled = false;
    button.textContent = label;
  }
}

$("#volume").addEventListener("input", (e) => { config.volume = +e.target.value; $("#volume-waarde").textContent = `${config.volume}%`; markDirty(); });
$("#stem").addEventListener("change", (e) => { config.stem = e.target.value; markDirty(); });
$("#taal").addEventListener("change", (e) => { config.taal = e.target.value; markDirty(); });
$("#aandachtsgeluid").addEventListener("change", (e) => { config.aandachtsgeluid = e.target.checked; markDirty(); });
$("#lampje").addEventListener("change", (e) => { config.lampje = e.target.value; markDirty(); });
for (const [id, key] of Object.entries(TIMES)) {
  $(`#${id}`).addEventListener("input", (e) => { config.tijden[key] = parseInt(e.target.value, 10) || 0; markDirty(); });
}
$("#stem-test").addEventListener("click", () =>
  (config.taal === "en"
    ? preview({ tekst: "Hello, I am the slingbag. This is how I sound." }, { stem: ENGLISH_VOICE(), volume: config.volume })
    : preview({ tekst: "Hallo, ik ben de slingbag. Zo klink ik." }, { stem: config.stem, volume: config.volume })));
$("#afsluiten").addEventListener("click", async () => {
  if (!confirm("Slingbag nu uitzetten? Wacht daarna 20 seconden voordat je de stroom loskoppelt.")) return;
  const res = await api("/api/systeem/afsluiten", { method: "POST" }).catch((e) => toast(e.message, true));
  if (res) toast(res.simulatie ? "Testmodus: uitzetten overgeslagen" : "De slingbag wordt uitgezet");
});

// --- logboek ----------------------------------------------------------------------------------

async function loadLog() {
  const rows = await api("/api/logboek?aantal=100").catch(() => []);
  const cols = ["tijdstip", "gebeurtenis", "toestand", "activiteit", "stap", "detail"];
  $("#logboek").replaceChildren(
    h("tr", {}, cols.map((c) => h("th", {}, c))),
    ...rows.map((r) => h("tr", {}, cols.map((c) => h("td", {}, c === "tijdstip" ? r[c].replace("T", " ") : r[c])))));
}
$("#logboek-wissen").addEventListener("click", async () => {
  if (!confirm("Het volledige logboek wissen? Download het eerst als je het wilt bewaren.")) return;
  await api("/api/logboek", { method: "DELETE" });
  loadLog();
});

// --- opslaan -----------------------------------------------------------------------------------

// --- hulpknop -------------------------------------------------------------------------------------

const PHASE_LABELS = {
  uit: "Geen gesprek", verbinden: "Verbinden…", luisteren: "Luistert", denken: "Denkt na", spreken: "Spreekt",
};
const PHASE_LIGHT = { verbinden: "aan", luisteren: "aan", denken: "pulseren", spreken: "aan" };
const SOORT_LABELS = {
  persoon: "persoon", voorkeur: "voorkeur", routine: "routine", gezondheid: "gezondheid", afspraak: "afspraak", overig: "overig",
};
let helpOptions = { online_stemmen: [], soorten: Object.keys(SOORT_LABELS), modellen: [] };
let lastOpenCount = 0;
let lastTranscript = "";

function getPath(obj, path) { return path.split(".").reduce((o, k) => o?.[k], obj); }
function setPath(obj, path, value) {
  const keys = path.split(".");
  const last = keys.pop();
  keys.reduce((o, k) => o[k], obj)[last] = value;
}

// Alle velden met data-pad zijn rechtstreeks gekoppeld aan config.hulpknop.
$$("[data-pad]").forEach((el) => {
  const event = el.type === "checkbox" || el.tagName === "SELECT" ? "change" : "input";
  el.addEventListener(event, () => {
    let value = el.value;
    if (el.type === "checkbox") value = el.checked;
    else if (el.type === "number" || el.type === "range") value = parseFloat(el.value) || 0;
    setPath(config, el.dataset.pad, value);
    if (el.dataset.pad.endsWith("spreeksnelheid")) $("#snelheid-waarde").textContent = `${value}×`;
    if (el.dataset.pad.endsWith("model")) updateModelNote();
    markDirty();
  });
});

// Bij een model dat nog wordt geëvalueerd (zoals Claude Haiku 5.5) een korte toelichting tonen.
function updateModelNote() {
  const chosen = [config.hulpknop.model, config.hulpknop.geheugenmodel];
  const notes = (helpOptions.modellen || []).filter((m) => m.notitie && chosen.includes(m.id))
    .map((m) => `${m.naam}: ${m.notitie}`);
  $("#model-notitie").textContent = notes.join(" ");
  $("#model-notitie").classList.toggle("hidden", notes.length === 0);
}

async function renderHelpSettings() {
  helpOptions = await api("/api/hulp/opties").catch(() => helpOptions);
  const voiceSelect = $("#online-stem");
  const voices = [...new Set([...helpOptions.online_stemmen, config.hulpknop.online_stem])];
  voiceSelect.replaceChildren(...voices.map((v) => h("option", { value: v }, v)));
  $("#herinnering-soort").replaceChildren(...helpOptions.soorten.map((k) => h("option", { value: k }, SOORT_LABELS[k] || k)));
  $("#modelkeuzes").replaceChildren(...(helpOptions.modellen || []).map((m) => h("option", { value: m.id }, m.naam)));
  $$("[data-pad]").forEach((el) => {
    const value = getPath(config, el.dataset.pad);
    if (el.type === "checkbox") el.checked = !!value;
    else el.value = value ?? "";
  });
  $("#snelheid-waarde").textContent = `${config.hulpknop.spreeksnelheid}×`;
  updateModelNote();
  renderWindows();
  loadKey();
}

function renderWindows() {
  const caretaker = config.hulpknop.begeleider;
  $("#tijdvakken").replaceChildren(...caretaker.tijden.map((w, wi) => {
    const from = h("input", { type: "time", value: w.van, "aria-label": "Van" });
    const to = h("input", { type: "time", value: w.tot, "aria-label": "Tot" });
    from.addEventListener("change", () => { w.van = from.value; markDirty(); });
    to.addEventListener("change", () => { w.tot = to.value; markDirty(); });
    const days = h("div", { class: "days" }, DAYS.map((d, i) => {
      const box = h("input", { type: "checkbox", checked: w.dagen.includes(i + 1) });
      box.addEventListener("change", () => {
        w.dagen = box.checked ? [...w.dagen, i + 1].sort() : w.dagen.filter((x) => x !== i + 1);
        markDirty();
      });
      return h("label", {}, box, h("span", {}, d));
    }));
    return h("div", { class: "card" },
      h("div", { class: "window" }, "van", from, "tot", to,
        h("button", { class: "small danger", onclick: () => { caretaker.tijden.splice(wi, 1); renderWindows(); markDirty(); } }, "✕")),
      days);
  }));
}
$("#nieuw-tijdvak").addEventListener("click", () => {
  config.hulpknop.begeleider.tijden.push({ dagen: [1, 2, 3, 4, 5, 6, 7], van: "09:00", tot: "21:00" });
  renderWindows();
  markDirty();
});

function updateHelpStatus(hulp) {
  $("#hulp-fase").textContent = hulp.actief ? PHASE_LABELS[hulp.fase] || hulp.fase : "Hulpknop staat uit";
  $("#hulp-lamp").className = `lamp ${PHASE_LIGHT[hulp.fase] || ""}`;
  const active = hulp.fase !== "uit";
  $("#hulp-start").classList.toggle("hidden", active);
  $("#hulp-stop").classList.toggle("hidden", !active);
  $("#hulp-gesprek-uit").classList.toggle("hidden", hulp.gesprek !== null);
  const transcript = JSON.stringify(hulp.gesprek || []);
  if (transcript !== lastTranscript) {
    lastTranscript = transcript;
    const chat = $("#hulp-gesprek");
    chat.replaceChildren(...(hulp.gesprek || []).map((t) => h("div", { class: `bubble ${t.rol}` }, t.tekst)));
    chat.scrollTop = chat.scrollHeight;
  }
  const open = hulp.open_hulpvragen || 0;
  $("#hulp-banner").classList.toggle("hidden", open === 0);
  $("#hulp-badge").textContent = open;
  $("#hulp-badge").classList.toggle("hidden", open === 0);
  if (open > lastOpenCount) {
    // Nieuwe hulpvraag: trillen (Android) en de lijst verversen.
    navigator.vibrate?.([300, 150, 300, 150, 300]);
    loadRequests();
  }
  lastOpenCount = open;
}

async function loadHelp() {
  await Promise.all([loadRequests(), loadMemories(), loadConversations(), loadKey(), loadSummaries(), loadCosts()]);
}

// Waarden uit het protocol (docs/protocol.md, 6.4); de oude waarden van 0.5.1 blijven leesbaar.
const CATEGORIE_LABELS = {
  activiteit: "activiteit", orientatie: "tijd en oriëntatie", herinnering: "herinneringen", gezelschap: "gezelschap",
  praktisch: "hulp bij een taak", gezondheid: "gezondheid", onrust: "onrust of verwarring",
  begeleider: "contact met begeleider", technisch: "technisch probleem", overig: "overig",
  taakhulp: "hulp bij een taak", tijd_en_planning: "tijd en planning", contact_begeleider: "contact met begeleider",
  medicatie: "medicijnen", veiligheid: "veiligheid", onrust_of_verwarring: "onrust of verwarring",
};
const UITKOMST_LABELS = {
  opgelost: "opgelost", activiteit_gestart: "activiteit gestart", begeleider_ingeschakeld: "doorgegeven aan begeleider",
  doorverwezen_noodplan: "noodplan genoemd", afgebroken: "afgebroken", niet_begrepen: "niet begrepen",
  technische_fout: "technische fout",
  geholpen: "geholpen", doorverwezen_naar_begeleider: "doorgegeven aan begeleider", niet_opgelost: "niet opgelost",
};

async function loadSummaries() {
  const items = await api("/api/hulp/samenvattingen").catch(() => []);
  $("#samenvattingen").replaceChildren(...(items.length ? items.slice(0, 30).map((s) => h("div", { class: "request" },
    h("div", { class: "request-head" },
      `${s.spoed ? "🚨 Spoed · " : ""}${time(s.begin)} · ${CATEGORIE_LABELS[s.categorie] || s.categorie} · ${UITKOMST_LABELS[s.uitkomst] || s.uitkomst}`),
    h("div", {}, s.korte_samenvatting || ""),
    h("div", { class: "muted small" },
      `${s.beurten} beurten · ${s.niet_verstaan}× niet verstaan · ${Math.round(s.duur_s / 6) / 10} min${s.bron === "pi" ? " · samengevat door de slingbag zelf" : ""}`)))
    : [h("p", { class: "muted" }, "Nog geen gespreksoverzichten.")]));
}
$("#samenvattingen-wissen").addEventListener("click", async () => {
  if (!confirm("Alle gespreksoverzichten wissen?")) return;
  await api("/api/hulp/samenvattingen", { method: "DELETE" });
  loadSummaries();
});

function dollars(usd) { return usd == null ? "—" : `$${Number(usd).toFixed(usd < 0.1 ? 4 : 2)}`; }
function secs(s) { return s == null ? "—" : `${String(s).replace(".", ",")} s`; }

async function loadCosts() {
  const data = await api("/api/hulp/kosten").catch(() => ({ dagen: [] }));
  if (!data.dagen.length) {
    $("#kosten").replaceChildren(h("p", { class: "muted" }, "Nog geen aanroepen."));
    return;
  }
  const head = h("tr", {}, ...["Dag", "Aanroepen", "Kosten", "Eerste zin", "Spraak naar tekst", "Stem per zin"].map((t) => h("th", {}, t)));
  const body = data.dagen.map((d) => {
    const kind = (k) => d.per_soort[k] || {};
    const cost = dollars(d.kosten_usd) + (d.kosten_onbekend ? ` (+${d.kosten_onbekend} onbekend)` : "");
    return h("tr", {},
      h("td", {}, new Date(d.datum).toLocaleDateString("nl-NL", { weekday: "short", day: "numeric", month: "short" })),
      h("td", {}, `${d.aanroepen}${d.fouten ? ` (${d.fouten} mislukt)` : ""}`),
      h("td", {}, cost),
      h("td", {}, secs(kind("gesprek").gem_eerste_zin_s)),
      h("td", {}, secs(kind("transcriptie").gem_duur_s)),
      h("td", {}, secs(kind("stem").gem_duur_s)));
  });
  $("#kosten").replaceChildren(h("table", {}, h("thead", {}, head), h("tbody", {}, ...body)));
}
$("#kosten-wissen").addEventListener("click", async () => {
  if (!confirm("Het kostenoverzicht wissen?")) return;
  await api("/api/hulp/kosten", { method: "DELETE" });
  loadCosts();
});

async function loadKey() {
  const key = await api("/api/hulp/sleutel").catch(() => null);
  if (key) $("#sleutel-status").textContent = key.ingesteld ? `· ingesteld (…${key.eind})` : "· nog niet ingesteld";
}

async function loadRequests() {
  const items = await api("/api/hulp/hulpvragen").catch(() => []);
  const name = config?.hulpknop.begeleider.naam || "begeleider";
  const reply = (item, status, bericht) => async () => {
    try {
      await api(`/api/hulp/hulpvragen/${item.id}`, { method: "POST", json: { status, bericht } });
      toast(bericht ? "Verstuurd: wordt voorgelezen op de slingbag" : "Bijgewerkt");
      loadRequests();
      refreshStatus();
    } catch (e) { toast(e.message, true); }
  };
  $("#hulpvragen").replaceChildren(...(items.length ? items.slice(0, 20).map((item) => {
    const custom = h("input", { type: "text", maxlength: 200, placeholder: "Eigen bericht, wordt voorgelezen" });
    return h("div", { class: `request ${item.status}` },
      h("div", { class: "request-head" },
        `${item.spoed ? "🚨 Dringend · " : ""}${time(item.tijdstip)} · ${item.status}`),
      h("div", {}, item.reden),
      item.reactie ? h("div", { class: "muted small" }, `Reactie van ${name}: “${item.reactie}”`) : "",
      item.status === "afgehandeld" ? "" : h("div", { class: "actions" },
        h("button", { class: "small primary", onclick: reply(item, "gezien", "Ik kom eraan.") }, "Ik kom eraan"),
        h("button", { class: "small", onclick: reply(item, "gezien", "Ik bel je zo.") }, "Ik bel je zo"),
        h("button", { class: "small", onclick: reply(item, "afgehandeld") }, "Afgehandeld")),
      item.status === "afgehandeld" ? "" : h("div", { class: "row" }, custom,
        h("button", { class: "small", onclick: () => custom.value.trim() && reply(item, "gezien", custom.value.trim())() }, "Stuur")));
  }) : [h("p", { class: "muted" }, "Nog geen hulpvragen.")]));
}

async function loadMemories() {
  const items = await api("/api/hulp/herinneringen").catch(() => []);
  $("#herinneringen").replaceChildren(...(items.length ? items.map((m) => {
    const area = h("textarea", { rows: 2, maxlength: 300 });
    area.value = m.tekst;
    area.addEventListener("change", async () => {
      try { await api(`/api/hulp/herinneringen/${m.id}`, { method: "PUT", json: { tekst: area.value } }); toast("Herinnering bijgewerkt"); }
      catch (e) { toast(e.message, true); }
    });
    return h("div", { class: "memory" },
      h("div", {}, area, h("div", { class: "meta" },
        `${SOORT_LABELS[m.soort] || m.soort} · ${m.bron === "begeleider" ? "ingevuld door begeleider" : "uit een gesprek"} · ${m.bijgewerkt.slice(0, 10)}`)),
      h("button", { class: "small danger", title: "Verwijderen", onclick: async () => {
        await api(`/api/hulp/herinneringen/${m.id}`, { method: "DELETE" }).catch((e) => toast(e.message, true));
        loadMemories();
      } }, "✕"));
  }) : [h("p", { class: "muted" }, "Nog geen herinneringen.")]));
}
$("#herinnering-toevoegen").addEventListener("click", async () => {
  const tekst = $("#herinnering-tekst").value.trim();
  if (!tekst) return;
  try {
    await api("/api/hulp/herinneringen", { method: "POST", json: { tekst, soort: $("#herinnering-soort").value } });
    $("#herinnering-tekst").value = "";
    loadMemories();
  } catch (e) { toast(e.message, true); }
});
$("#herinneringen-wissen").addEventListener("click", async () => {
  if (!confirm("Alle herinneringen wissen? Dit kan niet ongedaan worden gemaakt.")) return;
  await api("/api/hulp/herinneringen", { method: "DELETE" });
  loadMemories();
});

async function loadConversations() {
  const items = await api("/api/hulp/gesprekken").catch(() => []);
  $("#gesprekken").replaceChildren(...(items.length ? items.map((c) => {
    const body = h("div", { class: "chat hidden" });
    return h("div", { class: "request" },
      h("button", { class: "small", onclick: async () => {
        if (body.classList.toggle("hidden")) return;
        const full = await api(`/api/hulp/gesprekken/${c.id}`).catch(() => null);
        body.replaceChildren(...(full?.beurten || []).map((t) => h("div", { class: `bubble ${t.rol}` }, t.tekst)));
      } }, `${time(c.begin)} · ${c.beurten} beurten`), body);
  }) : [h("p", { class: "muted" }, "Geen bewaarde gesprekken.")]));
}
$("#gesprekken-wissen").addEventListener("click", async () => {
  if (!confirm("Alle bewaarde gesprekken wissen?")) return;
  await api("/api/hulp/gesprekken", { method: "DELETE" });
  loadConversations();
});

$("#sleutel-opslaan").addEventListener("click", async () => {
  try {
    await api("/api/hulp/sleutel", { method: "PUT", json: { sleutel: $("#sleutel").value } });
    $("#sleutel").value = "";
    toast("Sleutel opgeslagen op de slingbag");
    loadKey();
  } catch (e) { toast(e.message, true); }
});
$("#hulp-test").addEventListener("click", async () => {
  try {
    const r = await api("/api/hulp/test", { method: "POST" });
    toast(`Verbinding werkt${r.verbruikt != null ? ` · verbruikt: $${Number(r.verbruikt).toFixed(2)}` : ""}`);
  } catch (e) { toast(e.message, true); }
});
$("#hulp-start").addEventListener("click", async () => {
  try { await api("/api/hulp/start", { method: "POST" }); } catch (e) { toast(e.message, true); }
  refreshStatus();
});
$("#hulp-stop").addEventListener("click", async () => {
  await api("/api/acties/stop", { method: "POST" }).catch((e) => toast(e.message, true));
  refreshStatus();
});
async function sayTyped() {
  const tekst = $("#hulp-tekst").value.trim();
  if (!tekst) return;
  try { await api("/api/hulp/zeg", { method: "POST", json: { tekst } }); $("#hulp-tekst").value = ""; }
  catch (e) { toast(e.message, true); }
}
$("#hulp-zeg").addEventListener("click", sayTyped);
$("#hulp-tekst").addEventListener("keydown", (e) => { if (e.key === "Enter") sayTyped(); });
$("#hulp-stemtest").addEventListener("click", async () => {
  if (JSON.stringify(config) !== JSON.stringify(savedConfig)) toast("Sla eerst op om de nieuwe stem te horen");
  try { const r = await api("/api/hulp/stemtest", { method: "POST" }); toast(`Speelt af (${r.stem === "online" ? "natuurlijke stem" : "Piper"})`); }
  catch (e) { toast(e.message, true); }
});
$("#push-test").addEventListener("click", async () => {
  try { await api("/api/hulp/pushtest", { method: "POST" }); toast("Testmelding verstuurd"); }
  catch (e) { toast(e.message, true); }
});

// --- cloud ------------------------------------------------------------------------------

async function loadCloud() {
  let c;
  try { c = await api("/api/cloud"); } catch { return; }
  const status = c.ingetrokken ? "De cloud heeft deze slingbag ontkoppeld. Koppel opnieuw met een nieuwe code."
    : c.gekoppeld ? `Gekoppeld${c.laatste_sync ? `, laatst gesynchroniseerd ${time(c.laatste_sync)}` : ", nog niet gesynchroniseerd"}.`
    : "Niet gekoppeld. De slingbag werkt zelfstandig.";
  $("#cloud-status").textContent = status;
  const rows = [];
  if (c.gekoppeld) {
    rows.push(`Apparaat ${c.apparaat_id.slice(0, 8)} · instellingen versie ${c.instellingen_versie}`);
    rows.push(`Logboek: ${c.wachtend} gebeurtenis(sen) wachten, bevestigd t/m ${c.bevestigd_seq}`);
  }
  if (c.laatste_fout) rows.push(`Laatste fout (${time(c.laatste_fout.tijd)}): ${c.laatste_fout.melding}`);
  rows.push(`Live-verbinding: ${c.websocket.verbonden ? "verbonden" : c.websocket.melding}`);
  rows.push(`Bluetooth (${c.bluetooth_naam}): ${c.bluetooth.melding}`);
  if (c.koppelmodus) rows.push(c.koppelmodus_tot ? `Koppelmodus tot ${time(c.koppelmodus_tot)}` : "Koppelmodus (niet gekoppeld)");
  rows.push(`Cloud-API: ${c.api_adres || "nog niet ingesteld"} · sleutel ${c.vingerafdruk}${c.ontwikkelmodus ? " · ontwikkelmodus" : ""}`);
  if (c.gekoppeld && c.transcripten_delen) rows.push("Gesprekstekst delen staat aan (ingesteld door de zorgorganisatie).");
  if (c.quarantaine) rows.push(`${c.quarantaine} logboekregel(s) geweigerd door de cloud; bewaard op de slingbag.`);
  $("#cloud-gegevens").replaceChildren(...rows.map((r) => h("p", { class: "muted" }, r)));
  $("#cloud-koppelen").classList.toggle("hidden", c.gekoppeld && !c.ingetrokken);
  $("#cloud-sync").disabled = !c.gekoppeld;
  $("#cloud-ontkoppel").disabled = !c.gekoppeld;
  // Koppelmodus start op de slingbag zelf; alleen in de simulatie (zonder knoppen) via de app.
  $("#cloud-koppelmodus").classList.toggle("hidden", !c.koppelmodus_via_app);
}

function renderCloudKeys() {
  const keys = config.cloud?.extra_sleutels || [];
  $("#cloud-sleutels").replaceChildren(...keys.map((k, i) => h("div", { class: "row" },
    h("span", { class: "small" }, `${k.key_id} · ${k.public_key.slice(0, 10)}…`),
    h("button", { class: "small danger", onclick: () => { keys.splice(i, 1); renderCloudKeys(); markDirty(); } }, "✕"))));
}

$("#cloud-sleutel-toevoegen").addEventListener("click", () => {
  const key_id = $("#cloud-sleutel-id").value.trim();
  const public_key = $("#cloud-sleutel").value.trim();
  if (!key_id || public_key.length !== 43) return toast("Vul een key_id en een publieke sleutel van 43 tekens in.", true);
  config.cloud.extra_sleutels.push({ key_id, public_key });
  $("#cloud-sleutel-id").value = $("#cloud-sleutel").value = "";
  renderCloudKeys();
  markDirty();
});

$("#cloud-koppel").addEventListener("click", async (e) => {
  if (JSON.stringify(config.cloud) !== JSON.stringify(savedConfig.cloud)) return toast("Sla eerst de cloudinstellingen op.", true);
  e.target.disabled = true;
  try {
    await api("/api/cloud/koppelen", { method: "POST", json: { code: $("#cloud-code").value } });
    $("#cloud-code").value = "";
    toast("Gekoppeld met de cloud");
  } catch (err) { toast(err.message, true); }
  e.target.disabled = false;
  loadCloud();
});
$("#cloud-sync").addEventListener("click", async () => {
  try { await api("/api/cloud/sync", { method: "POST" }); toast("Synchroniseren gestart"); }
  catch (e) { toast(e.message, true); }
  setTimeout(loadCloud, 2000);
});
$("#cloud-koppelmodus").addEventListener("click", async () => {
  try { await api("/api/cloud/koppelmodus", { method: "POST" }); toast("Koppelmodus staat 10 minuten aan"); }
  catch (e) { toast(e.message, true); }
  loadCloud();
});
$("#cloud-ontkoppel").addEventListener("click", async () => {
  if (!confirm("Ontkoppelen? Logboekregels die nog niet verstuurd zijn, vervallen. Trek de slingbag ook in de web-app in.")) return;
  try {
    const r = await api("/api/cloud/ontkoppelen", { method: "POST" });
    toast(r.cloud_ingelicht ? "Ontkoppeld" : "Ontkoppeld op de slingbag; trek hem ook in de web-app in");
  }
  catch (e) { toast(e.message, true); }
  loadCloud();
});
setInterval(() => { if ($("#tab-instellingen").classList.contains("active")) loadCloud(); }, 10000);

function changed() { renderAll(); markDirty(); }

function renderAll() {
  renderActivities();
  renderPlanning();
  const sel = $("#start-activiteit");
  const current = sel.value;
  sel.replaceChildren(...config.activiteiten.map((a) => h("option", { value: a.id, selected: a.id === current }, a.naam)));
}

$("#opslaan").addEventListener("click", async () => {
  try {
    await api("/api/config", { method: "PUT", json: config });
    savedConfig = structuredClone(config);
    renderLive();
    markDirty();
    toast("Opgeslagen. Spraak wordt voorbereid.");
    refreshStatus();
  } catch (e) {
    toast([e.message, ...(e.details || [])].join("\n"), true);
  }
});
$("#annuleren").addEventListener("click", () => {
  config = structuredClone(savedConfig);
  init(false);
});

async function init(fetchConfig = true) {
  if (fetchConfig) {
    [savedConfig, defaultTexts] = await Promise.all([api("/api/config"), api("/api/standaardteksten")]);
    config = structuredClone(savedConfig);
  }
  const voices = await api("/api/stemmen").catch(() => []);
  if (!voices.includes(config.stem)) voices.unshift(config.stem);
  renderAll();
  renderSettings(voices);
  renderSpeaker();
  renderLive();
  renderCloudKeys();
  await renderHelpSettings();
  loadCloud();
  markDirty();
}

window.addEventListener("beforeunload", (e) => {
  if (JSON.stringify(config) !== JSON.stringify(savedConfig)) e.preventDefault();
});

init().catch((e) => toast(`Kan instellingen niet laden: ${e.message}`, true));
refreshStatus();
setInterval(refreshStatus, 1500);
