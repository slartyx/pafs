import { Disc3, Filter, FolderTree, Play, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type BookSort, type BookStatus } from "../api/client";
import type { Book, BookSeries, BookSeriesList, Count } from "../api/types";
import { Thumb } from "../components/FolderGrid";
import { FolderList, SortSwitch } from "../components/lists";
import { EpisodeBadge, ReleaseName, useLongPress } from "../components/rows";
import { SeriesGenre } from "../components/SeriesGenre";
import { useIsMobile } from "../hooks/useMediaQuery";
import { bookLeft, bookPercent } from "../lib/books";
import { number } from "../lib/format";
import { useListSort, type SortOption } from "../lib/sort";
import { queueThumb, thumbKnown, thumbUrl } from "../lib/thumbs";
import { playBook } from "../player/resume";
import { useAppStore, type ViewMode } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";
import { PageTitle } from "./views";

// The audiobooks view in three tabs: started (the books the user is in the middle of), series (the
// series & authors as cover tiles, one opens its books) and all (the catalog with text, genre, status
// filter and the a–z jump). Music never shows up here, and audiobooks nowhere in the music views.

type Tab = "started" | "series" | "all";
const TABS: Tab[] = ["started", "series", "all"];

const bookFilterState = {
  tab: "" as Tab | "", // "" = the one stored in the browser
  series: "",
  seriesName: "",
  genre: "",
  text: "",
  jump: "",
  jumpEp: 0,
};

function storedTab(): Tab {
  if (bookFilterState.tab) return bookFilterState.tab;
  try {
    const t = localStorage.getItem("pafs.audiobooks.tab");
    if (t === "started" || t === "series" || t === "all") return t;
  } catch {
    /* blocked */
  }
  return "started";
}

/** Opens a series or author in /audiobooks (e.g. when clicked in FolderView). */
export function openAudiobookSeries(key: string, name = "") {
  bookFilterState.tab = "series";
  bookFilterState.series = key;
  bookFilterState.seriesName = name.toLowerCase();
  bookFilterState.genre = "";
  bookFilterState.text = "";
  bookFilterState.jump = "";
  bookFilterState.jumpEp = 0;
  try {
    localStorage.setItem("pafs.sort.audiobooks.status", "all");
  } catch {
    /* blocked */
  }
}

/** Filters /audiobooks by a specific genre (e.g. when clicked on the genre pill in FolderView). */
export function openAudiobookGenre(genre: string) {
  bookFilterState.tab = "all";
  bookFilterState.genre = genre;
  bookFilterState.text = "";
  bookFilterState.jump = "";
  bookFilterState.jumpEp = 0;
  try {
    localStorage.setItem("pafs.sort.audiobooks.status", "all");
  } catch {
    /* blocked */
  }
}

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}

function formatSeriesCount(finished: number, count: number): string {
  return finished > 0 ? `${number(finished)}/${number(count)}` : number(count);
}

// tiles of the started and series tabs: at least 150 px (two columns on a phone), like the cover grid
const TILES = "grid grid-cols-[repeat(auto-fill,minmax(150px,1fr))] gap-x-3 gap-y-4 px-4 pb-6 pt-3";

/** A thin progress line at the bottom of a cover. */
function CoverBar({ percent }: { percent: number }) {
  return (
    <div className="absolute inset-x-0 bottom-0 h-1.5 bg-black/50">
      <div className="h-full bg-accent" style={{ width: `${percent}%` }} />
    </div>
  );
}

/** One book in progress: the cover with the progress and [resume], below the name, time left and series. */
function StartedTile({ b }: { b: Book }) {
  const [, navigate] = useLocation();
  const openSheet = useAppStore((s) => s.openSheet);
  // the store follows the player while it plays; the row from the server has the track number
  const live = useAudiobooks((s) => s.progress.get(b.id));
  const p = live ?? b.progress;
  const percent = bookPercent(b, p);
  const trackIndex = p.trackIndex ?? (p.trackId === b.progress.trackId ? b.progress.trackIndex : undefined);
  const press = useLongPress(() => openSheet({ kind: "folder", folder: b }));
  return (
    <div
      role="gridcell"
      onClick={() => !press.swallow() && navigate(`/f/${b.id}`)}
      {...press.handlers}
      className="group min-w-0 cursor-pointer select-none"
    >
      <div className="relative aspect-square overflow-hidden rounded-lg border border-line bg-panel group-hover:border-accent/60">
        <Thumb f={b} />
        <button
          type="button"
          aria-label="resume"
          title="resume"
          onClick={(e) => {
            e.stopPropagation();
            playBook(b, "resume");
          }}
          className="absolute bottom-3 right-2 flex size-10 items-center justify-center rounded-full bg-accent text-accent-fg shadow-lg hover:brightness-110"
        >
          <Play size={18} fill="currentColor" />
        </button>
        <CoverBar percent={percent} />
      </div>
      <div className="mt-1.5 line-clamp-2 break-all font-mono text-[11.5px] leading-[1.3]" title={b.name}>
        <EpisodeBadge episode={b.episode} />
        <ReleaseName name={b.name} episode={b.episode} />
      </div>
      <div className="mt-0.5 truncate font-mono text-[10.5px] tabular-nums text-muted">
        <span className="text-accent">{percent}%</span> · {bookLeft(b, p)}
        {trackIndex ? ` · ${trackIndex}/${b.relTracks}` : ""}
      </div>
      {b.series && <div className="truncate font-mono text-[10.5px] text-accent/80">{b.series}</div>}
    </div>
  );
}

