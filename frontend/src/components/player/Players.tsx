import { ChevronDown, Disc3, FolderOpen, ListMusic, Maximize2, SkipForward } from "lucide-react";
import { useRef, useState } from "react";
import { Link, useLocation } from "wouter";
import { api } from "../../api/client";
import type { Track } from "../../api/types";
import { useCover, useCoverState } from "../../hooks/useCover";
import { useCoarse, useIsDesktop } from "../../hooks/useMediaQuery";
import { copyText } from "../../lib/clipboard";
import { genreLabel, trackBadge } from "../../lib/format";
import { playerControls } from "../../player/useAudioController";
import { useAppStore } from "../../stores/app";
import { useCastStore } from "../../stores/cast";
import { useQualityStore } from "../../player/quality";
import { currentItem, usePlayerStore } from "../../stores/player";
import { CoverViewer } from "../CoverViewer";
import { Marquee } from "../Marquee";
import { Badge, FavButton, IconButton } from "../ui";
import { CastButton, CastLabel } from "./Cast";
import { AudiobookSpeedButton, PlayPause, SeekStepButton, TransportControls, VolumeControl, useIsAudiobookTrack } from "./Controls";
import { ProgressBar, ProgressLine, TimeText } from "./Progress";
import { QueueList } from "./QueueList";

function useCurrentTrack() {
  return usePlayerStore((s) => currentItem(s)?.track);
}

/** Small square in the player bars: the release cover, or the disc icon when there is none. */
function Thumb({ releaseId, size }: { releaseId: number | undefined; size: "md" | "sm" }) {
  const cover = useCover(releaseId);
  const box = size === "md" ? "size-12" : "size-10";
  if (cover) return <img src={cover} alt="" className={`${box} shrink-0 rounded-md object-cover`} />;
  return (
    <div className={`flex ${box} shrink-0 items-center justify-center rounded-md bg-elev text-accent`}>
      <Disc3 size={size === "md" ? 24 : 20} />
    </div>
  );
}

/** The big square of the full player: cover, or the disc icon. A tap shows the cover big (admins
 * can pick another one there, like in the release view). */
function NowPlayingArt({ releaseId, artist, album }: { releaseId: number | undefined; artist?: string | null; album?: string | null }) {
  const { url: cover, retry } = useCoverState(releaseId);
  const admin = useAppStore((s) => !!s.user?.isAdmin);
  const [big, setBig] = useState(false);
  return (
    <div className="flex w-full max-w-[min(70vw,22rem)] flex-col items-center">
      {cover ? (
        <button type="button" className="w-full cursor-zoom-in" onClick={() => setBig(true)} title="show cover">
          <img src={cover} alt="" className="aspect-square w-full rounded-2xl border border-line object-cover" />
        </button>
      ) : (
        <button
          type="button"
          disabled={!admin || !releaseId}
          onClick={() => setBig(true)}
          title={admin ? "find a cover" : undefined}
          className="flex aspect-square w-full items-center justify-center rounded-2xl border border-line bg-panel"
        >
          <Disc3 size={96} className="text-accent" strokeWidth={1.2} />
        </button>
      )}
      {big && releaseId && (
        // its own touches: a swipe there does not close the player
        <div
          onClick={(e) => e.stopPropagation()}
          onTouchStart={(e) => e.stopPropagation()}
          onTouchMove={(e) => e.stopPropagation()}
          onTouchEnd={(e) => e.stopPropagation()}
        >
          <CoverViewer folderId={releaseId} cover={cover} artist={artist} album={album} onClose={() => setBig(false)} onPicked={retry} />
        </div>
      )}
    </div>
  );
}

/**
 * The track's artist as a link to the artist's releases: the artist of that name, else the
 * release's artist (the track only has the name from its tag).
 */
function ArtistLink({ t, className = "", onGo }: { t: Track; className?: string; onGo?(): void }) {
  const [, navigate] = useLocation();
  const name = t.artist ?? "";
  if (!name) return null;
  return (
    <button
      type="button"
      className={`max-w-full truncate text-left hover:text-accent ${className}`}
      onClick={(e) => {
        e.stopPropagation();
        api.findArtist(name, t.releaseId).then(
          (a) => {
            onGo?.();
            navigate(`/artists/${a.id}`);
          },
          () => useAppStore.getState().notify(`no releases of ${name}`),
        );
      }}
    >
      {name}
    </button>
  );
}

