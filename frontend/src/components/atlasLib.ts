import { api } from "../api/client";
import type { Atlas, AtlasMapData, AtlasPoint, MoodAxis, Track } from "../api/types";
import { useAppStore } from "../stores/app";
import { usePlayerStore } from "../stores/player";

/** Helpers of the ai atlas and its sound map: the map data, names, colours, mixes. */

/** A release on the map; name "" until it was loaded (see nameOf). */
export type Pt = AtlasPoint & { placed?: boolean };

// the map in view coordinates (the svg's viewBox)
export const W = 1000;
export const H = 560;
const P = 16;
export const px = (x: number) => P + x * (W - 2 * P);
export const py = (y: number) => P + (1 - y) * (H - 2 * P);

// one hue per cluster (or legend entry), readable on light and dark themes
export const hue = (c: number, k: number) => `hsl(${Math.round((c * 360) / Math.max(k, 1) + 15) % 360} 65% 52%)`;

export const short = (name: string) => name.replace(/_/g, " ").replace(/-\(?[A-Z0-9]+\)?-(WEB|CD|VINYL|\d?CD|EP|LP).*$/i, "");

export function shuffled<T>(xs: T[]): T[] {
  const a = xs.slice();
  for (let i = a.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [a[i], a[j]] = [a[j], a[i]];
  }
  return a;
}

// ---- names: loaded when shown, kept for the session

const names = new Map<number, string>();
const asked = new Set<number>();

/** The name of a release, or "" while it is not loaded. */
export const nameOf = (p: { id: number; name?: string }) => p.name || names.get(p.id) || "";

/** Loads the names not known yet (at most 2000 at a time); true when any came. */
export async function loadNames(ids: number[]): Promise<boolean> {
  const todo = [...new Set(ids)].filter((id) => !names.has(id) && !asked.has(id)).slice(0, 2000);
  if (!todo.length) return false;
  for (const id of todo) asked.add(id);
  try {
    const res = await api.aiNames(todo);
    for (const n of res) names.set(n.id, n.name);
    return res.length > 0;
  } catch {
    for (const id of todo) asked.delete(id);
    return false;
  }
}

/** Remembers names that came with other answers (placed releases, journeys, neighbours). */
export function knowNames(items: { id: number; name?: string }[]) {
  for (const x of items) if (x.name) names.set(x.id, x.name);
}

// ---- the map data: typed columns, an index by id and a grid for finding the dot under the pointer

const CELL = 8; // grid cell in view units

const column = (b64: string) => Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));

// the map is some MB: kept while the atlas is the same one, for the tabs that draw from it
let mapKept: { computed: string; data: Promise<MapData> } | null = null;
export function loadMap(computed: string): Promise<MapData> {
  if (mapKept?.computed !== computed) {
    const data = api.aiMap().then((d) => new MapData(d));
    mapKept = { computed, data };
    data.catch(() => {
      if (mapKept?.data === data) mapKept = null; // the next visit tries again
    });
  }
  return mapKept.data;
}

// ---- moods

export const moodAxes: { id: MoodAxis; low: string; high: string }[] = [
  { id: "energy", low: "calm", high: "energetic" },
  { id: "dark", low: "bright", high: "dark" },
  { id: "vocal", low: "instrumental", high: "vocals" },
  { id: "melodic", low: "hypnotic", high: "melodic" },
];

/** A wish per axis, -100..100: 0 any, 60: only the most energetic 40 %, -60: only the calmest 40 %. */
export type MoodWish = Record<MoodAxis, number>;
export const noWish: MoodWish = { energy: 0, dark: 0, vocal: 0, melodic: 0 };

/** Which releases of the map fulfil a wish (1 per point); null: nothing wished or no moods. */
export function moodMatch(m: MapData | null, w: MoodWish): Uint8Array | null {
  const on = moodAxes.filter((x) => w[x.id] !== 0);
  if (!m?.moods || !on.length) return null;
  const ok = new Uint8Array(m.n).fill(1);
  for (const { id } of on) {
    const col = m.moods[id];
    const v = w[id];
    for (let i = 0; i < m.n; i++) if (v > 0 ? col[i] < v : col[i] > 100 + v) ok[i] = 0;
  }
  return ok;
}

