import { create } from "zustand";
import type { Track } from "../api/types";
import { audioEngine } from "../player/engine";
import { inAudiobookLibrary } from "./audiobooks";

export type Repeat = "off" | "all" | "one";

export const AUDIOBOOK_SPEEDS = [1, 1.25, 1.5, 1.75, 2] as const;

export function formatPlaybackSpeed(s: number): string {
  return Number.isInteger(s) ? `${s}.0x` : `${s}x`;
}

/** A queue entry; uid keeps the same track twice in the queue apart. */
export interface QueueItem {
  uid: string;
  track: Track;
}

let seq = 0;
const uid = () => `${Date.now().toString(36)}-${(seq++).toString(36)}-${Math.random().toString(36).slice(2, 7)}`;
const wrap = (tracks: Track[], uids?: string[]): QueueItem[] =>
  tracks.map((track, i) => ({ uid: uids?.length === tracks.length ? uids[i] : uid(), track }));

function shuffled<T>(a: T[]): T[] {
  const r = a.slice();
  for (let i = r.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [r[i], r[j]] = [r[j], r[i]];
  }
  return r;
}

/**
 * Note: no currentTime here. Playback progress lives in the audio engine and is read by the
 * progress bar and time display only, so lists and layout never re-render while playing.
 */
export interface PlayerState {
  queue: QueueItem[];
  current: number; // index into queue, -1 = nothing loaded
  original: QueueItem[] | null; // order before shuffle, to restore it
  isPlaying: boolean;
  volume: number;
  muted: boolean;
  repeat: Repeat;
  shuffle: boolean;
  audiobookSpeed: number;

  playTracks(tracks: Track[], start?: number, shuffle?: boolean): void;
  enqueue(tracks: Track[]): void;
  playNext(tracks: Track[]): void;
  jumpTo(index: number): void;
  next(): void;
  prev(): void;
  advance(uid: string): void;
  removeAt(index: number): void;
  move(from: number, to: number): void;
  clear(): void;
  setPlaying(playing: boolean): void;
  togglePlay(): void;
  setVolume(v: number): void;
  toggleMute(): void;
  cycleRepeat(): void;
  toggleShuffle(): void;
  setAudiobookSpeed(speed: number): void;
  cycleAudiobookSpeed(): void;
}

/** Next index for automatic advance (manual=false) or the next button (manual=true). */
export function upcomingIndex(s: Pick<PlayerState, "queue" | "current" | "repeat">, manual = false): number {
  if (s.current < 0 || s.queue.length === 0) return -1;
  if (s.repeat === "one" && !manual) return s.current;
  if (s.current + 1 < s.queue.length) return s.current + 1;
  return s.repeat === "all" ? 0 : -1;
}

const STORAGE = "pafs.player";
const SPEED_STORAGE = "pafs.player.audiobookSpeed";
const MAX_SAVED = 3000;

interface Saved {
  queue: Track[];
  uids?: string[]; // kept, so a cast device that plays this queue is found again after a reload
  current: number;
  volume: number;
  muted: boolean;
  repeat: Repeat;
  shuffle: boolean;
  audiobookSpeed?: number;
}

function loadSpeed(): number {
  try {
    const raw = localStorage.getItem(SPEED_STORAGE);
    if (raw) {
      const n = Number(raw);
      if (Number.isFinite(n) && n >= 0.5 && n <= 3) return n;
    }
  } catch {
    /* blocked */
  }
  return 1;
}

function load(): Partial<PlayerState> {
  const audiobookSpeed = loadSpeed();
  try {
    const raw = localStorage.getItem(STORAGE);
    if (!raw) return { audiobookSpeed };
    const s = JSON.parse(raw) as Saved;
    const queue = wrap(s.queue ?? [], s.uids);
    return {
      queue,
      current: queue.length ? Math.min(Math.max(s.current, 0), queue.length - 1) : -1,
      volume: typeof s.volume === "number" ? s.volume : 1,
      muted: !!s.muted,
      repeat: s.repeat ?? "off",
      shuffle: !!s.shuffle,
      audiobookSpeed: typeof s.audiobookSpeed === "number" && s.audiobookSpeed >= 0.5 && s.audiobookSpeed <= 3 ? s.audiobookSpeed : audiobookSpeed,
    };
  } catch {
    return { audiobookSpeed };
  }
}