/** The started tab: the books in progress, last listened first. */
function StartedGrid({ books }: { books: Book[] | null }) {
  if (books === null) return null;
  if (books.length === 0) {
    return <p className="px-4 py-6 font-mono text-xs text-muted">nothing started yet – pick a book under series or all</p>;
  }
  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className={TILES} role="grid" aria-label="started audiobooks">
        {books.map((b) => (
          <StartedTile key={b.id} b={b} />
        ))}
      </div>
    </div>
  );
}

const STATUS: SortOption<BookStatus>[] = [["all", "all"], ["progress", "in progress"], ["unplayed", "unplayed"], ["finished", "finished"]];
const SORTS: SortOption<BookSort>[] = [["name", "name"], ["added", "recently added"], ["duration", "duration"], ["year", "year"]];
type SeriesSort = "count" | "name";
const SERIES_SORTS: SortOption<SeriesSort>[] = [["count", "count"], ["name", "a–z"]];
const seriesCollator = new Intl.Collator("de", { numeric: true, sensitivity: "base" });

/** True once the element came near the visible area (stays true): covers further down wait in no queue. */
function useNear<T extends Element>() {
  const ref = useRef<T>(null);
  const [near, setNear] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el || near) return;
    const io = new IntersectionObserver((e) => e.some((x) => x.isIntersecting) && setNear(true), { rootMargin: "400px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [near]);
  return [ref, near] as const;
}

/** Representative release cover for a series or author, falling back across candidate releases. */
function SeriesThumb({ s, near }: { s: BookSeries; near: boolean }) {
  const cands = useMemo(
    () => (s.coverIds?.length ? s.coverIds : s.coverId ? [s.coverId] : []),
    [s.coverId, s.coverIds],
  );
  const [src, setSrc] = useState<string | null>(() => {
    if (s.cover === "known" && s.coverId) return thumbUrl(s.coverId);
    for (const id of cands) {
      const k = thumbKnown(id, "try");
      if (k === true) return thumbUrl(id);
      if (k === null) break;
    }
    return null;
  });

  useEffect(() => {
    if (s.cover === "none" || cands.length === 0) {
      setSrc(null);
      return;
    }
    if (s.cover === "known" && s.coverId) {
      setSrc(thumbUrl(s.coverId));
      return;
    }
    if (!near) return;
    let cancelled = false;
    let cancelCurrent: (() => void) | null = null;
    const tryFrom = (idx: number) => {
      if (cancelled) return;
      if (idx >= cands.length) {
        setSrc(null);
        return;
      }
      const id = cands[idx];
      const k = thumbKnown(id, "try");
      if (k === true) {
        setSrc(thumbUrl(id));
        return;
      }
      if (k === false) {
        tryFrom(idx + 1);
        return;
      }
      cancelCurrent = queueThumb(id, (ok) => {
        if (cancelled) return;
        if (ok) setSrc(thumbUrl(id));
        else tryFrom(idx + 1);
      });
    };
    tryFrom(0);
    return () => {
      cancelled = true;
      cancelCurrent?.();
    };
  }, [s.key, s.cover, s.coverId, cands, near]);

  if (src) {
    return <img src={src} alt="" loading="lazy" draggable={false} className="size-full object-cover" />;
  }
  return (
    <div className="flex size-full items-center justify-center bg-elev text-muted">
      <Disc3 size={40} strokeWidth={1.2} className="text-accent/60" />
    </div>
  );
}

/** One series or author: the cover with the number of books and the finished share, below the name. */
function SeriesCard({ s, onOpen }: { s: BookSeries; onOpen(): void }) {
  const percent = s.count > 0 ? Math.round((s.finished / s.count) * 100) : 0;
  const [ref, near] = useNear<HTMLButtonElement>();
  return (
    <button ref={ref} type="button" onClick={onOpen} title={`${s.name} (${formatSeriesCount(s.finished, s.count)})`} className="group flex min-w-0 flex-col text-left select-none">
      <div className="relative aspect-square w-full overflow-hidden rounded-lg border border-line bg-panel group-hover:border-accent/60">
        <SeriesThumb s={s} near={near} />
        <span className="absolute right-1.5 top-1.5 rounded bg-black/75 px-1.5 py-0.5 font-mono text-[11px] leading-none tabular-nums text-white/90">
          {number(s.count)}
        </span>
        {s.finished > 0 && <CoverBar percent={percent} />}
      </div>
      <div className="mt-1.5 line-clamp-2 w-full break-words font-mono text-[12px] leading-[1.3] group-hover:text-accent">{s.name}</div>
      <div className="font-mono text-[10.5px] tabular-nums text-muted">
        {s.finished > 0 ? `${number(s.finished)}/${number(s.count)} finished` : `${number(s.count)} books`}
      </div>
    </button>
  );
}

/** The series tab: all series & authors (> 3 books) as cover tiles, filtered by name, by count or a–z. */
function SeriesGrid({ data, onOpen }: { data: BookSeriesList | null; onOpen(key: string, name: string): void }) {
  const [seriesSort, setSeriesSort] = useListSort("audiobooks.series", SERIES_SORTS);
  const [filter, setFilter] = useState("");
  const items = useMemo(() => {
    if (!data) return [];
    const f = filter.trim().toLowerCase();
    const list = f ? data.items.filter((s) => s.name.toLowerCase().includes(f)) : data.items;
    return seriesSort === "name" ? list.slice().sort((a, b) => seriesCollator.compare(a.name, b.name)) : list;
  }, [data, seriesSort, filter]);
  if (!data) return null;
  const single: BookSeries = { key: "_single", name: "single / other", count: data.singleCount, finished: data.singleFinished, cover: "none" };
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-w-0 shrink-0 flex-wrap items-center gap-2 px-4 pt-2">
        <div className="relative min-w-40 flex-1 md:max-w-xs">
          <Filter size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted" />
          <input
            type="text"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") setFilter("");
              e.stopPropagation();
            }}
            placeholder="filter series…"
            aria-label="filter series"
            spellCheck={false}
            autoComplete="off"
            className="h-8 w-full rounded-md border border-line bg-elev pl-7 pr-7 text-xs outline-none placeholder:text-muted focus:border-accent md:h-7"
          />
          {filter && (
            <button type="button" aria-label="clear filter" onClick={() => setFilter("")} className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-muted hover:text-fg">
              <X size={12} />
            </button>
          )}
        </div>
        <SortSwitch value={seriesSort} options={SERIES_SORTS} onChange={(v) => setSeriesSort(v as SeriesSort)} />
        <span className="font-mono text-[11px] tabular-nums text-muted">
          {number(data.items.length)} series · {number(data.finished)}/{number(data.total)} finished
        </span>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className={TILES} role="group" aria-label="series">
          {items.map((s) => (
            <SeriesCard key={s.key} s={s} onOpen={() => onOpen(s.key, s.name)} />
          ))}
          {!filter.trim() && data.singleCount > 0 && <SeriesCard s={single} onOpen={() => onOpen(single.key, single.name)} />}
        </div>
        {items.length === 0 && filter.trim() && <p className="px-4 font-mono text-xs text-muted">no series match</p>}
      </div>
    </div>
  );
}

