// Casting to the Cast devices of the browser's own network with Google's Cast SDK (Chrome on
// Android and desktop). Clients outside the server's network use it: the server only sees the
// devices of its own network. The device fetches audio and cover from the pafs address this tab
// uses, with signed links (POST /api/cast/links). It gets a window of the queue; more follows
// while it plays and this tab is open. The SDK only lists the few entries around the current one,
// so this file keeps its own list of what the device has. cast.ts drives it like a server device
// (castTo, syncCast, castStop …) and gets its state as CastStatus through the handler given to
// initBrowserCast.

import { api } from "../api/client";
import type { CastDevice, CastLink, CastQueue, CastStatus } from "../api/types";
import { useAppStore } from "../stores/app";
import { BROWSER_DEVICE, useCastStore } from "../stores/cast";
import { usePlayerStore } from "../stores/player";

/* The SDK has no types here; it is used through these few calls only. */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Sdk = any;
const w = window as unknown as { cast?: Sdk; chrome?: Sdk; __onGCastApiAvailable?: (ok: boolean) => void };

const SDK = "https://www.gstatic.com/cv/js/sender/v1/cast_sender.js?loadCastFramework=1";
const WINDOW = 50; // entries the device holds at most after the current one
const MAX_BYTES = 48 * 1024; // of entries in one message; the device takes 64 KB
const REFILL = 5; // fewer left than that: the next window follows

interface Handlers {
  status(st: CastStatus): void;
  /** a session of an earlier visit was picked up again (reload) */
  resumed(dev: CastDevice): void;
}

let on: Handlers | null = null;
let player: Sdk = null;
let controller: Sdk = null;
interface Loaded {
  uid: string;
  key: string; // uid and hand-over: unique, comes back in the device's status
  id?: number; // item id given by the device, once it told
}
let loaded: Loaded[] = []; // handed to the device, in playback order
let target: CastQueue | null = null; // to load next: of several quick ones only the last is
let loading: Promise<void> | null = null;
let after: (() => void) | null = null; // a command given while loading
let refilling = false;
let rest: CastQueue | null = null; // the last change of the queue
let edits: Promise<unknown> = Promise.resolve(); // changes of the device's queue, one after the other
const unplayable = new Set<number>(); // track ids a Cast device cannot play
let quiet = false; // this tab ends the session itself: no "ended" status

const LOADED = "pafs.cast.loaded"; // the list, for a reload of the page

function setLoaded(list: Loaded[]) {
  loaded = list;
  try {
    if (list.length) sessionStorage.setItem(LOADED, JSON.stringify(list));
    else sessionStorage.removeItem(LOADED);
  } catch {
    /* blocked */
  }
}

/** The list of before the reload, if it is about what the device plays now. */
function savedLoaded(key: string): Loaded[] | null {
  try {
    const list = JSON.parse(sessionStorage.getItem(LOADED) ?? "[]") as Loaded[];
    return list.some((l) => l.key === key) ? list : null;
  } catch {
    return null;
  }
}

const me = () => useAppStore.getState().user?.id ?? 0;
const context = (): Sdk => w.cast.framework.CastContext.getInstance();
const session = (): Sdk => (useCastStore.getState().browser ? context().getCurrentSession() : null);