export const usePlayerStore = create<PlayerState>()((set, get) => ({
  queue: [],
  current: -1,
  original: null,
  isPlaying: false,
  volume: 1,
  muted: false,
  repeat: "off",
  shuffle: false,
  audiobookSpeed: 1,
  ...load(),

  playTracks(tracks, start = 0, shuffle) {
    if (!tracks.length) return;
    audioEngine.unlock();
    let queue = wrap(tracks);
    const isBook = tracks.some((t) => inAudiobookLibrary(t.libraryId));
    const useShuffle = isBook ? false : (shuffle ?? get().shuffle);
    let current = Math.min(Math.max(start, 0), queue.length - 1);
    let original: QueueItem[] | null = null;
    if (useShuffle) {
      original = queue;
      const first = shuffle ? queue[Math.floor(Math.random() * queue.length)] : queue[current];
      queue = [first, ...shuffled(queue.filter((q) => q !== first))];
      current = 0;
    }
    set({ queue, current, original, shuffle: useShuffle, isPlaying: true });
  },

  enqueue(tracks) {
    const items = wrap(tracks);
    set((s) => ({
      queue: [...s.queue, ...items],
      original: s.original ? [...s.original, ...items] : null,
      current: s.current < 0 ? 0 : s.current,
    }));
  },

  playNext(tracks) {
    const items = wrap(tracks);
    set((s) => {
      const at = s.current + 1;
      return {
        queue: [...s.queue.slice(0, at), ...items, ...s.queue.slice(at)],
        original: s.original ? [...s.original, ...items] : null,
        current: s.current < 0 ? 0 : s.current,
      };
    });
  },

  jumpTo(index) {
    if (index < 0 || index >= get().queue.length) return;
    audioEngine.unlock();
    set({ current: index, isPlaying: true });
  },

  next() {
    const i = upcomingIndex(get(), true);
    if (i >= 0) {
      audioEngine.unlock();
      set({ current: i });
    }
  },

  prev() {
    const s = get();
    if (s.current > 0) set({ current: s.current - 1 });
    else if (s.repeat === "all" && s.queue.length) set({ current: s.queue.length - 1 });
  },

  advance(id) {
    const i = get().queue.findIndex((q) => q.uid === id);
    if (i >= 0) set({ current: i, isPlaying: true });
  },

  removeAt(index) {
    set((s) => {
      if (index < 0 || index >= s.queue.length) return s;
      const removed = s.queue[index];
      const queue = s.queue.filter((_, i) => i !== index);
      let current = s.current;
      if (index < current) current--;
      else if (index === current) current = Math.min(current, queue.length - 1);
      return {
        queue,
        current,
        original: s.original ? s.original.filter((q) => q !== removed) : null,
        isPlaying: queue.length ? s.isPlaying : false,
      };
    });
  },

  move(from, to) {
    set((s) => {
      if (from === to || from < 0 || to < 0 || from >= s.queue.length || to >= s.queue.length) return s;
      const queue = s.queue.slice();
      const [it] = queue.splice(from, 1);
      queue.splice(to, 0, it);
      const cur = s.queue[s.current];
      return { queue, current: cur ? queue.indexOf(cur) : -1 };
    });
  },

  clear() {
    set({ queue: [], current: -1, original: null, isPlaying: false });
  },

  setPlaying(isPlaying) {
    if (isPlaying) audioEngine.unlock();
    set({ isPlaying: isPlaying && get().current >= 0 });
  },

  togglePlay() {
    get().setPlaying(!get().isPlaying);
  },

  setVolume(volume) {
    set({ volume: Math.min(1, Math.max(0, volume)), muted: false });
  },

  toggleMute() {
    set((s) => ({ muted: !s.muted }));
  },

  cycleRepeat() {
    set((s) => ({ repeat: s.repeat === "off" ? "all" : s.repeat === "all" ? "one" : "off" }));
  },

  toggleShuffle() {
    set((s) => {
      const cur = s.queue[s.current];
      if (!s.shuffle) {
        const rest = s.queue.filter((q) => q !== cur);
        const queue = cur ? [cur, ...shuffled(rest)] : shuffled(rest);
        return { shuffle: true, original: s.queue, queue, current: cur ? 0 : -1 };
      }
      const queue = s.original ?? s.queue;
      return { shuffle: false, original: null, queue, current: cur ? queue.indexOf(cur) : -1 };
    });
  },

  setAudiobookSpeed(speed) {
    const next = Number.isFinite(speed) ? Math.min(3, Math.max(0.5, speed)) : 1;
    try {
      localStorage.setItem(SPEED_STORAGE, String(next));
    } catch {
      /* blocked */
    }
    set({ audiobookSpeed: next });
  },

  cycleAudiobookSpeed() {
    const cur = get().audiobookSpeed;
    const idx = AUDIOBOOK_SPEEDS.findIndex((v) => Math.abs(v - cur) < 0.01);
    const next = AUDIOBOOK_SPEEDS[(idx + 1) % AUDIOBOOK_SPEEDS.length];
    get().setAudiobookSpeed(next);
  },
}));

// persist queue and settings (not the play state)
let saveTimer: ReturnType<typeof setTimeout> | null = null;
usePlayerStore.subscribe((s, prev) => {
  if (s.queue === prev.queue && s.current === prev.current && s.volume === prev.volume && s.muted === prev.muted &&
    s.repeat === prev.repeat && s.shuffle === prev.shuffle && s.audiobookSpeed === prev.audiobookSpeed) return;
  if (saveTimer) clearTimeout(saveTimer);
  saveTimer = setTimeout(() => {
    try {
      const start = Math.max(0, s.current - 100);
      const saved: Saved = {
        queue: s.queue.slice(start, start + MAX_SAVED).map((q) => q.track),
        uids: s.queue.slice(start, start + MAX_SAVED).map((q) => q.uid),
        current: s.current - start,
        volume: s.volume,
        muted: s.muted,
        repeat: s.repeat,
        shuffle: s.shuffle,
        audiobookSpeed: s.audiobookSpeed,
      };
      localStorage.setItem(STORAGE, JSON.stringify(saved));
    } catch {
      /* storage full or blocked */
    }
  }, 400);
});

export const currentItem = (s: PlayerState): QueueItem | undefined => s.queue[s.current];