export class MapData {
  readonly n: number;
  readonly ids: Float64Array;
  readonly vx: Float32Array; // view coordinates (px / py)
  readonly vy: Float32Array;
  readonly c: Uint16Array;
  readonly genre: Int32Array;
  readonly label: Int32Array;
  readonly lib: Int32Array;
  readonly year: Int16Array;
  readonly month: Int32Array;
  readonly genres: string[];
  readonly labels: string[];
  readonly libs: string[];
  readonly monthNames: string[]; // by index of month
  readonly months: string[]; // sorted, without ""
  readonly monthRank: Int32Array; // index of month -> its place in months
  readonly index = new Map<number, number>();
  /** 0..100 per release, null: the embedder did not answer when the atlas was computed */
  readonly moods: Record<MoodAxis, Uint8Array> | null;
  private readonly cols = Math.ceil(W / CELL);
  private readonly rows = Math.ceil(H / CELL);
  private readonly cellStart: Int32Array;
  private readonly cellItems: Int32Array;

  constructor(d: AtlasMapData) {
    const n = d.ids.length;
    this.n = n;
    this.ids = Float64Array.from(d.ids);
    this.vx = new Float32Array(n);
    this.vy = new Float32Array(n);
    for (let i = 0; i < n; i++) {
      this.vx[i] = px(d.x[i] / 65535);
      this.vy[i] = py(d.y[i] / 65535);
      this.index.set(d.ids[i], i);
    }
    this.c = Uint16Array.from(d.c);
    this.genre = Int32Array.from(d.genre);
    this.label = Int32Array.from(d.label);
    this.lib = Int32Array.from(d.lib);
    this.year = Int16Array.from(d.year);
    this.month = Int32Array.from(d.month);
    this.genres = d.genres;
    this.labels = d.labels;
    this.libs = d.libs;
    this.monthNames = d.months;
    const md = d.moods;
    this.moods = md ? { energy: column(md.energy), dark: column(md.dark), vocal: column(md.vocal), melodic: column(md.melodic) } : null;
    this.months = d.months.filter(Boolean).sort();
    const rank = new Map(this.months.map((m, i) => [m, i]));
    this.monthRank = Int32Array.from(d.months, (m) => rank.get(m) ?? -1);
    // the grid: the dots of each cell, one after the other
    const cells = this.cols * this.rows;
    const count = new Int32Array(cells + 1);
    const cellOf = new Int32Array(n);
    for (let i = 0; i < n; i++) {
      const cx = Math.min(this.cols - 1, Math.max(0, Math.floor(this.vx[i] / CELL)));
      const cy = Math.min(this.rows - 1, Math.max(0, Math.floor(this.vy[i] / CELL)));
      cellOf[i] = cy * this.cols + cx;
      count[cellOf[i] + 1]++;
    }
    for (let k = 0; k < cells; k++) count[k + 1] += count[k];
    this.cellStart = count.slice();
    this.cellItems = new Int32Array(n);
    const fill = count.slice();
    for (let i = 0; i < n; i++) this.cellItems[fill[cellOf[i]]++] = i;
  }

  /** The point i as a release. */
  pt(i: number): Pt {
    return {
      id: this.ids[i],
      x: (this.vx[i] - P) / (W - 2 * P),
      y: 1 - (this.vy[i] - P) / (H - 2 * P),
      c: this.c[i],
      name: names.get(this.ids[i]) ?? "",
      genre: this.genres[this.genre[i]] || undefined,
      label: this.labels[this.label[i]] || undefined,
      lib: this.libs[this.lib[i]] || undefined,
      year: this.year[i] || undefined,
      month: this.monthNames[this.month[i]] || undefined,
    };
  }

  /** Calls f for every point in the view rectangle (view units). */
  each(x0: number, y0: number, x1: number, y1: number, f: (i: number) => void) {
    const c0 = Math.max(0, Math.floor(x0 / CELL));
    const c1 = Math.min(this.cols - 1, Math.floor(x1 / CELL));
    const r0 = Math.max(0, Math.floor(y0 / CELL));
    const r1 = Math.min(this.rows - 1, Math.floor(y1 / CELL));
    for (let r = r0; r <= r1; r++) {
      for (let c = c0; c <= c1; c++) {
        const k = r * this.cols + c;
        for (let j = this.cellStart[k]; j < this.cellStart[k + 1]; j++) f(this.cellItems[j]);
      }
    }
  }

