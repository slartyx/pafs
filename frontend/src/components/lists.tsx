import { LayoutGrid, List, Play, Shuffle } from "lucide-react";
import { useCallback, useRef, useState, type ReactNode } from "react";
import { useLocation } from "wouter";
import { api, type PageFetcher } from "../api/client";
import type { Entity, Folder, Track } from "../api/types";
import { useCursorList, type CursorList } from "../hooks/useCursorList";
import { useListKeys } from "../hooks/useListKeys";
import { useIsMobile } from "../hooks/useMediaQuery";
import { number } from "../lib/format";
import { AZ, DATE, useListSort, type SortOption } from "../lib/sort";
import { useAppStore, type ViewMode } from "../stores/app";
import { usePlayerStore } from "../stores/player";
import { FolderGrid } from "./FolderGrid";
import { FolderRow, TrackRow, playFolder } from "./rows";
import { Empty, IconButton, Spinner } from "./ui";
import { VirtualList, type VirtualListHandle } from "./VirtualList";

export const rowHeight = (mobile: boolean) => (mobile ? 64 : 44);

/** How a list is sorted, with the choices it offers. */
export interface ListSortProps {
  value: string;
  options: SortOption[];
  onChange(v: string): void;
}

/** "a–z | date": small switch at the right of a list's header line. */
export function SortSwitch({ value, options, onChange }: ListSortProps) {
  return (
    <div className="no-scrollbar inline-flex max-w-full shrink-0 flex-nowrap overflow-x-auto rounded border border-line font-mono text-[11px]" role="group" aria-label="sort">
      {options.map(([v, label]) => (
        <button
          key={v}
          type="button"
          aria-pressed={value === v}
          onClick={() => onChange(v)}
          className={`shrink-0 whitespace-nowrap px-2 py-0.5 ${value === v ? "bg-elev text-fg" : "text-muted hover:text-fg"}`}
        >
          {label}
        </button>
      ))}
    </div>
  );
}

/** "list | covers": rows or the cover grid, remembered. */
export function ViewSwitch({ value, onChange }: { value?: ViewMode; onChange?(v: ViewMode): void } = {}) {
  const storeView = useAppStore((s) => s.viewMode);
  const storeSetView = useAppStore((s) => s.setViewMode);
  const view = value ?? storeView;
  const setView = onChange ?? storeSetView;
  return (
    <div className="inline-flex shrink-0 overflow-hidden rounded border border-line" role="group" aria-label="view">
      {([["list", List, "list"], ["grid", LayoutGrid, "covers"]] as const).map(([v, Icon, label]) => (
        <button
          key={v}
          type="button"
          aria-pressed={view === v}
          aria-label={label}
          title={label}
          onClick={() => setView(v)}
          className={`px-1.5 py-0.5 ${view === v ? "bg-elev text-fg" : "text-muted hover:text-fg"}`}
        >
          <Icon size={13} />
        </button>
      ))}
    </div>
  );
}

/**
 * Pages through a list and returns at most max items (a whole search result to play).
 */
export async function collect<T>(fetcher: PageFetcher<T>, max: number): Promise<T[]> {
  const out: T[] = [];
  const ctl = new AbortController();
  let cursor: string | null = null;
  do {
    const page = await fetcher(cursor, ctl.signal);
    out.push(...page.items);
    cursor = page.next;
  } while (cursor && out.length < max);
  return out.slice(0, max);
}

/** Plays (or shuffles) the tracks load() returns: the play buttons above a whole list. */
async function playAll(load: () => Promise<Track[]>, shuffle: boolean) {
  const notify = useAppStore.getState().notify;
  try {
    const tracks = await load();
    if (!tracks.length) return notify("no tracks");
    usePlayerStore.getState().playTracks(tracks, 0, shuffle ? true : undefined);
  } catch (e) {
    notify((e as Error).message);
  }
}

/** The line above a list: how many, the play buttons, the sort switch and (for folder lists) the view switch. */
function ListHeader({
  text,
  sort,
  view = false,
  viewMode,
  onViewModeChange,
  load,
}: {
  text: string | null;
  sort?: ListSortProps;
  view?: boolean;
  viewMode?: ViewMode;
  onViewModeChange?(v: ViewMode): void;
  load?: () => Promise<Track[]>;
}) {
  if (!text && !sort && !view) return null;
  return (
    <div className="no-scrollbar flex min-w-0 shrink-0 flex-nowrap items-center justify-between gap-x-2 overflow-x-auto px-4 pb-1.5 text-xs text-muted">
      <span className="shrink-0 whitespace-nowrap tabular-nums">{text}</span>
      <div className="flex shrink-0 flex-nowrap items-center gap-1.5">
        {load && text && (
          <span className="-my-1 flex shrink-0">
            <IconButton label="shuffle all" className="size-8" onClick={() => playAll(load, true)}>
              <Shuffle size={15} />
            </IconButton>
            <IconButton label="play all" className="size-8" onClick={() => playAll(load, false)}>
              <Play size={15} />
            </IconButton>
          </span>
        )}
        {sort && <SortSwitch {...sort} />}
        {view && <ViewSwitch value={viewMode} onChange={onViewModeChange} />}
      </div>
    </div>
  );
}

