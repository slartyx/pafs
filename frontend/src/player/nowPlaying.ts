import { api } from "../api/client";
import { castingTo, useCastStore } from "../stores/cast";
import { currentItem, usePlayerStore } from "../stores/player";
import { output } from "./output";

/**
 * Tells the chat what this tab is playing: track id, play state and position, sent when the
 * track changes, on play/pause and after seeking (never while just playing along). Off when
 * the user does not want to share it.
 */
const KEY = "pafs.shareListening";

export function sharingListening(): boolean {
  try {
    return localStorage.getItem(KEY) !== "off";
  } catch {
    return true;
  }
}

export function setSharingListening(on: boolean) {
  try {
    localStorage.setItem(KEY, on ? "on" : "off");
  } catch {
    /* blocked */
  }
  reportNowPlaying(true);
}

/** Id of this browser tab: the server keeps one report per tab and shows the one that plays. */
export const TAB_ID = Math.random().toString(36).slice(2, 12);

let last: { trackId: number | null; playing: boolean; pos: number; at: number; device?: string } | null = null;
let timer: ReturnType<typeof setTimeout> | null = null;
let pendingForce = false;

/**
 * Debounced; force = send even if nothing seems to have changed (e.g. after a reconnect). A new
 * track is sent at once: with the phone locked, timers can be held back for a long time.
 */
export function reportNowPlaying(force = false) {
  pendingForce ||= force;
  if (timer) clearTimeout(timer);
  timer = null;
  const s = usePlayerStore.getState();
  const trackId = (sharingListening() ? currentItem(s)?.track.id : undefined) ?? null;
  if (last && last.trackId !== trackId) {
    flush();
    return;
  }
  timer = setTimeout(flush, 400);
}

function flush() {
  timer = null;
  const force = pendingForce;
  pendingForce = false;
  send(force);
}

function send(force: boolean) {
  const s = usePlayerStore.getState();
  const item = sharingListening() ? currentItem(s) : undefined;
  const trackId = item?.track.id ?? null;
  const playing = !!item && s.isPlaying;
  const pos = Math.round(output.currentTime * 1000);
  const device = castingTo()?.name;
  const now = Date.now();
  if (!force && last && last.trackId === trackId && last.playing === playing && last.device === device) {
    // same track and state: only a jump (seek) is worth telling
    const expected = last.pos + (playing ? now - last.at : 0);
    if (trackId === null || Math.abs(expected - pos) < 3000) return;
  }
  last = { trackId, playing, pos, at: now, device };
  api.nowPlaying(TAB_ID, trackId, playing, pos, device).catch(() => {
    last = null; // try again with the next change
  });
}

/** Watches the player store for track and play-state changes (and the cast device). */
export function watchNowPlaying(): () => void {
  const a = usePlayerStore.subscribe((s, prev) => {
    if (currentItem(s)?.uid !== currentItem(prev)?.uid || s.isPlaying !== prev.isPlaying) reportNowPlaying();
  });
  const b = useCastStore.subscribe((s, prev) => {
    if (s.active !== prev.active) reportNowPlaying();
  });
  return () => {
    a();
    b();
  };
}
