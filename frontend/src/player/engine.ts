// Dual-deck audio engine for gapless playback.
//
// Two persistent <audio> elements: the active deck plays, the standby deck preloads the next
// track once the active one has less than 15 s left (25 % for short tracks). In the last 500 ms
// a 20 ms timer watches the active deck; at <= 40 ms remaining and standby.readyState >= 3 the
// standby deck starts and the roles swap. "ended" stays as the fallback for throttled
// background tabs (iOS/Android lock screen), where timers run late or not at all.
//
// The engine knows nothing about the queue: the controller hands it callbacks.
//
// Transcoded ("live") sources have no length and no byte ranges: the deck shows offset +
// element time, takes the duration from the index, and seeks by loading the stream again from
// the new second (?t=). They switch on "ended" only, so they are not quite gapless.

/** A track to play. */
export interface Source {
  uid: string;
  /** the URL from the start; for live sources from t seconds */
  url(t: number): string;
  live: boolean;
  /** seconds, from the index (a live stream does not know its length) */
  duration: number;
  /** what plays, e.g. "flac [direct]" or "flac -> opus 128k" */
  label: string;
}


export interface EngineCallbacks {
  /** next track for automatic advance (respects repeat/shuffle), or null at the end */
  getUpcoming(): Source | null;
  /** the engine moved on to uid (deck switch or ended fallback) */
  onAdvance(uid: string): void;
  /** the last track ended and there is nothing to play */
  onEnded(): void;
  onPlayState(playing: boolean): void;
  onError(uid: string): void;
  /** duration known / seek done / play state changed: time to refresh MediaSession position */
  onPosition(): void;
}

export interface TimeSnapshot {
  /** whole seconds, so subscribers re-render at most once per second */
  current: number;
  duration: number;
}

const SWITCH_WINDOW = 0.5; // s before the end: start the fast check
const SWITCH_AT = 0.04; // s before the end: start the standby deck
const CHECK_MS = 20;

function silentWav(): string {
  const samples = 800; // 0.1 s at 8 kHz, 8 bit mono
  const buf = new Uint8Array(44 + samples);
  const v = new DataView(buf.buffer);
  const str = (o: number, s: string) => [...s].forEach((c, i) => (buf[o + i] = c.charCodeAt(0)));
  str(0, "RIFF");
  v.setUint32(4, 36 + samples, true);
  str(8, "WAVEfmt ");
  v.setUint32(16, 16, true);
  v.setUint16(20, 1, true);
  v.setUint16(22, 1, true);
  v.setUint32(24, 8000, true);
  v.setUint32(28, 8000, true);
  v.setUint16(32, 1, true);
  v.setUint16(34, 8, true);
  str(36, "data");
  v.setUint32(40, samples, true);
  buf.fill(128, 44);
  let bin = "";
  buf.forEach((b) => (bin += String.fromCharCode(b)));
  return "data:audio/wav;base64," + btoa(bin);
}

class AudioEngine {
  private decks: HTMLAudioElement[] = [];
  private uids: (string | null)[] = [null, null];
  private srcs: (Source | null)[] = [null, null];
  private offsets = [0, 0]; // live sources: second the stream on the deck starts at
  private a = 0;
  private rate = 1;
  private unlocked = false;
  private timer: ReturnType<typeof setInterval> | null = null;
  private cb: EngineCallbacks | null = null;
  private listeners = new Set<() => void>();
  private snap: TimeSnapshot = { current: 0, duration: 0 };
  private silent = "";

  constructor() {
    if (typeof Audio === "undefined") return;
    this.decks = [this.makeDeck(0), this.makeDeck(1)];
  }

  attach(cb: EngineCallbacks) {
    this.cb = cb;
  }

  private makeDeck(i: number): HTMLAudioElement {
    const el = new Audio();
    el.preload = "auto";
    el.preservesPitch = true;
    const isActive = () => i === this.a;
    for (const ev of ["timeupdate", "seeked", "loadedmetadata"]) el.addEventListener(ev, () => isActive() && this.onTime());
    el.addEventListener("durationchange", () => {
      if (!isActive()) return;
      this.onTime();
      this.cb?.onPosition();
    });
    el.addEventListener("play", () => {
      if (!isActive()) return;
      this.cb?.onPlayState(true);
      this.cb?.onPosition();
    });
    el.addEventListener("pause", () => {
      if (!isActive() || el.ended) return;
      this.cb?.onPlayState(false);
      this.cb?.onPosition();
    });
    el.addEventListener("ended", () => isActive() && this.handleEnded());
    el.addEventListener("error", () => {
      const uid = this.uids[i];
      if (!el.getAttribute("src") || el.src.startsWith("data:")) return;
      if (isActive()) {
        if (uid) this.cb?.onError(uid);
      } else {
        this.uids[i] = null; // broken preload: the ended fallback loads it again on the active deck
      }
    });
    return el;
  }

