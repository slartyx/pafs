import type { Folder, Track } from "../api/types";

/** Numbers as 1,234.5 (UI language is English). */
export const LOCALE = "en-US";

export function duration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || ms < 0 || !isFinite(ms)) return "–:––";
  const s = Math.round(ms / 1000);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
}

export function clock(sec: number): string {
  if (!isFinite(sec) || sec < 0) sec = 0;
  return duration(sec * 1000);
}

export function bytes(n: number): string {
  if (!n) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB", "PB"];
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)));
  return `${(n / 1024 ** i).toLocaleString(LOCALE, { maximumFractionDigits: i >= 3 ? 1 : 0 })} ${u[i]}`;
}

export function number(n: number): string {
  return n.toLocaleString(LOCALE);
}

/** "just now", "5 min ago", "today 21:14", "yesterday 21:14", else "10-16 21:14". */
export function ago(iso: string): string {
  const d = new Date(iso);
  const s = (Date.now() - d.getTime()) / 1000;
  const hm = time(d);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  const today = new Date();
  if (d.toDateString() === today.toDateString()) return `today ${hm}`;
  const y = new Date(today);
  y.setDate(today.getDate() - 1);
  if (d.toDateString() === y.toDateString()) return `yesterday ${hm}`;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hm}`;
}

const pad = (n: number) => String(n).padStart(2, "0");

/** 24 h clock: "21:14". */
export function time(d: Date): string {
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** ISO date: "2026-10-18". */
export function date(iso: string): string {
  const d = new Date(iso);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

export type Badge = { text: string; kind: "mp3" | "flac" | "hires" };

function lossless(bitDepth: number | null, sampleRate: number | null): Badge {
  const hires = (bitDepth ?? 16) > 16 || (sampleRate ?? 44100) > 48000;
  const sr = sampleRate ? `${(sampleRate / 1000).toLocaleString(LOCALE, { maximumFractionDigits: 1 })}` : "";
  return { text: `FLAC ${bitDepth ?? 16}/${sr}`, kind: hires ? "hires" : "flac" };
}

export function folderBadge(f: Folder): Badge | null {
  if (!f.formats) return null;
  if (f.formats & 2) return lossless(f.bitDepth, f.sampleRate);
  return { text: f.bitrate ? `MP3 ${f.bitrate}` : "MP3", kind: "mp3" };
}

export function trackBadge(t: Track): Badge {
  if (t.format === "flac") return lossless(t.bitDepth, t.sampleRate);
  return { text: t.bitrate ? `MP3 ${t.bitrate}` : "MP3", kind: "mp3" };
}

const tailRe = /-(\([^)]*\d[^)]*\)|\((?:WEB|CD|Vinyl|Promo)\)|(?:WEB|CDM?|CDS|CDR|MCD|VINYL|VLS|LP|SAT|DVB|CABLE|FM|LIVE|TAPE|DIGITAL|Promo[^-]*|(?:19|20)\d\d))(?=-|$)/i;

/**
 * Splits a release dir name for display: [artist, title, tail]. The tail (catalog number,
 * source, year, group) is shown dimmed; nothing is dropped, the parts concatenate to the name.
 */
export function splitReleaseName(name: string): [string, string, string] {
  let head = name.indexOf("_-_");
  if (head <= 0) head = name.indexOf("-");
  if (head <= 0) return [name, "", ""];
  const m = tailRe.exec(name.slice(head));
  const tail = m ? head + m.index : name.length;
  return [name.slice(0, head), name.slice(head, tail), name.slice(tail)];
}

const epTokenRe = /^(?:(?:folge|f|teil|kapitel|band|episode|akt|se|silber[\s_.\-]*edition|sonderedition|box)[\s_.\-]*0*\d{1,4}[a-z]?|0*\d{1,4})(?:[\s_.\-:]+|$)/i;

/**
 * Strips the redundant series/author prefix and raw episode token from a release dir name when a
 * series or author is selected, returning [cleanTitle, tail].
 */
export function splitSeriesReleaseName(name: string, hasEpisode = false): [string, string] {
  let head = name.indexOf("_-_");
  if (head <= 0) head = name.indexOf("-");
  const m = head > 0 ? tailRe.exec(name.slice(head)) : null;
  const tailIdx = m && head > 0 ? head + m.index : name.length;
  const rawBody = name.slice(0, tailIdx);
  const tail = name.slice(tailIdx);

  let body = rawBody;
  if (body.includes("_-_") || body.includes("--")) {
    const parts = body
      .split(/_-_|\-\-/)
      .map((p) => p.trim())
      .filter(Boolean);
    if (parts.length >= 2) {
      parts.shift();
      if (parts.length >= 2 && epTokenRe.test(parts[0])) {
        parts.shift();
      } else if (parts.length >= 3 && epTokenRe.test(parts[1])) {
        parts.splice(0, 2);
      }
      body = parts.join(" – ");
    }
  } else if (head > 0) {
    body = body.slice(head + 1);
  } else if (/^die\.drei\.fragezeichen\./i.test(body)) {
    body = body
      .replace(/^die\.drei\.fragezeichen\.(?:kids\.)?/i, "")
      .replace(/\.(?:hoerspiel|hoerbuch)\b.*$/i, "")
      .replace(/\./g, " ");
  }

  body = body.replace(/_+/g, " ").trim();
  if (hasEpisode) {
    const stripped = body.replace(epTokenRe, "").trim();
    if (stripped.length >= 2) body = stripped;
  }
  if (!body) return [rawBody.replace(/_+/g, " "), tail];
  return [body, tail];
}

/** Ninja_Tune_(ZEN) -> ["Ninja Tune", "ZEN"]; other names stay as they are. */
export function labelFolderName(name: string): [string, string | null] {
  const m = /^(.*)_\(([^)]+)\)$/.exec(name);
  if (!m) return [name, null];
  return [m[1].replace(/_+/g, " ").trim(), m[2]];
}

/** Loose label compare (like the backend's SameKey):"Ninja Tune Records" matches "Ninja_Tune". */
export function sameLabel(a: string | null | undefined, b: string | null | undefined): boolean {
  if (!a || !b) return false;
  const k = (s: string) =>
    s.toLowerCase().replace(/^the[\s_]+/, "").replace(/[^a-z0-9]/g, "").replace(/(records|recordings|recording|music|label|ltd|limited)$/, "");
  return k(a) === k(b);
}

/** Second line of a release row: genre (or series for audiobooks) first, then length and quality; Vinyl/CD etc. called out. */
export function releaseFacts(f: Folder): { genre: string | null; text: string; source: string | null; quality: Badge | null } {
  const parts = [`${f.relTracks} ${f.relTracks === 1 ? "track" : "tracks"}`, duration(f.durationMs)];
  let quality: Badge | null = null;
  if (f.formats & 2) quality = folderBadge(f);
  else if (f.bitrate) parts.push(String(f.bitrate));
  const source = f.source && f.source !== "WEB" ? f.source.charAt(0) + f.source.slice(1).toLowerCase() : null;
  return { genre: f.series || f.genre, text: parts.join(" · "), source, quality };
}

/** A long stretch of time: "14d 06h 32m", "5h 03m", "12m". */
export function span(ms: number): string {
  const m = Math.floor(Math.max(ms, 0) / 60_000);
  const d = Math.floor(m / 1440);
  const h = Math.floor((m % 1440) / 60);
  if (d) return `${d}d ${pad(h)}h ${pad(m % 60)}m`;
  if (h) return `${h}h ${pad(m % 60)}m`;
  return `${m}m`;
}

/** "House · Ninja Tune": genre and label of a track, whatever is known. */
export function genreLabel(t: Track): string {
  return [t.genre, t.label].filter(Boolean).join(" · ");
}

export function hours(ms: number): string {
  const h = ms / 3_600_000;
  return h >= 10 ? `${Math.round(h)} h` : h >= 1 ? `${h.toLocaleString(LOCALE, { maximumFractionDigits: 1 })} h` : duration(ms);
}

export function folderSubtitle(f: Folder): string {
  const parts: string[] = [];
  if (f.isRelease) {
    parts.push(`${f.relTracks} ${f.relTracks === 1 ? "track" : "tracks"}`, duration(f.durationMs));
  } else if (f.children) {
    parts.push(`${number(f.children)} dirs`);
  }
  if (f.label) parts.push(f.label);
  if (f.year) parts.push(String(f.year));
  return parts.join(" · ");
}
