import type { BookProgress, Folder } from "../api/types";
import { span } from "./format";

/** Share of an audiobook the user has heard, 0–100 (whole book: elapsed / length). */
export function bookPercent(f: Pick<Folder, "durationMs">, p: BookProgress): number {
  if (p.finished) return 100;
  if (f.durationMs <= 0) return 0;
  return Math.min(99, Math.max(0, Math.floor((p.elapsedMs / f.durationMs) * 100)));
}

/** "4h 18m left" for the whole book. */
export function bookLeft(f: Pick<Folder, "durationMs">, p: BookProgress): string {
  return `${span(Math.max(f.durationMs - p.elapsedMs, 0))} left`;
}

/** The small state behind an audiobook in a list: "[34% · 2h 10m left]", "[done]", or "" when unplayed. */
export function bookState(f: Pick<Folder, "durationMs">, p: BookProgress | undefined): string {
  if (!p) return "";
  if (p.finished) return "[done]";
  if (p.elapsedMs <= 0) return "";
  return `[${bookPercent(f, p)}% · ${bookLeft(f, p)}]`;
}

/** A progress bar in text: "[#####-------]". */
export function textBar(percent: number, width = 12): string {
  const n = Math.min(width, Math.max(0, Math.round((percent / 100) * width)));
  return `[${"#".repeat(n)}${"-".repeat(width - n)}]`;
}
