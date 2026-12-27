import { Dices, ListPlus, Play, Save, Sparkles, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useLocation, useSearch } from "wouter";
import { api } from "../api/client";
import type { Draw, Entity, GenOptions, Ref, Rules, Track } from "../api/types";
import { rowHeight, SortSwitch } from "../components/lists";
import { button, NameDialog, SavePlaylistDialog } from "../components/PlaylistDialogs";
import { FolderRow, TrackRow } from "../components/rows";
import { Empty, Spinner } from "../components/ui";
import { VirtualList } from "../components/VirtualList";
import { useIsMobile } from "../hooks/useMediaQuery";
import { number } from "../lib/format";
import { DEFAULT_RULES, drawSummary, langName, rulesFromParam, rulesSummary, rulesToParam } from "../lib/rules";
import { AZ, DATE, sortFolders, sortTracks, useListSort, type SortOption } from "../lib/sort";
import { useAppStore } from "../stores/app";
import { usePlayerStore } from "../stores/player";
import { PageTitle } from "./views";

const SORTS: SortOption[] = [["drawn", "drawn"], AZ, DATE];
const field = "h-9 rounded-md border border-line bg-bg px-2 font-mono text-sm outline-none focus:border-accent";
const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 items-start gap-3">
      <span className="w-14 shrink-0 pt-2 font-mono text-xs text-muted">{label}</span>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">{children}</div>
    </div>
  );
}

function Chip({ children, onRemove }: { children: ReactNode; onRemove(): void }) {
  return (
    <span className="inline-flex h-7 items-center gap-1 rounded-md bg-elev pl-2 pr-1 font-mono text-xs">
      {children}
      <button type="button" aria-label="remove" onClick={onRemove} className="rounded p-0.5 text-muted hover:text-fg">
        <X size={12} />
      </button>
    </span>
  );
}

function Toggle<T extends string | number>({ value, options, onChange }: { value: T; options: [T, string][]; onChange(v: T): void }) {
  return (
    <div className="inline-flex overflow-hidden rounded-md border border-line font-mono text-xs">
      {options.map(([v, label]) => (
        <button
          key={String(v)}
          type="button"
          onClick={() => onChange(v)}
          className={`h-8 px-2.5 ${value === v ? "bg-fg text-bg" : "text-muted hover:text-fg"}`}
        >
          {label}
        </button>
      ))}
    </div>
  );
}

