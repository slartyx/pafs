import { ArrowDownWideNarrow, ArrowUp, ChevronRight, Disc3, Download, ImageDown, ListEnd, ListPlus, Play, Shuffle, Tag } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation } from "wouter";
import { api } from "../api/client";
import { SimilarButton } from "./AiViews";
import type { Count, Folder, FolderDetail } from "../api/types";
import { FolderGrid } from "../components/FolderGrid";
import { NfoButton } from "../components/NfoViewer";
import { CoverViewer } from "../components/CoverViewer";
import { LabelInfo, LabelLogo, ReleaseInfo } from "../components/ReleaseInfo";
import { ViewSwitch, playFromList, rowHeight } from "../components/lists";
import { FolderRow, ReleaseName, TrackRow, playFolder } from "../components/rows";
import { Badge, Empty, FavButton, IconButton, Spinner } from "../components/ui";
import { VirtualList, type VirtualListHandle } from "../components/VirtualList";
import { useCoverState } from "../hooks/useCover";
import { useCursorList } from "../hooks/useCursorList";
import { useListKeys } from "../hooks/useListKeys";
import { useIsDesktop, useIsMobile } from "../hooks/useMediaQuery";
import { bytes, duration, folderBadge, hours, labelFolderName, number } from "../lib/format";
import { mayDownload, startDownload } from "../lib/download";
import { bookLeft, bookPercent, textBar } from "../lib/books";
import { thumbUrl } from "../lib/thumbs";
import { playBook } from "../player/resume";
import { SeriesGenre } from "../components/SeriesGenre";
import { useAppStore } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";
import { usePlayerStore } from "../stores/player";
import { openAudiobookGenre, openAudiobookSeries } from "./AudiobooksView";

type Sort = "name" | "date";

// the genre chip picked per dir in this session: back from a release, the dir shows the same list
const genreOf = new Map<number, string | null>();

function readSort(): Sort {
  try {
    return localStorage.getItem("pafs.sort") === "date" ? "date" : "name";
  } catch {
    return "name";
  }
}

/**
 * The commander: subfolders first, then the tracks of this folder (a release includes its
 * CD1/CD2 folders), all in one virtual list. Subfolders and tracks load page by page.
 */
