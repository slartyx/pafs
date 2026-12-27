// Casting from the browser's side. The player store stays the source of truth for the queue:
// while a device is active, store changes become requests (new entry -> jump, or PUT queue when
// the server does not have this queue yet; edited queue -> PUT queue debounced, play/pause ->
// commands) and cast-status events move the store along (the device went on to the next entry,
// paused, ended). The server owns the queue on the device, so it plays on when this tab is closed.
//
// Requests are numbered. A status names the last request it takes into account, so one that was
// on its way while the user did something new does not turn that back.

import { api, ApiError } from "../api/client";
import type { CastDevice, CastQueue, CastStatus } from "../api/types";
import { useAppStore } from "../stores/app";
import { BROWSER_DEVICE, castingTo, useCastStore } from "../stores/cast";
import { currentItem, usePlayerStore, type PlayerState } from "../stores/player";
import { browserControl, browserLoad, browserRest, browserStart, browserStop, browserVolume, initBrowserCast } from "./browserCast";
import { audioEngine } from "./engine";
import { castClock, output } from "./output";
import { sourceFor } from "./quality";
import { takeStartAt } from "./resume";

const KEY = "pafs.cast"; // device this browser casts to, to pick it up again after a reload
const MAX_ITEMS = 5000;

const notify = (m: string) => useAppStore.getState().notify(m);
const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

function remember(id: string | null) {
  try {
    if (id) localStorage.setItem(KEY, id);
    else localStorage.removeItem(KEY);
  } catch {
    /* blocked */
  }
}

function remembered(): string | null {
  try {
    return localStorage.getItem(KEY);
  } catch {
    return null;
  }
}

// a store change made because of a cast-status must not be sent back
let fromDevice = false;
// device this tab is stopping itself: its "ended" event is expected
let stopping: string | null = null;
// device this tab is starting: if that fails, the request's error is the message to show
let starting: string | null = null;
function applyFromDevice(patch: Partial<PlayerState>) {
  fromDevice = true;
  try {
    usePlayerStore.setState(patch);
  } finally {
    fromDevice = false;
  }
}

const CLIENT = Math.random().toString(36).slice(2, 12);
let seq = 0;
let needSeq = 0; // a status of this tab's session counts from this request on; 0 = any
let open = 0; // requests on their way
// the queue the server has, by reference: the store replaces the array on every change
let sent: { dev: string; queue: PlayerState["queue"]; repeat: PlayerState["repeat"] } | null = null;
let puts = 0;

/** Sends a numbered request. */
async function numbered<T>(send: (n: { client: string; seq: number }) => Promise<T>): Promise<T> {
  const n = ++seq;
  needSeq = n;
  open++;
  try {
    return await send({ client: CLIENT, seq: n });
  } catch (e) {
    if (needSeq === n) needSeq = 0; // the server may never have seen it
    throw e;
  } finally {
    open--;
  }
}

/** The status is from after everything this tab asked for. */
const upToDate = (st: CastStatus) => (st.client === CLIENT ? (st.seq ?? 0) >= needSeq : open === 0);

/** A command failed: say so, and show what the device really does. */
function failed(dev: { name: string }, e: unknown) {
  notify(`${dev.name}: ${errText(e)}`);
  loadCast();
}

function queueBody(s: PlayerState, positionMs: number, playing: boolean, takeover = false): CastQueue | null {
  const cur = currentItem(s);
  if (!cur) return null;
  const start = Math.max(0, Math.min(s.current - 100, s.queue.length - MAX_ITEMS));
  return {
    items: s.queue.slice(start, start + MAX_ITEMS).map((q) => ({ uid: q.uid, trackId: q.track.id })),
    current: cur.uid,
    positionMs: Math.round(positionMs),
    playing,
    repeat: s.repeat,
    takeover,
  };
}

async function sendQueue(dev: CastDevice, body: CastQueue, from: PlayerState): Promise<void> {
  if (dev.kind === "browser") return browserLoad(body);
  const mine = { dev: dev.id, queue: from.queue, repeat: from.repeat };
  const n = ++puts;
  await numbered((from) => putQueue(dev, { ...body, ...from }));
  if (n === puts) sent = mine; // else a newer one is on its way
}

