import { ListPlus, Play, Route, Save, X } from "lucide-react";
import { useMemo } from "react";
import { Link } from "wouter";
import type { Atlas, Folder, Journey, Track } from "../api/types";
import { useCover } from "../hooks/useCover";
import { usePlayerStore } from "../stores/player";
import { clusterName, hue, moodAxes, nameOf, noWish, short, type MoodWish, type Pt } from "./atlasLib";
import { playFolder } from "./rows";
import { IconButton, Spinner } from "./ui";

/** The panels under the sound map: the selected release, an area, a journey. */

const round = "size-8 rounded-full border border-line";

/** The selected release: cover, what it is, play / queue / open / journey, and its sound neighbours. */
export function Selected({
  a,
  p,
  near,
  find,
  onClose,
  onHover,
  onPick,
  onJourney,
}: {
  a: Atlas;
  p: Pt;
  near: Folder[] | null;
  find(id: number): Pt | undefined;
  onClose(): void;
  onHover(p: Pt | null): void;
  onPick(p: Pt): void;
  onJourney(): void;
}) {
  const cover = useCover(p.id);
  const nc = a.clusters.length;
  return (
    <div className="grid gap-3 rounded-lg border border-line bg-panel p-3 sm:grid-cols-[auto_minmax(0,1fr)]">
      <div className="flex min-w-0 gap-3 sm:w-64 sm:flex-col">
        {cover ? (
          <img src={cover} alt="" className="size-20 shrink-0 rounded-md object-cover sm:size-40" />
        ) : (
          <div className="size-20 shrink-0 rounded-md sm:size-40" style={{ background: hue(p.c, nc), opacity: 0.35 }} />
        )}
        <div className="min-w-0">
          <div className="flex items-start gap-1">
            <Link href={`/f/${p.id}`} className="min-w-0 flex-1 break-words text-sm font-medium hover:text-accent" title={nameOf(p)}>
              {short(nameOf(p)) || "…"}
            </Link>
            <IconButton label="close" className="size-6 shrink-0" onClick={onClose}>
              <X size={14} />
            </IconButton>
          </div>
          <div className="text-xs text-muted">
            {p.genre && <span className="text-accent">{p.genre} · </span>}
            {clusterName(a, p.c)}
            {p.year ? ` · ${p.year}` : ""}
          </div>
          {p.label && <div className="truncate text-xs text-muted">{p.label}</div>}
          <div className="mt-2 flex gap-1">
            <IconButton label="play" className={round} onClick={() => playFolder({ id: p.id, name: nameOf(p) })}>
              <Play size={14} fill="currentColor" />
            </IconButton>
            <IconButton label="queue" className={round} onClick={() => playFolder({ id: p.id, name: nameOf(p) }, "enqueue")}>
              <ListPlus size={15} />
            </IconButton>
            <IconButton label="journey from here: then click where it goes" className={round} onClick={onJourney}>
              <Route size={14} />
            </IconButton>
          </div>
        </div>
      </div>
      <div className="min-w-0">
        <div className="mb-1 text-xs font-semibold">sounds like</div>
        {near === null ? (
          <Spinner className="size-4" />
        ) : near.length === 0 ? (
          <div className="text-xs text-muted">no neighbours found</div>
        ) : (
          <div className="grid gap-0.5">
            {near.map((f) => {
              const q = find(f.id);
              return (
                <div key={f.id} className="flex min-w-0 items-center gap-1" onMouseEnter={() => onHover(q ?? null)} onMouseLeave={() => onHover(null)}>
                  <IconButton label="play" className="size-7 shrink-0" onClick={() => playFolder({ id: f.id, name: f.name })}>
                    <Play size={12} fill="currentColor" />
                  </IconButton>
                  <Link href={`/f/${f.id}`} className="min-w-0 flex-1 truncate font-mono text-[11.5px] hover:text-accent" title={f.name}>
                    {short(f.name)}
                  </Link>
                  {q ? (
                    <IconButton label="show on the map" className="size-7 shrink-0" onClick={() => onPick(q)}>
                      <span className="size-2.5 rounded-full" style={q.placed ? { border: `2px solid ${hue(q.c, nc)}` } : { background: hue(q.c, nc) }} />
                    </IconButton>
                  ) : (
                    <span className="w-7 shrink-0 text-center text-[10px] text-muted" title="no sound vectors">
                      –
                    </span>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}

function Actions({ busy, onPlay, onQueue, onSave }: { busy?: boolean; onPlay(): void; onQueue(): void; onSave(): void }) {
  return (
    <div className="flex shrink-0 items-center gap-1">
      {busy && <Spinner className="size-4" />}
      <IconButton label="play" className={round} onClick={onPlay} disabled={busy}>
        <Play size={14} fill="currentColor" />
      </IconButton>
      <IconButton label="queue" className={round} onClick={onQueue} disabled={busy}>
        <ListPlus size={15} />
      </IconButton>
      <IconButton label="save as playlist" className={round} onClick={onSave} disabled={busy}>
        <Save size={14} />
      </IconButton>
    </div>
  );
}

/** The releases inside a lasso: what they are, and a mix of them to play, queue or keep. */
export function AreaPanel({
  pts,
  busy,
  onPlay,
  onQueue,
  onSave,
  onClose,
  onHover,
}: {
  pts: Pt[];
  busy: boolean;
  onPlay(): void;
  onQueue(): void;
  onSave(): void;
  onClose(): void;
  onHover(p: Pt | null): void;
}) {
  const genres = useMemo(() => {
    const m = new Map<string, number>();
    for (const p of pts) if (p.genre) m.set(p.genre, (m.get(p.genre) ?? 0) + 1);
    return [...m.entries()].sort((x, y) => y[1] - x[1]).slice(0, 5);
  }, [pts]);
  return (
    <div className="grid gap-2 rounded-lg border border-line bg-panel p-3">
      <div className="flex items-center gap-2">
        <div className="min-w-0 flex-1">
          <div className="text-sm font-medium">{pts.length.toLocaleString()} releases in the area</div>
          {genres.length > 0 && <div className="truncate text-xs text-muted">{genres.map(([g, n]) => `${g} ${n}`).join(" · ")}</div>}
        </div>
        <Actions busy={busy} onPlay={onPlay} onQueue={onQueue} onSave={onSave} />
        <IconButton label="close" className="size-6 shrink-0" onClick={onClose}>
          <X size={14} />
        </IconButton>
      </div>
      <div className="text-[11px] text-muted">a mix: two tracks of each, from up to 30 of them</div>
      <div className="grid max-h-40 gap-0.5 overflow-y-auto sm:grid-cols-2">
        {pts.slice(0, 60).map((p) => (
          <Link
            key={p.id}
            href={`/f/${p.id}`}
            className="truncate font-mono text-[11.5px] hover:text-accent"
            title={nameOf(p)}
            onMouseEnter={() => onHover(p)}
            onMouseLeave={() => onHover(null)}
          >
            {short(nameOf(p)) || "…"}
          </Link>
        ))}
        {pts.length > 60 && <span className="text-[11px] text-muted">… {pts.length - 60} more</span>}
      </div>
    </div>
  );
}

/** Mood sliders: the middle is "any", towards an end only the releases that are more like it. */
export function MoodPanel({
  wish,
  setWish,
  count,
  inArea,
  busy,
  onPlay,
  onQueue,
  onSave,
  onClose,
}: {
  wish: MoodWish;
  setWish(w: MoodWish): void;
  count: number | null; // null: nothing wished yet
  inArea: boolean;
  busy: boolean;
  onPlay(): void;
  onQueue(): void;
  onSave(): void;
  onClose(): void;
}) {
  return (
    <div className="grid gap-2 rounded-lg border border-line bg-panel p-3">
      <div className="flex items-center gap-2">
        <div className="min-w-0 flex-1 text-sm font-medium">
          {count === null ? "mood: move a slider" : `${count.toLocaleString()} releases in that mood${inArea ? ", in the area" : ""}`}
          {count !== null && (
            <button type="button" className="ml-2 text-xs font-normal text-muted hover:text-accent" onClick={() => setWish(noWish)}>
              [any]
            </button>
          )}
        </div>
        {!!count && <Actions busy={busy} onPlay={onPlay} onQueue={onQueue} onSave={onSave} />}
        <IconButton label="close" className="size-6 shrink-0" onClick={onClose}>
          <X size={14} />
        </IconButton>
      </div>
      <div className="grid gap-x-6 gap-y-1 sm:grid-cols-2">
        {moodAxes.map((x) => {
          const v = wish[x.id];
          return (
            <label key={x.id} className="grid grid-cols-[5.5rem_minmax(0,1fr)_4.5rem] items-center gap-2 text-xs">
              <span className={`text-right ${v < 0 ? "text-fg" : "text-muted"}`}>{x.low}</span>
              <input
                type="range"
                min={-95}
                max={95}
                step={5}
                value={v}
                onChange={(e) => setWish({ ...wish, [x.id]: Number(e.target.value) })}
                onDoubleClick={() => setWish({ ...wish, [x.id]: 0 })}
                className="h-8 w-full accent-[var(--accent)]"
                aria-label={`${x.low} to ${x.high}`}
                aria-valuetext={v === 0 ? "any" : v > 0 ? `the most ${x.high} ${100 - v} %` : `the most ${x.low} ${100 + v} %`}
              />
              <span className={v > 0 ? "text-fg" : "text-muted"}>{x.high}</span>
            </label>
          );
        })}
      </div>
      <div className="text-[11px] text-muted">as the model hears it: a hint, no measurement · a mix: two tracks of each, from up to 30 of them</div>
    </div>
  );
}

export interface Trip {
  from: Pt;
  to: Pt;
  steps: number;
  data: Journey | null;
  error?: string;
}

const STEPS = [6, 12, 20];

/** A sound journey: its stops in order, play from any of them, play / queue / keep the whole way. */
export function JourneyPanel({
  a,
  trip,
  onSteps,
  onSave,
  onClose,
  onHover,
}: {
  a: Atlas;
  trip: Trip;
  onSteps(n: number): void;
  onSave(ids: number[]): void;
  onClose(): void;
  onHover(id: number | null): void;
}) {
  const nc = a.clusters.length;
  const tracks: Track[] = trip.data?.tracks ?? [];
  const play = (i: number) => usePlayerStore.getState().playTracks(tracks, i);
  return (
    <div className="grid gap-2 rounded-lg border border-line bg-panel p-3">
      <div className="flex flex-wrap items-center gap-2">
        <Route size={15} className="shrink-0 text-accent" />
        <div className="min-w-0 flex-1 text-sm">
          <span className="font-medium">{short(nameOf(trip.from)) || "…"}</span> <span className="text-muted">→</span>{" "}
          <span className="font-medium">{short(nameOf(trip.to)) || "…"}</span>
        </div>
        <div className="flex rounded-full bg-elev p-0.5 text-xs">
          {STEPS.map((n) => (
            <button
              key={n}
              type="button"
              className={`rounded-full px-2 py-0.5 ${trip.steps === n ? "bg-panel text-fg shadow" : "text-muted"}`}
              onClick={() => onSteps(n)}
              title={`${n} stops`}
            >
              {n}
            </button>
          ))}
        </div>
        <Actions
          busy={!trip.data && !trip.error}
          onPlay={() => play(0)}
          onQueue={() => usePlayerStore.getState().enqueue(tracks)}
          onSave={() => onSave(tracks.map((t) => t.id))}
        />
        <IconButton label="close" className="size-6 shrink-0" onClick={onClose}>
          <X size={14} />
        </IconButton>
      </div>
      {trip.error && <div className="text-xs text-muted">{trip.error}</div>}
      {trip.data && (
        <ol className="grid gap-0.5">
          {trip.data.stops.map((st, i) => {
            const t = tracks.find((x) => x.id === st.track);
            return (
              <li key={st.id} className="flex min-w-0 items-center gap-1.5" onMouseEnter={() => onHover(st.id)} onMouseLeave={() => onHover(null)}>
                <span className="w-5 shrink-0 text-right text-[11px] tabular-nums text-muted">{i + 1}</span>
                <span className="size-2.5 shrink-0 rounded-full" style={{ background: hue(st.c, nc) }} />
                <IconButton label="play from here" className="size-7 shrink-0" onClick={() => play(Math.max(0, tracks.findIndex((x) => x.id === st.track)))}>
                  <Play size={12} fill="currentColor" />
                </IconButton>
                <div className="min-w-0 flex-1">
                  <Link href={`/f/${st.id}`} className="block truncate font-mono text-[11.5px] hover:text-accent" title={st.name}>
                    {short(st.name)}
                  </Link>
                  {t && <div className="truncate text-[11px] text-muted">{t.title || t.filename}</div>}
                </div>
                {st.genre && <span className="hidden shrink-0 text-[11px] text-accent sm:inline">{st.genre}</span>}
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}