/** Status line for the currently selected series/author, with a [play next] / [resume] button and [×] clear button. */
function SeriesStatusBar({
  seriesKey,
  name,
  finished,
  count,
  q,
  sort,
  onClear,
  onResolvedMeta,
}: {
  seriesKey: string;
  name: string;
  finished: number;
  count: number;
  q: string;
  sort: BookSort;
  onClear(): void;
  onResolvedMeta?(meta: { key: string; name: string; count: number; finished: number }): void;
}) {
  const progress = useAudiobooks((s) => s.progress);
  const rev = useAudiobooks((s) => s.rev);
  const notify = useAppStore((s) => s.notify);
  const [nextBook, setNextBook] = useState<{ id: number; name: string; inProgress: boolean } | null>(null);
  const [fallbackMeta, setFallbackMeta] = useState<{ name: string; count: number; finished: number } | null>(null);

  useEffect(() => {
    const ctl = new AbortController();
    api
      .audiobooks({ series: seriesKey, status: "all", q, sort })(null, ctl.signal)
      .then((page) => {
        if (ctl.signal.aborted) return;
        const pMap = useAudiobooks.getState().progress;
        const finCount = page.items.filter((f) => pMap.get(f.id)?.finished).length;
        const totCount = page.total ?? page.items.length;
        const resolvedName = name || page.items[0]?.series || seriesKey;
        setFallbackMeta({ name: resolvedName, count: totCount, finished: finCount });
        onResolvedMeta?.({ key: seriesKey, name: resolvedName, count: totCount, finished: finCount });

        const first = page.items.find((f) => !pMap.get(f.id)?.finished);
        if (!first) {
          setNextBook(null);
          return;
        }
        const st = pMap.get(first.id);
        setNextBook({ id: first.id, name: first.name, inProgress: Boolean(st && !st.finished && st.elapsedMs > 0) });
      })
      .catch(() => {});
    return () => ctl.abort();
  }, [seriesKey, name, finished, count, q, sort, rev]); // eslint-disable-line react-hooks/exhaustive-deps

  const effName = name || fallbackMeta?.name || seriesKey;
  const effCount = count > 0 ? count : (fallbackMeta?.count ?? 0);
  const effFinished = count > 0 ? finished : (fallbackMeta?.finished ?? 0);
  const pct = effCount > 0 ? Math.round((effFinished / effCount) * 100) : 0;
  const liveInProgress = nextBook ? Boolean(progress.get(nextBook.id) && !progress.get(nextBook.id)?.finished && (progress.get(nextBook.id)?.elapsedMs ?? 0) > 0) : false;
  const isResume = nextBook?.inProgress || liveInProgress;

  const handlePlayNext = async () => {
    if (nextBook) {
      playBook({ id: nextBook.id }, isResume ? "resume" : "start");
      return;
    }
    try {
      const page = await api.audiobooks({ series: seriesKey, status: "all", q, sort })(null, new AbortController().signal);
      const pMap = useAudiobooks.getState().progress;
      const first = page.items.find((f) => !pMap.get(f.id)?.finished);
      if (!first) return notify("all audiobooks in this series are finished");
      const st = pMap.get(first.id);
      playBook(first, st && !st.finished && st.elapsedMs > 0 ? "resume" : "start");
    } catch {
      notify("could not load series");
    }
  };

  return (
    <div className="flex min-w-0 shrink-0 items-center justify-between gap-2 border-b border-line bg-elev/40 px-4 py-1.5 font-mono text-xs">
      <div className="flex min-w-0 flex-1 items-center gap-3">
        <div className="min-w-0 truncate">
          <span className="font-semibold text-accent">{effName}</span>
          {effCount > 0 && (
            <span className="text-muted">
              {" "}
              — {number(effFinished)} / {number(effCount)} finished ({pct}%)
            </span>
          )}
        </div>
        <SeriesGenre seriesKey={seriesKey} className="hidden shrink-0 sm:inline-flex" />
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        {effFinished < effCount && (
          <button
            type="button"
            onClick={handlePlayNext}
            className="shrink-0 rounded px-1.5 py-0.5 font-mono text-xs text-accent hover:bg-accent/15"
          >
            {isResume ? "[resume]" : "[play next]"}
          </button>
        )}
        <button
          type="button"
          onClick={onClear}
          title="clear series filter"
          className="shrink-0 rounded px-1.5 py-0.5 font-mono text-xs text-muted hover:bg-elev hover:text-accent"
        >
          [×]
        </button>
      </div>
    </div>
  );
}

