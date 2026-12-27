import { api } from "../api/client";
import { currentItem, usePlayerStore } from "../stores/player";
import { audioEngine } from "./engine";
import { output } from "./output";

/**
 * Listening history: a track counts as played once it actually ran 30 s (or half of a shorter
 * track). Only real listening counts: paused time and jumps (seeking) are not added. Each queue
 * entry is reported once per play-through. While a cast device plays, the server counts.
 */
let uid: string | null = null;
let listened = 0;
let lastT: number | null = null;
let reported = false;

function onTime() {
  const s = usePlayerStore.getState();
  const item = currentItem(s);
  if (!item || output.casting) return;
  const { current, duration } = audioEngine.getTimeSnapshot();
  if (item.uid !== uid || (lastT !== null && current < lastT - 2 && current < 3)) {
    // another track, or the same entry started again (repeat one)
    uid = item.uid;
    listened = 0;
    reported = false;
    lastT = current;
    return;
  }
  if (s.isPlaying && lastT !== null) {
    const d = current - lastT;
    if (d > 0 && d <= 2) listened += d;
  }
  lastT = current;
  const needed = duration > 0 ? Math.min(30, duration / 2) : 30;
  if (!reported && listened >= needed) {
    reported = true;
    api.recordPlay(item.track.id).catch(() => {
      reported = false; // try again on the next tick
    });
  }
}

/** Starts counting; returns the stop function. */
export function trackPlays(): () => void {
  return audioEngine.subscribeTime(onTime);
}
