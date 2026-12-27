import { Disc3, Download, EllipsisVertical, Folder as FolderIcon, ListPlus, Play, Tag } from "lucide-react";
import { memo, useRef } from "react";
import { api } from "../api/client";
import type { Folder, Track } from "../api/types";
import { ago, bytes, date, duration, folderBadge, number, releaseFacts, sameLabel, splitReleaseName, splitSeriesReleaseName, trackBadge } from "../lib/format";
import { mayDownload, startDownload } from "../lib/download";
import { bookState } from "../lib/books";
import { playBook } from "../player/resume";
import { useAppStore } from "../stores/app";
import { inAudiobookLibrary, useAudiobooks } from "../stores/audiobooks";
import { usePlayerStore } from "../stores/player";
import { Avatar } from "./Online";
import { Badge, Eq, FavButton, IconButton } from "./ui";

/**
 * Plays every track below a folder (release, label or month folder).
 * genre: the genre chip shown above a label or month folder, only those releases play.
 * An audiobook the user is in the middle of goes on where it stopped (see playBook).
 */
export async function playFolder(f: Pick<Folder, "id" | "name"> & { libraryId?: number }, mode: "play" | "enqueue" | "next" | "shuffle" = "play", genre: string | null = null) {
  const notify = useAppStore.getState().notify;
  const book = useAudiobooks.getState().progress.get(f.id);
  const resumable = Boolean(book && !book.finished && book.elapsedMs > 0);
  if (mode === "play" && !genre && (inAudiobookLibrary(f.libraryId) || resumable)) {
    return playBook(f, resumable ? "resume" : "start");
  }
  try {
    const tracks = await api.folderAllTracks(f.id, genre);
    if (!tracks.length) return notify("no tracks in this dir");
    const p = usePlayerStore.getState();
    if (mode === "enqueue") {
      p.enqueue(tracks);
      notify(`${tracks.length} tracks queued`);
    } else if (mode === "next") {
      p.playNext(tracks);
      notify(`${tracks.length} tracks up next`);
    } else {
      p.playTracks(tracks, 0, mode === "shuffle" ? true : undefined);
    }
  } catch {
    notify("could not load dir");
  }
}

/**
 * Long press opens the action sheet (touch). The click that follows the press is swallowed so
 * the row does not open as well.
 */
export function useLongPress(onLong: () => void) {
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const fired = useRef(false);
  const start = useRef<[number, number]>([0, 0]);
  const clear = () => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = null;
  };
  const handlers = {
    onTouchStart: (e: React.TouchEvent) => {
      fired.current = false;
      start.current = [e.touches[0].clientX, e.touches[0].clientY];
      timer.current = setTimeout(() => {
        fired.current = true;
        navigator.vibrate?.(10);
        onLong();
      }, 450);
    },
    onTouchMove: (e: React.TouchEvent) => {
      const [x, y] = start.current;
      if (Math.abs(e.touches[0].clientX - x) > 8 || Math.abs(e.touches[0].clientY - y) > 8) clear();
    },
    onTouchEnd: clear,
    onContextMenu: (e: React.MouseEvent) => {
      e.preventDefault();
      onLong();
    },
  };
  return {
    handlers,
    /** call first in onClick: true when the click belongs to a long press */
    swallow: () => {
      if (fired.current) {
        fired.current = false;
        return true;
      }
      return false;
    },
  };
}

function MoreButton({ onClick }: { onClick(): void }) {
  return (
    <IconButton
      label="more"
      className="size-9 text-muted"
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
    >
      <EllipsisVertical size={18} />
    </IconButton>
  );
}

/** Where the user is in an audiobook, e.g. "[34% · 2h 10m left]" or "[done]"; nothing for music or an unplayed book. */
export function BookState({ f, className = "" }: { f: Pick<Folder, "id" | "durationMs">; className?: string }) {
  const p = useAudiobooks((s) => s.progress.get(f.id));
  const text = bookState(f, p);
  if (!text) return null;
  return <span className={`shrink-0 whitespace-nowrap font-mono text-[11px] tabular-nums ${p?.finished ? "text-muted" : "text-accent"} ${className}`}>{text}</span>;
}

/** Three-digit episode badge (#001, #045, #154) when an audiobook has an episode number. */
export function EpisodeBadge({ episode }: { episode?: number | null }) {
  if (!episode || episode <= 0) return null;
  return <span className="mr-1.5 inline-block font-mono text-xs tabular-nums text-accent">#{String(episode).padStart(3, "0")}</span>;
}