  private get active() {
    return this.decks[this.a];
  }

  private get standby() {
    return this.decks[1 - this.a];
  }

  get activeUid(): string | null {
    return this.uids[this.a];
  }

  get standbyUid(): string | null {
    return this.uids[1 - this.a];
  }

  get currentTime(): number {
    return (this.active?.currentTime ?? 0) + this.offsets[this.a];
  }

  get duration(): number {
    const src = this.srcs[this.a];
    if (src?.live) return src.duration;
    const d = this.active?.duration;
    return d && isFinite(d) ? d : (src?.duration ?? 0);
  }

  /** the source on the active deck */
  get activeSource(): Source | null {
    return this.srcs[this.a];
  }

  get paused(): boolean {
    return this.active?.paused ?? true;
  }

  /**
   * Must run inside the first user gesture (tap on play): starts and pauses a silent clip on the
   * standby deck so mobile browsers later allow it to start without a gesture (locked screen).
   */
  unlock() {
    if (this.unlocked || !this.decks.length) return;
    this.unlocked = true;
    const s = this.standby;
    if (!s.getAttribute("src")) {
      this.silent ||= silentWav();
      s.src = this.silent;
      s.play()
        .then(() => {
          if (s.src === this.silent) s.pause();
        })
        .catch(() => {});
    }
  }

  /**
   * Hard load on the active deck (user picked a track). Reuses the standby deck when it already
   * holds it. startAt (s) continues a track elsewhere, e.g. coming back from a cast device.
   */
  load(src: Source, autoplay: boolean, startAt = 0) {
    if (!this.decks.length) return;
    this.stopTimer();
    if (this.standbyUid === src.uid && !(src.live && startAt > 0)) {
      const old = this.active;
      this.a = 1 - this.a;
      this.reset(old, 1 - this.a);
      if (!src.live) this.active.currentTime = startAt;
    } else {
      this.reset(this.standby, 1 - this.a);
      this.put(this.a, src, startAt);
    }
    if (autoplay) this.play();
    this.onTime();
    this.cb?.onPosition();
  }

  play() {
    const el = this.active;
    if (!el || !el.getAttribute("src")) return;
    el.preservesPitch = true;
    el.defaultPlaybackRate = this.rate;
    el.playbackRate = this.rate;
    el.play().catch((e: DOMException) => {
      if (e.name !== "AbortError") this.cb?.onPlayState(false);
    });
  }

  pause() {
    this.stopTimer();
    this.active?.pause();
  }

  stop() {
    this.stopTimer();
    if (!this.decks.length) return;
    this.reset(this.decks[0], 0);
    this.reset(this.decks[1], 1);
    this.onTime();
  }

  seek(t: number) {
    const el = this.active;
    if (!el || !this.duration) return;
    t = Math.max(0, Math.min(t, this.duration - 0.05));
    const src = this.srcs[this.a];
    if (src?.live) {
      // a live stream cannot jump: ask for it again from t
      const playing = !el.paused;
      this.put(this.a, src, t);
      if (playing) this.play();
      this.onTime();
      this.cb?.onPosition();
    } else {
      el.currentTime = t;
    }
    if (this.duration - this.currentTime > SWITCH_WINDOW) this.stopTimer();
  }

  seekRelative(deltaSec: number) {
    this.seek(this.currentTime + deltaSec);
  }

  setPlaybackRate(rate: number) {
    const r = Number.isFinite(rate) && rate > 0 ? Math.min(3, Math.max(0.5, rate)) : 1;
    this.rate = r;
    for (const d of this.decks) {
      d.preservesPitch = true;
      d.defaultPlaybackRate = r;
      d.playbackRate = r;
    }
  }

  get playbackRate(): number {
    return this.rate;
  }

  /** puts src on deck i, starting at startAt seconds */
  private put(i: number, src: Source, startAt: number) {
    const el = this.decks[i];
    el.preservesPitch = true;
    el.defaultPlaybackRate = this.rate;
    if (src.live) {
      this.offsets[i] = startAt;
      el.src = src.url(startAt);
    } else {
      this.offsets[i] = 0;
      el.src = src.url(0);
      if (startAt > 0) el.currentTime = startAt; // before the metadata: the start position
    }
    el.playbackRate = this.rate;
    this.uids[i] = src.uid;
    this.srcs[i] = src;
  }