export function FolderView({ id }: { id: number }) {
  const [detail, setDetail] = useState<FolderDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [sort, setSort] = useState<Sort>(readSort);
  const [sel, setSel] = useState(-1);
  const [genre, setGenreState] = useState<string | null>(() => genreOf.get(id) ?? null);
  const setGenre = (g: string | null) => {
    genreOf.set(id, g);
    setGenreState(g);
  };
  const [genres, setGenres] = useState<Count[]>([]);
  const [index, setIndex] = useState<Count[]>([]);
  const mobile = useIsMobile();
  const desktop = useIsDesktop();
  const [, navigate] = useLocation();
  const ref = useRef<VirtualListHandle>(null);

  useEffect(() => {
    const ctl = new AbortController();
    setDetail(null);
    setError(null);
    setSel(-1);
    api.folder(id, ctl.signal).then(setDetail, (e: Error) => !ctl.signal.aborted && setError(e.message));
    return () => ctl.abort();
  }, [id]);

  // an admin set the genre of an audiobook series: the release shows the new one
  const genreRev = useAudiobooks((s) => s.genreRev);
  const shownGenreRev = useRef(genreRev);
  useEffect(() => {
    if (genreRev === shownGenreRev.current) return;
    shownGenreRev.current = genreRev;
    const ctl = new AbortController();
    api.folder(id, ctl.signal).then(setDetail, () => {});
    return () => ctl.abort();
  }, [id, genreRev]);

  const showChildren = !!detail && !detail.isRelease && detail.children > 0;
  const showTracks = !!detail && (detail.isRelease || detail.tracks > 0);
  // cover grid: only for dirs that hold nothing but dirs and releases (tracks stay a list)
  const grid = useAppStore((s) => s.viewMode) === "grid" && showChildren && !showTracks;
  const children = useCursorList(
    showChildren ? `c:${id}:${sort}:${genre ?? ""}` : null,
    useMemo(() => api.folderChildren(id, sort, genre), [id, sort, genre]),
  );
  const hasReleases = !!detail && detail.childReleases > 0;
  useEffect(() => {
    if (!hasReleases) return;
    const ctl = new AbortController();
    api.folderGenres(id, ctl.signal).then(setGenres, () => {});
    return () => ctl.abort();
  }, [id, hasReleases]);
  const wantIndex = showChildren && sort === "name" && children.total > 40;
  useEffect(() => {
    if (!wantIndex) return setIndex([]);
    const ctl = new AbortController();
    api.folderIndex(id, genre, ctl.signal).then(setIndex, () => {});
    return () => ctl.abort();
  }, [id, genre, wantIndex]);
  const tracks = useCursorList(showTracks ? `t:${id}` : null, useMemo(() => api.folderTracks(id), [id]));

  const nChildren = showChildren ? children.total : 0;
  const count = nChildren + (showTracks ? tracks.total : 0);

  const onRangeEnd = useCallback(
    (last: number) => {
      if (showChildren && children.hasMore) {
        if (!children.loading && last >= children.items.length - 40) children.loadMore();
        return;
      }
      if (showTracks && tracks.hasMore && !tracks.loading && last - nChildren >= tracks.items.length - 40) tracks.loadMore();
    },
    [showChildren, showTracks, children, tracks, nChildren],
  );

  const open = useCallback((f: Folder) => navigate(`/f/${f.id}`), [navigate]);
  const playAt = useCallback(
    (i: number) => playFromList(tracks, i, () => api.folderAllTracks(id)),
    [tracks, id],
  );
  const up = useCallback(() => {
    if (!detail) {
      navigate("/");
      return;
    }
    const isBook = detail.libraryKind === "audiobook" || useAudiobooks.getState().ids.has(detail.libraryId);
    if (isBook) {
      if (detail.isDisc && detail.parentId) {
        navigate(`/f/${detail.parentId}`);
      } else if (detail.isRelease || detail.crumbs.length <= 2 || !detail.parentId) {
        navigate("/audiobooks");
      } else {
        navigate(`/f/${detail.parentId}`);
      }
      return;
    }
    if (detail.parentId) navigate(`/f/${detail.parentId}`);
    else navigate("/");
  }, [detail, navigate]);

  useListKeys({
    count: grid ? 0 : count, // the cover grid has no row keys
    selected: sel,
    setSelected: setSel,
    list: ref,
    onEnter: (i) => {
      if (i < nChildren) {
        const f = children.items[i];
        if (f) open(f);
      } else playAt(i - nChildren);
    },
    onBack: up,
    onKey: (k, i) => {
      const f = i < nChildren ? children.items[i] : undefined;
      const t = i >= nChildren ? tracks.items[i - nChildren] : undefined;
      if (k === "a") {
        if (f) playFolder(f, "enqueue");
        else if (t) {
          usePlayerStore.getState().enqueue([t]);
          useAppStore.getState().notify("added to queue");
        }
      } else if (k === "f") {
        if (f) useAppStore.getState().toggleFavorite("folders", f.id);
        else if (t) useAppStore.getState().toggleFavorite("tracks", t.id);
      } else if (k === "p" && detail) playFolder(detail, "play", genre);
      else return false;
      return true;
    },
  });

  if (error) return <Empty>dir not found ({error})</Empty>;
  if (!detail) return <div className="flex justify-center py-16"><Spinner /></div>;

  const h = rowHeight(mobile);
  const [labelName, labelCode] = labelFolderName(detail.name);
  const contextLabel = labelCode ? labelName : null;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Breadcrumbs detail={detail} onUp={up} />
      {detail.isRelease ? <ReleaseHeader f={detail} /> : <FolderHeader f={detail} genre={genre} sort={sort} setSort={(s) => {
        setSort(s);
        try {
          localStorage.setItem("pafs.sort", s);
        } catch {
          /* ignore */
        }
      }} />}
      {genres.length > 1 && (
        <GenreChips genres={genres} total={detail.children} value={genre} onChange={(g) => { setGenre(g); setSel(-1); }} />
      )}
      {count === 0 && !children.loading && !tracks.loading ? (
        <Empty>empty dir</Empty>
      ) : (
        <div className="relative flex min-h-0 flex-1 flex-col">
        {grid ? (
          <FolderGrid ref={ref} className={index.length > 1 ? "pr-6" : ""} items={children.items} total={children.total} onOpen={open} onRangeEnd={onRangeEnd} scrollKey={`c:${id}:${sort}:${genre ?? ""}`} />
        ) : (
        <VirtualList
          ref={ref}
          className={`min-h-0 flex-1 pb-4 ${index.length > 1 ? "pr-6" : ""}`}
          count={count}
          rowHeight={h}
          onRangeEnd={onRangeEnd}
          getKey={(i) => (i < nChildren ? `c${children.items[i]?.id ?? i}` : `t${tracks.items[i - nChildren]?.id ?? i}`)}
          scrollKey={`f:${id}:${sort}:${genre ?? ""}`}
          renderRow={(i) =>
            i < nChildren ? (
              <FolderRow f={children.items[i]} selected={i === sel} compact={mobile} contextLabel={contextLabel} onOpen={open} />
            ) : (
              <TrackRow t={tracks.items[i - nChildren]} index={i - nChildren} selected={i === sel} compact={mobile} onPlay={playAt} />
            )
          }
        />
        )}
        {index.length > 1 && <AZBar index={index} onJump={(i) => { ref.current?.scrollToIndex(i, "start"); setSel(i); }} />}
        </div>
      )}
      {desktop && (
        <div className="shrink-0 border-t border-line px-4 py-1 font-mono text-[10px] text-muted">
          ↑↓ select · enter open/play · ⌫ up · space play/pause · a queue · f favorite · p play dir · / search
        </div>
      )}
    </div>
  );
}

