// Measures API latency (server time incl. JSON, without browser): p50/p95 over N runs.
//   node scripts/bench-api.mjs http://127.0.0.1:8081
const base = process.argv[2] ?? "http://127.0.0.1:8081";
const N = 30;

async function time(path) {
  const t = [];
  let body;
  for (let i = 0; i < N + 3; i++) {
    const s = performance.now();
    const r = await fetch(base + path, { headers: { "Accept-Encoding": "gzip" } });
    body = await r.json();
    if (!r.ok) throw new Error(`${path}: ${r.status} ${JSON.stringify(body)}`);
    if (i >= 3) t.push(performance.now() - s); // 3 warm-up runs
  }
  t.sort((a, b) => a - b);
  return { p50: t[Math.floor(N * 0.5)], p95: t[Math.floor(N * 0.95)], body };
}

const label = await (await fetch(base + "/api/labels?limit=1")).json();
const lib = await (await fetch(base + "/api/libraries")).json();
const rel = await (await fetch(base + "/api/releases?limit=1")).json();
const sampleTrack = (await (await fetch(`${base}/api/folders/${rel.items[0].id}/tracks`)).json()).items[0];
const w = sampleTrack.title.toLowerCase().split(" ");

// deep keyset page: walk 50 pages of 1000 releases, then time the next one
let cursor = null;
for (let i = 0; i < 50; i++) {
  const p = await (await fetch(`${base}/api/releases?limit=1000${cursor ? `&cursor=${cursor}` : ""}`)).json();
  cursor = p.next;
}

const cases = [
  ["Suche 1 Wort (Titelwort)", `/api/search?q=${w[0]}`],
  ["search 2 words (titles)", `/api/search?q=${encodeURIComponent(w.join(" "))}`],
  ["Suche Interpret + Titelwort", `/api/search?q=${encodeURIComponent(sampleTrack.artist.split(" ")[0] + " " + w[1])}`],
  ["Suche Katalognummer", `/api/search?q=${encodeURIComponent(rel.items[0].catno)}`],
  ["Suche unspezifisch (3 Zeichen 'kal')", `/api/search?q=kal`],
  ["Suche sehr kurz (2 Zeichen 'ka')", `/api/search?q=ka`],
  ["search hits page 2 (titles)", null],
  ["Releases A–Z, Seite 1 (200)", `/api/releases?limit=200`],
  ["releases after 50,000 rows (keyset)", `/api/releases?limit=200&cursor=${cursor}`],
  ["label dir: 200 subdirs", null],
  ["Release: Titelliste", `/api/folders/${rel.items[0].id}/tracks`],
  ["Labels A–Z (500)", `/api/labels?limit=500`],
  ["Statistik", `/api/stats`],
];

const rows = [];
for (const [name, path0] of cases) {
  let path = path0;
  if (name.startsWith("Such-Treffer")) {
    const first = await (await fetch(`${base}/api/search/tracks?q=kal&limit=200`)).json();
    path = `/api/search/tracks?q=kal&limit=200&cursor=${first.next}`;
  }
  if (name.startsWith("label dir")) {
    const root = lib[0].rootFolderId;
    const labels = await (await fetch(`${base}/api/folders/${root}/children?limit=1`)).json();
    path = `/api/folders/${labels.items[0].id}/children?limit=200`;
  }
  const r = await time(path);
  const hits = r.body.tracks ? `R ${r.body.releases.total} / T ${r.body.tracks.total}` : r.body.items ? `${r.body.items.length} Zeilen` : "";
  rows.push({ Abfrage: name, "p50 ms": r.p50.toFixed(1), "p95 ms": r.p95.toFixed(1), Treffer: hits });
}
console.table(rows);
console.log("label sample:", label.items[0]?.name, "| track sample:", sampleTrack.title, "/", sampleTrack.artist);
