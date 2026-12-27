import { Check, ChevronDown, ChevronUp, Dices, Disc3, FileDown, ListChecks, ListPlus, MoreVertical, Pencil, Play, Plus, Sliders, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api } from "../api/client";
import type { Playlist, Track, WantedItem } from "../api/types";
import { ListImportDialog } from "../components/ListImport";
import { button, NameDialog, Sheet } from "../components/PlaylistDialogs";
import { SortSwitch } from "../components/lists";
import { Empty, IconButton, Spinner } from "../components/ui";
import { VirtualList } from "../components/VirtualList";
import { ago, duration, number } from "../lib/format";
import { rulesSummary, rulesToParam } from "../lib/rules";
import { AZ, DATE, useListSort, type SortOption } from "../lib/sort";
import { useAppStore } from "../stores/app";
import { usePlayerStore } from "../stores/player";
import { useWantedNew } from "../stores/wanted";
import { PageTitle } from "./views";

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));
const notify = (m: string) => useAppStore.getState().notify(m);

/** The tracks of a playlist: a static one's list, a fresh draw for a smart one. */
async function tracksOf(p: Playlist): Promise<Track[]> {
  if (p.rules) return (await api.drawPlaylist(p.id)).tracks;
  return (await api.playlistTracks(p.id)(null, new AbortController().signal)).items;
}

async function playPlaylist(p: Playlist, how: "play" | "append") {
  try {
    const tracks = await tracksOf(p);
    if (!tracks.length) return notify(`${p.name}: no tracks`);
    if (how === "play") usePlayerStore.getState().playTracks(tracks, 0, false);
    else {
      usePlayerStore.getState().enqueue(tracks);
      notify(`${number(tracks.length)} tracks added to queue`);
    }
  } catch (e) {
    notify(errText(e));
  }
}

function Action({ icon, label, onClick }: { icon: ReactNode; label: string; onClick(): void }) {
  return (
    <button type="button" onClick={onClick} className="flex h-11 w-full items-center gap-4 rounded-lg px-1 text-left text-[15px] hover:bg-elev">
      <span className="text-muted">{icon}</span>
      {label}
    </button>
  );
}

function SmartBadge() {
  return <span className="shrink-0 font-mono text-[11px] text-accent">[smart]</span>;
}

/** What a playlist row says below its name. */
function sub(p: Playlist): string {
  if (p.rules) return rulesSummary(p.rules);
  return `${number(p.tracks)} tracks · ${duration(p.durationMs)}`;
}

/** Actions of a playlist; changed() reloads the list, gone() runs after a delete. */
function PlaylistActions({ p, onClose, changed, gone }: { p: Playlist; onClose(): void; changed(): void; gone(): void }) {
  const [, navigate] = useLocation();
  const [rename, setRename] = useState(false);
  const run = (fn: () => void) => () => {
    onClose();
    fn();
  };
  if (rename) {
    return (
      <NameDialog
        title="rename"
        initial={p.name}
        onClose={onClose}
        onSave={async (name) => {
          await api.updatePlaylist(p.id, { name });
          changed();
        }}
      />
    );
  }
  const openGenerator = () => navigate(`/generator?r=${rulesToParam(p.rules!)}&p=${p.id}`);
  return (
    <Sheet title={p.name} onClose={onClose}>
      <Action icon={<Play size={20} />} label="play" onClick={run(() => playPlaylist(p, "play"))} />
      <Action icon={<ListPlus size={20} />} label="append to queue" onClick={run(() => playPlaylist(p, "append"))} />
      {p.rules && <Action icon={<Dices size={20} />} label="open in generator" onClick={run(openGenerator)} />}
      {p.rules && <Action icon={<Sliders size={20} />} label="edit rules" onClick={run(openGenerator)} />}
      <Action icon={<Pencil size={20} />} label="rename" onClick={() => setRename(true)} />
      <Action
        icon={<Trash2 size={20} />}
        label="delete"
        onClick={run(() => {
          if (!confirm(`delete playlist "${p.name}"?`)) return;
          api.deletePlaylist(p.id).then(() => {
            notify(`deleted: ${p.name}`);
            gone();
          }, (e) => notify(errText(e)));
        })}
      />
    </Sheet>
  );
}

/** All own playlists, last changed first. */
// date: last changed first
const LIST_SORTS: SortOption[] = [DATE, AZ];
const collator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