function Breadcrumbs({ detail, onUp }: { detail: FolderDetail; onUp(): void }) {
  const scroller = useRef<HTMLDivElement>(null);
  useEffect(() => {
    scroller.current?.scrollTo({ left: scroller.current.scrollWidth });
  }, [detail.id]);
  return (
    <div className="flex shrink-0 items-center gap-1 px-2 pt-2">
      <IconButton label="up (backspace)" onClick={onUp} className="size-9">
        <ArrowUp size={17} />
      </IconButton>
      <div ref={scroller} className="flex min-w-0 flex-1 items-center overflow-x-auto whitespace-nowrap font-mono text-xs [scrollbar-width:none]">
        {detail.crumbs.map((c, i) => (
          <span key={c.id} className="inline-flex items-center">
            {i > 0 && <ChevronRight size={13} className="mx-0.5 shrink-0 text-muted" />}
            {i === detail.crumbs.length - 1 ? (
              <span className="text-fg">{c.name}</span>
            ) : (
              <Link href={`/f/${c.id}`} className="text-muted hover:text-accent">
                {c.name}
              </Link>
            )}
          </span>
        ))}
      </div>
    </div>
  );
}

function FolderHeader({ f, genre, sort, setSort }: { f: FolderDetail; genre: string | null; sort: Sort; setSort(s: Sort): void }) {
  const [name, code] = labelFolderName(f.name);
  const facts = [
    f.dirs > 0 || !f.childReleases ? `${number(f.children)} dirs` : null,
    f.childReleases ? `${number(f.childReleases)} releases · ${hours(f.childDurationMs)}` : null,
    f.tracks ? `${number(f.tracks)} tracks` : null,
  ]
    .filter(Boolean)
    .join(" · ");
  // a label folder: the logo of its label beside the name, its facts below
  const label = !f.isRelease && f.labelId ? f.labelId : null;
  return (
    <>
    <div className="flex shrink-0 items-center gap-1 pb-2 pl-4 pr-2 pt-1">
      {label && f.cover !== "none" && (
        <LabelLogo src={thumbUrl(f.id)} size={44} className="mr-2" />
      )}
      <div className="min-w-0 flex-1">
        <h1 className={`line-clamp-2 break-words text-[17px] font-semibold leading-tight ${code ? "" : "font-mono"}`}>{name}</h1>
        <div className="mt-0.5 text-xs text-muted">
          {code && <span className="mr-1 font-mono">{code} ·</span>}
          {facts}
        </div>
      </div>
      {f.children > 0 && !f.tracks && <ViewSwitch />}
      <IconButton
        label={sort === "name" ? "sort: name (switch to newest)" : "sort: newest (switch to name)"}
        active={sort === "date"}
        onClick={() => setSort(sort === "name" ? "date" : "name")}
      >
        <ArrowDownWideNarrow size={18} />
      </IconButton>
      <IconButton label={genre ? `shuffle ${genre}` : "shuffle all"} onClick={() => playFolder(f, "shuffle", genre)}>
        <Shuffle size={18} />
      </IconButton>
      <IconButton label={genre ? `play ${genre}` : "play all"} onClick={() => playFolder(f, "play", genre)}>
        <Play size={18} />
      </IconButton>
      <SimilarButton folderId={f.id} />
      <FavButton kind="folders" id={f.id} />
    </div>
    {label && <LabelInfo labelId={label} className="shrink-0 px-4 pb-2" />}
    </>
  );
}

