import { useEffect, useState } from "react";
import { forgetThumb } from "../lib/thumbs";

// releases without a cover (or whose share was offline) in this session: not asked again
const missing = new Set<number>();

// r=2: covers are asked again every time since then (no-cache); the r keeps old browser cache
// entries (kept for a day before) from showing a cover that was changed
export const coverUrl = (releaseId: number) => `/api/folders/${releaseId}/cover?r=2`;

export type CoverStatus = "loading" | "ok" | "none";

/**
 * The cover of a release: its URL once the image has loaded, the status (loading / ok / none) and
 * retry(), which asks again (after an online search). Covers are found on the server the first time
 * they are asked for, so the first one can take a moment; after that they come from the server cache
 * and the browser cache.
 */
export function useCoverState(releaseId: number | null | undefined) {
  const [key, setKey] = useState(0);
  const [result, setResult] = useState<{ id: number; key: number; ok: boolean } | null>(null);
  useEffect(() => {
    if (!releaseId) return;
    if (missing.has(releaseId)) return setResult({ id: releaseId, key, ok: false });
    const img = new Image();
    img.onload = () => setResult({ id: releaseId, key, ok: true });
    img.onerror = () => {
      missing.add(releaseId);
      setResult({ id: releaseId, key, ok: false });
    };
    img.src = key ? `${coverUrl(releaseId)}&v=${key}` : coverUrl(releaseId);
    return () => {
      img.onload = null;
      img.onerror = null;
    };
  }, [releaseId, key]);
  const done = !!releaseId && result?.id === releaseId && result.key === key;
  const status: CoverStatus = !releaseId ? "none" : !done ? "loading" : result.ok ? "ok" : "none";
  const url = status === "ok" && releaseId ? (key ? `${coverUrl(releaseId)}&v=${key}` : coverUrl(releaseId)) : null;
  const retry = () => {
    if (!releaseId) return;
    missing.delete(releaseId);
    forgetThumb(releaseId);
    setKey(Date.now()); // a new address: never one the browser has from an earlier change
  };
  return { url, status, retry };
}

/** Just the URL of the cover, null while loading or when there is none (player bars). */
export function useCover(releaseId: number | null | undefined): string | null {
  return useCoverState(releaseId).url;
}