  /** The point nearest to (x, y) within dist (view units) that ok accepts; -1: none. */
  nearest(x: number, y: number, dist: number, ok: (i: number) => boolean): number {
    let best = -1;
    let bd = dist * dist;
    this.each(x - dist, y - dist, x + dist, y + dist, (i) => {
      const dx = this.vx[i] - x;
      const dy = this.vy[i] - y;
      const d = dx * dx + dy * dy;
      if (d <= bd && ok(i)) {
        bd = d;
        best = i;
      }
    });
    return best;
  }
}

const clusterNames = new WeakMap<Atlas, Map<number, string>>();

/** A cluster's name: its first tag, with the second one when another cluster has the same first. */
export function clusterName(a: Atlas, c: number): string {
  let m = clusterNames.get(a);
  if (!m) {
    m = new Map();
    const firsts = a.clusters.map((x) => x.tags?.[0]);
    for (const x of a.clusters) {
      const t = x.tags ?? [];
      const twin = t[0] !== undefined && firsts.filter((f) => f === t[0]).length > 1;
      m.set(x.id, !t[0] ? `cluster ${x.id + 1}` : twin && t[1] ? `${t[0]} · ${t[1]}` : t[0]);
    }
    clusterNames.set(a, m);
  }
  return m.get(c) ?? `cluster ${c + 1}`;
}

/** A mix of releases: two random tracks from each of up to max random ones, shuffled. */
export async function mixOf(ids: number[], max = 30): Promise<Track[]> {
  const pick = shuffled(ids).slice(0, max);
  const lists = await Promise.all(pick.map((id) => api.folderAllTracks(id).catch(() => [] as Track[])));
  return shuffled(lists.flatMap((ts) => shuffled(ts).slice(0, 2)));
}

/** A mix of a sound cluster: from up to 12 random releases in it (of the map, else its typical ones). */
export async function playClusterMix(a: Atlas, c: number, m?: MapData | null) {
  const notify = useAppStore.getState().notify;
  let ids: number[] = [];
  if (m) {
    for (let i = 0; i < m.n; i++) if (m.c[i] === c) ids.push(m.ids[i]);
  } else ids = a.clusters.find((x) => x.id === c)?.releases.map((r) => r.id) ?? [];
  if (!ids.length) return;
  notify(`mixing ${clusterName(a, c)} …`);
  const tracks = await mixOf(ids, 12);
  if (!tracks.length) return notify("no tracks");
  usePlayerStore.getState().playTracks(tracks, 0);
  notify(`${clusterName(a, c)}: ${tracks.length} tracks`);
}

// ---- colours of the map

export type ColorBy = "cluster" | "genre" | "label" | "year" | "lib" | MoodAxis;
export const colorModes: { id: ColorBy; label: string }[] = [
  { id: "cluster", label: "sound" },
  { id: "genre", label: "genre" },
  { id: "label", label: "label" },
  { id: "year", label: "year" },
  { id: "lib", label: "library" },
  ...moodAxes.map((x) => ({ id: x.id, label: x.high })),
];

export interface Palette {
  /** the colours; colorIdx[i] picks the one of point i */
  colors: string[];
  colorIdx: Uint16Array;
  /** the colour of a release (also one off the map data) */
  color(p: Pt): string;
  /** what the legend groups point i by; null: not in the legend */
  key(i: number): string | null;
  keyOf(p: Pt): string | null;
  legend: { key: string; label: string; color: string; count: number }[];
  range?: [number | string, number | string]; // year, mood: the ends of the scale
  gradient?: string;
}

export const OTHER = "var(--text-muted)";
const TOP = 10;
const STEPS = 32;
const yearHue = (t: number) => `hsl(${Math.round(220 - 200 * t)} 70% 50%)`;
const moodHue = (t: number) => `hsl(275 ${Math.round(8 + 77 * t)}% ${Math.round(66 - 10 * t)}%)`; // grey: little of it
const moodGradient = `linear-gradient(to right, ${[0, 0.5, 1].map(moodHue).join(", ")})`;
const yearGradient = `linear-gradient(to right, ${[0, 0.25, 0.5, 0.75, 1].map(yearHue).join(", ")})`;