/** Genre filter above a label or month folder: "all 112 · Techno 81 · Acid 17 ...". */
function GenreChips({ genres, total, value, onChange }: { genres: Count[]; total: number; value: string | null; onChange(g: string | null): void }) {
  const chip = (active: boolean) =>
    `shrink-0 rounded-full border px-3 py-1 text-xs ${active ? "border-fg bg-fg text-bg" : "border-line text-muted hover:text-fg"}`;
  return (
    <div className="flex shrink-0 gap-1.5 overflow-x-auto px-4 pb-2 [scrollbar-width:none]" role="tablist" aria-label="genre">
      <button type="button" role="tab" aria-selected={value === null} className={chip(value === null)} onClick={() => onChange(null)}>
        all <span className="tabular-nums opacity-70">{number(total)}</span>
      </button>
      {genres.map((g) => (
        <button key={g.name} type="button" role="tab" aria-selected={value === g.name} className={chip(value === g.name)} onClick={() => onChange(value === g.name ? null : g.name)}>
          {g.name} <span className="tabular-nums opacity-70">{number(g.count)}</span>
        </button>
      ))}
    </div>
  );
}

/** A-Z bar on the right edge: tap or drag to a letter, the list jumps to the first entry. */
function AZBar({ index, onJump }: { index: Count[]; onJump(position: number): void }) {
  const starts: number[] = [];
  let pos = 0;
  for (const c of index) {
    starts.push(pos);
    pos += c.count;
  }
  const bar = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState<string | null>(null);
  const pick = (clientY: number) => {
    const el = bar.current;
    if (!el) return;
    const r = el.getBoundingClientRect();
    const i = Math.min(index.length - 1, Math.max(0, Math.floor(((clientY - r.top) / r.height) * index.length)));
    setActive(index[i].name);
    onJump(starts[i]);
  };
  return (
    <>
      <div
        ref={bar}
        className="absolute bottom-2 right-0 top-1 z-10 flex w-6 touch-none select-none flex-col items-center justify-between py-1 font-mono text-[10px] text-muted"
        onPointerDown={(e) => {
          e.currentTarget.setPointerCapture(e.pointerId);
          pick(e.clientY);
        }}
        onPointerMove={(e) => e.buttons && pick(e.clientY)}
        onPointerUp={() => setActive(null)}
        onPointerCancel={() => setActive(null)}
        aria-label="jump to letter"
      >
        {index.map((c) => (
          <span key={c.name} className="leading-none">
            {c.name}
          </span>
        ))}
      </div>
      {active && (
        <div className="pointer-events-none absolute right-10 top-1/3 z-10 flex size-14 items-center justify-center rounded-xl bg-fg font-mono text-2xl text-bg">
          {active}
        </div>
      )}
    </>
  );
}
/** An audiobook: where the user is in it, and the actions on that. */
function BookControls({ f }: { f: FolderDetail }) {
  const p = useAudiobooks((s) => s.progress.get(f.id));
  const notify = useAppStore((s) => s.notify);
  const books = useAudiobooks.getState();
  const run = (action: Promise<void>, done: string) => action.then(() => notify(done), (e: Error) => notify(e.message));
  const link = "hover:text-accent";
  return (
    <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-xs text-muted">
      {p?.finished ? (
        <span>[done]</span>
      ) : p && p.elapsedMs > 0 ? (
        <span className="text-accent">
          {textBar(bookPercent(f, p))} {bookPercent(f, p)}% · {bookLeft(f, p)}
        </span>
      ) : (
        <span>unplayed</span>
      )}
      <button type="button" className={link} onClick={() => playBook(f, "start")}>
        [play from start]
      </button>
      {!p?.finished && (
        <button type="button" className={link} onClick={() => run(books.markFinished(f.id), "marked as finished")}>
          [mark as finished]
        </button>
      )}
      {p && (
        <button type="button" className={link} onClick={() => run(books.reset(f.id), "progress reset")}>
          [reset progress]
        </button>
      )}
      {f.seriesKey && <SeriesGenre seriesKey={f.seriesKey} />}
    </div>
  );
}

