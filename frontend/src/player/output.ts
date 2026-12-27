// Where the sound comes out: the local dual-deck engine or a cast device. Everything that shows
// or uses the playback position (progress bar, time display, MediaSession, now playing, seeking)
// goes through `output`, which follows whichever is active. Like the engine, the time snapshot
// changes at most once per second, so only the time display re-renders.

import type { CastStatus } from "../api/types";
import { useCastStore } from "../stores/cast";
import { audioEngine, type TimeSnapshot } from "./engine";

/** Position of a cast device: the last reported position, moved on while it plays. */
class CastClock {
  private st: CastStatus | null = null;
  private at = 0;
  private snap: TimeSnapshot = { current: 0, duration: 0 };
  private listeners = new Set<() => void>();
  private timer: ReturnType<typeof setInterval> | null = null;

  update(st: CastStatus | null) {
    this.st = st;
    this.at = performance.now();
    const running = !!st && st.state === "playing";
    if (running && !this.timer) this.timer = setInterval(() => this.tick(), 250);
    if (!running && this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
    this.tick();
  }

  /** optimistic jump (seek) before the device confirms it */
  jump(seconds: number) {
    if (this.st) this.update({ ...this.st, positionMs: seconds * 1000 });
  }

  get duration(): number {
    return this.st ? this.st.durationMs / 1000 : 0;
  }

  get currentTime(): number {
    if (!this.st) return 0;
    let p = this.st.positionMs / 1000;
    if (this.st.state === "playing") p += (performance.now() - this.at) / 1000;
    return this.duration ? Math.min(p, this.duration) : p;
  }

  private tick() {
    const cur = Math.floor(this.currentTime);
    const dur = Math.round(this.duration);
    if (cur !== this.snap.current || dur !== this.snap.duration) {
      this.snap = { current: cur, duration: dur };
      this.listeners.forEach((l) => l());
    }
  }

  subscribeTime = (l: () => void) => {
    this.listeners.add(l);
    return () => this.listeners.delete(l);
  };

  getTimeSnapshot = () => this.snap;
}

export const castClock = new CastClock();

const casting = () => useCastStore.getState().active !== null;

const listeners = new Set<() => void>();
const notify = (fromCast: boolean) => () => {
  if (fromCast === casting()) listeners.forEach((l) => l());
};
audioEngine.subscribeTime(notify(false));
castClock.subscribeTime(notify(true));
useCastStore.subscribe((s, prev) => {
  if (s.active !== prev.active) listeners.forEach((l) => l());
});

export const output = {
  get casting() {
    return casting();
  },
  get currentTime() {
    return casting() ? castClock.currentTime : audioEngine.currentTime;
  },
  get duration() {
    return casting() ? castClock.duration : audioEngine.duration;
  },
  subscribeTime(l: () => void) {
    listeners.add(l);
    return () => {
      listeners.delete(l);
    };
  },
  getTimeSnapshot: (): TimeSnapshot => (casting() ? castClock.getTimeSnapshot() : audioEngine.getTimeSnapshot()),
};