async function putQueue(dev: CastDevice, body: CastQueue): Promise<void> {
  try {
    await api.castQueue(dev.id, body);
  } catch (e) {
    if (e instanceof ApiError && e.status === 409) {
      const who = useCastStore.getState().sessions[dev.id]?.username ?? "someone else";
      if (!confirm(`${dev.name} is playing for ${who} – take over?`)) throw new Error("not taken over");
      await api.castQueue(dev.id, { ...body, takeover: true });
      return;
    }
    throw e;
  }
}

/** Another entry of the queue: a short request when the server has the queue already. */
async function sendEntry(dev: CastDevice, body: CastQueue, from: PlayerState): Promise<void> {
  if (dev.kind !== "browser" && sent?.dev === dev.id && sent.queue === from.queue && sent.repeat === from.repeat) {
    try {
      await numbered((n) => api.castJump(dev.id, { uid: body.current, positionMs: body.positionMs, playing: body.playing, ...n }));
      return;
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 404)) throw e;
      sent = null; // not its queue any more
      const now = usePlayerStore.getState();
      if (currentItem(now)?.uid !== body.current) return; // the user went on: that request brings the queue
    }
  }
  await sendQueue(dev, body, from);
}

/** Play the queue on dev, from where it is now. */
export async function castTo(dev: CastDevice) {
  const cs = useCastStore.getState();
  if (cs.active === dev.id) return;
  const s = usePlayerStore.getState();
  let pos = output.currentTime * 1000;
  let playing = s.isPlaying;
  if (cs.active) {
    // from one device to another: take the position along
    const prev = cs.active;
    stopping = prev;
    const st = await stopDevice(prev);
    stopping = null;
    if (st) {
      pos = st.positionMs;
      playing = st.state === "playing" || st.state === "buffering" || st.state === "loading";
    }
  }
  const body = queueBody(s, pos, playing);
  const cur = currentItem(s);
  audioEngine.pause();
  cs.setActive(dev.id);
  remember(dev.id);
  if (!body || !cur) return; // nothing queued yet: the next play goes to the device
  castClock.update({
    deviceId: dev.id, device: dev.name, userId: useAppStore.getState().user?.id ?? 0, username: "", uid: cur.uid,
    trackId: cur.track.id, state: "loading", positionMs: pos, durationMs: cur.track.durationMs ?? 0, volume: 1, muted: false,
  });
  starting = dev.id;
  try {
    await sendQueue(dev, body, s);
    notify(`playing on ${dev.name}`);
  } catch (e) {
    if (useCastStore.getState().active === dev.id) leave(null, playing); // go on here as before
    if (errText(e) !== "not taken over") notify(`${dev.name}: ${errText(e)}`);
  } finally {
    starting = null;
  }
}

/** Ends playing on a device; its last state. */
async function stopDevice(id: string): Promise<CastStatus | null> {
  if (id === BROWSER_DEVICE) return browserStop();
  return api.castStop(id).catch(() => null);
}

/** Opens Chrome's device dialog and plays the queue on the device picked there (a device of the own network). */
export async function castToBrowser() {
  const dev = await browserStart(); // first: the dialog needs the click
  if (!dev) return;
  useCastStore.setState({ browserDevice: dev });
  await castTo(dev);
}

/** Back to this device: the local player goes on where the device was. */
export async function castStop() {
  const dev = castingTo();
  const id = useCastStore.getState().active;
  if (!id) return;
  const playing = usePlayerStore.getState().isPlaying;
  stopping = id;
  const st = await stopDevice(id);
  stopping = null;
  leave(st, playing);
  if (dev) notify(`back on this device`);
}

