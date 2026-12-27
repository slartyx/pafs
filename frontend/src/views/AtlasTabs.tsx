import { ArrowRight, Map as MapIcon, Play, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api } from "../api/client";
import type { Atlas, AtlasRelease, DuplicateKind, Duplicates, Listener, Listening, Misfits, SoundGroup } from "../api/types";
import { loadMap, moodAxes, short, type MapData } from "../components/atlasLib";
import { MoodBars, signatureText } from "../components/MoodBars";
import { playFolder } from "../components/rows";
import type { Lit } from "../components/SoundMap";
import { IconButton, Spinner } from "../components/ui";
import { ago, bytes, duration, number } from "../lib/format";
import { useAppStore } from "../stores/app";
import { usePlayerStore } from "../stores/player";

// The tabs of the ai atlas beside the map: genres, labels & artists, years, duplicates, listening.

/** full: the dir name as it is, for telling two copies apart */
export function ReleaseLink({ r, full }: { r: AtlasRelease; full?: boolean }) {
  return (
    <span className="flex min-w-0 items-center gap-1">
      <IconButton label="play" className="size-7 shrink-0" onClick={() => playFolder({ id: r.id, name: r.name })}>
        <Play size={12} fill="currentColor" />
      </IconButton>
      <Link href={`/f/${r.id}`} className={`min-w-0 font-mono text-[11.5px] hover:text-accent ${full ? "break-all leading-tight" : "truncate"}`} title={r.name}>
        {full ? r.name : short(r.name)}
      </Link>
    </span>
  );
}

function Section({ title, hint, children }: { title: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-1 text-sm font-semibold">{title}</h2>
      {hint && <p className="mb-2 text-xs text-muted">{hint}</p>}
      {children}
    </section>
  );
}

function Chips<T extends string>({ value, onChange, items }: { value: T; onChange(v: T): void; items: [T, ReactNode][] }) {
  return (
    <div className="mb-2 flex flex-wrap gap-1.5 text-xs">
      {items.map(([k, label]) => (
        <button
          key={k}
          type="button"
          aria-pressed={value === k}
          onClick={() => onChange(k)}
          className={`rounded-full border px-2.5 py-1 ${value === k ? "border-accent text-accent" : "border-line text-muted hover:text-fg"}`}
        >
          {label}
        </button>
      ))}
    </div>
  );
}

const More = ({ onClick, busy }: { onClick(): void; busy: boolean }) => (
  <button type="button" disabled={busy} onClick={onClick} className="mx-auto mt-2 flex h-9 items-center gap-2 rounded-full border border-line px-4 text-xs text-muted hover:text-fg">
    {busy && <Spinner className="size-3.5" />} more
  </button>
);

// ---------- genres ----------

export function GenresTab({ a }: { a: Atlas }) {
  const max = Math.max(...a.genres.map((g) => g.coherence));
  const min = Math.min(...a.genres.map((g) => g.coherence));
  return (
    <>
      <GenreCheck />
      {a.genres.length > 0 && (
        <Section title="genres by sound" hint="how alike the releases of a genre sound (longer bar = more alike), and what the model hears in it.">
          <div className="grid grid-cols-1 gap-1">
            {a.genres.map((g) => {
              const w = max > min ? 15 + (85 * (g.coherence - min)) / (max - min) : 100;
              return (
                <Link
                  key={g.name}
                  href={`/genres/${encodeURIComponent(g.name)}`}
                  className="group grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-2 text-xs sm:grid-cols-[10rem_minmax(0,1fr)_minmax(0,1fr)]"
                  title={`${g.releases} releases of the sample · similarity ${(g.coherence * 100).toFixed(0)} %`}
                >
                  <span className="truncate group-hover:text-accent">
                    {g.name} <span className="text-muted">{g.releases}</span>
                  </span>
                  <span className="h-2.5 rounded-full bg-elev">
                    <span className="block h-full rounded-full bg-accent/70" style={{ width: `${w}%` }} />
                  </span>
                  {g.sounds && <span className="hidden truncate text-muted sm:block">{g.sounds}</span>}
                </Link>
              );
            })}
          </div>
        </Section>
      )}
    </>
  );
}