const LETTERS = ["#", ..."abcdefghijklmnopqrstuvwxyz".split("")];

function buildEpisodeMarks(maxEp: number): number[] {
  const step = maxEp >= 100 ? 50 : 25;
  const out = [1];
  for (let n = step; n <= maxEp; n += step) {
    out.push(n);
  }
  return out;
}

/** One entry of the jump navigation: a letter or an episode mark, with the number of books when known. */
type JumpItem = { value: string; label: string; count?: number };

/** The entry before the active one (for "↑ earlier"); null when the list already starts at the top. */
function prevJumpItem(items: JumpItem[], active: string): JumpItem | null {
  const i = items.findIndex((it) => it.value === active);
  if (i <= 0) return null;
  return items[i - 1];
}

export function AudiobooksView() {
  const libraries = useAudiobooks((s) => s.libraries);
  const rev = useAudiobooks((s) => s.rev);
  const genreRev = useAudiobooks((s) => s.genreRev);
  const mobile = useIsMobile();
  const [mobileScrolled, setMobileScrolled] = useState(false);
  const desktopView = useAppStore((s) => s.viewMode);
  const setDesktopView = useAppStore((s) => s.setViewMode);
  const [mobileView, setMobileViewState] = useState<ViewMode>(() => {
    try {
      const saved = localStorage.getItem("pafs.audiobooks.mobileView");
      if (saved === "list" || saved === "grid") return saved;
    } catch {
      /* blocked */
    }
    return "grid"; // covers: the rows are small on a phone
  });
  const setMobileView = (v: ViewMode) => {
    setMobileViewState(v);
    try {
      localStorage.setItem("pafs.audiobooks.mobileView", v);
    } catch {
      /* blocked */
    }
  };
  const entriesView = mobile ? mobileView : desktopView;
  const setEntriesView = mobile ? setMobileView : setDesktopView;

  const [tab, setTabState] = useState<Tab>(storedTab);
  const [started, setStarted] = useState<Book[] | null>(null);
  const [seriesData, setSeriesData] = useState<BookSeriesList | null>(null);
  const [genres, setGenres] = useState<Count[]>([]);
  const [pickedSeries, setSeriesState] = useState(() => bookFilterState.series);
  const series = tab === "series" ? pickedSeries : ""; // the books of a series: only in the series tab
  const [genre, setGenreState] = useState(() => bookFilterState.genre);
  const [smallSeriesMeta, setSmallSeriesMeta] = useState<{ key: string; name: string; count: number; finished: number } | null>(() =>
    bookFilterState.series && bookFilterState.seriesName
      ? { key: bookFilterState.series, name: bookFilterState.seriesName, count: 0, finished: 0 }
      : null,
  );
  const [status, setStatus] = useListSort("audiobooks.status", STATUS);
  const [sort, setSortState] = useListSort("audiobooks", SORTS);
  const [jump, setJumpState] = useState(() => bookFilterState.jump);
  const [jumpEp, setJumpEpState] = useState(() => bookFilterState.jumpEp);
  const [text, setTextState] = useState(() => bookFilterState.text);
  const q = useDebounced(text.trim(), 250);

  const setJump = (next: string | ((prev: string) => string)) => {
    setJumpState((prev) => {
      const v = typeof next === "function" ? next(prev) : next;
      bookFilterState.jump = v;
      return v;
    });
  };

  const setJumpEp = (next: number | ((prev: number) => number)) => {
    setJumpEpState((prev) => {
      const v = typeof next === "function" ? next(prev) : next;
      bookFilterState.jumpEp = v;
      return v;
    });
  };

  const setText = (next: string) => {
    bookFilterState.text = next;
    setTextState(next);
  };

  const setGenre = (next: string) => {
    bookFilterState.genre = next;
    setGenreState(next);
    setJump("");
    setJumpEp(0);
  };

  const setSeries = (next: string) => {
    bookFilterState.series = next;
    if (!next) bookFilterState.seriesName = "";
    setSeriesState(next);
    if (!next) setSmallSeriesMeta(null);
    setJump("");
    setJumpEp(0);
  };

  const setSort = (next: BookSort) => {
    setSortState(next);
    setJump("");
    setJumpEp(0);
  };

  /** Switches the tab; the series tab chosen again goes back from a series to all series. */
  const selectTab = (next: Tab) => {
    if (next === tab && next === "series" && pickedSeries) setSeries("");
    bookFilterState.tab = next;
    setTabState(next);
    setMobileScrolled(false);
    try {
      localStorage.setItem("pafs.audiobooks.tab", next);
    } catch {
      /* blocked */
    }
  };

  // the started books: for the tab and its count, again when a book is started, finished or reset
  useEffect(() => {
    let alive = true;
    api.continueListening().then(
      (b) => alive && setStarted(b),
      () => alive && setStarted([]),
    );
    return () => {
      alive = false;
    };
  }, [rev]);

  useEffect(() => {
    let alive = true;
    api.audiobookSeries().then(
      (d) => alive && setSeriesData(d),
      () => {},
    );
    api.audiobookGenres().then(
      (g) => alive && setGenres(g),
      () => {},
    );
    return () => {
      alive = false;
    };
  }, [libraries, rev, genreRev]);

  // how many books start with each letter (greys out / hides empty letters in the jump navigation)
  const [letterCounts, setLetterCounts] = useState<Map<string, number> | null>(null);
  const indexRev = status === "all" ? 0 : rev;
  useEffect(() => {
    const ctl = new AbortController();
    api.audiobookIndex({ series, status, genre, q }, ctl.signal).then(
      (ix) => setLetterCounts(new Map(ix.letters.map((l) => [l.name, l.count]))),
      () => {},
    );
    return () => ctl.abort();
  }, [series, status, genre, q, indexRev]);

  const activeSeries = useMemo(() => {
    if (!series) return null;
    if (series === "_single" && seriesData) {
      return { key: "_single", name: "single / other", count: seriesData.singleCount, finished: seriesData.singleFinished, maxEpisode: 0 };
    }
    const found = seriesData?.items.find((s) => s.key === series);
    if (found) return found;
    if (smallSeriesMeta && smallSeriesMeta.key === series) {
      return { ...smallSeriesMeta, maxEpisode: 0 };
    }
    return { key: series, name: bookFilterState.seriesName || series, count: 0, finished: 0, maxEpisode: 0 };
  }, [series, seriesData, smallSeriesMeta]);

  const useEpisodeJump = Boolean(activeSeries && activeSeries.count > 40 && (activeSeries.maxEpisode ?? 0) >= 20 && sort === "name");
  const showLetterJump = Boolean(sort === "name" && !useEpisodeJump && (!activeSeries || activeSeries.count > 40));
  const episodeMarks = useMemo(
    () => (useEpisodeJump && activeSeries?.maxEpisode ? buildEpisodeMarks(activeSeries.maxEpisode) : []),
    [useEpisodeJump, activeSeries?.maxEpisode],
  );

  const handleLetterJump = (ch: string, toggleIfSame = true) => {
    if (ch === "#") {
      setJump("");
      return;
    }
    setJump((prev) => (toggleIfSame && prev === ch ? "" : ch));
  };

  const handleEpisodeJump = (ep: number, toggleIfSame = true) => {
    if (ep <= 1) {
      setJumpEp(0);
      return;
    }
    setJumpEp((prev) => (toggleIfSame && prev === ep ? 0 : ep));
  };

  const scrubItems = useMemo<JumpItem[]>(() => {
    if (useEpisodeJump) {
      return episodeMarks.map((ep) => ({ value: String(ep), label: `#${ep}` }));
    }
    if (showLetterJump) {
      // empty letters are left out ("#" stays: it is the way back to the top)
      if (!letterCounts) return LETTERS.map((ch) => ({ value: ch, label: ch }));
      return LETTERS.filter((ch) => ch === "#" || (letterCounts.get(ch) ?? 0) > 0).map((ch) => ({
        value: ch,
        label: ch,
        count: letterCounts.get(ch) ?? 0,
      }));
    }
    return [];
  }, [useEpisodeJump, episodeMarks, showLetterJump, letterCounts]);

  const activeJumpValue = useEpisodeJump ? (jumpEp > 1 ? String(jumpEp) : "1") : jump || "#";
  const prevJump = useEpisodeJump || showLetterJump ? prevJumpItem(scrubItems, activeJumpValue) : null;
  const selectJump = (val: string, toggleIfSame: boolean) => {
    if (useEpisodeJump) handleEpisodeJump(Number(val), toggleIfSame);
    else handleLetterJump(val, toggleIfSame);
  };

  const fetcher = useMemo(
    () => api.audiobooks({ series, status, genre, q, sort, jump: showLetterJump ? jump : "", jumpEp: useEpisodeJump ? jumpEp : 0 }),
    [series, status, genre, q, sort, showLetterJump, jump, useEpisodeJump, jumpEp],
  );
  // a list filtered by status changes when a book is started or finished
  const listKey = `audiobooks:${series}:${genre}:${sort}:${status}:${status === "all" ? "" : rev}:g${genreRev}:${q}:${showLetterJump ? jump : ""}:${useEpisodeJump ? jumpEp : 0}`;
  useEffect(() => {
    setMobileScrolled(false);
  }, [listKey]);
  const total = libraries.reduce((n, l) => n + l.releases, 0);
  const trimSeries = series !== "" && series !== "_single";
  const collapsed = mobile && mobileScrolled;

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-x-hidden">
      {!collapsed && (
        <PageTitle
          sub={
            <span className="flex flex-wrap items-center gap-x-3">
              <span>{number(total)} audiobooks</span>
              {libraries.map((l) =>
                l.rootFolderId ? (
                  <Link key={l.id} href={`/f/${l.rootFolderId}`} className="inline-flex items-center gap-1 font-mono hover:text-accent" title="browse the dirs">
                    <FolderTree size={11} /> {l.name}/
                  </Link>
                ) : null,
              )}
            </span>
          }
        >
          audiobooks
        </PageTitle>
      )}
      {libraries.length === 0 ? (
        <p className="px-4 text-sm text-muted">no audiobook library yet – set a library's kind to audiobooks in settings</p>
      ) : (
        <>
          <div role="tablist" aria-label="audiobooks" className="flex min-w-0 shrink-0 border-b border-line px-2 md:px-4">
            {TABS.map((t) => {
              const n = t === "started" ? started?.length : t === "series" ? seriesData?.items.length : total;
              const on = tab === t;
              return (
                <button
                  key={t}
                  type="button"
                  role="tab"
                  aria-selected={on}
                  onClick={() => selectTab(t)}
                  className={`-mb-px min-w-0 flex-1 truncate border-b-2 px-3 py-2.5 font-mono text-sm transition-colors md:flex-none md:py-2 ${
                    on ? "border-accent font-semibold text-accent" : "border-transparent text-muted hover:text-fg"
                  }`}
                >
                  {t}
                  {n !== undefined && <span className="ml-1.5 text-[11px] font-normal tabular-nums opacity-70">{number(n)}</span>}
                </button>
              );
            })}
          </div>
          {tab === "started" ? (
            <StartedGrid books={started} />
          ) : tab === "series" && !pickedSeries ? (
            <SeriesGrid
              data={seriesData}
              onOpen={(key, name) => {
                bookFilterState.seriesName = name.toLowerCase();
                setSeries(key);
              }}
            />
          ) : (
          <>
          {collapsed ? (
            <div className="flex min-w-0 shrink-0 items-center justify-between gap-2 border-b border-line bg-bg/95 px-4 py-1.5 backdrop-blur-xs">
              <div className="no-scrollbar flex min-w-0 flex-1 items-center gap-1.5 overflow-x-auto font-mono text-[11px]">
                <span className="shrink-0 font-semibold text-fg">audiobooks</span>
                {activeSeries && (
                  <span className="shrink-0 rounded bg-accent/15 px-1.5 py-0.5 text-accent">
                    {activeSeries.name.toLowerCase()}
                  </span>
                )}
                {genre && (
                  <span className="shrink-0 rounded bg-accent/15 px-1.5 py-0.5 text-accent">
                    {genre.toLowerCase()}
                  </span>
                )}
                {status !== "all" && (
                  <span className="shrink-0 rounded bg-elev px-1.5 py-0.5 text-muted">
                    {status}
                  </span>
                )}
                {(jump || jumpEp > 1) && (
                  <span className="shrink-0 rounded bg-accent/15 px-1.5 py-0.5 text-accent">
                    {useEpisodeJump ? `#${jumpEp}` : jump}
                  </span>
                )}
                {q && (
                  <span className="shrink-0 rounded bg-elev px-1.5 py-0.5 text-muted">
                    “{q}”
                  </span>
                )}
              </div>
              <button
                type="button"
                onClick={() => setMobileScrolled(false)}
                className=" inline-flex shrink-0 items-center gap-1 rounded border border-line bg-elev px-2 py-0.5 font-mono text-[11px] text-accent hover:border-accent"
              >
                <Filter size={11} />
                filter / a–z ▾
              </button>
            </div>
          ) : (
            <div className="min-w-0 max-w-full shrink-0 overflow-hidden bg-bg/95">
              <div className="flex min-w-0 flex-col gap-1.5 px-4 pb-1.5 pt-1.5 md:flex-row md:flex-wrap md:items-center md:gap-2 md:pb-2 md:pt-2">
                <div className="flex min-w-0 items-center gap-1.5 md:contents">
                  <div className="relative min-w-0 flex-1 md:min-w-36 md:max-w-xs">
                    <Filter size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted" />
                    <input
                      type="text"
                      value={text}
                      onChange={(e) => setText(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Escape") setText("");
                        e.stopPropagation(); // keep the list shortcuts out of the input
                      }}
                      placeholder="filter audiobooks or genre…"
                      aria-label="filter audiobooks"
                      spellCheck={false}
                      autoComplete="off"
                      className="h-7 w-full rounded-md border border-line bg-elev pl-7 pr-7 text-xs outline-none placeholder:text-muted focus:border-accent"
                    />
                    {text && (
                      <button type="button" aria-label="clear filter" onClick={() => setText("")} className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-muted hover:text-fg">
                        <X size={12} />
                      </button>
                    )}
                  </div>
                  {(genres.length > 0 || genre) && (
                    <div className="flex shrink-0 items-center gap-1 md:order-3">
                      <select
                        aria-label="filter by genre"
                        value={genre}
                        onChange={(e) => setGenre(e.target.value)}
                        className={`h-7 max-w-36 truncate rounded border px-2 font-mono text-[11px] outline-none transition-colors md:h-6 md:max-w-44 ${
                          genre
                            ? "border-accent bg-accent/15 font-semibold text-accent"
                            : "border-line bg-elev text-muted hover:text-fg focus:border-accent"
                        }`}
                      >
                        <option value="">all genres</option>
                        {genre && !genres.some((g) => g.name.toLowerCase() === genre.toLowerCase()) && (
                          <option value={genre}>{genre.toLowerCase()}</option>
                        )}
                        {genres.map((g) => (
                          <option key={g.name} value={g.name}>
                            {g.name.toLowerCase()} ({number(g.count)})
                          </option>
                        ))}
                      </select>
                      {genre && (
                        <button
                          type="button"
                          onClick={() => setGenre("")}
                          title="clear genre filter"
                          className="shrink-0 rounded px-1.5 py-0.5 font-mono text-xs text-accent hover:bg-accent/15"
                        >
                          [×]
                        </button>
                      )}
                    </div>
                  )}
                </div>
                <div className="no-scrollbar flex min-w-0 max-w-full flex-nowrap items-center overflow-x-auto md:order-2">
                  <SortSwitch value={status} options={STATUS} onChange={(v) => setStatus(v as BookStatus)} />
                </div>
              </div>
              {showLetterJump && (
                <div
                  className="no-scrollbar flex min-w-0 flex-nowrap items-center gap-0.5 overflow-x-auto border-b border-line/60 px-4 pb-1.5 font-mono text-[11px]"
                  role="group"
                  aria-label="jump to letter"
                >
                  {LETTERS.map((ch) => {
                    const on = (ch === "#" && jump === "") || jump === ch;
                    const n = letterCounts?.get(ch);
                    const empty = ch !== "#" && letterCounts !== null && !n;
                    return (
                      <button
                        key={ch}
                        type="button"
                        aria-pressed={on}
                        disabled={empty}
                        title={n !== undefined ? `${ch} · ${number(n)}` : undefined}
                        onClick={() => handleLetterJump(ch, true)}
                        className={`shrink-0 rounded px-1.5 py-0.5 transition-colors disabled:cursor-default disabled:opacity-30 ${
                          on ? "bg-accent/20 font-semibold text-accent" : "text-muted enabled:hover:bg-elev enabled:hover:text-fg"
                        }`}
                      >
                        {ch}
                      </button>
                    );
                  })}
                  {jump && prevJump && (
                    <button
                      type="button"
                      onClick={() => selectJump(prevJump.value, false)}
                      title="show the entries before"
                      className="ml-1 shrink-0 rounded px-1.5 py-0.5 text-muted hover:bg-elev hover:text-fg"
                    >
                      [↑ {prevJump.value === "#" ? "top" : prevJump.label}]
                    </button>
                  )}
                  {jump && (
                    <button
                      type="button"
                      onClick={() => setJump("")}
                      className="ml-1 shrink-0 rounded px-1.5 py-0.5 text-accent hover:bg-accent/15"
                    >
                      [×]
                    </button>
                  )}
                </div>
              )}
              {useEpisodeJump && episodeMarks.length > 1 && (
                <div
                  className="no-scrollbar flex min-w-0 flex-nowrap items-center gap-1 overflow-x-auto border-b border-line/60 px-4 pb-1.5 font-mono text-[11px]"
                  role="group"
                  aria-label="jump to episode"
                >
                  <span className="mr-1 shrink-0 text-muted">jump:</span>
                  {episodeMarks.map((ep) => {
                    const on = (ep === 1 && jumpEp === 0) || jumpEp === ep;
                    return (
                      <button
                        key={ep}
                        type="button"
                        aria-pressed={on}
                        onClick={() => handleEpisodeJump(ep, true)}
                        className={`shrink-0 rounded border px-1.5 py-0.5 tabular-nums transition-colors ${
                          on ? "border-accent bg-accent/15 font-semibold text-accent" : "border-line bg-elev text-muted hover:text-fg"
                        }`}
                      >
                        #{ep}
                      </button>
                    );
                  })}
                  {jumpEp > 1 && prevJump && (
                    <button
                      type="button"
                      onClick={() => selectJump(prevJump.value, false)}
                      title="show the entries before"
                      className="ml-0.5 shrink-0 rounded px-1.5 py-0.5 text-muted hover:bg-elev hover:text-fg"
                    >
                      [↑ {prevJump.value === "1" ? "top" : prevJump.label}]
                    </button>
                  )}
                  {jumpEp > 1 && (
                    <button
                      type="button"
                      onClick={() => setJumpEp(0)}
                      className="ml-0.5 shrink-0 rounded px-1.5 py-0.5 text-accent hover:bg-accent/15"
                    >
                      [×]
                    </button>
                  )}
                </div>
              )}
              {activeSeries && (
                <SeriesStatusBar
                  seriesKey={activeSeries.key}
                  name={activeSeries.name}
                  finished={activeSeries.finished}
                  count={activeSeries.count}
                  q={q}
                  sort={sort}
                  onClear={() => setSeries("")}
                  onResolvedMeta={(meta) => {
                    if (!seriesData?.items.some((s) => s.key === meta.key)) {
                      setSmallSeriesMeta((prev) =>
                        prev && prev.key === meta.key && prev.name === meta.name && prev.count === meta.count && prev.finished === meta.finished
                          ? prev
                          : meta,
                      );
                    }
                  }}
                />
              )}
            </div>
          )}
          <div className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-x-hidden">
            <FolderList
              key={listKey}
              listKey={listKey}
              fetcher={fetcher}
              empty="no audiobooks match"
              trimSeries={trimSeries}
              viewMode={entriesView}
              onViewModeChange={setEntriesView}
              onScrollTop={mobile ? (top) => setMobileScrolled((prev) => (top > 48 ? true : top <= 6 ? false : prev)) : undefined}
              sort={{ value: sort, options: SORTS, onChange: (v) => setSort(v as BookSort) }}
            />
          </div>
          </>
          )}
        </>
      )}
    </div>
  );
}