/** Fixed-width episode column (#001, #045, #154); empty when an audiobook has no episode number. */
export function EpisodeCol({ episode, className = "w-11" }: { episode?: number | null; className?: string }) {
  return (
    <span className={`shrink-0 text-right font-mono text-xs tabular-nums text-accent ${className}`}>
      {episode && episode > 0 ? `#${String(episode).padStart(3, "0")}` : ""}
    </span>
  );
}

/** Full release dir name: artist emphasized, catalog number / source / year / group dimmed. */
export function ReleaseName({ name, episode, trimSeries = false, className = "" }: { name: string; episode?: number | null; trimSeries?: boolean; className?: string }) {
  if (trimSeries) {
    const [title, tail] = splitSeriesReleaseName(name, Boolean(episode && episode > 0));
    return (
      <span className={className}>
        <span className="font-semibold">{title}</span>
        {tail && <span className="text-muted"> {tail}</span>}
      </span>
    );
  }
  const [artist, title, tail] = splitReleaseName(name);
  return (
    <span className={className}>
      <span className="font-semibold">{artist}</span>
      {title}
      <span className="text-muted">{tail}</span>
    </span>
  );
}

function Facts({ f, showLabel, isBook }: { f: Folder; showLabel: boolean; isBook?: boolean }) {
  const { genre: rawGenre, text, source, quality } = releaseFacts(f);
  const genre = isBook ? (f.series || null) : rawGenre;
  return (
    <span className="flex min-w-0 items-center gap-1.5 overflow-hidden truncate">
      {genre && <span className="max-w-28 shrink-0 truncate text-accent">{genre}</span>}
      {genre && <span aria-hidden>·</span>}
      <span className="shrink-0 tabular-nums">{text}</span>
      {quality && <Badge b={quality} />}
      {source && <span className="shrink-0 text-hires">· {source}</span>}
      {showLabel && f.label && (
        <span className="inline-flex min-w-0 items-center gap-1 truncate">
          · <Tag size={11} className="shrink-0" />
          <span className="truncate">{f.label}</span>
        </span>
      )}
    </span>
  );
}

/**
 * The desktop rows are containers: their columns follow the width of the row, not of the window
 * (an open queue leaves the list half of it). The name always keeps room; the other columns join
 * when there is enough. In a narrow row the buttons only take their place on hover.
 */
const rowActions = "hidden items-center group-hover:flex group-aria-selected:flex @2xl:flex @2xl:opacity-0 @2xl:group-hover:opacity-100 @2xl:group-aria-selected:opacity-100";

interface FolderRowProps {
  f: Folder | undefined;
  selected?: boolean;
  compact: boolean; // phone: two lines, actions in the sheet
  showPath?: boolean;
  trimSeries?: boolean;
  /** label of the folder we are in: rows with that label do not repeat it */
  contextLabel?: string | null;
  onOpen(f: Folder): void;
}

