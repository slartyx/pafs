import { Crosshair, Heart, Lasso, Maximize, Minus, Pause, Play, Plus, Route, SlidersHorizontal, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type PointerEvent as RPointerEvent } from "react";
import { api } from "../api/client";
import type { Atlas, Folder, Track } from "../api/types";
import { useAppStore } from "../stores/app";
import { currentItem, usePlayerStore } from "../stores/player";
import {
  clusterName,
  colorModes,
  H,
  inPolygon,
  loadMap,
  knowNames,
  loadNames,
  type MapData,
  mixOf,
  moodMatch,
  noWish,
  nameOf,
  palette,
  playClusterMix,
  px,
  py,
  short,
  W,
  type ColorBy,
  type MoodWish,
  type Pt,
} from "./atlasLib";
import { SavePlaylistDialog } from "./PlaylistDialogs";
import { AreaPanel, JourneyPanel, MoodPanel, Selected, type Trip } from "./SoundMapPanels";
import { IconButton, Spinner } from "./ui";

/**
 * The sound map of the ai atlas: every analysed release a dot, alike sounds close together (UMAP of
 * a sample, the others placed between their nearest). The dots are drawn on a canvas; what belongs
 * to a few releases (selection, neighbours, journey, names when zoomed in) on an svg above it.
 *
 * The wheel (once the map was clicked, or with ctrl) and two fingers zoom, dragging moves, a click
 * selects a release and draws lines to its sound neighbours, a cluster name plays a mix of that
 * cluster. A search lights up releases by name or by sound; the release that plays now pulses,
 * favourites carry a ring. A lasso (or shift + drag) takes an area as a mix; a journey goes from
 * one release to another in small steps of sound. The dots can be coloured by sound cluster,
 * genre, label, year, library or mood, and a timeline shows how the collection grew. Mood sliders
 * leave the releases that fit (calm and dark, …) and make a mix of them. lit: releases to light up
 * from outside (what somebody listens to).
 */

type Named = { id: number; name: string; genre?: string | null };

const KMAX = 150;
const LABELS = 120; // names shown when at most this many dots are in view

interface View {
  k: number;
  x: number;
  y: number;
}

const clampView = (v: View): View => {
  const k = Math.min(KMAX, Math.max(1, v.k));
  return { k, x: Math.min(0, Math.max(W - W * k, v.x)), y: Math.min(0, Math.max(H - H * k, v.y)) };
};

const ptX = (p: Pt) => px(p.x);
const ptY = (p: Pt) => py(p.y);

interface Area {
  poly: [number, number][];
  pts: Pt[];
}

// css colours for the canvas ("var(--x)" read once from the page)
const resolved = new Map<string, string>();
function canvasColor(c: string, el: Element): string {
  if (!c.startsWith("var(")) return c;
  let v = resolved.get(c);
  if (!v) {
    v = getComputedStyle(el).getPropertyValue(c.slice(4, -1)).trim() || "#888";
    resolved.set(c, v);
  }
  return v;
}

export interface Lit {
  ids: Set<number>;
  label: string;
}