export function palette(a: Atlas, m: MapData, by: ColorBy): Palette {
  const n = m.n;
  const colorIdx = new Uint16Array(n);
  if (by === "cluster") {
    const nc = a.clusters.length;
    const colors = Array.from({ length: nc }, (_, c) => hue(c, nc));
    const count = new Array<number>(nc).fill(0);
    for (let i = 0; i < n; i++) {
      colorIdx[i] = Math.min(m.c[i], nc - 1);
      count[colorIdx[i]]++;
    }
    return {
      colors,
      colorIdx,
      color: (p) => hue(p.c, nc),
      key: (i) => String(m.c[i]),
      keyOf: (p) => String(p.c),
      legend: a.clusters.map((c) => ({ key: String(c.id), label: clusterName(a, c.id), color: hue(c.id, nc), count: count[c.id] ?? c.size })),
    };
  }
  const mood = moodAxes.find((x) => x.id === by);
  if (mood) {
    const col = m.moods?.[mood.id];
    const colors = [...Array.from({ length: STEPS + 1 }, (_, s) => moodHue(s / STEPS)), OTHER];
    for (let i = 0; i < n; i++) colorIdx[i] = col ? Math.round((col[i] / 100) * STEPS) : STEPS + 1;
    const at = (p: Pt) => m.index.get(p.id);
    return {
      colors,
      colorIdx,
      color: (p) => (at(p) === undefined ? OTHER : colors[colorIdx[at(p)!]]),
      key: () => null,
      keyOf: () => null,
      legend: [],
      range: [mood.low, mood.high],
      gradient: moodGradient,
    };
  }
  if (by === "year") {
    const ys: number[] = [];
    for (let i = 0; i < n; i++) if (m.year[i] > 1900) ys.push(m.year[i]);
    ys.sort((x, y) => x - y);
    const colors = [...Array.from({ length: STEPS + 1 }, (_, s) => yearHue(s / STEPS)), OTHER];
    if (!ys.length) return { colors, colorIdx: colorIdx.fill(STEPS + 1), color: () => OTHER, key: () => null, keyOf: () => null, legend: [] };
    // the 2nd to 98th percentile: a few odd years do not squeeze the scale
    const lo = ys[Math.floor(ys.length * 0.02)];
    const hi = Math.max(lo + 1, ys[Math.min(ys.length - 1, Math.floor(ys.length * 0.98))]);
    const t = (y: number) => Math.min(1, Math.max(0, (y - lo) / (hi - lo)));
    for (let i = 0; i < n; i++) colorIdx[i] = m.year[i] > 1900 ? Math.round(t(m.year[i]) * STEPS) : STEPS + 1;
    return {
      colors,
      colorIdx,
      color: (p) => (p.year && p.year > 1900 ? yearHue(t(p.year)) : OTHER),
      key: (i) => (m.year[i] ? String(m.year[i]) : null),
      keyOf: (p) => (p.year ? String(p.year) : null),
      legend: [],
      range: [lo, hi],
      gradient: yearGradient,
    };
  }
  const col = by === "genre" ? m.genre : by === "label" ? m.label : m.lib;
  const vals = by === "genre" ? m.genres : by === "label" ? m.labels : m.libs;
  const counts = new Map<number, number>();
  for (let i = 0; i < n; i++) if (col[i] > 0) counts.set(col[i], (counts.get(col[i]) ?? 0) + 1);
  const top = [...counts.entries()].sort((x, y) => y[1] - x[1] || vals[x[0]].localeCompare(vals[y[0]])).slice(0, TOP);
  const slot = new Map(top.map(([v], k) => [v, k]));
  const colors = [...top.map((_, k) => hue(k, top.length)), OTHER];
  for (let i = 0; i < n; i++) colorIdx[i] = slot.get(col[i]) ?? top.length;
  const byName = new Map(top.map(([v], k) => [vals[v], k]));
  const valOf = (p: Pt) => (by === "genre" ? p.genre : by === "label" ? p.label : p.lib) ?? "";
  return {
    colors,
    colorIdx,
    color: (p) => colors[byName.get(valOf(p)) ?? top.length],
    key: (i) => (slot.has(col[i]) ? vals[col[i]] : null),
    keyOf: (p) => (byName.has(valOf(p)) ? valOf(p) : null),
    legend: top.map(([v, cnt], k) => ({ key: vals[v], label: vals[v], color: colors[k], count: cnt })),
  };
}

/** Is (x, y) inside the polygon (even-odd rule)? */
export function inPolygon(x: number, y: number, poly: [number, number][]) {
  let inside = false;
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
    const [xi, yi] = poly[i];
    const [xj, yj] = poly[j];
    if (yi > y !== yj > y && x < ((xj - xi) * (y - yi)) / (yj - yi) + xi) inside = !inside;
  }
  return inside;
}
