import { api } from "../api/client";
import { inAudiobookLibrary, useAudiobooks } from "../stores/audiobooks";
import { useCastStore } from "../stores/cast";
import { currentItem, upcomingIndex, usePlayerStore } from "../stores/player";
import { audioEngine } from "./engine";
import { output } from "./output";

/**
 * Audiobook progress: while a track of an audiobook library plays, its position is stored on the
 * server every 15 s, and at once on pause, after a seek, when the track changes and when the tab
 * is closed. The server works out the rest (the place in the whole book, finished or not), so
 * the book goes on at the same place in any browser or Subsonic app.
 *
 * Music tracks are never reported. The position is read from the output (local decks or a cast
 * device) when it is sent; nothing of it is kept in the player store.
 */
const EVERY = 15_000; // ms between reports while playing
const SETTLE = 3_000; // ms a new track plays before its first report (skipping through chapters)

let uid: string | null = null;
let lastSent = 0; // when the last report left
let lastTick: number | null = null; // position (s) at the last tick
let dirty = false; // the position moved since the last report

/** The audiobook track that plays here, with its position; null for music or nothing. */
function current(): { trackId: number; positionMs: number; uid: string; atEnd: boolean } | null {
  const s = usePlayerStore.getState();
  const item = currentItem(s);
  if (!item || !inAudiobookLibrary(item.track.libraryId)) return null;
  // the local decks may still hold the track before: its time is not this track's
  if (!output.casting && audioEngine.activeUid !== item.uid) return null;
  const pos = output.currentTime;
  const dur = output.duration;
  return {
    trackId: item.track.id,
    positionMs: Math.max(0, Math.round(pos * 1000)),
    uid: item.uid,
    atEnd: dur > 0 && dur - pos <= 1.5 && upcomingIndex(s) < 0,
  };
}

function send(ended = false, keepalive = false) {
  const c = current();
  if (!c) return;
  lastSent = Date.now();
  dirty = false;
  api.reportProgress(c.trackId, c.positionMs, ended, keepalive).then(
    (p) => p && useAudiobooks.getState().setProgress(p),
    () => {
      dirty = true; // the next tick or pause tries again
    },
  );
}

function onTime() {
  const c = current();
  if (!c) {
    uid = null;
    lastTick = null;
    return;
  }
  const t = c.positionMs / 1000;
  if (c.uid !== uid) {
    // another track: its first report follows once it has played a moment
    uid = c.uid;
    lastTick = t;
    lastSent = Date.now() - EVERY + SETTLE;
    dirty = true;
    return;
  }
  const jumped = lastTick !== null && Math.abs(t - lastTick) > 3; // a seek
  if (lastTick !== t) dirty = true;
  lastTick = t;
  if (jumped) send();
  else if (usePlayerStore.getState().isPlaying && Date.now() - lastSent >= EVERY) send();
}

/** Immediate progress report after an explicit seek on an audiobook track. */
export function flushProgress() {
  if (current()) send(false);
}

/** Starts reporting; returns the stop function. */
export function trackProgress(): () => void {
  const offTime = output.subscribeTime(onTime);
  const offStore = usePlayerStore.subscribe((s, prev) => {
    if (prev.isPlaying && !s.isPlaying) {
      // paused, or the last track ran out
      const c = current();
      if (c) send(c.atEnd);
    }
  });
  const offCast = useCastStore.subscribe((s, prev) => {
    if (s.active !== prev.active) uid = null; // the output changed: start over with its time
  });
  const leave = () => {
    if (dirty) send(false, true);
  };
  const hidden = () => {
    if (document.visibilityState === "hidden") leave();
  };
  window.addEventListener("pagehide", leave);
  document.addEventListener("visibilitychange", hidden);
  return () => {
    offTime();
    offStore();
    offCast();
    window.removeEventListener("pagehide", leave);
    document.removeEventListener("visibilitychange", hidden);
  };
}