export function PlaylistsView() {
  const [lists, setLists] = useState<Playlist[] | null>(null);
  const [sort, setSort] = useListSort("playlists", LIST_SORTS);
  const shown = useMemo(() => (sort === "name" && lists ? lists.slice().sort((a, b) => collator.compare(a.name, b.name)) : lists), [lists, sort]);
  const [menu, setMenu] = useState<Playlist | null>(null);
  const [importing, setImporting] = useState(false);
  const [, navigate] = useLocation();
  const load = useCallback(async () => {
    const ac = new AbortController();
    const all: Playlist[] = [];
    let cursor: string | null = null;
    try {
      do {
        const p = await api.playlists()(cursor, ac.signal);
        all.push(...p.items);
        cursor = p.next;
      } while (cursor);
    } catch (e) {
      notify(errText(e));
    }
    setLists(all);
  }, []);
  useEffect(() => {
    load();
  }, [load]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle
        sub={lists && `${number(lists.length)} playlists`}
        actions={
          <>
            <button type="button" className={button} onClick={() => setImporting(true)} title="a list from a web page as a playlist">
              <FileDown size={14} /> import list
            </button>
            <Link href="/generator" className={button}>
              <Dices size={14} /> generator
            </Link>
          </>
        }
      >
        playlists
      </PageTitle>
      {lists && lists.length > 1 && (
        <div className="flex shrink-0 justify-end px-4 pb-1">
          <SortSwitch value={sort} options={LIST_SORTS} onChange={setSort} />
        </div>
      )}
      {!lists && <Spinner className="mx-auto mt-8" />}
      {lists && !lists.length && <Empty>no playlists · save the queue or a generator result</Empty>}
      <div className="min-h-0 flex-1 overflow-y-auto pb-4">
        {shown?.map((p) => (
          <div key={p.id} className="group mx-1 flex items-center gap-2 rounded-md px-3 py-2 hover:bg-elev">
            <button
              type="button"
              className="min-w-0 flex-1 text-left"
              onClick={() => (p.rules ? setMenu(p) : navigate(`/playlists/${p.id}`))}
            >
              <div className="flex items-center gap-2">
                <span className="truncate text-sm">{p.name}</span>
                {p.rules && <SmartBadge />}
              </div>
              <div className="truncate font-mono text-[11px] text-muted">
                {sub(p)} · {ago(p.updatedAt)}
              </div>
            </button>
            <IconButton label="play" className="size-9" onClick={() => playPlaylist(p, "play")}>
              <Play size={16} />
            </IconButton>
            <IconButton label="append to queue" className="size-9" onClick={() => playPlaylist(p, "append")}>
              <ListPlus size={17} />
            </IconButton>
            <IconButton label="more" className="size-9" onClick={() => setMenu(p)}>
              <MoreVertical size={17} />
            </IconButton>
          </div>
        ))}
      </div>
      {menu && <PlaylistActions p={menu} onClose={() => setMenu(null)} changed={load} gone={load} />}
      {importing && <ListImportDialog onClose={() => setImporting(false)} saved={load} />}
    </div>
  );
}

const ROW = 52;

/**
 * What of a playlist's list is still missing (wanted entries made by its import), and what a scan
 * brought in since: a found one joins the playlist with a click.
 */
function PlaylistWanted({ items, add, remove }: { items: WantedItem[]; add(it: WantedItem): void; remove(it: WantedItem): void }) {
  const found = items.filter((i) => i.release || i.track);
  return (
    <details className="mx-4 mb-2 shrink-0 rounded-md border border-line text-xs" open={found.length > 0}>
      <summary className="flex cursor-pointer items-center gap-2 px-2 py-1.5 text-muted">
        <ListChecks size={14} />
        <span className="flex-1">
          wanted · {number(items.length - found.length)} missing
          {found.length > 0 && <span className="text-accent"> · {number(found.length)} found</span>}
        </span>
        <Link href="/wanted" className="hover:text-accent">
          all wanted
        </Link>
      </summary>
      <div className="max-h-56 overflow-y-auto px-1 pb-1">
        {items.map((it) => {
          const hit = it.release || it.track;
          return (
            <div key={it.id} className="group flex items-center gap-2 rounded px-1 hover:bg-elev">
              <span className={`shrink-0 ${hit ? "text-accent" : "text-muted"}`}>{hit ? <Check size={13} /> : <Disc3 size={13} />}</span>
              <span className="min-w-0 flex-1 truncate py-1">
                {it.artist} – {it.title}
                {it.new && <span className="ml-1.5 rounded-full bg-accent px-1.5 text-[10px] font-semibold text-accent-fg">new</span>}
                {it.release && (
                  <Link href={`/f/${it.release.id}`} className="ml-2 font-mono text-[11px] text-muted hover:text-accent">
                    {it.release.name}
                  </Link>
                )}
                {it.track && (
                  <Link href={`/f/${it.track.releaseId}`} className="ml-2 font-mono text-[11px] text-muted hover:text-accent">
                    {it.track.title} · {it.track.release}
                  </Link>
                )}
              </span>
              {hit && (
                <IconButton label="add to the playlist" className="size-7" onClick={() => add(it)}>
                  <Plus size={14} />
                </IconButton>
              )}
              <IconButton label="remove from wanted" className="size-7 opacity-60 group-hover:opacity-100" onClick={() => remove(it)}>
                <X size={14} />
              </IconButton>
            </div>
          );
        })}
      </div>
    </details>
  );
}

