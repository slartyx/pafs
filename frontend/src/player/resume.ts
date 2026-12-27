import { api } from "../api/client";
import type { BookProgress, Folder, Track } from "../api/types";
import { useAppStore } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";
import { usePlayerStore } from "../stores/player";

// Going on with an audiobook: the whole book goes into the queue, the player jumps to the stored
// track and starts a little before the stored position (to find back into the text).
//
// The start position is handed to the audio controller as a one-shot value keyed by the track: it
// is not player state (the position never is, see stores/player) and applies to the next load of
// that track only. The engine starts there for a direct stream (currentTime, a range request) and
// for a transcoded one (?t=) alike.

/** seconds the resume starts before the stored position */
const REWIND = 3;

let pending: { trackId: number; seconds: number } | null = null;

/** The start position for the next load of trackId, once; 0 when there is none. */
export function takeStartAt(trackId: number): number {
  const p = pending;
  pending = null;
  return p && p.trackId === trackId ? p.seconds : 0;
}

/** Where to go on: the index of the stored track and the second to start at. */
export function resumePoint(tracks: Track[], p: BookProgress | null | undefined): { index: number; seconds: number } {
  if (!p || p.finished || !tracks.length) return { index: 0, seconds: 0 };
  let index = p.trackId === null ? -1 : tracks.findIndex((t) => t.id === p.trackId);
  let positionMs = p.positionMs;
  if (index < 0) {
    // the stored track left the index (a rescan): the elapsed time still says where
    let before = 0;
    index = tracks.length - 1;
    positionMs = 0;
    for (let i = 0; i < tracks.length; i++) {
      const d = tracks[i].durationMs ?? 0;
      if (p.elapsedMs < before + d) {
        index = i;
        positionMs = p.elapsedMs - before;
        break;
      }
      before += d;
    }
  }
  return { index, seconds: Math.max(0, positionMs / 1000 - REWIND) };
}

/** Plays an audiobook: from where the user stopped ("resume"), or from the first track. */
export async function playBook(f: Pick<Folder, "id">, mode: "resume" | "start" = "resume") {
  const notify = useAppStore.getState().notify;
  try {
    const [tracks, stored] = await Promise.all([
      api.folderAllTracks(f.id),
      // ask the server: another device may have moved on since this tab loaded
      mode === "resume" ? api.folderProgress(f.id).catch(() => useAudiobooks.getState().progress.get(f.id) ?? null) : null,
    ]);
    if (!tracks.length) return notify("no tracks in this dir");
    if (stored) useAudiobooks.getState().setProgress(stored);
    const { index, seconds } = resumePoint(tracks, stored);
    pending = seconds > 0 ? { trackId: tracks[index].id, seconds } : null;
    usePlayerStore.getState().playTracks(tracks, index, false); // a book is never shuffled
  } catch {
    notify("could not load dir");
  }
}