export function SoundMap({
  a,
  focus,
  setFocus,
  lit,
  onUnlit,
}: {
  a: Atlas;
  focus: number | null;
  setFocus(c: number | null): void;
  lit: Lit | null;
  onUnlit(): void;
}) {
  const notify = useAppStore((s) => s.notify);
  const favs = useAppStore((s) => s.favFolders);
  const playingTrack = usePlayerStore((s) => currentItem(s)?.track);
  const svgRef = useRef<SVGSVGElement>(null);
  const gRef = useRef<SVGGElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const lassoRef = useRef<SVGPolylineElement>(null);
  const view = useRef<View>({ k: 1, x: 0, y: 0 });
  const settleTimer = useRef<number | undefined>(undefined);
  const drawReq = useRef(0);
  const active = useRef(false); // the map was clicked: the wheel zooms it
  const hintTimer = useRef<number | undefined>(undefined);
  const [m, setM] = useState<MapData | null>(null);
  const [mapError, setMapError] = useState<string | null>(null);
  const [, setNamesTick] = useState(0);
  const [hint, setHint] = useState(false);
  const [settled, setSettled] = useState<View>({ k: 1, x: 0, y: 0 }); // the view once it rests
  const [hover, setHover] = useState<Pt | null>(null);
  const [sel, setSel] = useState<Pt | null>(null);
  const [near, setNear] = useState<Folder[] | null>(null);
  const [placed, setPlaced] = useState<Map<number, Pt>>(() => new Map());
  const [query, setQuery] = useState("");
  const [mode, setMode] = useState<"name" | "sound">("name");
  const [nameHits, setNameHits] = useState<Set<number> | null>(null);
  const [soundHits, setSoundHits] = useState<Set<number> | null>(null);
  const [searching, setSearching] = useState(false);
  const [showFavs, setShowFavs] = useState(true);
  const [lassoTool, setLassoTool] = useState(false);
  const [lassoing, setLassoing] = useState(false);
  const lassoPts = useRef<[number, number][]>([]);
  const [area, setArea] = useState<Area | null>(null);
  const [areaBusy, setAreaBusy] = useState(false);
  const areaMix = useRef<{ area: Area; tracks: Track[] } | null>(null);
  const [jpick, setJpick] = useState<null | "start" | Pt>(null); // a journey: waiting for its start or its end
  const [trip, setTrip] = useState<Trip | null>(null);
  const [saving, setSaving] = useState<(() => Promise<number[]>) | null>(null);
  const [colorBy, setColorBy] = useState<ColorBy>("cluster");
  const [pick, setPick] = useState<string | null>(null); // a legend entry: the others dimmed
  const [until, setUntil] = useState<number | null>(null); // the timeline: index into m.months
  const [timePlay, setTimePlay] = useState(false);
  const [moodTool, setMoodTool] = useState(false);
  const [wish, setWish] = useState<MoodWish>(noWish);
  const [moodBusy, setMoodBusy] = useState(false);
  const names = () => setNamesTick((t) => t + 1);
  const nameLoad = (ids: number[]) => loadNames(ids).then((got) => got && names());

  // ---- the map data: loaded for every computation of the atlas
  useEffect(() => {
    let gone = false;
    setM(null);
    setMapError(null);
    loadMap(a.computed).then(
      (d) => !gone && setM(d),
      (e: Error) => !gone && setMapError(e.message),
    );
    return () => {
      gone = true;
    };
  }, [a.computed]);

  const find = (id: number): Pt | undefined => {
    const i = m?.index.get(id);
    return i !== undefined ? m!.pt(i) : placed.get(id);
  };
  const placedList = useMemo(() => [...placed.values()], [placed]);
  const n = m?.n ?? 0;
  const base = n > 50000 ? 1.5 : n > 10000 ? 2 : n > 1500 ? 3 : n > 400 ? 4.5 : 6.5;
  const rAt = (k: number) => (base * Math.pow(k, 0.35)) / k; // zoomed in, dots grow a little on screen
  const r = rAt(settled.k);

  // ---- what is shown: the timeline hides what came later; legend, search and area dim the rest
  const visibleAt = useMemo(() => (m && until !== null ? (i: number) => m.monthRank[m.month[i]] <= until : () => true), [m, until]);
  const shownPt = (p: Pt) => until === null || !m || (!!p.month && m.months.indexOf(p.month) <= until);
  const pal = useMemo(() => (m ? palette(a, m, colorBy) : null), [a, m, colorBy]);
  const pickKey = colorBy === "cluster" ? (focus !== null ? String(focus) : null) : pick;
  const hits = (mode === "name" ? nameHits : soundHits) ?? lit?.ids ?? null;
  const mood = useMemo(() => (moodTool ? moodMatch(m, wish) : null), [m, moodTool, wish]);
  const areaIds = useMemo(() => (area ? new Set(area.pts.map((p) => p.id)) : null), [area]);
  const dimPt = (p: Pt) =>
    (pickKey !== null && pal?.keyOf(p) !== pickKey) || (hits !== null && !hits.has(p.id)) || (areaIds !== null && !areaIds.has(p.id)) || (mood !== null && !mood[m?.index.get(p.id) ?? -1]);
  const colorPt = (p: Pt) => pal?.color(p) ?? "var(--text-muted)";
  const fresh = until !== null ? until : -1;
  const visibleCount = useMemo(() => {
    if (!m || until === null) return n;
    let c = 0;
    for (let i = 0; i < m.n; i++) if (visibleAt(i)) c++;
    return c;
  }, [m, n, until, visibleAt]);

  // the canvas draws the dots by colour, dimmed ones first
  const groups = useMemo(() => {
    if (!m || !pal) return null;
    const bright: number[][] = pal.colors.map(() => []);
    const dim: number[][] = pal.colors.map(() => []);
    for (let i = 0; i < m.n; i++) {
      if (!visibleAt(i)) continue;
      const id = m.ids[i];
      const d = (pickKey !== null && pal.key(i) !== pickKey) || (hits !== null && !hits.has(id)) || (areaIds !== null && !areaIds.has(id)) || (mood !== null && !mood[i]);
      (d ? dim : bright)[pal.colorIdx[i]].push(i);
    }
    return { bright, dim };
  }, [m, pal, pickKey, hits, areaIds, visibleAt, mood]);

  // the releases the mood sliders leave (in an area: of those), for the mix
  const moodIds = useMemo(() => {
    const ids: number[] = [];
    if (m && mood) for (let i = 0; i < m.n; i++) if (mood[i] && visibleAt(i) && (areaIds === null || areaIds.has(m.ids[i]))) ids.push(m.ids[i]);
    return ids;
  }, [m, mood, visibleAt, areaIds]);
  const moodMix = async () => {
    setMoodBusy(true);
    try {
      return await mixOf(moodIds);
    } finally {
      setMoodBusy(false);
    }
  };
  const moodPlay = async (how: "play" | "queue") => {
    const tracks = await moodMix();
    if (!tracks.length) return notify("no tracks");
    if (how === "play") usePlayerStore.getState().playTracks(tracks, 0);
    else usePlayerStore.getState().enqueue(tracks);
    notify(`${how === "play" ? "playing" : "queued"}: ${tracks.length} tracks in that mood`);
  };

  const draw = () => {
    drawReq.current = 0;
    const cv = canvasRef.current;
    const ctx = cv?.getContext("2d");
    if (!cv || !ctx) return;
    const dpr = window.devicePixelRatio || 1;
    const cw = Math.round(cv.clientWidth * dpr);
    const ch = Math.round(cv.clientHeight * dpr);
    if (cv.width !== cw || cv.height !== ch) {
      cv.width = cw;
      cv.height = ch;
    }
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, cw, ch);
    if (!m || !groups || !pal) return;
    const v = view.current;
    const f = cw / W;
    ctx.setTransform(f * v.k, 0, 0, f * v.k, f * v.x, f * v.y);
    const rr = rAt(v.k);
    const tiny = rr * v.k * f < 1.6; // squares are cheaper and look the same
    const x0 = -v.x / v.k - 4 * rr;
    const y0 = -v.y / v.k - 4 * rr;
    const x1 = (W - v.x) / v.k + 4 * rr;
    const y1 = (H - v.y) / v.k + 4 * rr;
    const passes: [number[][], number][] = [
      [groups.dim, 0.1],
      [groups.bright, 0.85],
    ];
    for (const [lists, alpha] of passes) {
      ctx.globalAlpha = alpha;
      lists.forEach((list, ci) => {
        if (!list.length) return;
        ctx.fillStyle = canvasColor(pal.colors[ci], cv);
        ctx.beginPath();
        for (const i of list) {
          const x = m.vx[i];
          const y = m.vy[i];
          if (x < x0 || x > x1 || y < y0 || y > y1) continue;
          const rad = fresh >= 0 && m.monthRank[m.month[i]] === fresh ? rr * 2.2 : rr;
          if (tiny) ctx.rect(x - rad, y - rad, 2 * rad, 2 * rad);
          else {
            ctx.moveTo(x + rad, y);
            ctx.arc(x, y, rad, 0, 2 * Math.PI);
          }
        }
        ctx.fill();
      });
    }
    ctx.globalAlpha = 1;
  };
  const drawRef = useRef(draw);
  drawRef.current = draw;
  const requestDraw = () => {
    if (!drawReq.current) drawReq.current = requestAnimationFrame(() => drawRef.current());
  };
  useEffect(requestDraw);
  useEffect(() => {
    const cv = canvasRef.current;
    if (!cv) return;
    const ro = new ResizeObserver(() => requestDraw());
    ro.observe(cv);
    return () => {
      ro.disconnect();
      cancelAnimationFrame(drawReq.current);
      drawReq.current = 0;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  /** Puts releases on the map (it has them; the others the server places) and returns them. */
  const placeAll = async (items: Named[]): Promise<Pt[]> => {
    knowNames(items);
    const known: Pt[] = [];
    const todo: Named[] = [];
    for (const f of items) {
      const p = find(f.id);
      if (p) known.push(p);
      else if (!todo.some((x) => x.id === f.id)) todo.push(f);
    }
    if (!todo.length) return known;
    try {
      const res = await api.aiPlace(todo.slice(0, 500).map((f) => f.id));
      const add: Pt[] = res.map((q) => ({ ...q, placed: true }));
      addPlaced(add);
      return [...known, ...add];
    } catch {
      return known;
    }
  };
  const addPlaced = (add: Pt[]) => {
    knowNames(add);
    const fresh = add.filter((p) => !m?.index.has(p.id));
    if (!fresh.length) return;
    setPlaced((old) => {
      const next = new Map(old);
      for (const p of fresh) next.set(p.id, p);
      return next;
    });
  };

  // ---- view: applied to the svg group and the canvas at once, the rest follows once it rests
  const apply = (v: View) => {
    const c = clampView(v);
    view.current = c;
    gRef.current?.setAttribute("transform", `translate(${c.x} ${c.y}) scale(${c.k})`);
    requestDraw();
    window.clearTimeout(settleTimer.current);
    settleTimer.current = window.setTimeout(() => setSettled(c), 120);
  };
  const zoomAt = (f: number, sx: number, sy: number) => {
    const v = view.current;
    const k = Math.min(KMAX, Math.max(1, v.k * f));
    const q = k / v.k;
    apply({ k, x: sx - (sx - v.x) * q, y: sy - (sy - v.y) * q });
  };
  const toView = (cx: number, cy: number): [number, number] => {
    const b = svgRef.current!.getBoundingClientRect();
    return [((cx - b.left) * W) / b.width, ((cy - b.top) * H) / b.height];
  };
  /** screen -> map coordinates (those of px / py) */
  const toMap = (cx: number, cy: number): [number, number] => {
    const [vx, vy] = toView(cx, cy);
    const v = view.current;
    return [(vx - v.x) / v.k, (vy - v.y) / v.k];
  };
  /** Zoom so that these map coordinates fill the map (one: zoom in around it). */
  const fitXY = (xs: ArrayLike<number>, ys: ArrayLike<number>, kMax = 12) => {
    if (!xs.length) return;
    let [x0, x1, y0, y1] = [Infinity, -Infinity, Infinity, -Infinity];
    for (let i = 0; i < xs.length; i++) {
      x0 = Math.min(x0, xs[i]);
      x1 = Math.max(x1, xs[i]);
      y0 = Math.min(y0, ys[i]);
      y1 = Math.max(y1, ys[i]);
    }
    const w = Math.max(x1 - x0, 60) + 60;
    const h = Math.max(y1 - y0, 40) + 40;
    const k = Math.max(1, Math.min(kMax, W / w, H / h));
    apply({ k, x: W / 2 - ((x0 + x1) / 2) * k, y: H / 2 - ((y0 + y1) / 2) * k });
  };
  const fit = (pts: Pt[], kMax = 12) => fitXY(pts.map(ptX), pts.map(ptY), kMax);
  /** Zoom to the dots whose id is in ids (and placed ones). */
  const fitIds = (ids: Set<number>, kMax = 12) => {
    const xs: number[] = [];
    const ys: number[] = [];
    for (const id of ids) {
      const p = find(id);
      if (p && shownPt(p)) {
        xs.push(ptX(p));
        ys.push(ptY(p));
      }
    }
    fitXY(xs, ys, kMax);
  };
  const centerOn = (p: Pt) => {
    const k = Math.max(view.current.k, 6);
    apply({ k, x: W / 2 - ptX(p) * k, y: H / 2 - ptY(p) * k });
  };

  // a new atlas: back to the whole map, placed releases belong to the old one
  useEffect(() => {
    apply({ k: 1, x: 0, y: 0 });
    setSel(null);
    setSoundHits(null);
    setPlaced(new Map());
    setArea(null);
    setTrip(null);
    setJpick(null);
    setUntil(null);
    setTimePlay(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [a]);

  // the wheel zooms once the map was clicked (or with ctrl / a trackpad pinch); else the page scrolls
  useEffect(() => {
    const el = svgRef.current;
    if (!el) return;
    const on = (e: WheelEvent) => {
      if (!(active.current || e.ctrlKey || e.metaKey)) {
        setHint(true);
        window.clearTimeout(hintTimer.current);
        hintTimer.current = window.setTimeout(() => setHint(false), 1500);
        return;
      }
      e.preventDefault();
      const [x, y] = toView(e.clientX, e.clientY);
      zoomAt(Math.exp(-e.deltaY * 0.0015), x, y);
    };
    el.addEventListener("wheel", on, { passive: false });
    return () => el.removeEventListener("wheel", on);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // escape: first a pending journey or the lasso, then the selection
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (jpick) setJpick(null);
      else if (lassoTool) setLassoTool(false);
      else setSel(null);
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, [jpick, lassoTool]);

  // the sound neighbours of the selected release, placed on the map
  useEffect(() => {
    setNear(null);
    if (!sel) return;
    nameLoad([sel.id]);
    const ac = new AbortController();
    api.similar("folders", sel.id, ac.signal).then(
      (res) => {
        const list = res.releases.filter((f) => f.id !== sel.id).slice(0, 8);
        setNear(list);
        placeAll(list);
      },
      () => !ac.signal.aborted && setNear([]),
    );
    return () => ac.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel]);

  // what plays now, placed when it is not on the map
  useEffect(() => {
    if (playingTrack && m && !find(playingTrack.releaseId)) placeAll([{ id: playingTrack.releaseId, name: playingTrack.release, genre: playingTrack.genre }]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [playingTrack?.releaseId, m]);

  // the name of what the pointer is on
  useEffect(() => {
    if (hover && !nameOf(hover)) nameLoad([hover.id]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hover?.id]);

  // the timeline plays: a month at a time, the whole way in about 15 seconds, then all again
  const months = m?.months ?? [];
  useEffect(() => {
    if (!timePlay || !months.length) return;
    const step = Math.max(40, Math.round(15000 / months.length));
    const t = window.setInterval(() => {
      setUntil((u) => {
        const i = u === null ? 0 : u + 1;
        if (i >= months.length) {
          setTimePlay(false);
          return null;
        }
        return i;
      });
    }, step);
    return () => window.clearInterval(t);
  }, [timePlay, months.length]);

  // zoomed in far enough: the names of the dots in view
  const labels = useMemo(() => {
    if (!m || settled.k < 3) return [];
    const v = settled;
    const [x0, y0, x1, y1] = [-v.x / v.k, -v.y / v.k, (W - v.x) / v.k, (H - v.y) / v.k];
    const out: number[] = [];
    let over = false;
    m.each(x0, y0, x1, y1, (i) => {
      if (over || !visibleAt(i) || m.vx[i] < x0 || m.vx[i] > x1 || m.vy[i] < y0 || m.vy[i] > y1) return;
      if (out.length >= LABELS) over = true;
      else out.push(i);
    });
    return over ? [] : out;
  }, [m, settled, visibleAt]);
  useEffect(() => {
    if (labels.length && m) nameLoad(labels.map((i) => m.ids[i]));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [labels]);

  // ---- a journey: from one release to another in small steps of sound
  const runJourney = (from: Pt, to: Pt, steps: number) => {
    setTrip({ from, to, steps, data: null });
    setSel(null);
    nameLoad([from.id, to.id]);
    api.aiJourney(from.id, to.id, steps).then(
      (data) => {
        knowNames(data.stops);
        addPlaced(data.stops.filter((s) => s.placed && !find(s.id)).map((s) => ({ ...s, placed: true })));
        setTrip((t) => (t && t.from.id === from.id && t.to.id === to.id && t.steps === steps ? { ...t, data } : t));
        fit([from, to, ...data.stops.filter((s) => s.placed)], 8);
      },
      (err: Error) => setTrip((t) => (t && t.from.id === from.id && t.to.id === to.id ? { ...t, error: err.message } : t)),
    );
  };

  // ---- an area: a mix of what is inside, made once per area
  const areaTracks = async (ar: Area) => {
    if (areaMix.current?.area === ar) return areaMix.current.tracks;
    setAreaBusy(true);
    try {
      const tracks = await mixOf(ar.pts.map((p) => p.id));
      areaMix.current = { area: ar, tracks };
      return tracks;
    } finally {
      setAreaBusy(false);
    }
  };
  const areaPlay = async (how: "play" | "queue") => {
    if (!area) return;
    const tracks = await areaTracks(area);
    if (!tracks.length) return notify("no tracks");
    if (how === "play") usePlayerStore.getState().playTracks(tracks, 0);
    else usePlayerStore.getState().enqueue(tracks);
    notify(`${how === "play" ? "playing" : "queued"}: ${tracks.length} tracks from the area`);
  };

  // ---- pointer: drag moves, two fingers pinch, a tap selects (or plays a cluster mix); the lasso
  // tool or shift + drag draws an area
  const ptrs = useRef(new Map<number, { x: number; y: number }>());
  const gesture = useRef<{ moved: boolean; sx: number; sy: number; target: Element | null; lasso: boolean } | null>(null);
  const lastTap = useRef(0);
  /** The release under the pointer: an svg dot (placed ones), else the nearest canvas dot. */
  const ptAt = (target: EventTarget | null, cx: number, cy: number): Pt | null => {
    const id = (target as Element | null)?.getAttribute?.("data-id");
    if (id != null) return find(Number(id)) ?? null;
    if (!m) return null;
    const [x, y] = toMap(cx, cy);
    const b = svgRef.current!.getBoundingClientRect();
    const reach = (8 * W) / b.width / view.current.k; // 8 screen pixels
    const i = m.nearest(x, y, Math.max(reach, rAt(view.current.k) * 1.5), visibleAt);
    return i < 0 ? null : m.pt(i);
  };
  const drawLasso = () => lassoRef.current?.setAttribute("points", lassoPts.current.map((q) => q.join(",")).join(" "));
  const onDown = (e: RPointerEvent<SVGSVGElement>) => {
    if (e.button !== 0 && e.pointerType === "mouse") return;
    active.current = true;
    setHint(false);
    svgRef.current?.setPointerCapture(e.pointerId);
    ptrs.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (ptrs.current.size === 1) {
      const lasso = lassoTool || e.shiftKey;
      gesture.current = { moved: false, sx: e.clientX, sy: e.clientY, target: e.target as Element, lasso };
      if (lasso) {
        lassoPts.current = [toMap(e.clientX, e.clientY)];
        setLassoing(true);
      }
    } else if (gesture.current) {
      // a second finger: a pinch, no tap and no lasso
      gesture.current.moved = true;
      gesture.current.lasso = false;
      setLassoing(false);
    }
    setHover(null);
  };
  const onMove = (e: RPointerEvent<SVGSVGElement>) => {
    const prev = ptrs.current.get(e.pointerId);
    if (!prev) {
      // hovering
      const p = ptAt(e.target, e.clientX, e.clientY);
      if (p?.id !== hover?.id) setHover(p);
      return;
    }
    const now = { x: e.clientX, y: e.clientY };
    const b = svgRef.current!.getBoundingClientRect();
    const s = W / b.width;
    if (ptrs.current.size === 1) {
      const g = gesture.current;
      if (g && !g.moved && Math.hypot(now.x - g.sx, now.y - g.sy) > 4) g.moved = true;
      if (g?.lasso) {
        lassoPts.current.push(toMap(now.x, now.y));
        drawLasso();
      } else if (g?.moved) apply({ ...view.current, x: view.current.x + (now.x - prev.x) * s, y: view.current.y + (now.y - prev.y) * s });
      ptrs.current.set(e.pointerId, now);
      return;
    }
    const before = [...ptrs.current.values()];
    ptrs.current.set(e.pointerId, now);
    const after = [...ptrs.current.values()];
    if (before.length < 2) return;
    const dist = (q: { x: number; y: number }[]) => Math.hypot(q[0].x - q[1].x, q[0].y - q[1].y) || 1;
    const mid = (q: { x: number; y: number }[]) => ({ x: (q[0].x + q[1].x) / 2, y: (q[0].y + q[1].y) / 2 });
    const m0 = mid(before);
    const m1 = mid(after);
    const [vx, vy] = toView(m1.x, m1.y);
    zoomAt(dist(after) / dist(before), vx, vy);
    apply({ ...view.current, x: view.current.x + (m1.x - m0.x) * s, y: view.current.y + (m1.y - m0.y) * s });
  };
  const takeArea = (poly: [number, number][]) => {
    let [x0, x1, y0, y1] = [Infinity, -Infinity, Infinity, -Infinity];
    for (const [x, y] of poly) {
      x0 = Math.min(x0, x);
      x1 = Math.max(x1, x);
      y0 = Math.min(y0, y);
      y1 = Math.max(y1, y);
    }
    const pts: Pt[] = [];
    m?.each(x0, y0, x1, y1, (i) => {
      if (visibleAt(i) && inPolygon(m.vx[i], m.vy[i], poly)) pts.push(m.pt(i));
    });
    for (const p of placedList) if (shownPt(p) && inPolygon(ptX(p), ptY(p), poly)) pts.push(p);
    if (!pts.length) return notify("no releases in that area");
    setArea({ poly, pts });
    setLassoTool(false);
    setSel(null);
    nameLoad(pts.slice(0, 60).map((p) => p.id));
  };
  const onUp = (e: RPointerEvent<SVGSVGElement>) => {
    if (!ptrs.current.delete(e.pointerId) || ptrs.current.size > 0) return;
    const g = gesture.current;
    gesture.current = null;
    if (g?.lasso) {
      setLassoing(false);
      const poly = lassoPts.current;
      lassoPts.current = [];
      drawLasso();
      if (g.moved && poly.length >= 3 && e.type !== "pointercancel") return takeArea(poly);
    }
    if (!g || g.moved || e.type === "pointercancel") return;
    const t = g.target;
    if (e.pointerType === "touch") {
      const now = Date.now();
      const dbl = now - lastTap.current < 300;
      lastTap.current = dbl ? 0 : now;
      if (dbl) {
        const [x, y] = toView(e.clientX, e.clientY);
        return zoomAt(2, x, y);
      }
    }
    const c = t?.getAttribute?.("data-c");
    if (c != null && !jpick) return void playClusterMix(a, Number(c), m);
    const p = ptAt(t, e.clientX, e.clientY);
    if (jpick) {
      // a journey waits for its start, then its end
      if (!p) return;
      if (jpick === "start") return setJpick(p);
      if (p.id === jpick.id) return;
      setJpick(null);
      return runJourney(jpick, p, trip?.steps ?? 12);
    }
    setSel(p);
  };

  // ---- search: by name as you type, by sound on enter (the whole collection, placed)
  useEffect(() => {
    const q = query.trim();
    if (mode !== "name" || q.length < 2) {
      setNameHits(null);
      return;
    }
    const ac = new AbortController();
    const t = window.setTimeout(() => {
      api.aiFind(q, ac.signal).then(
        (res) => setNameHits(new Set(res.ids)),
        () => {},
      );
    }, 300);
    return () => {
      window.clearTimeout(t);
      ac.abort();
    };
  }, [query, mode]);
  const shownHits = useMemo(() => {
    if (!hits) return 0;
    let c = 0;
    for (const id of hits) if (m?.index.has(id) || placed.has(id)) c++;
    return c;
  }, [hits, m, placed]);
  const search = async () => {
    const q = query.trim();
    if (!q) return;
    if (mode === "name") {
      if (nameHits) fitIds(nameHits);
      return;
    }
    setSearching(true);
    try {
      const res = await api.semantic(q);
      if (res.missing) notify("no sound vectors yet");
      const items: Named[] = [
        ...res.releases.map((f) => ({ id: f.id, name: f.name })),
        ...res.tracks.map((t) => ({ id: t.releaseId, name: t.release, genre: t.genre })),
      ];
      const pts = await placeAll(items);
      setSoundHits(new Set(pts.map((p) => p.id)));
      fit(pts);
    } catch (err) {
      notify((err as Error).message);
    } finally {
      setSearching(false);
    }
  };
  const clearSearch = () => {
    setQuery("");
    setSoundHits(null);
    setNameHits(null);
  };

  // cluster names at the middle of their dots
  const centres = useMemo(() => {
    if (!m) return [];
    const nc = a.clusters.length;
    const sx = new Float64Array(nc);
    const sy = new Float64Array(nc);
    const cnt = new Float64Array(nc);
    for (let i = 0; i < m.n; i++) {
      const c = m.c[i];
      if (c >= nc) continue;
      sx[c] += m.vx[i];
      sy[c] += m.vy[i];
      cnt[c]++;
    }
    return a.clusters.filter((c) => cnt[c.id] > 0).map((c) => ({ c: c.id, x: sx[c.id] / cnt[c.id], y: sy[c.id] / cnt[c.id] }));
  }, [a, m]);
  const favPts = useMemo(() => [...favs].map((id) => find(id)).filter((p): p is Pt => !!p && shownPt(p)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [favs, m, placed, until]);
  const nowPt = playingTrack ? find(playingTrack.releaseId) : undefined;
  const nearPts = (near ?? []).map((f) => find(f.id)).filter((p): p is Pt => !!p);
  const tripPts = (trip?.data?.stops ?? []).map((s) => find(s.id) ?? (s.placed ? { ...s, placed: true } : null)).filter((p): p is Pt => !!p);
  const visiblePlaced = placedList.filter(shownPt);
  const tool = "size-7 rounded-md border border-line bg-panel/90";
  const legendHover = (key: string | null) => (colorBy === "cluster" ? setFocus(key === null ? null : Number(key)) : setPick(key));
  const legendFit = (key: string) => {
    if (!m || !pal) return;
    const xs: number[] = [];
    const ys: number[] = [];
    for (let i = 0; i < m.n; i++) {
      if (visibleAt(i) && pal.key(i) === key) {
        xs.push(m.vx[i]);
        ys.push(m.vy[i]);
      }
    }
    fitXY(xs, ys, 6);
  };
  const monthIdx = until ?? months.length - 1;
  const k = settled.k;

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] gap-2">
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          search();
        }}
      >
        <div className="flex rounded-full bg-elev p-0.5 text-xs">
          {(["name", "sound"] as const).map((md) => (
            <button
              key={md}
              type="button"
              className={`rounded-full px-2.5 py-1 ${mode === md ? "bg-panel text-fg shadow" : "text-muted"}`}
              onClick={() => {
                setMode(md);
                setSoundHits(null);
              }}
            >
              {md}
            </button>
          ))}
        </div>
        <input
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            if (mode === "sound") setSoundHits(null);
          }}
          placeholder={mode === "name" ? "find on the map…" : "describe a sound, enter…"}
          className="min-w-[9rem] flex-1 rounded-md border border-line bg-panel px-2 py-1 text-sm"
        />
        {searching && <Spinner className="size-4" />}
        {hits && (
          <span className="text-xs text-muted">
            {hits === lit?.ids ? `${lit.label}: ` : ""}
            {shownHits} on the map
            <button
              type="button"
              className="ml-1 hover:text-accent"
              onClick={() => {
                clearSearch();
                onUnlit();
              }}
              title="clear"
            >
              [x]
            </button>
          </span>
        )}
      </form>

      <div className="relative">
        <div className="relative overflow-hidden rounded-lg border border-line bg-panel">
          <canvas ref={canvasRef} className="pointer-events-none absolute inset-0 size-full" />
          <svg
            ref={svgRef}
            viewBox={`0 0 ${W} ${H}`}
            className={`relative block w-full touch-none select-none ${lassoTool ? "cursor-crosshair" : hover ? "cursor-pointer" : ""}`}
            role="img"
            aria-label="sound map"
            onPointerDown={onDown}
            onPointerMove={onMove}
            onPointerUp={onUp}
            onPointerCancel={onUp}
            onPointerLeave={() => {
              if (ptrs.current.size === 0) {
                setHover(null);
                active.current = false;
              }
            }}
            onDoubleClick={(e) => {
              if (lassoTool || jpick) return;
              const [x, y] = toView(e.clientX, e.clientY);
              zoomAt(2, x, y);
            }}
          >
            <g ref={gRef}>
              {area && (
                <polygon
                  points={area.poly.map((q) => q.join(",")).join(" ")}
                  fill="var(--accent)"
                  fillOpacity={0.06}
                  stroke="var(--accent)"
                  strokeOpacity={0.6}
                  strokeWidth={1.5}
                  strokeDasharray="4 3"
                  vectorEffect="non-scaling-stroke"
                  pointerEvents="none"
                />
              )}
              {visiblePlaced.map((p) => {
                const d = dimPt(p);
                const c = colorPt(p);
                return (
                  <circle
                    key={p.id}
                    data-id={p.id}
                    cx={ptX(p)}
                    cy={ptY(p)}
                    r={Math.max(r * 1.8, 2.5 / k)}
                    fill={c}
                    fillOpacity={d ? 0.05 : 0.2}
                    stroke={c}
                    strokeOpacity={d ? 0.2 : 1}
                    strokeWidth={1.5}
                    vectorEffect="non-scaling-stroke"
                  />
                );
              })}
              {showFavs && (
                <g pointerEvents="none">
                  {favPts.map((p) => (
                    <circle key={p.id} cx={ptX(p)} cy={ptY(p)} r={Math.max(r * 2.5, 3.5 / k)} fill="none" stroke="var(--text-primary)" strokeOpacity={0.7} strokeWidth={1} vectorEffect="non-scaling-stroke" />
                  ))}
                </g>
              )}
              {labels.length > 0 && m && (
                <g pointerEvents="none">
                  {labels.map((i) => {
                    const nm = nameOf({ id: m.ids[i] });
                    return nm ? (
                      <text
                        key={i}
                        x={m.vx[i] + Math.max(r * 1.6, 3 / k)}
                        y={m.vy[i]}
                        dominantBaseline="middle"
                        fontSize={10 / k}
                        fill="var(--text-primary)"
                        stroke="var(--bg-secondary)"
                        strokeWidth={2.5 / k}
                        paintOrder="stroke"
                        opacity={0.85}
                      >
                        {short(nm)}
                      </text>
                    ) : null;
                  })}
                </g>
              )}
              {sel && (
                <g pointerEvents="none">
                  {nearPts.map((p) => (
                    <line key={p.id} x1={ptX(sel)} y1={ptY(sel)} x2={ptX(p)} y2={ptY(p)} stroke={colorPt(sel)} strokeOpacity={0.8} strokeWidth={1.5} vectorEffect="non-scaling-stroke" />
                  ))}
                  {nearPts.map((p) => (
                    <circle key={p.id} cx={ptX(p)} cy={ptY(p)} r={Math.max(r * 2, 3 / k)} fill={colorPt(p)} stroke="var(--text-primary)" strokeWidth={1} vectorEffect="non-scaling-stroke" />
                  ))}
                  <circle cx={ptX(sel)} cy={ptY(sel)} r={Math.max(r * 3, 5 / k)} fill={colorPt(sel)} stroke="var(--text-primary)" strokeWidth={2} vectorEffect="non-scaling-stroke" />
                </g>
              )}
              {tripPts.length > 1 && (
                <g pointerEvents="none">
                  <polyline
                    points={tripPts.map((p) => `${ptX(p)},${ptY(p)}`).join(" ")}
                    fill="none"
                    stroke="var(--accent)"
                    strokeWidth={2.5}
                    strokeLinejoin="round"
                    strokeOpacity={0.9}
                    vectorEffect="non-scaling-stroke"
                  />
                  {tripPts.map((p, i) => (
                    <circle
                      key={p.id}
                      cx={ptX(p)}
                      cy={ptY(p)}
                      r={Math.max(r * (i === 0 || i === tripPts.length - 1 ? 3 : 2), (i === 0 || i === tripPts.length - 1 ? 5 : 3.5) / k)}
                      fill={colorPt(p)}
                      stroke="var(--accent)"
                      strokeWidth={2}
                      vectorEffect="non-scaling-stroke"
                    />
                  ))}
                </g>
              )}
              {jpick && jpick !== "start" && (
                <circle cx={ptX(jpick)} cy={ptY(jpick)} r={Math.max(r * 3, 5 / k)} fill={colorPt(jpick)} stroke="var(--accent)" strokeWidth={2.5} vectorEffect="non-scaling-stroke" pointerEvents="none" />
              )}
              {nowPt && (
                <g pointerEvents="none">
                  <circle cx={ptX(nowPt)} cy={ptY(nowPt)} r={Math.max(r * 2, 4 / k)} fill="none" stroke="var(--accent)" strokeWidth={2} vectorEffect="non-scaling-stroke" />
                  <circle cx={ptX(nowPt)} cy={ptY(nowPt)} r={Math.max(r * 2, 4 / k)} fill="none" stroke="var(--accent)" strokeWidth={2} vectorEffect="non-scaling-stroke">
                    <animate attributeName="r" values={`${Math.max(r * 2, 4 / k)};${Math.max(r * 6, 14 / k)};${Math.max(r * 2, 4 / k)}`} dur="1.8s" repeatCount="indefinite" />
                    <animate attributeName="stroke-opacity" values="0.9;0;0.9" dur="1.8s" repeatCount="indefinite" />
                  </circle>
                </g>
              )}
              {hover && (
                <circle cx={ptX(hover)} cy={ptY(hover)} r={Math.max(r * 2.5, 4 / k)} fill={colorPt(hover)} stroke="var(--text-primary)" strokeWidth={1.5} vectorEffect="non-scaling-stroke" pointerEvents="none" />
              )}
              {colorBy === "cluster" &&
                !jpick &&
                labels.length === 0 &&
                centres.map((c) => (
                  <text
                    key={c.c}
                    data-c={c.c}
                    x={c.x}
                    y={c.y}
                    textAnchor="middle"
                    dominantBaseline="middle"
                    fontSize={13 / k}
                    fontWeight={600}
                    fill="var(--text-primary)"
                    stroke="var(--bg-secondary)"
                    strokeWidth={3 / k}
                    paintOrder="stroke"
                    opacity={focus === null || focus === c.c ? 0.9 : 0.25}
                    className="cursor-pointer"
                    onPointerEnter={() => setFocus(c.c)}
                    onPointerLeave={() => setFocus(null)}
                  >
                    <title>play a mix of this cluster</title>▶ {clusterName(a, c.c)}
                  </text>
                ))}
              {lassoing && (
                <polyline
                  ref={lassoRef}
                  fill="var(--accent)"
                  fillOpacity={0.08}
                  stroke="var(--accent)"
                  strokeWidth={1.5}
                  strokeDasharray="4 3"
                  vectorEffect="non-scaling-stroke"
                  pointerEvents="none"
                />
              )}
            </g>
          </svg>
          {!m && (
            <div className="absolute inset-0 flex items-center justify-center gap-2 text-sm text-muted">
              {mapError ?? (
                <>
                  <Spinner className="size-4" /> drawing {a.mapped ? a.mapped.toLocaleString() : ""} releases …
                </>
              )}
            </div>
          )}
        </div>

        <div className="absolute right-2 top-2 flex gap-1">
          <IconButton label="zoom in" className={tool} onClick={() => zoomAt(1.6, W / 2, H / 2)}>
            <Plus size={14} />
          </IconButton>
          <IconButton label="zoom out" className={tool} onClick={() => zoomAt(1 / 1.6, W / 2, H / 2)}>
            <Minus size={14} />
          </IconButton>
          <IconButton label="whole map" className={tool} onClick={() => apply({ k: 1, x: 0, y: 0 })}>
            <Maximize size={13} />
          </IconButton>
          <IconButton label="lasso: draw around an area to play it (or shift + drag)" active={lassoTool} className={tool} onClick={() => setLassoTool(!lassoTool)}>
            <Lasso size={13} />
          </IconButton>
          <IconButton label="journey: click a start, then where it goes" active={!!jpick} className={tool} onClick={() => setJpick(jpick ? null : (sel ?? "start"))}>
            <Route size={13} />
          </IconButton>
          {(!m || m.moods) && (
            <IconButton label="mood: only calm, dark, instrumental … ones" active={moodTool} className={tool} onClick={() => setMoodTool(!moodTool)}>
              <SlidersHorizontal size={13} />
            </IconButton>
          )}
          <IconButton label={showFavs ? "hide favourites" : "show favourites"} active={showFavs} className={tool} onClick={() => setShowFavs(!showFavs)}>
            <Heart size={13} fill={showFavs ? "currentColor" : "none"} />
          </IconButton>
          {nowPt && (
            <IconButton label="now playing" className={tool} onClick={() => centerOn(nowPt)}>
              <Crosshair size={13} />
            </IconButton>
          )}
        </div>

        {hover && (
          <div className="pointer-events-none absolute left-2 top-2 max-w-[60%] rounded-md border border-line bg-elev px-2 py-1 text-xs shadow">
            <div className="break-all font-mono">{nameOf(hover) || "…"}</div>
            <div className="text-muted">
              {hover.genre && <span className="text-accent">{hover.genre} · </span>}
              {clusterName(a, hover.c)}
              {hover.year ? ` · ${hover.year}` : ""}
              {hover.placed && " · placed"}
            </div>
            {(hover.label || hover.lib) && <div className="text-muted">{[hover.label, hover.lib].filter(Boolean).join(" · ")}</div>}
          </div>
        )}
        {(jpick || lassoTool) && (
          <div className="absolute inset-x-0 bottom-3 mx-auto flex w-fit items-center gap-2 rounded-md bg-elev/95 px-3 py-1.5 text-xs shadow">
            {jpick === "start" ? "journey: click where it starts" : jpick ? "journey: now click where it goes" : "lasso: draw around the releases to play"}
            <button type="button" className="hover:text-accent" title="cancel (esc)" onClick={() => (jpick ? setJpick(null) : setLassoTool(false))}>
              <X size={13} />
            </button>
          </div>
        )}
        {hint && !jpick && !lassoTool && (
          <div className="pointer-events-none absolute inset-x-0 bottom-3 mx-auto w-fit rounded-md bg-elev/95 px-3 py-1.5 text-xs shadow">
            click the map (or hold ctrl) to zoom with the wheel
          </div>
        )}
      </div>

      {months.length > 1 && (
        <div className="flex items-center gap-2 text-xs">
          <IconButton label={timePlay ? "stop" : "play the years"} className="size-7 shrink-0" onClick={() => setTimePlay(!timePlay)}>
            {timePlay ? <Pause size={13} /> : <Play size={13} />}
          </IconButton>
          <input
            type="range"
            min={0}
            max={months.length - 1}
            value={monthIdx}
            onChange={(e) => {
              const i = Number(e.target.value);
              setTimePlay(false);
              setUntil(i >= months.length - 1 ? null : i);
            }}
            className="min-w-0 flex-1 accent-[var(--accent)]"
            aria-label="arrived by"
          />
          <span className="w-44 shrink-0 text-right tabular-nums text-muted">
            {until !== null
              ? `arrived by ${months[until]} · ${visibleCount.toLocaleString()}`
              : `all ${n.toLocaleString()} · ${months[0].slice(0, 4)}–${months[months.length - 1].slice(0, 4)}`}
          </span>
        </div>
      )}

      <p className="text-[11px] text-muted">
        click into the map, then wheel: zoom (names show up close) · pinch · drag: move · click a dot: it and its sound neighbours · cluster name: a mix of
        it · lasso or shift + drag: play an area · sliders: a mix by mood · journey: from one release to another · pulsing: playing now · ring: favourite · hollow: analysed since
        the map was drawn
      </p>

      {moodTool && m?.moods && (
        <MoodPanel
          wish={wish}
          setWish={setWish}
          count={mood ? moodIds.length : null}
          inArea={areaIds !== null}
          busy={moodBusy}
          onPlay={() => moodPlay("play")}
          onQueue={() => moodPlay("queue")}
          onSave={() => setSaving(() => () => moodMix().then((ts) => ts.map((t) => t.id)))}
          onClose={() => setMoodTool(false)}
        />
      )}

      {trip && (
        <JourneyPanel
          a={a}
          trip={trip}
          onSteps={(st) => runJourney(trip.from, trip.to, st)}
          onSave={(ids) => setSaving(() => () => Promise.resolve(ids))}
          onClose={() => setTrip(null)}
          onHover={(id) => setHover(id === null ? null : (find(id) ?? null))}
        />
      )}

      {area && (
        <AreaPanel
          pts={area.pts}
          busy={areaBusy}
          onPlay={() => areaPlay("play")}
          onQueue={() => areaPlay("queue")}
          onSave={() => {
            const ar = area;
            setSaving(() => () => areaTracks(ar).then((ts) => ts.map((t) => t.id)));
          }}
          onClose={() => setArea(null)}
          onHover={setHover}
        />
      )}

      {sel && (
        <Selected
          a={a}
          p={sel}
          near={near}
          find={find}
          onClose={() => setSel(null)}
          onHover={(p) => setHover(p)}
          onPick={(p) => {
            setSel(p);
            centerOn(p);
          }}
          onJourney={() => setJpick(sel)}
        />
      )}

      <div className="flex flex-wrap items-center gap-1.5">
        <div className="flex max-w-full overflow-x-auto rounded-full bg-elev p-0.5 text-xs" role="group" aria-label="colour by">
          {(m && !m.moods ? colorModes.slice(0, 5) : colorModes).map((md) => (
            <button
              key={md.id}
              type="button"
              className={`shrink-0 rounded-full px-2.5 py-1 ${colorBy === md.id ? "bg-panel text-fg shadow" : "text-muted"}`}
              onClick={() => {
                setColorBy(md.id);
                setPick(null);
              }}
              title={`colour by ${md.label}`}
            >
              {md.label}
            </button>
          ))}
        </div>
        {pal?.range && (
          <span className="inline-flex items-center gap-1.5 text-xs text-muted">
            {pal.range[0]}
            <span className="h-2.5 w-32 rounded-full" style={{ background: pal.gradient }} />
            {pal.range[1]}
          </span>
        )}
        {pal?.legend.map((l) => (
          <button
            key={l.key}
            type="button"
            onMouseEnter={() => legendHover(l.key)}
            onMouseLeave={() => legendHover(null)}
            onClick={() => legendFit(l.key)}
            title="show it on the map"
            className="inline-flex max-w-[16rem] items-center gap-1.5 rounded-full border border-line px-2 py-0.5 text-xs hover:border-accent"
          >
            <span className="size-2.5 shrink-0 rounded-full" style={{ background: l.color }} />
            <span className="truncate">{l.label}</span>
            <span className="text-muted">{l.count.toLocaleString()}</span>
          </button>
        ))}
        {colorBy !== "cluster" && !pal?.range && <span className="text-xs text-muted">grey: the rest</span>}
      </div>

      {saving && <SavePlaylistDialog trackIds={saving} onClose={() => setSaving(null)} />}
    </div>
  );
}