export const FolderRow = memo(function FolderRow({ f, selected, compact, showPath, trimSeries, contextLabel, onOpen }: FolderRowProps) {
  const openSheet = useAppStore((s) => s.openSheet);
  const press = useLongPress(() => f && openSheet({ kind: "folder", folder: f }));
  if (!f) return <div className="mx-2 my-1 h-[calc(100%-8px)] animate-pulse rounded-md bg-elev/60" />;
  const showLabel = !sameLabel(f.label, contextLabel);
  const prefix = showPath ? `${f.library}/${f.path.includes("/") ? f.path.slice(0, f.path.lastIndexOf("/") + 1) : ""}` : "";
  const isBook = f.isRelease && (inAudiobookLibrary(f.libraryId) || Boolean(f.series) || Boolean(f.episode));

  if (compact) {
    return (
      <div
        role="row"
        aria-selected={selected}
        onClick={() => !press.swallow() && onOpen(f)}
        {...press.handlers}
        className={`flex h-full min-w-0 cursor-pointer select-none items-center gap-1 overflow-hidden border-b border-line/60 pl-4 pr-1 active:bg-elev ${selected ? "bg-sel" : ""}`}
      >
        <div className="min-w-0 flex-1 overflow-hidden">
          <div className="flex min-w-0 items-baseline gap-2">
            <div className="min-w-0 flex-1 line-clamp-2 break-all font-mono text-[12.5px] leading-[1.3]" title={f.name}>
              {prefix && <span className="text-muted">{prefix}</span>}
              {f.isRelease ? <ReleaseName name={f.name} episode={f.episode} trimSeries={trimSeries} /> : <span className="font-semibold">{f.name}</span>}
            </div>
            {isBook && <EpisodeCol episode={f.episode} className="w-10" />}
          </div>
          <div className="mt-0.5 flex min-w-0 items-center gap-1.5 overflow-hidden text-[11px] leading-4 text-muted">
            {f.plays ? <span className="shrink-0 text-accent">{f.plays}× ·</span> : null}
            <div className="min-w-0 flex-1 overflow-hidden">
              {f.isRelease ? (
                <Facts f={f} showLabel={showLabel} isBook={isBook} />
              ) : (
                <span className="tabular-nums">{number(f.children)} dirs</span>
              )}
            </div>
            {f.isRelease && <BookState f={f} />}
          </div>
        </div>
        <MoreButton onClick={() => openSheet({ kind: "folder", folder: f })} />
      </div>
    );
  }

  const Icon = f.isRelease ? Disc3 : FolderIcon;
  return (
    <div
      role="row"
      aria-selected={selected}
      onClick={() => onOpen(f)}
      onContextMenu={press.handlers.onContextMenu}
      className={`group @container mx-1 flex h-full min-w-0 cursor-pointer items-center gap-3 overflow-hidden rounded-md px-3 ${
        selected ? "bg-sel ring-1 ring-accent/40" : "hover:bg-elev"
      }`}
    >
      <Icon size={18} className={`shrink-0 ${f.isRelease ? "text-accent" : "text-muted"}`} />
      {/* short of room the path gives way first, then the name */}
      <div className="flex min-w-0 flex-1 font-mono text-[13px] leading-5" title={prefix + f.name}>
        {prefix && <span className="hidden min-w-10 shrink-[1000000] truncate text-muted @2xl:block">{prefix}</span>}
        {f.isRelease ? <ReleaseName name={f.name} episode={f.episode} trimSeries={trimSeries} className="min-w-0 truncate" /> : <span className="min-w-0 truncate">{f.name}</span>}
      </div>
      {isBook && <EpisodeCol episode={f.episode} className="w-11" />}
      {f.isRelease && <BookState f={f} />}
      <div className={`${f.plays ? "flex" : "hidden @2xl:flex"} shrink-0 items-center gap-3 text-xs text-muted @4xl:w-[40%]`}>
        <span className="hidden w-24 shrink-0 tabular-nums @2xl:inline">
          {f.isRelease ? `${f.relTracks} trk · ${duration(f.durationMs)}` : `${number(f.children)} dirs`}
        </span>
        <span className="hidden w-28 shrink-0 truncate text-accent @3xl:inline">{isBook ? (f.series || "") : (f.series || f.genre || "")}</span>
        <span className="hidden min-w-0 flex-1 truncate @4xl:inline">{showLabel ? (f.label ?? "") : ""}</span>
        <span className="hidden w-20 shrink-0 tabular-nums @6xl:inline">{f.isRelease ? bytes(f.size) : ""}</span>
        {f.plays ? (
          <span className="shrink-0 text-right tabular-nums text-accent @4xl:w-20">{f.plays}×</span>
        ) : (
          <span className="hidden w-20 shrink-0 tabular-nums @4xl:inline">{date(f.mtime)}</span>
        )}
      </div>
      <Badge b={folderBadge(f)} />
      <div className={rowActions}>
        <IconButton
          label="play"
          className="size-9"
          onClick={(e) => {
            e.stopPropagation();
            playFolder(f);
          }}
        >
          <Play size={17} />
        </IconButton>
        <IconButton
          label="add to queue"
          className="size-9"
          onClick={(e) => {
            e.stopPropagation();
            playFolder(f, "enqueue");
          }}
        >
          <ListPlus size={17} />
        </IconButton>
        <FavButton kind="folders" id={f.id} className="size-9" />
      </div>
    </div>
  );
});

interface TrackRowProps {
  t: Track | undefined;
  index: number;
  selected?: boolean;
  compact: boolean;
  showRelease?: boolean;
  onPlay(index: number): void;
}