/** Desktop: persistent bar at the bottom. */
export function PlayerBar() {
  const t = useCurrentTrack();
  const queueOpen = useAppStore((s) => s.queueOpen);
  const setQueueOpen = useAppStore((s) => s.setQueueOpen);
  const setFull = useAppStore((s) => s.setFullPlayer);
  return (
    <div
      className="grid h-20 w-full max-w-full min-w-0 shrink-0 grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)_minmax(0,1fr)] items-center gap-2 overflow-hidden border-t border-line bg-panel px-2 sm:gap-4 sm:px-4"
      onClick={(e) => {
        // a click on the empty parts of the bar opens the full player; buttons, links, sliders do their own thing
        if (t && !(e.target as HTMLElement).closest("button, a, input, select, [role=slider], [data-no-full]")) setFull(true);
      }}
    >
      <div className="flex min-w-0 items-center gap-2 sm:gap-3">
        <Thumb releaseId={t?.releaseId} size="md" />
        {t ? (
          <div className="min-w-0">
            <div className="truncate text-sm font-medium">{t.title}</div>
            <div className="truncate text-xs text-muted" title={genreLabel(t)}>
              <ArtistLink t={t} />
              {genreLabel(t) && <span className="opacity-80"> · {genreLabel(t)}</span>}
            </div>
            <Link href={`/f/${t.releaseId}`} className="block truncate font-mono text-[11px] text-muted hover:text-accent" title={t.release}>
              {t.release}
            </Link>
            <CastLabel className="text-[11px]" />
          </div>
        ) : (
          <div className="text-sm text-muted">queue empty</div>
        )}
        {t && <FavButton kind="tracks" id={t.id} />}
      </div>
      <div className="flex min-w-0 flex-col items-center gap-0.5">
        <TransportControls />
        <div className="flex w-full max-w-xl min-w-0 items-center gap-2">
          <TimeText kind="current" className="w-10 text-right" />
          <ProgressBar />
          <TimeText kind="duration" className="w-10" />
        </div>
      </div>
      <div className="flex min-w-0 items-center justify-end gap-1">
        <StreamInfo className="mr-1 hidden xl:inline" />
        {t && (
          <span className="hidden sm:inline-flex">
            <Badge b={trackBadge(t)} />
          </span>
        )}
        <CastButton />
        <div className="hidden md:flex">
          <VolumeControl />
        </div>
        <IconButton label="queue" active={queueOpen} onClick={() => setQueueOpen(!queueOpen)}>
          <ListMusic size={18} />
        </IconButton>
        <IconButton label="full screen" onClick={() => setFull(true)}>
          <Maximize2 size={16} />
        </IconButton>
      </div>
    </div>
  );
}

/** "/me is now playing <release>/<file>" for a chat, e.g. IRC. */
export const nowPlayingText = (t: Pick<Track, "release" | "filename">) => `/me is now playing ${t.release}/${t.filename}`;

/** Desktop only (wide screen with a mouse): "[cp]" copies the now-playing line to the clipboard. */
function CopyNowPlaying({ t }: { t: Track }) {
  const desktop = useIsDesktop();
  const coarse = useCoarse();
  const [done, setDone] = useState<"ok" | "no" | null>(null);
  if (!desktop || coarse) return null;
  return (
    <button
      type="button"
      className="shrink-0 font-mono text-xs text-muted hover:text-accent"
      title={`copy: ${nowPlayingText(t)}`}
      onClick={async () => {
        const ok = await copyText(nowPlayingText(t));
        setDone(ok ? "ok" : "no");
        useAppStore.getState().notify(ok ? "now playing copied" : "copy not allowed");
        setTimeout(() => setDone(null), 1500);
      }}
    >
      {done === "ok" ? "[ok]" : done === "no" ? "[--]" : "[cp]"}
    </button>
  );
}

/** What the local player plays: "flac [direct]" or "flac -> opus 128k" (nothing while casting). */
function StreamInfo({ className = "" }: { className?: string }) {
  const playing = useQualityStore((s) => s.playing);
  const casting = useCastStore((s) => s.active !== null);
  const has = usePlayerStore((s) => s.current >= 0);
  if (!playing || casting || !has) return null;
  return <span className={`whitespace-nowrap font-mono text-[10px] text-muted ${className}`} title="stream">{playing}</span>;
}