/** Leave cast mode; with a status, the local player is set to its entry and position. */
function leave(st: CastStatus | null, play: boolean) {
  const pos = st ? st.positionMs / 1000 : output.currentTime;
  useCastStore.getState().setActive(null);
  sent = null;
  needSeq = 0;
  remember(null);
  castClock.update(null);
  const s = usePlayerStore.getState();
  let idx = s.current;
  if (st) {
    const i = s.queue.findIndex((q) => q.uid === st.uid);
    if (i >= 0) idx = i;
  }
  const item = s.queue[idx];
  if (!item) return;
  audioEngine.load(sourceFor(item.track, item.uid), play, pos);
  usePlayerStore.setState({ current: idx, isPlaying: play });
}

let queueTimer: ReturnType<typeof setTimeout> | null = null;

/** The rest of the queue changed: the device only gets the new window. */
function sendRest(dev: CastDevice) {
  if (queueTimer) clearTimeout(queueTimer);
  queueTimer = null;
  const now = usePlayerStore.getState();
  const body = queueBody(now, output.currentTime * 1000, now.isPlaying);
  if (!body || castingTo()?.id !== dev.id) return;
  const send = dev.kind === "browser" ? browserRest(body) : sendQueue(dev, body, now);
  send.catch((e) => failed(dev, e));
}

/** Called by the audio controller on every store change while a device is active. */
export function syncCast(s: PlayerState, prev?: PlayerState) {
  if (fromDevice) return;
  const dev = castingTo();
  if (!dev) return;
  const cur = currentItem(s);
  const prevCur = prev ? currentItem(prev) : undefined;
  if (!cur) {
    if (prevCur) control(dev, "pause");
    return;
  }
  if (!prev || cur.uid !== prevCur?.uid) {
    // another entry: the device loads it (from the start, unless it already plays it)
    if (queueTimer) clearTimeout(queueTimer);
    queueTimer = null;
    const startMs = takeStartAt(cur.track.id) * 1000; // an audiobook going on where it stopped
    const body = queueBody(s, startMs, s.isPlaying);
    castClock.update({
      deviceId: dev.id, device: dev.name, userId: 0, username: "", uid: cur.uid, trackId: cur.track.id, state: "loading",
      positionMs: startMs, durationMs: cur.track.durationMs ?? 0, volume: 1, muted: false,
    });
    if (body) sendEntry(dev, body, s).catch((e) => failed(dev, e));
    return;
  }
  if (s.queue !== prev.queue || s.repeat !== prev.repeat) {
    if (queueTimer) clearTimeout(queueTimer);
    queueTimer = setTimeout(() => sendRest(dev), 300);
  }
  if (s.isPlaying !== prev.isPlaying) {
    if (s.isPlaying && queueTimer) sendRest(dev); // first the queue it is to play
    control(dev, s.isPlaying ? "play" : "pause");
  }
}

function control(dev: CastDevice, action: "play" | "pause") {
  if (dev.kind === "browser") browserControl(action);
  else numbered((n) => api.castControl(dev.id, action, n)).catch((e) => failed(dev, e));
}

export function castSeek(seconds: number) {
  const id = useCastStore.getState().active;
  if (!id) return;
  castClock.jump(seconds);
  if (id === BROWSER_DEVICE) return browserControl("seek", seconds);
  numbered((n) => api.castControl(id, "seek", { positionMs: Math.round(seconds * 1000), ...n })).catch((e) => failed(castingTo() ?? { name: "device" }, e));
}

let volumeTimer: ReturnType<typeof setTimeout> | null = null;
let volumeChange: { volume?: number; muted?: boolean } = {};
export function castVolume(volume: number, muted: boolean) {
  const cs = useCastStore.getState();
  const id = cs.active;
  if (!id) return;
  const st = cs.sessions[id];
  // only what changed: the other one may have been set on the device just now
  const change: typeof volumeChange = {};
  if (volume !== st?.volume) change.volume = volume;
  if (muted !== st?.muted) change.muted = muted;
  if (st) cs.setStatus({ ...st, volume, muted });
  if (id === BROWSER_DEVICE) return browserVolume(change);
  volumeChange = { ...volumeChange, ...change };
  if (volumeTimer) clearTimeout(volumeTimer);
  volumeTimer = setTimeout(() => {
    const send = volumeChange;
    volumeChange = {};
    if (Object.keys(send).length) api.castControl(id, "volume", send).catch((e) => notify(errText(e)));
  }, 150);
}