function ReleaseHeader({ f }: { f: FolderDetail }) {
  const [, navigate] = useLocation();
  const facts = [f.catno, f.year, f.source, f.group].filter(Boolean).join(" · ");
  const inBookLib = useAudiobooks((s) => s.ids.has(f.libraryId));
  const book = f.libraryKind === "audiobook" || inBookLib;
  const resumable = useAudiobooks((s) => {
    const p = s.progress.get(f.id);
    return !!p && !p.finished && p.elapsedMs > 0;
  });
  const { url: cover, status, retry } = useCoverState(f.id);
  const [searching, setSearching] = useState(false);
  const notify = useAppStore((s) => s.notify);
  const canDownload = useAppStore((s) => mayDownload(s.user));
  const admin = useAppStore((s) => !!s.user?.isAdmin);
  const [big, setBig] = useState(false);
  const findOnline = async () => {
    setSearching(true);
    try {
      const r = await api.coverOnline(f.id);
      if (r.found) retry();
      else notify("no cover found online");
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setSearching(false);
    }
  };
  return (
    <div className="shrink-0 border-b border-line px-4 pb-3 pt-1">
      <div className={`flex gap-3 ${cover ? "items-end sm:gap-4" : "items-start"}`}>
        {/* the cover takes the place of the disc icon; name and facts stay beside it */}
        {cover ? (
          <button type="button" onClick={() => setBig(true)} className="shrink-0 cursor-zoom-in" title="show cover">
            <img src={cover} alt="" className="size-24 rounded-lg border border-line object-cover sm:size-40" />
          </button>
        ) : (
          <button
            type="button"
            disabled={!admin}
            onClick={() => setBig(true)}
            title={admin ? "find a cover" : undefined}
            className="hidden size-16 shrink-0 items-center justify-center rounded-lg bg-elev text-accent enabled:hover:ring-1 enabled:hover:ring-accent sm:flex"
          >
            <Disc3 size={32} strokeWidth={1.4} />
          </button>
        )}
        {big && <CoverViewer folderId={f.id} cover={cover} artist={f.artist} album={f.title ?? f.name} onClose={() => setBig(false)} onPicked={retry} />}
        <div className="min-w-0 flex-1">
          <h1 className="break-all font-mono text-[14px] leading-snug sm:text-base">
            <ReleaseName name={f.name} />
            <NfoButton folderId={f.id} />
          </h1>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
            {book ? (
              <>
                {f.artist &&
                  (f.seriesKey ? (
                    <button
                      type="button"
                      onClick={() => {
                        openAudiobookSeries(f.seriesKey!, f.series || f.artist || "");
                        navigate("/audiobooks");
                      }}
                      className="text-left hover:text-accent hover:underline"
                    >
                      {f.artist}
                    </button>
                  ) : (
                    <span>{f.artist}</span>
                  ))}
                {f.series && f.seriesKey && (!f.artist || f.artist.toLowerCase() !== f.series.toLowerCase()) && (
                  <button
                    type="button"
                    onClick={() => {
                      openAudiobookSeries(f.seriesKey!, f.series!);
                      navigate("/audiobooks");
                    }}
                    className="font-mono text-left text-accent hover:underline"
                  >
                    {f.series}
                  </button>
                )}
              </>
            ) : (
              f.artistId &&
              f.artist && (
                <Link href={`/artists/${f.artistId}`} className="hover:text-accent">
                  {f.artist}
                </Link>
              )
            )}
            {f.labelId && f.label && (
              <Link href={`/labels/${f.labelId}`} className="inline-flex items-center gap-1 hover:text-accent">
                <Tag size={11} /> {f.label}
              </Link>
            )}
            {f.genre &&
              (book ? (
                <button
                  type="button"
                  onClick={() => {
                    openAudiobookGenre(f.genre!);
                    navigate("/audiobooks");
                  }}
                  title="filter audiobooks by this genre"
                  className="inline-flex items-center rounded-full border border-line bg-elev px-2 py-0.5 font-mono text-[11px] text-accent transition-colors hover:border-accent hover:bg-accent/15"
                >
                  {f.genre.toLowerCase()}
                </button>
              ) : (
                <span className="text-accent">{f.genre}</span>
              ))}
            {facts && <span className="font-mono">{facts}</span>}
            <span className="tabular-nums">
              {f.relTracks} tracks · {duration(f.durationMs)} · {bytes(f.size)}
            </span>
            <Badge b={folderBadge(f)} />
          </div>
        </div>
      </div>
      {book && <BookControls f={f} />}
      <div className="mt-3 flex items-center gap-2">
        <button
          type="button"
          onClick={() => playFolder(f)}
          className="inline-flex h-10 items-center gap-2 rounded-full bg-accent px-5 text-sm font-medium text-accent-fg hover:brightness-110"
        >
          <Play size={16} fill="currentColor" /> {resumable ? "resume" : "play"}
        </button>
        {!book && (
          <IconButton label="shuffle" onClick={() => playFolder(f, "shuffle")}>
            <Shuffle size={17} />
          </IconButton>
        )}
        <IconButton label="play next" onClick={() => playFolder(f, "next")}>
          <ListEnd size={18} />
        </IconButton>
        <IconButton label="add to queue" onClick={() => playFolder(f, "enqueue")}>
          <ListPlus size={18} />
        </IconButton>
        {!book && <SimilarButton folderId={f.id} />}
        {canDownload && (
          <IconButton label="download (zip)" onClick={() => startDownload("release", f.id)}>
            <Download size={18} />
          </IconButton>
        )}
        {status === "none" && (
          <IconButton label="find cover online" onClick={findOnline} disabled={searching}>
            {searching ? <Spinner className="size-4" /> : <ImageDown size={18} />}
          </IconButton>
        )}
        <FavButton kind="folders" id={f.id} />
      </div>
      <ReleaseInfo folderId={f.id} />
    </div>
  );
}