export const TrackRow = memo(function TrackRow({ t, index, selected, compact, showRelease, onPlay }: TrackRowProps) {
  // only the row of the current track re-renders when the track changes
  const isCurrent = usePlayerStore((s) => !!t && s.queue[s.current]?.track.id === t.id);
  const isPlaying = usePlayerStore((s) => isCurrent && s.isPlaying);
  const openSheet = useAppStore((s) => s.openSheet);
  const canDownload = useAppStore((s) => mayDownload(s.user));
  const press = useLongPress(() => t && openSheet({ kind: "track", track: t, play: () => onPlay(index) }));
  if (!t) return <div className="mx-2 my-1 h-[calc(100%-8px)] animate-pulse rounded-md bg-elev/60" />;
  const num = t.trackNo ? String(t.trackNo).padStart(2, "0") : String(index + 1).padStart(2, "0");
  const sub = [t.artist, showRelease ? t.release : null].filter(Boolean).join(" · ");
  // history: when it was played, or how often
  const extra = t.plays ? `${t.plays}×` : t.playedAt ? ago(t.playedAt) : null;

  if (compact) {
    return (
      <div
        role="row"
        aria-selected={selected}
        onClick={() => !press.swallow() && onPlay(index)}
        {...press.handlers}
        className={`flex h-full cursor-pointer select-none items-center gap-3 border-b border-line/60 pl-4 pr-1 active:bg-elev ${selected ? "bg-sel" : ""}`}
      >
        <span className="w-6 shrink-0 text-right font-mono text-xs tabular-nums text-muted">
          {isCurrent ? <Eq playing={isPlaying} /> : num}
        </span>
        <div className="min-w-0 flex-1">
          <div className={`truncate text-sm leading-5 ${isCurrent ? "text-accent" : ""}`}>{t.title}</div>
          <div className="truncate text-[11px] leading-4 text-muted">
            {extra && (
              <span className="inline-flex items-center gap-1 text-accent">
                {t.userName && (
                  <span className="inline-flex items-center gap-1 text-muted">
                    <Avatar name={t.userName} size={13} />
                    <span>{t.userName}</span>
                    <span aria-hidden>·</span>
                  </span>
                )}
                <span>{extra}</span> ·{" "}
              </span>
            )}
            {sub}
            {sub ? " · " : ""}
            {duration(t.durationMs)}
          </div>
        </div>
        <MoreButton onClick={() => openSheet({ kind: "track", track: t, play: () => onPlay(index) })} />
      </div>
    );
  }

  return (
    <div
      role="row"
      aria-selected={selected}
      onClick={() => onPlay(index)}
      onContextMenu={press.handlers.onContextMenu}
      className={`group @container mx-1 flex h-full cursor-pointer items-center gap-3 rounded-md px-3 ${
        selected ? "bg-sel ring-1 ring-accent/40" : "hover:bg-elev"
      }`}
    >
      <span className="w-6 shrink-0 text-right font-mono text-xs tabular-nums text-muted">
        {isCurrent ? <Eq playing={isPlaying} /> : num}
      </span>
      <div className="min-w-0 flex-1">
        <div className={`truncate text-sm leading-5 ${isCurrent ? "text-accent" : ""}`}>
          {t.title}
          {!showRelease && t.artist && <span className="text-muted @2xl:hidden"> · {t.artist}</span>}
        </div>
        {showRelease && sub && <div className="truncate text-xs text-muted">{sub}</div>}
      </div>
      {!showRelease && <div className="hidden w-1/4 truncate text-sm text-muted @2xl:block">{t.artist}</div>}
      {extra && (
        <span className="flex shrink-0 items-center justify-end gap-1.5 text-right text-xs tabular-nums text-accent">
          {t.userName && (
            <span className="inline-flex items-center gap-1 text-muted">
              <Avatar name={t.userName} size={15} />
              <span>{t.userName}</span>
            </span>
          )}
          <span>{extra}</span>
        </span>
      )}
      <span className="w-12 shrink-0 text-right font-mono text-xs tabular-nums text-muted">{duration(t.durationMs)}</span>
      <Badge b={trackBadge(t)} />
      <div className={rowActions}>
        <IconButton
          label="add to queue"
          className="size-9"
          onClick={(e) => {
            e.stopPropagation();
            usePlayerStore.getState().enqueue([t]);
            useAppStore.getState().notify("added to queue");
          }}
        >
          <ListPlus size={17} />
        </IconButton>
        {canDownload && (
          <IconButton
            label="download"
            className="size-9"
            onClick={(e) => {
              e.stopPropagation();
              startDownload("track", t.id);
            }}
          >
            <Download size={16} />
          </IconButton>
        )}
        <FavButton kind="tracks" id={t.id} className="size-9" />
      </div>
    </div>
  );
});