/** Loads the next page when the rendered range gets near the end of what is loaded. */
export function useAutoLoad<T>(list: CursorList<T>, offset = 0) {
  const { items, hasMore, loading, loadMore } = list;
  return useCallback(
    (last: number) => {
      if (hasMore && !loading && last - offset >= items.length - 40) loadMore();
    },
    [items.length, hasMore, loading, loadMore, offset],
  );
}

export function ListStatus({ list, empty }: { list: CursorList<unknown>; empty: ReactNode }) {
  if (list.error) return <Empty>error: {list.error}</Empty>;
  if (list.loading && !list.items.length) return <div className="flex justify-center py-10"><Spinner /></div>;
  if (!list.items.length) return <Empty>{empty}</Empty>;
  return null;
}

/** Plays track i of a list; loads the rest of the list first when it is not complete. */
export async function playFromList(list: CursorList<Track>, i: number, fetchAll?: () => Promise<Track[]>) {
  let tracks = list.items;
  if (list.hasMore && fetchAll) {
    try {
      const all = await fetchAll();
      const id = list.items[i]?.id;
      const j = all.findIndex((t) => t.id === id);
      if (j >= 0) {
        usePlayerStore.getState().playTracks(all, j);
        return;
      }
    } catch {
      /* fall back to what is loaded */
    }
  }
  tracks = list.items;
  usePlayerStore.getState().playTracks(tracks, i);
}

/** Virtual list of folders/releases with infinite scroll and commander keys. */
export function FolderList({
  listKey,
  fetcher,
  empty,
  showPath = false,
  trimSeries = false,
  header,
  contextLabel = null,
  sort,
  viewMode,
  onViewModeChange,
  onScrollTop,
  className = "",
  overlay,
  playAll: load,
}: {
  listKey: string;
  fetcher: PageFetcher<Folder>;
  empty: ReactNode;
  showPath?: boolean;
  trimSeries?: boolean;
  header?: ReactNode;
  contextLabel?: string | null;
  sort?: ListSortProps;
  viewMode?: ViewMode;
  onViewModeChange?(v: ViewMode): void;
  onScrollTop?(scrollTop: number): void;
  className?: string;
  overlay?: ReactNode;
  playAll?: () => Promise<Track[]>; // the tracks of the whole list, for play / shuffle all
}) {
  const list = useCursorList(listKey, fetcher);
  const mobile = useIsMobile();
  const storeView = useAppStore((s) => s.viewMode);
  const grid = (viewMode ?? storeView) === "grid";
  const [, navigate] = useLocation();
  const [sel, setSel] = useState(-1);
  const ref = useRef<VirtualListHandle>(null);
  const onRangeEnd = useAutoLoad(list);
  const open = useCallback((f: Folder) => navigate(`/f/${f.id}`), [navigate]);
  useListKeys({
    count: grid ? 0 : list.items.length, // the cover grid has no row keys
    selected: sel,
    setSelected: setSel,
    list: ref,
    onEnter: (i) => list.items[i] && open(list.items[i]),
    onKey: (k, i) => {
      const f = list.items[i];
      if (!f) return false;
      if (k === "a") playFolder(f, "enqueue");
      else if (k === "p") playFolder(f);
      else if (k === "f") useAppStore.getState().toggleFavorite("folders", f.id);
      else return false;
      return true;
    },
  });
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-x-hidden">
      {header}
      <ListHeader
        text={list.items.length > 0 ? `${number(list.total)}${list.total >= 10000 ? "+" : ""} entries` : null}
        sort={sort}
        view
        viewMode={viewMode}
        onViewModeChange={onViewModeChange}
        load={load}
      />
      <ListStatus list={list} empty={empty} />
      {list.items.length > 0 && (
        <div className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-x-hidden">
          {grid ? (
            <FolderGrid className={className} items={list.items} total={list.total} trimSeries={trimSeries} onOpen={open} onRangeEnd={onRangeEnd} onScrollTop={onScrollTop} scrollKey={listKey} />
          ) : (
            <VirtualList
              ref={ref}
              className={`min-h-0 flex-1 pb-4 ${className}`}
              count={list.total}
              rowHeight={rowHeight(mobile)}
              onRangeEnd={onRangeEnd}
              onScrollTop={onScrollTop}
              renderRow={(i) => <FolderRow f={list.items[i]} selected={i === sel} compact={mobile} showPath={showPath} trimSeries={trimSeries} contextLabel={contextLabel} onOpen={open} />}
              scrollKey={listKey}
            />
          )}
          {overlay}
        </div>
      )}
    </div>
  );
}

