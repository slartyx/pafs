// Playback quality: the original file, or a stream the server transcodes with ffmpeg.
//
// The choice is kept per browser (pafs.quality: a phone is no desktop); users.prefs holds the
// last choice as the start value for a new browser. "auto" plays the original on wifi / LAN and
// opus 128k on mobile data, with the data saver or on a slow connection (Network Information API).
// Browsers without that API (iOS Safari, Firefox) use "force transcode on mobile" on touch devices.
// A browser that cannot play Opus in WebM gets mp3 192k instead. A change applies from the next
// track on. For the tracks of an audiobook library "auto" transcodes to opus 64k: plenty for speech,
// and an hour of it is under 30 MB of mobile data.

import { create } from "zustand";
import { api } from "../api/client";
import type { Prefs, Track } from "../api/types";
import { inAudiobookLibrary } from "../stores/audiobooks";
import type { Source } from "./engine";

export const QUALITIES = [
  { name: "original", label: "original", desc: "direct play, the file as it is" },
  { name: "auto", label: "auto", desc: "original on wifi / lan, opus 128k (audiobooks: 64k) on mobile data, data saver or a slow connection" },
  { name: "opus192", label: "opus 192k", desc: "high quality transcode" },
  { name: "opus128", label: "opus 128k", desc: "balanced, mobile standard" },
  { name: "opus64", label: "opus 64k", desc: "low data, bandwidth saver" },
  { name: "mp3192", label: "mp3 192k", desc: "legacy compatibility" },
] as const;

export type Quality = (typeof QUALITIES)[number]["name"];
type Profile = Exclude<Quality, "original" | "auto">;

const label = (q: Quality) => QUALITIES.find((x) => x.name === q)?.label ?? q;
export const isQuality = (v: unknown): v is Quality => QUALITIES.some((x) => x.name === v);

interface NetworkInformation extends EventTarget {
  type?: string;
  effectiveType?: string;
  saveData?: boolean;
}
const connection = (): NetworkInformation | undefined =>
  (navigator as Navigator & { connection?: NetworkInformation }).connection;

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function write(key: string, v: string) {
  try {
    localStorage.setItem(key, v);
  } catch {
    /* blocked */
  }
}

interface QualityState {
  quality: Quality;
  forceMobile: boolean;
  /** the server has ffmpeg (from /api/auth/me) */
  serverCanTranscode: boolean;
  /** bumped when the network changes, so views showing it re-render */
  networkRev: number;
  /** what the local player plays now, e.g. "flac -> opus 128k" */
  playing: string;
  setQuality(q: Quality): void;
  setForceMobile(on: boolean): void;
}

const stored = read("pafs.quality");

export const useQualityStore = create<QualityState>()((set, get) => ({
  quality: isQuality(stored) ? stored : "original",
  forceMobile: read("pafs.forceMobile") === "on",
  serverCanTranscode: false,
  networkRev: 0,
  playing: "",
  setQuality(quality) {
    write("pafs.quality", quality);
    set({ quality });
    api.putPrefs({ quality }).catch(() => {}); // the start value for the next new browser
  },
  setForceMobile(forceMobile) {
    write("pafs.forceMobile", forceMobile ? "on" : "off");
    set({ forceMobile });
    get().setQuality(get().quality);
  },
}));

connection()?.addEventListener("change", () => useQualityStore.setState((s) => ({ networkRev: s.networkRev + 1 })));

/** After login: whether the server can transcode, and the user's quality for a new browser. */
export function adoptUserQuality(prefs: Prefs | undefined, serverCanTranscode: boolean) {
  useQualityStore.setState({ serverCanTranscode });
  if (read("pafs.quality") === null && isQuality(prefs?.quality)) {
    write("pafs.quality", prefs.quality);
    useQualityStore.setState({ quality: prefs.quality });
  }
}

/** Mobile data, data saver or a slow link (for "auto"). */
export function constrained(): boolean {
  const c = connection();
  if (c?.saveData) return true;
  if (c?.effectiveType && ["slow-2g", "2g", "3g"].includes(c.effectiveType)) return true;
  if (c?.type) return c.type === "cellular";
  // no network type known: the manual switch, on touch devices only
  return useQualityStore.getState().forceMobile && matchMedia("(pointer: coarse)").matches;
}

/** The network as "auto" sees it, for the settings page. */
export function networkInfo(): string {
  const c = connection();
  if (c?.saveData) return "data saver on";
  if (c?.type) return c.type + (c.effectiveType ? ` · ${c.effectiveType}` : "");
  if (c?.effectiveType) return `type unknown · ${c.effectiveType}`;
  return "unknown (this browser has no network api)";
}

let opusOk: boolean | null = null;
/** Opus in WebM; Safari before 15 and some older devices cannot. */
export function canPlayOpus(): boolean {
  if (opusOk === null) {
    try {
      opusOk = new Audio().canPlayType('audio/webm; codecs="opus"') !== "";
    } catch {
      opusOk = false;
    }
  }
  return opusOk;
}

/**
 * What actually plays now: "original" or a transcoding profile. For a track: what that track
 * plays as (audiobooks get the speech profile from "auto").
 */
export function effectiveProfile(track?: Pick<Track, "libraryId">): Profile | "original" {
  const s = useQualityStore.getState();
  if (!s.serverCanTranscode) return "original";
  let q: Quality = s.quality;
  if (q === "auto") q = !constrained() ? "original" : track && inAudiobookLibrary(track.libraryId) ? "opus64" : "opus128";
  if (q === "original") return "original";
  if (q.startsWith("opus") && !canPlayOpus()) return "mp3192";
  return q;
}

/** The source the player loads for a queue entry. */
export function sourceFor(track: Track, uid: string): Source {
  const p = effectiveProfile(track);
  const duration = (track.durationMs ?? 0) / 1000;
  if (p === "original") {
    return { uid, url: () => `/api/stream/${track.id}`, live: false, duration, label: `${track.format} [direct]` };
  }
  return {
    uid,
    url: (t) => `/api/stream/${track.id}?quality=${p}${t > 0 ? `&t=${t.toFixed(3)}` : ""}`,
    live: true,
    duration,
    label: `${track.format} -> ${label(p)}`,
  };
}