function GenreCheck() {
  const [genre, setGenre] = useState("");
  const [data, setData] = useState<Misfits | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const ac = new AbortController();
    setBusy(true);
    api
      .aiMisfits(genre, null, ac.signal)
      .then(setData, (e: Error) => !ac.signal.aborted && setError(e.message))
      .finally(() => !ac.signal.aborted && setBusy(false));
    return () => ac.abort();
  }, [genre]);
  const more = () => {
    if (!data?.next) return;
    setBusy(true);
    api
      .aiMisfits(genre, data.next)
      .then((d) => setData((o) => (o ? { ...d, items: [...o.items, ...d.items] } : d)), (e: Error) => setError(e.message))
      .finally(() => setBusy(false));
  };
  return (
    <Section
      title="genre check"
      hint="releases tagged with one genre while nearly all that sound most like them (of other labels and artists) carry another. a hint only: nothing is changed."
    >
      {error && <p className="text-xs text-muted">{error}</p>}
      {!data && !error && <Spinner className="size-4" />}
      {data && data.genres.length > 0 && (
        <Chips value={genre} onChange={setGenre} items={[["", "all"], ...data.genres.map((g) => [g.name, `${g.name} ${number(g.count)}`] as [string, string])]} />
      )}
      {data && data.items.length === 0 && <p className="text-xs text-muted">every release sounds like its genre.</p>}
      {data && data.items.length > 0 && (
        <>
          <div className="grid grid-cols-1 gap-1">
            {data.items.map((r) => (
              <div key={r.id} className="grid items-center gap-x-3 rounded-md border border-line bg-panel px-2 py-1 sm:grid-cols-[minmax(0,1fr)_auto]">
                <ReleaseLink r={r} />
                <span className="flex items-center gap-1.5 pl-8 text-xs sm:pl-0" title={`${r.votes} of the ${r.of} releases that sound most like it`}>
                  <span className="text-muted">{r.genre}</span>
                  <ArrowRight size={12} className="text-muted" />
                  <span className="text-accent">{r.sounds}</span>
                  <span className="tabular-nums text-muted">
                    {r.votes}/{r.of}
                  </span>
                </span>
              </div>
            ))}
          </div>
          {data.next && <More onClick={more} busy={busy} />}
          {data.total !== undefined && (
            <p className="mt-1 text-[11px] text-muted">
              {number(data.items.length)} of {number(data.total)}
            </p>
          )}
        </>
      )}
    </Section>
  );
}

// ---------- labels & artists ----------

export function LabelsTab({ a }: { a: Atlas }) {
  const [kind, setKind] = useState<"labels" | "artists">("labels");
  const d = a[kind];
  const list = (title: string, items: SoundGroup[]) => (
    <div className="min-w-0">
      <h3 className="mb-1 text-xs font-semibold">{title}</h3>
      <div className="grid grid-cols-1 gap-1">
        {items.map((x) => (
          <Link
            key={x.id}
            href={`/${kind}/${x.id}`}
            className="group grid grid-cols-[minmax(0,1fr)_6rem_2.5rem] items-center gap-2 text-xs"
            title={`${signatureText(x.signature)} · ${x.releases} releases analysed`}
          >
            <span className="truncate group-hover:text-accent">
              {x.name} <span className="text-muted">{x.releases}</span>
            </span>
            <span className="h-2 rounded-full bg-elev">
              <span className="block h-full rounded-full bg-accent/70" style={{ width: `${Math.round(x.signature * 100)}%` }} />
            </span>
            <span className="text-right tabular-nums text-muted">{Math.round(x.signature * 100)} %</span>
          </Link>
        ))}
      </div>
    </div>
  );
  return (
    <Section
      title={`${kind} by sound`}
      hint={`how alike the releases of a ${kind === "labels" ? "label" : "artist"} sound (with 15 or more analysed). its page shows how it sounds and which ones sound like it.`}
    >
      <Chips<"labels" | "artists"> value={kind} onChange={setKind} items={[["labels", "labels"], ["artists", "artists"]]} />
      {d.clear.length ? (
        <div className="grid gap-6 md:grid-cols-2">
          {list("a sound of its own", d.clear)}
          {list("all kinds of sounds", d.varied)}
        </div>
      ) : (
        <p className="text-xs text-muted">not enough analysed yet.</p>
      )}
    </Section>
  );
}

// ---------- years ----------

interface YearRow {
  year: number;
  n: number;
  v: number[]; // per mood axis
}