/** Loads the SDK where it can work (Chrome, a secure page); the store's `browser` says when it is ready. */
export function initBrowserCast(h: Handlers) {
  on = h;
  if (w.__onGCastApiAvailable) return; // loading or loaded
  if (!window.isSecureContext || !/Chrome\//.test(navigator.userAgent)) return;
  w.__onGCastApiAvailable = (ok) => {
    if (ok) setup();
  };
  const s = document.createElement("script");
  s.src = SDK;
  s.async = true;
  document.head.appendChild(s);
}

function setup() {
  const { cast, chrome } = w;
  context().setOptions({
    receiverApplicationId: chrome.cast.media.DEFAULT_MEDIA_RECEIVER_APP_ID,
    autoJoinPolicy: chrome.cast.AutoJoinPolicy.ORIGIN_SCOPED,
  });
  player = new cast.framework.RemotePlayer();
  controller = new cast.framework.RemotePlayerController(player);
  controller.addEventListener(cast.framework.RemotePlayerEventType.ANY_CHANGE, changed);
  context().addEventListener(cast.framework.CastContextEventType.SESSION_STATE_CHANGED, (e: Sdk) => {
    const S = cast.framework.SessionState;
    if (e.sessionState === S.SESSION_ENDED) {
      setLoaded([]);
      target = null;
      if (quiet) quiet = false;
      else on?.status({ ...status(), state: "ended", error: "stopped" });
    } else if (e.sessionState === S.SESSION_RESUMED) {
      setLoaded(savedLoaded(currentKey()) ?? listed());
      on?.resumed(device());
    }
  });
  useCastStore.setState({ browser: true });
}

function device(): CastDevice {
  const name = session()?.getCastDevice()?.friendlyName || "cast device";
  return { id: BROWSER_DEVICE, name, kind: "browser" };
}

/** the key sits in the stream URL (…&q=<uid>.<n>), so it survives the trip through the device */
function keyOf(contentId: string | undefined): string {
  if (!contentId) return "";
  try {
    return new URL(contentId).searchParams.get("q") ?? "";
  } catch {
    return "";
  }
}

const uidOf = (key: string) => key.split(".")[0];

const currentKey = (): string => keyOf(session()?.getMediaSession()?.media?.contentId ?? player?.mediaInfo?.contentId);

/** what the SDK knows of the device's queue: often only the entries around the current one */
function listed(): Loaded[] {
  const items: Sdk[] = session()?.getMediaSession()?.items ?? [];
  return items.map((it) => ({ key: keyOf(it.media?.contentId), id: it.itemId as number })).filter((l) => l.key).map((l) => ({ ...l, uid: uidOf(l.key) }));
}

/** Takes over the item ids the device told. */
function learn() {
  const ids = new Map(listed().map((l) => [l.key, l.id]));
  if (loaded.some((l) => l.id === undefined && ids.has(l.key))) setLoaded(loaded.map((l) => ({ ...l, id: l.id ?? ids.get(l.key) })));
}

function status(): CastStatus {
  const ses = session();
  const media = ses?.getMediaSession();
  const contentId: string | undefined = media?.media?.contentId ?? player?.mediaInfo?.contentId;
  const ps: string | null = player?.playerState ?? null;
  const state = ps === "PLAYING" ? "playing" : ps === "PAUSED" ? "paused" : ps === "BUFFERING" ? "buffering" : "idle";
  return {
    deviceId: BROWSER_DEVICE,
    device: device().name,
    userId: me(),
    username: useAppStore.getState().user?.username ?? "",
    uid: uidOf(keyOf(contentId)),
    trackId: Number(/\/api\/stream\/(\d+)/.exec(contentId ?? "")?.[1] ?? 0),
    state,
    positionMs: Math.round((player?.currentTime ?? 0) * 1000),
    durationMs: Math.round((player?.duration ?? 0) * 1000),
    volume: player?.volumeLevel ?? 1,
    muted: !!player?.isMuted,
  };
}

function changed() {
  if (!player?.isConnected || !on) return;
  if (loading) return; // still about what played before
  learn();
  on.status(status());
  const i = loaded.findIndex((l) => l.key === currentKey());
  if (i >= 0 && loaded.length - i <= REFILL) refill();
}

/** Opens Chrome's device dialog; the device, or null when the user closed it. Call it in a click. */
export async function browserStart(): Promise<CastDevice | null> {
  try {
    await context().requestSession();
  } catch {
    return null; // closed, or no device found
  }
  return session() ? device() : null;
}

/** Ends the session; the last state, to go on in this tab. */
export function browserStop(): CastStatus | null {
  const ses = session();
  if (!ses) return null;
  const st = status();
  quiet = true;
  ses.endSession(true);
  setLoaded([]);
  target = null;
  return st;
}

let handed = 0;
const TAG = Math.random().toString(36).slice(2, 6);

function link(l: CastLink, key: string): Sdk {
  const { chrome } = w;
  const info = new chrome.cast.media.MediaInfo(`${location.origin}${l.url}&q=${encodeURIComponent(key)}`, l.contentType);
  info.streamType = chrome.cast.media.StreamType.BUFFERED;
  info.duration = l.durationMs / 1000;
  const meta = new chrome.cast.media.MusicTrackMediaMetadata();
  meta.title = l.title;
  meta.artist = l.artist;
  meta.albumName = l.album;
  meta.images = [new chrome.cast.Image(location.origin + (l.cover || "/icons/icon-512.png"))];
  info.metadata = meta;
  const it = new chrome.cast.media.QueueItem(info);
  it.autoplay = true;
  it.preloadTime = 15;
  return it;
}

type Entry = { uid: string; trackId: number };

/** Queue items for entries; files a Cast device cannot play are left out. */
async function itemsFor(entries: Entry[]): Promise<(Loaded & { item: Sdk })[]> {
  if (!entries.length) return [];
  const links = await api.castLinks([...new Set(entries.map((e) => e.trackId))]);
  const by = new Map(links.map((l) => [l.trackId, l]));
  const out: (Loaded & { item: Sdk })[] = [];
  for (const e of entries) {
    const l = by.get(e.trackId);
    if (l?.playable) {
      const key = `${e.uid}.${TAG}${++handed}`;
      out.push({ uid: e.uid, key, item: link(l, key) });
    } else unplayable.add(e.trackId);
  }
  return out;
}

const bytes = new TextEncoder();

/** As many of the first items as fit in one message (at least one). */
function fitting<T extends { item: Sdk }>(items: T[]): T[] {
  let size = 0;
  const n = items.findIndex((x) => (size += bytes.encode(JSON.stringify(x.item)).length) > MAX_BYTES);
  return n < 0 ? items : items.slice(0, Math.max(n, 1));
}

/** Runs a change of the device's queue after the ones before it. */
function inTurn(fn: () => Promise<void>): Promise<void> {
  const p = edits.then(fn);
  edits = p.catch(() => {});
  return p;
}

const strip = (list: (Loaded & { item: Sdk })[]): Loaded[] => list.map(({ uid, key }) => ({ uid, key }));

const call = (fn: (ok: () => void, fail: (e: Sdk) => void) => void) =>
  new Promise<void>((resolve, reject) => fn(resolve, (e) => reject(new Error(e?.description || e?.code || "the device refused"))));

/** Plays body (from its current entry and position) on the device. A newer call replaces one that waits. */
export function browserLoad(body: CastQueue): Promise<void> {
  target = body;
  loading ??= (async () => {
    await null; // loading is set before anything can fail
    try {
      while (target) {
        const next: CastQueue = target;
        target = null;
        try {
          await loadNow(next);
        } catch (e) {
          if (!target) throw e;
        }
      }
    } finally {
      loading = null;
      const cmd = after;
      after = null;
      cmd?.();
    }
    changed();
  })();
  return loading;
}

async function loadNow(body: CastQueue): Promise<void> {
  const ses = session();
  if (!ses) throw new Error("no cast session");
  const { chrome } = w;
  const cur = body.items.find((e) => e.uid === body.current) ?? body.items[0];
  if (!cur) throw new Error("nothing to play");
  const items = fitting(await itemsFor([cur, ...following(body.items, cur.uid, body.repeat, WINDOW)]));
  if (target) return; // overtaken
  if (!items.length) throw new Error("not playable on this device");
  if (items[0].uid === body.current) items[0].item.startTime = body.positionMs / 1000;
  items[0].item.autoplay = body.playing;
  const req = new chrome.cast.media.QueueLoadRequest(items.map((x) => x.item));
  req.startIndex = 0;
  req.repeatMode = body.repeat === "one" ? chrome.cast.media.RepeatMode.SINGLE : chrome.cast.media.RepeatMode.OFF;
  await call((ok, fail) => ses.getSessionObj().queueLoad(req, ok, fail));
  setLoaded(strip(items));
}

/** The next max playable entries of queue after uid; repeat all goes on from the start, again and again. */
function following(queue: Entry[], uid: string, repeat: string, max: number): Entry[] {
  const i = queue.findIndex((q) => q.uid === uid);
  const out: Entry[] = [];
  if (i < 0) return out;
  let idle = 0; // entries left out in a row
  for (let j = i + 1; out.length < max && idle < queue.length; j++) {
    if (j >= queue.length && repeat !== "all") break;
    const e = queue[j % queue.length];
    if (unplayable.has(e.trackId)) idle++;
    else {
      idle = 0;
      out.push(e);
    }
  }
  return out;
}

/** The rest of the queue changed while the current entry plays: the device gets what is different. */
export function browserRest(body: CastQueue): Promise<void> {
  if (loading) return browserLoad(body);
  rest = body;
  return inTurn(async () => {
    if (rest !== body) return; // changed again since
    rest = null;
    await bringRest(body);
  });
}

async function bringRest(body: CastQueue): Promise<void> {
  if (loading) return; // an entry is loaded with the queue of now
  const media = session()?.getMediaSession();
  const anew = () =>
    browserLoad({ ...body, positionMs: (player?.currentTime ?? 0) * 1000, playing: usePlayerStore.getState().isPlaying });
  learn();
  const at = loaded.findIndex((l) => l.key === currentKey());
  if (!media || at < 0 || loaded[at].uid !== body.current) return anew();
  const { chrome } = w;
  media.queueSetRepeatMode?.(body.repeat === "one" ? chrome.cast.media.RepeatMode.SINGLE : chrome.cast.media.RepeatMode.OFF, () => {}, () => {});
  const held = loaded.slice(at + 1);
  const want = following(body.items, body.current, body.repeat, held.length);
  let k = 0;
  while (k < held.length && held[k].uid === want[k]?.uid) k++;
  const drop = held.slice(k);
  if (drop.length) {
    // the device removes by item id; without all of them old entries would stay and play
    if (drop.some((l) => l.id === undefined)) return anew();
    try {
      await call((ok, fail) => media.queueRemoveItems(new chrome.cast.media.QueueRemoveItemsRequest(drop.map((l) => l.id)), ok, fail));
    } catch {
      return anew();
    }
    const gone = new Set(drop.map((l) => l.key));
    setLoaded(loaded.filter((l) => !gone.has(l.key)));
  }
  await append(); // at once: the tab may be gone before the device comes to the end
}

/** Fills the device's queue up with what follows the last loaded entry. */
async function append(): Promise<void> {
  const media = session()?.getMediaSession();
  const last = loaded[loaded.length - 1];
  const at = loaded.findIndex((l) => l.key === currentKey());
  if (!media || !last || at < 0) return;
  const room = WINDOW - (loaded.length - 1 - at);
  if (room <= 0) return;
  const s = usePlayerStore.getState();
  if (s.repeat === "one") return;
  const queue = s.queue.map((q) => ({ uid: q.uid, trackId: q.track.id }));
  const items = fitting(await itemsFor(following(queue, last.uid, s.repeat, room)));
  // loaded anew or changed meanwhile: these are not what follows any more
  const same = () => !loading && loaded[loaded.length - 1]?.key === last.key;
  if (!items.length || !same() || usePlayerStore.getState().queue !== s.queue) return;
  const { chrome } = w;
  await call((ok, fail) => media.queueInsertItems(new chrome.cast.media.QueueInsertItemsRequest(items.map((x) => x.item)), ok, fail));
  if (same()) setLoaded(loaded.concat(strip(items)));
}

function refill() {
  if (refilling || !loaded.length) return;
  refilling = true;
  inTurn(append)
    .catch(() => {})
    .finally(() => {
      refilling = false;
    });
}

export function browserControl(action: "play" | "pause" | "seek", seconds = 0) {
  if (!player || !controller) return;
  if (loading) {
    // it is about the entry that is being loaded
    if (target) {
      if (action === "seek") target.positionMs = seconds * 1000;
      else target.playing = action === "play";
    } else after = () => browserControl(action, seconds);
    return;
  }
  if (action === "seek") {
    player.currentTime = seconds;
    controller.seek();
  } else if ((action === "play") === !!player.isPaused) {
    controller.playOrPause();
  }
}

export function browserVolume({ volume, muted }: { volume?: number; muted?: boolean }) {
  if (!player || !controller) return;
  if (volume !== undefined) {
    player.volumeLevel = volume;
    controller.setVolumeLevel();
  }
  if (muted !== undefined && !!player.isMuted !== muted) controller.muteOrUnmute();
}
