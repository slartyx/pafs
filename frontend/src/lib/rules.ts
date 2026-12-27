import type { Draw, Rules } from "../api/types";
import { number } from "./format";

/** Names of the language codes the scanner knows (internal/release/lang.go). */
const LANGS: Record<string, string> = {
  de: "german", fr: "french", es: "spanish", it: "italian", nl: "dutch", pt: "portuguese", sv: "swedish",
  no: "norwegian", da: "danish", fi: "finnish", is: "icelandic", pl: "polish", cs: "czech", sk: "slovak",
  hu: "hungarian", sl: "slovenian", hr: "croatian", sr: "serbian", bg: "bulgarian", ro: "romanian",
  el: "greek", tr: "turkish", ru: "russian", uk: "ukrainian", et: "estonian", lv: "latvian", lt: "lithuanian",
  ja: "japanese", ko: "korean", zh: "chinese",
};

/** "de · german", "no tag · english / instrumental" */
export function langName(code: string): string {
  if (code === "none") return "no tag · english / instrumental";
  return `${code} · ${LANGS[code] ?? code}`;
}

export const DEFAULT_RULES: Rules = { max: 100, mode: "tracks" };

/** "genre: techno | 1995-2002 | lang: de | max: 100 releases" */
export function rulesSummary(r: Rules, libraries?: { id: number; name: string }[]): string {
  const parts: string[] = [];
  if (r.q) parts.push(`"${r.q}"`);
  if (r.library != null) parts.push(`lib: ${libraries?.find((l) => l.id === r.library)?.name ?? r.library}`);
  if (r.genres?.length) parts.push(`genre: ${r.genres.join(", ").toLowerCase()}`);
  if (r.yearFrom != null || r.yearTo != null) {
    parts.push(r.yearFrom === r.yearTo ? `${r.yearFrom}` : `${r.yearFrom ?? "…"}-${r.yearTo ?? "…"}`);
  }
  if (r.langs?.length) parts.push(`lang: ${r.langs.map((l) => (l === "none" ? "no tag" : l)).join(", ")}`);
  if (r.artist) parts.push(`artist: ${r.artist.name.toLowerCase()}`);
  if (r.label) parts.push(`label: ${r.label.name.toLowerCase()}`);
  if (r.addedDays) parts.push(`new: ${r.addedDays}d`);
  parts.push(`max: ${r.max} ${r.mode}`);
  return parts.join(" | ");
}

/** "showing 100 random tracks of 4,820 matches" */
export function drawSummary(d: Draw): string {
  const of = (n: number) => `${number(n)}${d.capped ? "+" : ""}`;
  if (d.rules.mode === "releases") {
    if (!d.matchedReleases) return "no matching releases";
    const random = d.releases.length < d.matchedReleases ? " random" : "";
    return `showing ${number(d.releases.length)}${random} releases of ${of(d.matchedReleases)} matching releases`;
  }
  if (!d.matchedTracks) return "no matching tracks";
  const random = d.tracks.length < d.matchedTracks ? " random" : "";
  return `showing ${number(d.tracks.length)}${random} tracks of ${of(d.matchedTracks)} matches`;
}

/** Rules in the generator url (?r=…), so a reload and "open in generator" keep them. */
export function rulesToParam(r: Rules): string {
  return encodeURIComponent(JSON.stringify(r));
}

export function rulesFromParam(search: string): Rules | null {
  const v = new URLSearchParams(search).get("r");
  if (!v) return null;
  try {
    const r = JSON.parse(v) as Rules;
    return r && typeof r.max === "number" && (r.mode === "tracks" || r.mode === "releases") ? r : null;
  } catch {
    return null;
  }
}
