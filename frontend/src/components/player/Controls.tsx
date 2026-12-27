import { Pause, Play, Repeat, Repeat1, Shuffle, SkipBack, SkipForward, Volume1, Volume2, VolumeX } from "lucide-react";
import { castVolume } from "../../player/cast";
import { playerControls } from "../../player/useAudioController";
import { useAudiobooks } from "../../stores/audiobooks";
import { useCastStore } from "../../stores/cast";
import { currentItem, formatPlaybackSpeed, usePlayerStore } from "../../stores/player";
import { IconButton } from "../ui";

export function useIsAudiobookTrack(): boolean {
  const libId = usePlayerStore((s) => currentItem(s)?.track.libraryId);
  return useAudiobooks((s) => libId !== undefined && s.ids.has(libId));
}

export function SeekStepButton({ delta, big = false, className = "" }: { delta: -15 | 30; big?: boolean; className?: string }) {
  const has = usePlayerStore((s) => s.current >= 0);
  const label = delta < 0 ? `${delta}s` : `+${delta}s`;
  return (
    <button
      type="button"
      disabled={!has}
      aria-label={delta < 0 ? `rewind ${Math.abs(delta)} seconds` : `forward ${delta} seconds`}
      title={delta < 0 ? `back ${Math.abs(delta)}s` : `forward ${delta}s`}
      onClick={(e) => {
        e.stopPropagation();
        playerControls.seekRelative(delta);
      }}
      className={`inline-flex shrink-0 items-center justify-center rounded-md font-mono tabular-nums transition-colors hover:bg-elev hover:text-fg disabled:opacity-40 ${
        big ? "h-10 px-2 text-xs text-fg" : "h-8 px-1.5 text-[11px] text-muted"
      } ${className}`}
    >
      {label}
    </button>
  );
}

export function AudiobookSpeedButton({ big = false, className = "" }: { big?: boolean; className?: string }) {
  const isBook = useIsAudiobookTrack();
  const speed = usePlayerStore((s) => s.audiobookSpeed);
  const cycle = usePlayerStore((s) => s.cycleAudiobookSpeed);
  if (!isBook) return null;
  const active = Math.abs(speed - 1) >= 0.01;
  const text = `[${formatPlaybackSpeed(speed)}]`;
  return (
    <button
      type="button"
      aria-label={`playback speed ${formatPlaybackSpeed(speed)}`}
      title="audiobook playback speed (click to cycle)"
      onClick={(e) => {
        e.stopPropagation();
        cycle();
      }}
      className={`inline-flex shrink-0 items-center justify-center rounded font-mono tabular-nums transition-colors ${
        big ? "h-8 px-2 text-xs" : "h-7 px-1.5 text-[11px]"
      } ${
        active
          ? "bg-accent/15 font-semibold text-accent hover:bg-accent/25"
          : "text-muted hover:bg-elev hover:text-fg"
      } ${className}`}
    >
      {text}
    </button>
  );
}

export function PlayPause({ size = 20, className = "" }: { size?: number; className?: string }) {
  const playing = usePlayerStore((s) => s.isPlaying);
  const has = usePlayerStore((s) => s.current >= 0);
  return (
    <button
      type="button"
      disabled={!has}
      aria-label={playing ? "pause" : "play"}
      title={playing ? "pause (space)" : "play (space)"}
      onClick={(e) => {
        e.stopPropagation();
        playerControls.togglePlay();
      }}
      className={`inline-flex shrink-0 items-center justify-center rounded-full bg-fg text-bg transition-transform hover:scale-105 active:scale-95 disabled:opacity-40 ${className}`}
    >
      {playing ? <Pause size={size} fill="currentColor" /> : <Play size={size} fill="currentColor" className="translate-x-px" />}
    </button>
  );
}

export function TransportControls({ big = false }: { big?: boolean }) {
  const repeat = usePlayerStore((s) => s.repeat);
  const shuffle = usePlayerStore((s) => s.shuffle);
  const s = big ? 24 : 18;
  return (
    <div className={`flex items-center ${big ? "justify-between" : "gap-0.5 sm:gap-1"}`}>
      <IconButton label={shuffle ? "shuffle off" : "shuffle on"} active={shuffle} onClick={() => usePlayerStore.getState().toggleShuffle()}>
        <Shuffle size={big ? 20 : 16} />
      </IconButton>
      <IconButton label="previous" onClick={playerControls.prev} className={big ? "size-12" : "size-9"}>
        <SkipBack size={s} fill="currentColor" />
      </IconButton>
      <SeekStepButton delta={-15} big={big} />
      <PlayPause size={big ? 28 : 18} className={big ? "size-16" : "size-10"} />
      <SeekStepButton delta={30} big={big} />
      <IconButton
        label="next"
        onClick={(e) => {
          e.stopPropagation();
          playerControls.next();
        }}
        className={big ? "size-12" : "size-9"}
      >
        <SkipForward size={s} fill="currentColor" />
      </IconButton>
      <IconButton
        label={repeat === "off" ? "repeat: off" : repeat === "all" ? "repeat: all" : "repeat: track"}
        active={repeat !== "off"}
        onClick={() => usePlayerStore.getState().cycleRepeat()}
      >
        {repeat === "one" ? <Repeat1 size={big ? 20 : 16} /> : <Repeat size={big ? 20 : 16} />}
      </IconButton>
      {!big && <AudiobookSpeedButton />}
    </div>
  );
}

/** Local volume, or the device volume while a device plays. */
export function VolumeControl() {
  const localVolume = usePlayerStore((s) => s.volume);
  const localMuted = usePlayerStore((s) => s.muted);
  const cast = useCastStore((s) => (s.active ? s.sessions[s.active] : undefined));
  const casting = useCastStore((s) => s.active !== null);
  const volume = casting ? (cast?.volume ?? 1) : localVolume;
  const muted = casting ? !!cast?.muted : localMuted;
  const setVolume = (v: number) => (casting ? castVolume(v, false) : usePlayerStore.getState().setVolume(v));
  const toggleMute = () => (casting ? castVolume(volume, !muted) : usePlayerStore.getState().toggleMute());
  const Icon = muted || volume === 0 ? VolumeX : volume < 0.5 ? Volume1 : Volume2;
  return (
    <div className="flex items-center gap-1">
      <IconButton label={muted ? "unmute" : "mute"} onClick={toggleMute}>
        <Icon size={18} />
      </IconButton>
      <input
        type="range"
        className="seek w-24"
        min={0}
        max={1}
        step={0.01}
        value={muted ? 0 : volume}
        style={{ ["--p" as string]: `${(muted ? 0 : volume) * 100}%` }}
        aria-label="volume"
        onChange={(e) => setVolume(Number(e.currentTarget.value))}
        onKeyDown={(e) => e.stopPropagation()}
      />
    </div>
  );
}