const playingStates = new Set(["playing", "buffering", "loading"]);

/** A cast-status event (any device). */
export function onCastStatus(st: CastStatus) {
  const cs = useCastStore.getState();
  const before = cs.sessions[st.deviceId];
  cs.setStatus(st);
  if (st.deviceId !== cs.active || st.deviceId === stopping) return;
  const me = useAppStore.getState().user?.id;
  if (st.state === "ended") {
    if (st.deviceId === starting) return; // castTo reports the failure
    leave(st, false);
    notify(`${st.device}: ${st.error || "stopped"}`);
    return;
  }
  if (st.userId && me && st.userId !== me) {
    if (st.deviceId === starting) return; // this tab is about to take it over
    leave(st, false);
    notify(`${st.device} was taken over by ${st.username}`);
    return;
  }
  if (st.notice) notify(st.notice);
  else if (st.error && st.error !== before?.error) notify(`${st.device}: ${st.error}`);
  if (!upToDate(st)) return; // from before what the user just did
  castClock.update(st);
  const s = usePlayerStore.getState();
  const patch: Partial<PlayerState> = {};
  const i = s.queue.findIndex((q) => q.uid === st.uid);
  if (i >= 0 && i !== s.current) patch.current = i;
  const playing = playingStates.has(st.state);
  if (playing !== s.isPlaying) patch.isPlaying = playing;
  if (Object.keys(patch).length) applyFromDevice(patch);
}

/** Devices and running sessions; picks up the device this browser cast to before a reload. */
export async function loadCast() {
  try {
    const r = await api.castDevices();
    const cs = useCastStore.getState();
    const local = r.local ?? true;
    useCastStore.setState({ enabled: r.enabled, local, devices: r.devices, sessions: Object.fromEntries(r.sessions.map((st) => [st.deviceId, st])) });
    // outside the server's network: the devices of the own network, through the browser
    if (r.enabled && !local) initBrowserCast({ status: onCastStatus, resumed: onBrowserResumed });
    const me = useAppStore.getState().user?.id;
    const want = remembered();
    if (!cs.active && want && want !== BROWSER_DEVICE) {
      const st = r.sessions.find((x) => x.deviceId === want && x.userId === me);
      const s = usePlayerStore.getState();
      if (st && s.queue.some((q) => q.uid === st.uid)) {
        audioEngine.pause();
        useCastStore.getState().setActive(want);
        onCastStatus(st);
      } else remember(null);
    } else if (cs.active && cs.active !== BROWSER_DEVICE) {
      const st = r.sessions.find((x) => x.deviceId === cs.active);
      if (st) onCastStatus(st); // where the device is by now
      else if (!starting && !open) leave(null, false); // the session ended while the stream was down
    }
  } catch {
    /* offline: try again with the next stream connect */
  }
}

/** A browser session of an earlier visit came back (reload): go on showing it, if this tab cast there. */
function onBrowserResumed(dev: CastDevice) {
  const cs = useCastStore.getState();
  useCastStore.setState({ browserDevice: dev });
  if (cs.active || remembered() !== BROWSER_DEVICE) return;
  audioEngine.pause();
  cs.setActive(BROWSER_DEVICE);
}

/** Opens the picker and looks for devices again. */
export async function openCastPicker() {
  const cs = useCastStore.getState();
  cs.openPicker(true);
  if (!cs.local) return; // the devices of the own network: Chrome's dialog finds them
  useCastStore.setState({ searching: true });
  try {
    await api.castRefresh();
    await new Promise((r) => setTimeout(r, 2500)); // one discovery round
    await loadCast();
  } catch {
    /* shown as "no devices found" */
  } finally {
    useCastStore.setState({ searching: false });
  }
}
