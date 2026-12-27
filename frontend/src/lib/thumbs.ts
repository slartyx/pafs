// Thumbnails of the cover grid. A release whose cover is known (cover: "known") comes straight from
// the server cache. Releases not looked up yet (cover: "try") make the server read the share, so
// those requests wait in a small queue: only a few at a time, only for tiles that are still on screen.
// A tile that scrolls away gives its place up at once, also while its request runs (an online search
// can take half a minute): the server finishes the lookup anyway and keeps it for the next visit.

const MAX_PARALLEL = 3;

export const thumbUrl = (releaseId: number) => `/api/folders/${releaseId}/cover?s=thumb&r=2`; // r: see coverUrl

const good = new Set<number>(); // loaded in this session
const none = new Set<number>(); // answered "no cover" in this session

interface Task {
  id: number;
  done(ok: boolean): void;
  cancelled: boolean;
  img?: HTMLImageElement; // while it loads
}

const queue: Task[] = [];
let running = 0;

function pump() {
  while (running < MAX_PARALLEL && queue.length) {
    const t = queue.shift()!;
    if (t.cancelled) continue;
    running++;
    const img = new Image();
    t.img = img;
    const finish = (ok: boolean) => {
      t.img = undefined;
      running--;
      (ok ? good : none).add(t.id);
      if (!t.cancelled) t.done(ok);
      pump();
    };
    img.onload = () => finish(true);
    img.onerror = () => finish(false);
    img.src = thumbUrl(t.id);
  }
}

/** Stops a running request (the tile scrolled away) and lets the next one start. */
function abort(t: Task) {
  const img = t.img;
  if (!img) return;
  t.img = undefined;
  img.onload = img.onerror = null;
  img.src = ""; // the browser drops the request
  running--;
  pump();
}

/** What is already known about a release's thumbnail: true = show it, false = no cover, null = ask. */
export function thumbKnown(id: number, cover: string): boolean | null {
  if (none.has(id) || cover === "none") return false;
  if (good.has(id) || cover === "known") return true;
  return null;
}

/** Looks a thumbnail up (queued); the returned function cancels it, e.g. when the tile scrolls away. */
export function queueThumb(id: number, done: (ok: boolean) => void): () => void {
  const t: Task = { id, done, cancelled: false };
  queue.push(t);
  pump();
  return () => {
    t.cancelled = true;
    abort(t);
  };
}

/** After an online search found a cover: forget what was known about the release. */
export function forgetThumb(id: number) {
  none.delete(id);
  good.delete(id);
}