/** A static playlist: its tracks, to play, remove and reorder (saved right away). */
export function PlaylistView({ id }: { id: number }) {
  const [p, setP] = useState<Playlist | null>(null);
  const [tracks, setTracks] = useState<Track[] | null>(null);
  const [menu, setMenu] = useState(false);
  const [wanted, setWanted] = useState<WantedItem[]>([]);
  const [, navigate] = useLocation();
  const openSheet = useAppStore((s) => s.openSheet);
  const load = useCallback(async () => {
    try {
      const pl = await api.playlist(id);
      setP(pl);
      setTracks(pl.rules ? [] : await tracksOf(pl));
    } catch (e) {
      notify(errText(e));
      setTracks([]);
    }
    api.wanted(id).then(
      (r) => {
        setWanted(r.items);
        if (r.items.some((i) => i.new)) useWantedNew.getState().refresh();
      },
      () => setWanted([]),
    );
  }, [id]);
  useEffect(() => {
    load();
  }, [load]);

  const save = (next: Track[]) => {
    const prev = tracks;
    setTracks(next);
    api.setPlaylistTracks(id, next.map((t) => t.id)).then(setP, (e) => {
      setTracks(prev);
      notify(errText(e));
    });
  };
  const dropWanted = (it: WantedItem) =>
    api.deleteWanted(it.id).then(() => setWanted((l) => l.filter((x) => x.id !== it.id)), (e) => notify(errText(e)));
  const addFound = async (it: WantedItem) => {
    if (!tracks) return;
    try {
      const more = it.release ? await api.generatorTracks([it.release.id]) : it.track ? [it.track] : [];
      const have = new Set(tracks.map((t) => t.id));
      const fresh = more.filter((t) => !have.has(t.id));
      if (fresh.length) save([...tracks, ...fresh]);
      notify(`${number(fresh.length)} tracks added`);
      await dropWanted(it);
    } catch (e) {
      notify(errText(e));
    }
  };
  const move = (i: number, d: number) => {
    if (!tracks || i + d < 0 || i + d >= tracks.length) return;
    const next = tracks.slice();
    [next[i], next[i + d]] = [next[i + d], next[i]];
    save(next);
  };

  if (!p || !tracks) return <Spinner className="mx-auto mt-8" />;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle
        sub={
          <span className="font-mono">
            {p.rules && <SmartBadge />} {sub(p)}
          </span>
        }
        actions={
          <div className="flex items-center gap-1">
            <IconButton label="play" className="size-9" onClick={() => playPlaylist(p, "play")}>
              <Play size={16} />
            </IconButton>
            <IconButton label="append to queue" className="size-9" onClick={() => playPlaylist(p, "append")}>
              <ListPlus size={17} />
            </IconButton>
            <IconButton label="more" className="size-9" onClick={() => setMenu(true)}>
              <MoreVertical size={17} />
            </IconButton>
          </div>
        }
      >
        {p.name}
      </PageTitle>
      {wanted.length > 0 && <PlaylistWanted items={wanted} add={addFound} remove={dropWanted} />}
      {!tracks.length && <Empty>{p.rules ? "a smart playlist draws its tracks when played" : "no tracks"}</Empty>}
      {tracks.length > 0 && (
        <VirtualList
          className="min-h-0 flex-1 pb-4"
          count={tracks.length}
          rowHeight={ROW}
          renderRow={(i) => {
            const t = tracks[i];
            return (
              <div className="group mx-1 flex h-full items-center gap-2 rounded-md px-3 hover:bg-elev">
                <button type="button" className="flex min-w-0 flex-1 items-center gap-3 text-left" onClick={() => usePlayerStore.getState().playTracks(tracks, i, false)}>
                  <span className="w-8 shrink-0 text-right font-mono text-xs tabular-nums text-muted">{String(i + 1).padStart(2, "0")}</span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm">{t.title}</span>
                    <span className="block truncate text-xs text-muted">{[t.artist, t.genre, t.release].filter(Boolean).join(" · ")}</span>
                  </span>
                  <span className="font-mono text-xs tabular-nums text-muted">{duration(t.durationMs)}</span>
                </button>
                <IconButton label="go to release" className="hidden size-8 sm:flex" onClick={() => navigate(`/f/${t.releaseId}`)}>
                  <Disc3 size={16} />
                </IconButton>
                <IconButton label="move up" className="size-8" onClick={() => move(i, -1)}>
                  <ChevronUp size={16} />
                </IconButton>
                <IconButton label="move down" className="size-8" onClick={() => move(i, 1)}>
                  <ChevronDown size={16} />
                </IconButton>
                <IconButton label="remove" className="size-8" onClick={() => save(tracks.filter((_, j) => j !== i))}>
                  <X size={16} />
                </IconButton>
                <IconButton
                  label="more"
                  className="size-8"
                  onClick={() => openSheet({ kind: "track", track: t, play: () => usePlayerStore.getState().playTracks(tracks, i, false) })}
                >
                  <MoreVertical size={16} />
                </IconButton>
              </div>
            );
          }}
        />
      )}
      {menu && <PlaylistActions p={p} onClose={() => setMenu(false)} changed={load} gone={() => navigate("/playlists")} />}
    </div>
  );
}