function yearRows(m: MapData, genre: number): YearRow[] {
  if (!m.moods) return [];
  const cols = moodAxes.map((x) => m.moods![x.id]);
  const by = new Map<number, YearRow>();
  for (let i = 0; i < m.n; i++) {
    const year = m.year[i];
    if (year < 1950 || (genre && m.genre[i] !== genre)) continue;
    let r = by.get(year);
    if (!r) by.set(year, (r = { year, n: 0, v: [0, 0, 0, 0] }));
    r.n++;
    for (let k = 0; k < 4; k++) r.v[k] += cols[k][i];
  }
  // a year of a few releases says more about them than about the year
  return [...by.values()]
    .filter((r) => r.n >= 15)
    .map((r) => ({ ...r, v: r.v.map((x) => x / r.n) }))
    .sort((x, y) => x.year - y.year);
}

export function YearsTab({ a }: { a: Atlas }) {
  const [m, setM] = useState<MapData | null>(null);
  const [error, setError] = useState("");
  const [genre, setGenre] = useState(0);
  const [at, setAt] = useState<number | null>(null); // the year under the pointer, in all charts
  useEffect(() => {
    let gone = false;
    loadMap(a.computed).then((d) => !gone && setM(d), (e: Error) => !gone && setError(e.message));
    return () => {
      gone = true;
    };
  }, [a.computed]);
  const genres = useMemo(() => {
    if (!m) return [];
    const n = new Map<number, number>();
    for (let i = 0; i < m.n; i++) if (m.genre[i]) n.set(m.genre[i], (n.get(m.genre[i]) ?? 0) + 1);
    return [...n.entries()].sort((x, y) => y[1] - x[1]).slice(0, 25);
  }, [m]);
  const rows = useMemo(() => (m ? yearRows(m, genre) : []), [m, genre]);
  // one scale for the four charts
  const [lo, hi] = useMemo(() => {
    const all = rows.flatMap((r) => r.v);
    return [Math.max(0, Math.floor((Math.min(50, ...all) - 5) / 10) * 10), Math.min(100, Math.ceil((Math.max(50, ...all) + 5) / 10) * 10)];
  }, [rows]);
  const row = at === null ? null : rows.find((r) => r.year === at);
  return (
    <Section
      title="sound over the years"
      hint="how the releases of each year sound, on average; 50 is the middle of the whole collection. it shows what was collected from a year: pick a genre to compare like with like."
    >
      {error && <p className="text-xs text-muted">{error}</p>}
      {!m && !error && <Spinner className="size-4" />}
      {m && !m.moods && <p className="text-xs text-muted">no moods: the embedder did not answer when the atlas was computed.</p>}
      {m?.moods && (
        <>
          <div className="mb-3 flex flex-wrap items-center gap-3 text-xs">
            <select value={genre} onChange={(e) => setGenre(Number(e.target.value))} className="rounded-md border border-line bg-panel px-2 py-1.5" aria-label="genre">
              <option value={0}>all genres</option>
              {genres.map(([g, n]) => (
                <option key={g} value={g}>
                  {m.genres[g]} ({n.toLocaleString()})
                </option>
              ))}
            </select>
            <span className="tabular-nums text-muted">{row ? `${row.year}: ${row.n.toLocaleString()} releases` : rows.length ? `${rows[0].year}–${rows[rows.length - 1].year}` : ""}</span>
          </div>
          {rows.length < 3 ? (
            <p className="text-xs text-muted">too few years with 15 or more analysed releases.</p>
          ) : (
            <>
              <div className="grid gap-x-6 gap-y-4 sm:grid-cols-2">
                {moodAxes.map((x, k) => (
                  <YearChart key={x.id} rows={rows} k={k} low={x.low} high={x.high} lo={lo} hi={hi} at={at} setAt={setAt} />
                ))}
              </div>
              <details className="mt-3 text-xs">
                <summary className="cursor-pointer text-muted">as a table</summary>
                <div className="mt-2 max-h-80 overflow-auto">
                  <table className="w-full max-w-xl text-right tabular-nums">
                    <thead className="text-muted">
                      <tr>
                        <th className="py-1 text-left font-normal">year</th>
                        <th className="font-normal">releases</th>
                        {moodAxes.map((x) => (
                          <th key={x.id} className="font-normal">
                            {x.high}
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {rows.map((r) => (
                        <tr key={r.year} className="border-t border-line">
                          <td className="py-0.5 text-left">{r.year}</td>
                          <td>{r.n.toLocaleString()}</td>
                          {r.v.map((v, i) => (
                            <td key={i}>{Math.round(v)}</td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </details>
            </>
          )}
        </>
      )}
    </Section>
  );
}

const CW = 440;
const CH = 130;
const PAD = { l: 24, r: 10, t: 8, b: 18 };

function YearChart({
  rows,
  k,
  low,
  high,
  lo,
  hi,
  at,
  setAt,
}: {
  rows: YearRow[];
  k: number;
  low: string;
  high: string;
  lo: number;
  hi: number;
  at: number | null;
  setAt(y: number | null): void;
}) {
  const y0 = rows[0].year;
  const y1 = rows[rows.length - 1].year;
  const x = (year: number) => PAD.l + ((year - y0) / Math.max(1, y1 - y0)) * (CW - PAD.l - PAD.r);
  const y = (v: number) => PAD.t + ((hi - v) / (hi - lo)) * (CH - PAD.t - PAD.b);
  // a gap in the years is a gap in the line
  const path = rows.map((r, i) => `${i === 0 || r.year - rows[i - 1].year > 3 ? "M" : "L"}${x(r.year).toFixed(1)} ${y(r.v[k]).toFixed(1)}`).join("");
  const cur = at === null ? null : rows.find((r) => r.year === at);
  const ticks = Array.from({ length: y1 - y0 + 1 }, (_, i) => y0 + i).filter((v) => v % (y1 - y0 > 30 ? 10 : 5) === 0);
  const move = (e: { currentTarget: SVGSVGElement; clientX: number }) => {
    const b = e.currentTarget.getBoundingClientRect();
    const px = ((e.clientX - b.left) / b.width) * CW;
    let best = rows[0];
    for (const r of rows) if (Math.abs(x(r.year) - px) < Math.abs(x(best.year) - px)) best = r;
    setAt(best.year);
  };
  return (
    <figure className="min-w-0">
      <figcaption className="mb-0.5 flex justify-between text-xs">
        <span>
          {low} <span className="text-muted">↓</span> {high} <span className="text-muted">↑</span>
        </span>
        <span className="tabular-nums text-muted">{cur ? `${cur.year}: ${Math.round(cur.v[k])}` : ""}</span>
      </figcaption>
      <svg
        viewBox={`0 0 ${CW} ${CH}`}
        className="block w-full touch-pan-y"
        role="img"
        aria-label={`${low} to ${high}, ${y0} to ${y1}: from ${Math.round(rows[0].v[k])} to ${Math.round(rows[rows.length - 1].v[k])}`}
        onPointerMove={move}
        onPointerDown={move}
        onPointerLeave={() => setAt(null)}
      >
        {[lo, 50, hi].map((v) => (
          <g key={v}>
            <line x1={PAD.l} x2={CW - PAD.r} y1={y(v)} y2={y(v)} stroke="var(--text-muted)" strokeOpacity={v === 50 ? 0.5 : 0.18} strokeWidth={1} />
            <text x={PAD.l - 5} y={y(v)} textAnchor="end" dominantBaseline="middle" fontSize={10} fill="var(--text-muted)">
              {v}
            </text>
          </g>
        ))}
        {ticks.map((t) => (
          <text key={t} x={x(t)} y={CH - 4} textAnchor="middle" fontSize={10} fill="var(--text-muted)">
            {t}
          </text>
        ))}
        {cur && <line x1={x(cur.year)} x2={x(cur.year)} y1={PAD.t} y2={CH - PAD.b} stroke="var(--text-muted)" strokeOpacity={0.6} strokeWidth={1} />}
        <path d={path} fill="none" stroke="var(--accent)" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" />
        {cur && <circle cx={x(cur.year)} cy={y(cur.v[k])} r={4.5} fill="var(--accent)" stroke="var(--bg-primary)" strokeWidth={2} />}
      </svg>
    </figure>
  );
}

// ---------- duplicates ----------

const dupHints: Record<DuplicateKind, string> = {
  same: "two releases with the same recordings, the smaller one first.",
  inside: "every track of the first one is also on the second, which has more: singles of an album, eps in a compilation.",
  tracks: "one recording on several releases, on the most first.",
};

export function DuplicatesTab() {
  const admin = useAppStore((s) => !!s.user?.isAdmin);
  const [kind, setKind] = useState<DuplicateKind>("same");
  const [d, setD] = useState<Duplicates | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const asked = useRef(0);
  const load = useCallback(
    (cursor: string | null = null, fresh = false) => {
      const n = ++asked.current;
      setBusy(true);
      api
        .aiDuplicates(kind, cursor, fresh)
        .then(
          (x) => {
            if (n !== asked.current) return;
            setError("");
            setD((o) => (cursor && o ? { ...x, pairs: [...o.pairs, ...x.pairs], groups: [...o.groups, ...x.groups] } : x));
          },
          (e: Error) => n === asked.current && setError(e.message),
        )
        .finally(() => n === asked.current && setBusy(false));
    },
    [kind],
  );
  useEffect(() => load(), [load]);
  // comparing: ask again until it is done
  useEffect(() => {
    if (!d?.running) return;
    const t = window.setTimeout(() => load(), 4000);
    return () => window.clearTimeout(t);
  }, [d, load]);
  const first = d?.running && !d.computed;
  return (
    <Section
      title="duplicates by sound"
      hint="the same recording, whatever the names say: the middle of the track sounds the same and it is as long. other edits are not found. only shown, nothing is deleted."
    >
      {(error || d?.error) && <p className="text-xs text-muted">{error || d?.error}</p>}
      {((!d && !error) || first) && (
        <p className="flex items-center gap-2 text-xs text-muted">
          <Spinner className="size-4" /> comparing all tracks … (once a day, takes some minutes)
        </p>
      )}
      {d?.computed && (
        <>
          <div className="flex items-start gap-2">
            <div className="min-w-0 flex-1">
              <Chips<DuplicateKind>
                value={kind}
                onChange={(k) => {
                  setKind(k);
                  setD((o) => (o ? { ...o, pairs: [], groups: [], next: null } : o));
                }}
                items={[
                  ["same", `same release twice ${number(d.counts.same ?? 0)}`],
                  ["inside", `inside another ${number(d.counts.inside ?? 0)}`],
                  ["tracks", `recordings ${number(d.counts.tracks ?? 0)}`],
                ]}
              />
            </div>
            {admin && (
              <IconButton label="compare again" disabled={d.running} onClick={() => load(null, true)}>
                {d.running ? <Spinner className="size-4" /> : <RefreshCw size={15} />}
              </IconButton>
            )}
          </div>
          <p className="mb-2 text-xs text-muted">
            {dupHints[kind]}
            {kind === "same" && d.bytes > 0 && ` the second copies take ${bytes(d.bytes)}.`} compared {ago(d.computed)}.
          </p>
          <div className="grid grid-cols-1 gap-1.5">
            {d.pairs.map((p) => (
              <div key={`${p.a.id}-${p.b.id}`} className="grid items-center gap-x-3 rounded-md border border-line bg-panel px-2 py-1 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_7rem]">
                <ReleaseLink r={p.a} full />
                <ReleaseLink r={p.b} full />
                <span className="pl-8 text-[11px] tabular-nums text-muted md:pl-0 md:text-right">
                  {p.tracks} track{p.tracks === 1 ? "" : "s"} · {bytes(p.bytes)}
                </span>
              </div>
            ))}
            {d.groups.map((g) => (
              <div key={g.tracks[0].id} className="rounded-md border border-line bg-panel px-2 py-1.5">
                <div className="flex items-center gap-1 text-xs">
                  <IconButton label="play" className="size-7 shrink-0" onClick={() => usePlayerStore.getState().playTracks([g.tracks[0]], 0)}>
                    <Play size={12} fill="currentColor" />
                  </IconButton>
                  <span className="min-w-0 flex-1 truncate">
                    {[g.tracks[0].artist, g.tracks[0].title || g.tracks[0].filename].filter(Boolean).join(" – ")}
                  </span>
                  <span className="shrink-0 tabular-nums text-muted">
                    {g.count} × · {duration(g.tracks[0].durationMs)}
                  </span>
                </div>
                <div className="grid gap-0.5 pl-8 sm:grid-cols-2 sm:gap-x-4">
                  {g.tracks.map((t) => (
                    <Link key={t.id} href={`/f/${t.releaseId}`} className="truncate font-mono text-[11.5px] text-muted hover:text-accent" title={`${t.release} / ${t.filename}`}>
                      {t.release}
                    </Link>
                  ))}
                  {g.count > g.tracks.length && <span className="text-[11px] text-muted">… {g.count - g.tracks.length} more</span>}
                </div>
              </div>
            ))}
          </div>
          {!busy && !d.pairs.length && !d.groups.length && <p className="text-xs text-muted">none found.</p>}
          {d.next && <More onClick={() => load(d.next)} busy={busy} />}
        </>
      )}
    </Section>
  );
}

// ---------- listening ----------

export function ListeningTab({ onShow }: { onShow(lit: Lit): void }) {
  const me = useAppStore((s) => s.user);
  const [who, setWho] = useState<Listener[]>([]);
  const [user, setUser] = useState<number | undefined>(undefined);
  const [p, setP] = useState<Listening | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    if (me?.isAdmin) api.aiListeners().then(setWho, () => {});
  }, [me?.isAdmin]);
  useEffect(() => {
    const ac = new AbortController();
    setP(null);
    setError("");
    api.aiListening(user, ac.signal).then(setP, (e: Error) => !ac.signal.aborted && setError(e.message));
    return () => ac.abort();
  }, [user]);
  const others = who.filter((x) => x.id !== me?.id);
  return (
    <Section title={user === undefined ? "how you listen" : `how ${p?.user ?? "…"} listens`} hint="what was played, by its sound: moods, tastes and, for each taste, releases that sound like it and were not played yet.">
      {others.length > 0 && (
        <Chips
          value={String(user ?? "")}
          onChange={(v) => setUser(v ? Number(v) : undefined)}
          items={[["", "you"], ...others.map((x) => [String(x.id), `${x.name} ${number(x.plays)}`] as [string, string])]}
        />
      )}
      {error && <p className="text-xs text-muted">{error}</p>}
      {!p && !error && <Spinner className="size-4" />}
      {p && !p.enough && (
        <p className="text-xs text-muted">
          {p.plays ? `${number(p.plays)} plays, ${p.releases} of the releases analysed: too few to say something yet.` : "nothing played yet."}
        </p>
      )}
      {p?.enough && (
        <div className="grid grid-cols-1 gap-4">
          <div className="rounded-lg border border-line bg-panel p-3">
            {p.moods && <MoodBars moods={p.moods} />}
            <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted">
              <span>
                {number(p.plays)} plays{p.since ? ` since ${new Date(p.since).toLocaleDateString()}` : ""}, {Math.round((100 * p.analysed) / p.plays)} % of them analysed
              </span>
              {p.genres.length > 0 && <span>{p.genres.map((g) => `${g.name} ${g.count}`).join(" · ")}</span>}
              {p.ids.length > 0 && (
                <button type="button" className="inline-flex items-center gap-1 hover:text-accent" onClick={() => onShow({ ids: new Set(p.ids), label: "played" })}>
                  <MapIcon size={12} /> show on the map
                </button>
              )}
            </div>
          </div>
          {p.tastes.map((t, i) => (
            <div key={i} className="rounded-lg border border-line bg-panel p-3">
              <div className="mb-2 flex items-baseline gap-2 text-sm">
                <span className="min-w-0 truncate font-medium">{t.genres.map((g) => g.name).join(" · ") || `taste ${i + 1}`}</span>
                <span className="shrink-0 text-xs tabular-nums text-muted">{t.share} %</span>
              </div>
              {t.moods && <MoodBars moods={t.moods} className="mb-3" />}
              <div className="grid gap-x-6 gap-y-3 md:grid-cols-2">
                {t.releases.length > 0 && (
                  <div className="min-w-0">
                    <h3 className="mb-0.5 text-xs font-semibold">typical</h3>
                    {t.releases.map((r) => (
                      <ReleaseLink key={r.id} r={r} />
                    ))}
                  </div>
                )}
                <div className="min-w-0">
                  <h3 className="mb-0.5 text-xs font-semibold">not played yet</h3>
                  {t.tips.map((r) => (
                    <ReleaseLink key={r.id} r={r} />
                  ))}
                </div>
              </div>
            </div>
          ))}
        </div>
      )}
      {me && !me.isAdmin && <p className="mt-3 text-[11px] text-muted">admins can see this profile too, without the releases you played.</p>}
    </Section>
  );
}
