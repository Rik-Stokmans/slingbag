// Controleert na `vite build` dat de productiebouw geen nep-API bevat: geen mock-chunks, geen
// service worker van MSW, niets daarvan in de PWA-precache en geen MSW- of voorbeeldcode in de
// bundels. Stopt met een foutcode als er iets mis is.
// Gebruik: node scripts/controleer-productiebouw.mjs [map]   (standaard dist)
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative, resolve } from "node:path";

const dist = resolve(process.argv[2] ?? "dist");
if (!existsSync(join(dist, "index.html"))) {
  console.error(`Geen productiebouw gevonden in ${dist}. Draai eerst vite build.`);
  process.exit(1);
}

function files(dir) {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    return statSync(path).isDirectory() ? files(path) : [path];
  });
}

const problems = [];
const all = files(dist).map((path) => relative(dist, path).split("\\").join("/"));

for (const file of all) {
  if (/(^|\/)mock-[^/]*\.js$/.test(file)) problems.push(`mock-chunk in de bouw: ${file}`);
  if (/(^|\/)mockServiceWorker\.js$/.test(file)) problems.push(`service worker van MSW in de bouw: ${file}`);
}

// Kenmerken van MSW en van de verzonnen voorbeelddata uit src/mocks.
const markers = ["mockServiceWorker", "[MSW]", "setupWorker", "demo-niet-ondertekend", "8a1f0c2e-0000-4000-8000"];
for (const file of all.filter((f) => f.endsWith(".js"))) {
  const text = readFileSync(join(dist, file), "utf8");
  for (const marker of markers) {
    if (text.includes(marker)) problems.push(`${file} bevat "${marker}" (code van de nep-API)`);
  }
}

if (!all.includes("sw.js")) {
  problems.push("sw.js ontbreekt: de PWA-service worker is niet gemaakt.");
} else {
  const text = readFileSync(join(dist, "sw.js"), "utf8");
  const urls = [...text.matchAll(/url:\s*"([^"]+)"/g)].map((m) => m[1]);
  if (urls.length === 0) problems.push("Geen precache-lijst gevonden in sw.js.");
  for (const url of urls) {
    if (/mock|msw/i.test(url)) problems.push(`precache bevat ${url}`);
  }
  if (urls.length > 0 && !urls.includes("index.html")) problems.push("precache mist index.html.");
}

if (problems.length) {
  console.error("Productiebouw bevat code of bestanden van de nep-API:");
  for (const problem of problems) console.error(`  - ${problem}`);
  process.exit(1);
}
console.log(`Productiebouw in orde: geen nep-API, ${all.length} bestanden gecontroleerd.`);