/** Phone/tablet: compact bar above the bottom navigation; tap opens the full player. */
export function MiniPlayer() {
  const t = useCurrentTrack();
  const isBook = useIsAudiobookTrack();
  const casting = useCastStore((s) => s.active !== null);
  const setFull = useAppStore((s) => s.setFullPlayer);
  if (!t) return null;
  return (
    <div className="w-full max-w-full min-w-0 shrink-0 overflow-hidden border-t border-line bg-panel" onClick={() => setFull(true)}>
      <ProgressLine />
      <div className="flex h-14 min-w-0 items-center gap-1.5 px-2.5">
        <Thumb releaseId={t.releaseId} size="sm" />
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-medium">{t.title}</div>
          {casting ? (
            <CastLabel className="max-w-full text-xs" />
          ) : (
            <div className="truncate text-xs text-muted">{t.artist ? <ArtistLink t={t} /> : t.release}</div>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          <AudiobookSpeedButton className="px-1" />
          <SeekStepButton delta={-15} className="px-1" />
          <PlayPause size={18} className="size-10" />
          <SeekStepButton delta={30} className="px-1" />
          <IconButton
            label="next"
            className={`size-9 ${isBook ? "hidden sm:inline-flex" : ""}`}
            onClick={(e) => {
              e.stopPropagation();
              playerControls.next();
            }}
          >
            <SkipForward size={18} fill="currentColor" />
          </IconButton>
        </div>
      </div>
    </div>
  );
}

/** Full-screen player with the queue; swipe down (or the chevron) closes it. */
export function FullPlayer() {
  const open = useAppStore((s) => s.fullPlayer);
  const setFull = useAppStore((s) => s.setFullPlayer);
  const t = useCurrentTrack();
  const [tab, setTab] = useState<"now" | "queue">("now");
  const [dy, setDy] = useState(0);
  const start = useRef<number | null>(null);
  const [, navigate] = useLocation();
  if (!open) return null;
  const close = () => {
    setDy(0);
    setFull(false);
  };
  return (
    <div
      className="fixed inset-0 z-50 flex flex-col bg-bg pt-safe pb-safe transition-transform duration-75"
      style={{ transform: `translateY(${dy}px)` }}
      role="dialog"
      aria-label="player"
      onClick={(e) => {
        // a click on the empty parts closes it, like a click on the empty bar opens it
        if (!(e.target as HTMLElement).closest("button, a, input, select, img, [role=slider], [data-no-close]")) close();
      }}
      onTouchStart={(e) => (start.current = e.touches[0].clientY)}
      onTouchMove={(e) => {
        if (start.current === null) return;
        const d = e.touches[0].clientY - start.current;
        if (tab === "now" || d > 0) setDy(Math.max(0, d));
      }}
      onTouchEnd={() => {
        if (dy > 120) close();
        else setDy(0);
        start.current = null;
      }}
    >
      <div className="flex items-center justify-between px-2 py-2">
        <IconButton label="close" onClick={close}>
          <ChevronDown size={24} />
        </IconButton>
        <div className="flex rounded-full bg-elev p-1 text-sm">
          {(["now", "queue"] as const).map((k) => (
            <button
              key={k}
              type="button"
              className={`rounded-full px-4 py-1.5 ${tab === k ? "bg-panel text-fg shadow" : "text-muted"}`}
              onClick={() => setTab(k)}
            >
              {k === "now" ? "now playing" : "queue"}
            </button>
          ))}
        </div>
        <span className="size-10">
          <CastButton size={20} />
        </span>
      </div>
      {tab === "queue" ? (
        <div data-no-close className="flex min-h-0 flex-1 flex-col">
          <QueueList className="min-h-0 flex-1" />
        </div>
      ) : (
        <div className="mx-auto flex w-full max-w-lg min-h-0 flex-1 flex-col justify-end gap-6 px-6 pb-6">
          <div className="flex min-h-0 flex-1 items-center justify-center">
            <NowPlayingArt releaseId={t?.releaseId} artist={t?.albumArtist ?? t?.artist} album={t?.album ?? t?.release} />
          </div>
          {t && (
            <div>
              <div className="flex items-start gap-3">
                <div className="min-w-0 flex-1">
                  <div className="truncate text-xl font-semibold">{t.title}</div>
                  <div className="truncate text-muted">
                    <ArtistLink t={t} onGo={close} />
                  </div>
                  {genreLabel(t) && <div className="truncate text-xs text-muted">{genreLabel(t)}</div>}
                </div>
                <div className="flex flex-col items-end gap-1">
                  <Badge b={trackBadge(t)} />
                  <StreamInfo />
                </div>
                <FavButton kind="tracks" id={t.id} />
              </div>
              {/* its own line, the whole width: the badges and the heart sit above it; desktop: [cp] at its end */}
              <div className="mt-1 flex min-w-0 items-center gap-2">
                <button
                  type="button"
                  className="flex min-w-0 flex-1 items-center gap-1 text-left text-xs text-muted hover:text-accent"
                  title={t.release}
                  onClick={() => {
                    close();
                    navigate(`/f/${t.releaseId}`);
                  }}
                >
                  <FolderOpen size={13} className="shrink-0" />
                  <Marquee className="font-mono">{t.release}</Marquee>
                </button>
                <CopyNowPlaying t={t} />
              </div>
            </div>
          )}
          <div>
            <ProgressBar />
            <div className="flex items-center justify-between gap-2">
              <TimeText kind="current" />
              <div className="flex items-center gap-2">
                <AudiobookSpeedButton big />
                <CastLabel className="text-xs" />
              </div>
              <TimeText kind="remaining" />
            </div>
          </div>
          <TransportControls big />
        </div>
      )}
    </div>
  );
}