  setVolume(volume: number, muted: boolean) {
    for (const d of this.decks) {
      d.volume = volume; // ignored on iOS (hardware volume only)
      d.muted = muted;
    }
  }

  /**
   * Keeps the standby deck in line with the queue: drops a preload that is no longer the next
   * track (queue reordered, shuffle/repeat toggled, user skipped) and preloads inside the window.
   */
  syncStandby() {
    if (!this.cb || !this.decks.length || !this.activeUid) return;
    const up = this.cb.getUpcoming();
    const su = this.standbyUid;
    if (su && (!up || su !== up.uid)) {
      this.reset(this.standby, 1 - this.a);
    }
    if (up && !this.standbyUid && this.inPreloadWindow()) {
      const s = this.standby;
      s.preload = "auto";
      this.put(1 - this.a, up, 0);
      s.load();
    }
  }

  private inPreloadWindow(): boolean {
    const d = this.duration;
    if (!d) return false;
    const threshold = d < 60 ? Math.max(d * 0.25, 2) : 15;
    return d - this.currentTime <= threshold;
  }

  private onTime() {
    const cur = Math.floor(this.currentTime);
    const dur = Math.round(this.duration);
    if (cur !== this.snap.current || dur !== this.snap.duration) {
      this.snap = { current: cur, duration: dur };
      this.listeners.forEach((l) => l());
    }
    const el = this.active;
    if (!el || el.paused) return;
    this.syncStandby();
    // live sources switch on "ended": their length from the index is not exact to the millisecond
    if (!this.srcs[this.a]?.live && this.duration && this.duration - this.currentTime <= SWITCH_WINDOW && !this.timer) {
      this.timer = setInterval(() => this.checkSwitch(), CHECK_MS);
    }
  }

  private checkSwitch() {
    const el = this.active;
    const rem = this.duration - this.currentTime;
    if (el.paused || rem > SWITCH_WINDOW + 0.1) {
      this.stopTimer();
      return;
    }
    if (rem <= SWITCH_AT && this.standbyUid && this.standby.readyState >= 3) this.switchDecks();
  }

  private stopTimer() {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  private switchDecks() {
    this.stopTimer();
    const up = this.cb?.getUpcoming();
    if (!up || up.uid !== this.standbyUid) {
      this.reset(this.standby, 1 - this.a);
      return;
    }
    const old = this.active;
    const next = this.standby;
    this.a = 1 - this.a;
    next.preservesPitch = true;
    next.defaultPlaybackRate = this.rate;
    next.playbackRate = this.rate;
    next.play().catch((e: DOMException) => {
      if (e.name !== "AbortError") this.cb?.onPlayState(false);
    });
    this.reset(old, 1 - this.a);
    this.cb?.onAdvance(up.uid);
    this.onTime();
    this.cb?.onPosition();
  }

  /** Fallback when the fast check did not fire (background throttling) or nothing was preloaded. */
  private handleEnded() {
    this.stopTimer();
    const up = this.cb?.getUpcoming();
    if (!up) {
      this.cb?.onPlayState(false);
      this.cb?.onEnded();
      return;
    }
    if (this.standbyUid === up.uid) {
      this.switchDecks();
      return;
    }
    this.load(up, true);
    this.cb?.onAdvance(up.uid);
  }

  private reset(el: HTMLAudioElement, index: number) {
    el.pause();
    el.removeAttribute("src");
    el.load();
    this.uids[index] = null;
    this.srcs[index] = null;
    this.offsets[index] = 0;
  }

  // ---- time subscription (useSyncExternalStore) ----
  subscribeTime = (l: () => void) => {
    this.listeners.add(l);
    return () => this.listeners.delete(l);
  };

  getTimeSnapshot = () => this.snap;

  /** for debugging in the console: window.__pafsEngine.debug() */
  debug() {
    return this.decks.map((d, i) => ({
      deck: i === this.a ? "active" : "standby",
      uid: this.uids[i],
      src: d.getAttribute("src"),
      live: this.srcs[i]?.live,
      offset: this.offsets[i],
      readyState: d.readyState,
      paused: d.paused,
      t: d.currentTime,
      d: d.duration,
    }));
  }
}

export const audioEngine = new AudioEngine();
(globalThis as unknown as { __pafsEngine: AudioEngine }).__pafsEngine = audioEngine;
