import { Headphones, Music2, Pause } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { api } from "../api/client";
import type { NowPlaying } from "../api/types";
import { output } from "../player/output";
import { playerControls } from "../player/useAudioController";
import { useAppStore } from "../stores/app";
import { useChatStore } from "../stores/chat";
import { usePlayerStore } from "../stores/player";

const clock = (ms: number) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};

/** Where the other person is now: the reported position plus the time since the event arrived. */
function positionNow(np: NowPlaying, receivedAt: number) {
  const p = np.positionMs + (np.playing ? Date.now() - receivedAt : 0);
  return np.durationMs > 0 ? Math.min(p, np.durationMs) : p;
}

/** Play the same release from the same track, at about the same position. */
async function listenAlong(np: NowPlaying, receivedAt: number) {
  const notify = useAppStore.getState().notify;
  try {
    const all = await api.folderAllTracks(np.releaseId).catch(() => []);
    let tracks = all;
    let start = all.findIndex((t) => t.id === np.trackId);
    if (start < 0) {
      tracks = await api.tracksBatch([np.trackId]);
      start = 0;
    }
    if (!tracks.length) return notify("track not found");
    const pos = positionNow(np, receivedAt) / 1000;
    usePlayerStore.getState().playTracks(tracks, start);
    // jump once the engine knows the length of the new track
    let tries = 0;
    const seek = () => {
      if (output.duration > 0) {
        if (pos > 2) playerControls.seek(Math.min(pos, output.duration - 1));
      } else if (tries++ < 40) setTimeout(seek, 150);
    };
    setTimeout(seek, 150);
    notify("listening along");
  } catch (e) {
    notify((e as Error).message);
  }
}

/** "♪ Artist – Title  1:23 / 6:40" with a link to the release and a listen-along button. */
export function NowPlayingLine({ np, mine }: { np: NowPlaying; mine: boolean }) {
  const receivedAt = useChatStore((s) => s.onlineAt);
  const [, tick] = useState(0);
  useEffect(() => {
    if (!np.playing) return;
    const id = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(id);
  }, [np.playing]);
  const pos = positionNow(np, receivedAt);
  return (
    <div className="flex min-w-0 items-center gap-2 text-xs">
      {np.playing ? <Music2 size={13} className="shrink-0 animate-pulse text-accent" /> : <Pause size={13} className="shrink-0 text-muted" />}
      <Link href={`/f/${np.releaseId}`} className="min-w-0 flex-1 truncate hover:underline" title={np.release}>
        <span className="font-medium">{np.title}</span>
        {np.artist && <span className="text-muted"> – {np.artist}</span>}
        {np.device && <span className="text-muted"> · on {np.device}</span>}
      </Link>
      <span className="shrink-0 font-mono text-[11px] text-muted">
        {clock(pos)}
        {np.durationMs > 0 && ` / ${clock(np.durationMs)}`}
      </span>
      {!mine && (
        <button
          type="button"
          onClick={() => listenAlong(np, receivedAt)}
          title="listen along: same release, same position"
          className="inline-flex shrink-0 items-center gap-1 rounded-full border border-line px-2 py-0.5 text-[11px] hover:border-accent hover:text-accent"
        >
          <Headphones size={12} /> listen along
        </button>
      )}
    </div>
  );
}