/** Virtual list of tracks (search results, favorites). */
export function TrackList({ listKey, fetcher, empty, fetchAll, sort, playAll: load }: {
  listKey: string;
  fetcher: PageFetcher<Track>;
  empty: ReactNode;
  fetchAll?: () => Promise<Track[]>;
  sort?: ListSortProps;
  playAll?: () => Promise<Track[]>; // the whole list, for play / shuffle all
}) {
  const list = useCursorList(listKey, fetcher);
  const mobile = useIsMobile();
  const [sel, setSel] = useState(-1);
  const ref = useRef<VirtualListHandle>(null);
  const onRangeEnd = useAutoLoad(list);
  const play = useCallback((i: number) => playFromList(list, i, fetchAll), [list, fetchAll]);
  useListKeys({
    count: list.items.length,
    selected: sel,
    setSelected: setSel,
    list: ref,
    onEnter: play,
    onKey: (k, i) => {
      const t = list.items[i];
      if (!t) return false;
      if (k === "a") usePlayerStore.getState().enqueue([t]);
      else if (k === "f") useAppStore.getState().toggleFavorite("tracks", t.id);
      else return false;
      return true;
    },
  });
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ListHeader text={list.items.length > 0 ? `${number(list.total)}${list.total >= 10000 ? "+" : ""} tracks` : null} sort={sort} load={load} />
      <ListStatus list={list} empty={empty} />
      {list.items.length > 0 && (
        <VirtualList
          ref={ref}
          className="min-h-0 flex-1 pb-4"
          count={list.total}
          rowHeight={rowHeight(mobile)}
          onRangeEnd={onRangeEnd}
          renderRow={(i) => <TrackRow t={list.items[i]} index={i} selected={i === sel} compact={mobile} showRelease onPlay={play} />}
          scrollKey={listKey}
        />
      )}
    </div>
  );
}

/** Artists or labels, A–Z; q narrows them to names containing it. */
export function EntityList({ kind, q = "", dense = false, activeId, favorites }: {
  kind: "artists" | "labels";
  q?: string;
  dense?: boolean;
  activeId?: number;
  /** the favorite artists instead, sorted by the favorites view */
  favorites?: { fetcher: PageFetcher<Entity>; sort: ListSortProps };
}) {
  // date: the newest release first
  const [own, setSort] = useListSort("entities", [AZ, DATE]);
  const sort = favorites ? favorites.sort.value : own;
  const fetcher = favorites ? favorites.fetcher : kind === "artists" ? api.artists(q, own) : api.labels(q, own);
  const list = useCursorList(`${favorites ? "fav-" : ""}${kind}:${sort}${q ? `?q=${q}` : ""}`, fetcher);
  const mobile = useIsMobile();
  const [, navigate] = useLocation();
  const onRangeEnd = useAutoLoad(list);
  const h = dense ? 34 : rowHeight(mobile);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ListHeader
        text={dense || !list.items.length ? null : `${number(list.total)} ${kind}`}
        sort={favorites ? favorites.sort : { value: own, options: [AZ, DATE], onChange: (v) => setSort(v as "name" | "date") }}
      />
      <ListStatus list={list} empty={favorites ? "no favorite artists yet (♥ on an artist)" : q ? `no matching ${kind}` : `no ${kind}`} />
      {list.items.length > 0 && (
        <VirtualList
          className="min-h-0 flex-1"
          count={list.total}
          rowHeight={h}
          onRangeEnd={onRangeEnd}
          renderRow={(i) => {
            const e: Entity | undefined = list.items[i];
            if (!e) return <div className="mx-2 my-1 h-[calc(100%-8px)] animate-pulse rounded bg-elev/60" />;
            return (
              <button
                type="button"
                onClick={() => navigate(`/${kind}/${e.id}`)}
                className={`mx-1 flex h-full w-[calc(100%-8px)] items-center gap-2 rounded-md px-3 text-left ${
                  activeId === e.id ? "bg-sel text-accent" : "hover:bg-elev"
                } ${dense ? "text-[13px]" : "text-sm"}`}
              >
                <span className="min-w-0 flex-1 truncate">{e.name}</span>
                {e.code && <span className="font-mono text-[10px] text-muted">{e.code}</span>}
                <span className="font-mono text-[11px] tabular-nums text-muted">{e.releases}</span>
              </button>
            );
          }}
        />
      )}
    </div>
  );
}