/** Artist or label: type, pick one of the names from the index. */
function EntityPicker({ kind, value, onChange }: { kind: "artists" | "labels"; value?: Ref; onChange(r?: Ref): void }) {
  const [q, setQ] = useState("");
  const [hits, setHits] = useState<Entity[]>([]);
  useEffect(() => {
    const t = q.trim();
    if (t.length < 2) {
      setHits([]);
      return;
    }
    const ac = new AbortController();
    const timer = setTimeout(() => {
      (kind === "artists" ? api.artists(t) : api.labels(t))(null, ac.signal).then((p) => setHits(p.items.slice(0, 8)), () => {});
    }, 200);
    return () => {
      clearTimeout(timer);
      ac.abort();
    };
  }, [q, kind]);
  if (value) return <Chip onRemove={() => onChange(undefined)}>{value.name.toLowerCase()}</Chip>;
  return (
    <div className="relative w-full max-w-xs">
      <input className={`${field} w-full`} placeholder={kind === "artists" ? "any artist" : "any label"} value={q} onChange={(e) => setQ(e.target.value)} />
      {hits.length > 0 && (
        <div className="absolute left-0 right-0 top-10 z-20 rounded-md border border-line bg-panel py-1 shadow-lg">
          {hits.map((h) => (
            <button
              key={h.id}
              type="button"
              className="flex w-full items-center gap-2 px-2 py-1.5 text-left text-sm hover:bg-elev"
              onClick={() => {
                onChange({ id: h.id, name: h.name });
                setQ("");
                setHits([]);
              }}
            >
              <span className="min-w-0 flex-1 truncate">{h.name}</span>
              <span className="font-mono text-[11px] text-muted">{number(h.releases)}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

const intOrUndef = (v: string) => (v.trim() === "" || Number.isNaN(Number(v)) ? undefined : Math.trunc(Number(v)));

/** The multi-search: filters, a random draw, and what to do with it. */
export function GeneratorView() {
  const search = useSearch();
  const [, navigate] = useLocation();
  const params = new URLSearchParams(search);
  const editId = Number(params.get("p")) || null; // opened from a smart playlist: its rules can be saved back
  const [rules, setRules] = useState<Rules>(() => rulesFromParam(search) ?? DEFAULT_RULES);
  const [opts, setOpts] = useState<GenOptions | null>(null);
  const [draw, setDraw] = useState<Draw | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [dialog, setDialog] = useState<"static" | "smart" | null>(null);
  const [genre, setGenre] = useState("");
  const [filters, setFilters] = useState(true); // phones fold the form away after a draw
  const notify = useAppStore((s) => s.notify);
  const mobile = useIsMobile();
  const set = (patch: Partial<Rules>) => setRules((r) => ({ ...r, ...patch }));

  useEffect(() => {
    api.generatorOptions().then(setOpts, (e) => setErr(errText(e)));
  }, []);

  const run = useCallback(
    async (r: Rules) => {
      setBusy(true);
      setErr("");
      try {
        const d = await api.generatorRun(r);
        setDraw(d);
        if (mobile) setFilters(false);
        navigate(`/generator?r=${rulesToParam(d.rules)}${editId ? `&p=${editId}` : ""}`, { replace: true });
      } catch (e) {
        setErr(errText(e));
      } finally {
        setBusy(false);
      }
    },
    [editId, navigate, mobile],
  );

  // opened with rules (reload, "open in generator"): draw right away
  const first = useRef(true);
  useEffect(() => {
    if (first.current && rulesFromParam(search)) run(rules);
    first.current = false;
  }, [run, rules, search]);

  // drawn: the order of the draw; shown and played as sorted. Mode releases lists release dirs;
  // playing or saving them loads their tracks (in album order).
  const [sort, setSort] = useListSort("generator", SORTS);
  const tracks = useMemo(() => sortTracks(draw?.tracks ?? [], sort), [draw, sort]);
  const releases = useMemo(() => sortFolders(draw?.releases ?? [], sort), [draw, sort]);
  const count = tracks.length + releases.length;
  const allTracks = async () => (releases.length ? api.generatorTracks(releases.map((f) => f.id)) : tracks);
  const play = (i: number) => usePlayerStore.getState().playTracks(tracks, i, false);
  const act = async (fn: (t: Track[]) => void) => {
    try {
      const t = await allTracks();
      if (t.length) fn(t);
    } catch (e) {
      notify(errText(e));
    }
  };
  const genres = opts?.genres ?? [];
  const addGenre = (g: string) => {
    const hit = genres.find((x) => x.name.toLowerCase() === g.trim().toLowerCase());
    if (hit && !rules.genres?.includes(hit.name)) set({ genres: [...(rules.genres ?? []), hit.name] });
    setGenre("");
  };
  const presets: [number, string][] = [[0, "any"], [7, "7d"], [30, "30d"], [90, "90d"], [365, "365d"]];

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle sub="filters on the releases · free text also finds track titles">generator</PageTitle>
      {!filters && (
        <div className="flex shrink-0 items-center gap-2 px-4 pb-2">
          <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted">{rulesSummary(rules, opts?.libraries)}</span>
          <button type="button" className={button} onClick={() => setFilters(true)}>
            filters
          </button>
          <button type="button" className={`${button} border-accent text-accent`} disabled={busy} onClick={() => run(rules)}>
            <Dices size={14} /> reshuffle
          </button>
        </div>
      )}
      <form
        className={`${filters ? "grid" : "hidden"} min-h-0 gap-2 overflow-y-auto px-4 lg:shrink-0 lg:overflow-visible pb-3 lg:grid-cols-2 lg:gap-x-8`}
        onSubmit={(e) => {
          e.preventDefault();
          run(rules);
        }}
      >
        <Row label="query">
          <input className={`${field} w-full`} placeholder="release, title, artist…" value={rules.q ?? ""} onChange={(e) => set({ q: e.target.value || undefined })} />
        </Row>
        <Row label="library">
          <select className={field} value={rules.library ?? ""} onChange={(e) => set({ library: intOrUndef(e.target.value) })}>
            <option value="">all</option>
            {opts?.libraries.map((l) => (
              <option key={l.id} value={l.id}>
                {l.name}
              </option>
            ))}
          </select>
        </Row>
        <Row label="genre">
          {rules.genres?.map((g) => (
            <Chip key={g} onRemove={() => set({ genres: rules.genres!.filter((x) => x !== g) })}>
              {g.toLowerCase()}
            </Chip>
          ))}
          <input
            className={`${field} w-40`}
            list="gen-genres"
            placeholder="add genre…"
            value={genre}
            onChange={(e) => {
              setGenre(e.target.value);
              if (genres.some((x) => x.name === e.target.value)) addGenre(e.target.value);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && genre.trim()) {
                e.preventDefault();
                addGenre(genre);
              }
            }}
          />
          <datalist id="gen-genres">
            {genres.map((g) => (
              <option key={g.name} value={g.name}>
                {number(g.count)}
              </option>
            ))}
          </datalist>
        </Row>
        <Row label="year">
          <input
            className={`${field} w-20`}
            inputMode="numeric"
            placeholder={opts?.yearMin ? String(opts.yearMin) : "from"}
            value={rules.yearFrom ?? ""}
            onChange={(e) => set({ yearFrom: intOrUndef(e.target.value) })}
          />
          <span className="text-muted">–</span>
          <input
            className={`${field} w-20`}
            inputMode="numeric"
            placeholder={opts?.yearMax ? String(opts.yearMax) : "to"}
            value={rules.yearTo ?? ""}
            onChange={(e) => set({ yearTo: intOrUndef(e.target.value) })}
          />
        </Row>
        <Row label="lang">
          {rules.langs?.map((l) => (
            <Chip key={l} onRemove={() => set({ langs: rules.langs!.filter((x) => x !== l) })}>
              {l === "none" ? "no tag" : l}
            </Chip>
          ))}
          <select
            className={field}
            value=""
            onChange={(e) => e.target.value && set({ langs: [...(rules.langs ?? []), e.target.value] })}
          >
            <option value="">add language…</option>
            {opts?.langs
              .filter((l) => !rules.langs?.includes(l.name))
              .map((l) => (
                <option key={l.name} value={l.name}>
                  {langName(l.name)} ({number(l.count)})
                </option>
              ))}
          </select>
        </Row>
        <Row label="added">
          <Toggle value={presets.some(([d]) => d === (rules.addedDays ?? 0)) ? (rules.addedDays ?? 0) : -1} options={presets} onChange={(d) => set({ addedDays: d || undefined })} />
          <input
            className={`${field} w-16`}
            inputMode="numeric"
            placeholder="days"
            aria-label="added within days"
            value={rules.addedDays ?? ""}
            onChange={(e) => set({ addedDays: intOrUndef(e.target.value) || undefined })}
          />
        </Row>
        <Row label="artist">
          <EntityPicker kind="artists" value={rules.artist} onChange={(artist) => set({ artist })} />
        </Row>
        <Row label="label">
          <EntityPicker kind="labels" value={rules.label} onChange={(label) => set({ label })} />
        </Row>
        <Row label="max">
          <input
            className={`${field} w-20`}
            inputMode="numeric"
            value={rules.max}
            onChange={(e) => set({ max: Math.min(2000, Math.max(1, intOrUndef(e.target.value) ?? 1)) })}
            aria-label="max tracks"
          />
          <Toggle value={rules.mode} options={[["tracks", "tracks"], ["releases", "releases"]]} onChange={(mode) => set({ mode })} />
        </Row>
        <div className="flex flex-wrap items-center gap-2 lg:col-span-2">
          <button type="submit" className={`${button} border-accent text-accent`} disabled={busy}>
            <Dices size={14} /> {draw ? "reshuffle" : "generate"}
          </button>
          <button type="button" className={button} disabled={busy} onClick={() => setRules(DEFAULT_RULES)}>
            reset
          </button>
          {busy && <Spinner />}
          {err && <span className="text-xs text-red-500">{err}</span>}
        </div>
      </form>

      {draw && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-t border-line px-4 py-2">
          <span className="mr-auto font-mono text-xs text-muted">{drawSummary(draw)}</span>
          <SortSwitch value={sort} options={SORTS} onChange={setSort} />
          <button type="button" className={button} disabled={!count} onClick={() => act((t) => usePlayerStore.getState().playTracks(t, 0, false))}>
            <Play size={14} /> play now
          </button>
          <button
            type="button"
            className={button}
            disabled={!count}
            onClick={() =>
              act((t) => {
                usePlayerStore.getState().enqueue(t);
                notify(`${number(t.length)} tracks added to queue`);
              })
            }
          >
            <ListPlus size={14} /> append to queue
          </button>
          <button type="button" className={button} disabled={!count} onClick={() => setDialog("static")}>
            <Save size={14} /> save as playlist
          </button>
          {editId ? (
            <button
              type="button"
              className={button}
              onClick={() => api.updatePlaylist(editId, { rules: draw.rules }).then((p) => notify(`rules saved: ${p.name}`), (e) => notify(errText(e)))}
            >
              <Sparkles size={14} /> save rules
            </button>
          ) : (
            <button type="button" className={button} onClick={() => setDialog("smart")}>
              <Sparkles size={14} /> save as smart playlist
            </button>
          )}
        </div>
      )}
      {draw && !count && <Empty>no results</Empty>}
      {releases.length > 0 && (
        <VirtualList
          className="min-h-0 flex-1 pb-4"
          count={releases.length}
          rowHeight={rowHeight(mobile)}
          renderRow={(i) => <FolderRow f={releases[i]} compact={mobile} showPath onOpen={(f) => navigate(`/f/${f.id}`)} />}
        />
      )}
      {tracks.length > 0 && (
        <VirtualList
          className="min-h-0 flex-1 pb-4"
          count={tracks.length}
          rowHeight={rowHeight(mobile)}
          renderRow={(i) => <TrackRow t={tracks[i]} index={i} compact={mobile} showRelease onPlay={play} />}
        />
      )}
      {dialog === "static" && <SavePlaylistDialog trackIds={async () => (await allTracks()).map((t) => t.id)} onClose={() => setDialog(null)} />}
      {dialog === "smart" && draw && (
        <NameDialog
          title="save as smart playlist"
          onClose={() => setDialog(null)}
          onSave={async (name) => {
            const p = await api.createPlaylist({ name, rules: draw.rules });
            notify(`saved: ${p.name}`);
          }}
        />
      )}
    </div>
  );
}
