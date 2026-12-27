import { useEffect } from "react";
import type { Track } from "../api/types";
import { coverUrl } from "../hooks/useCover";
import { inAudiobookLibrary, useAudiobooks } from "../stores/audiobooks";
import { currentItem, usePlayerStore, upcomingIndex, type PlayerState } from "../stores/player";
import { castSeek, syncCast } from "./cast";
import { audioEngine } from "./engine";
import { reportNowPlaying } from "./nowPlaying";
import { output } from "./output";
import { flushProgress } from "./progress";
import { sourceFor, useQualityStore } from "./quality";
import { takeStartAt } from "./resume";

/** the player bar shows what the local decks play ("flac -> opus 128k") */
const showPlaying = () => useQualityStore.setState({ playing: audioEngine.activeSource?.label ?? "" });

const ARTWORK: MediaImage[] = [
  { src: "/icons/icon-192.png", sizes: "192x192", type: "image/png" },
  { src: "/icons/icon-512.png", sizes: "512x512", type: "image/png" },
];

const ms = typeof navigator !== "undefined" && "mediaSession" in navigator ? navigator.mediaSession : null;

let metaTrack: Track | undefined;

function setMetadata(t: Track | undefined) {
  if (!ms) return;
  metaTrack = t;
  if (!t) {
    ms.metadata = null;
    return;
  }
  const meta = (artwork: MediaImage[]) =>
    new MediaMetadata({
      title: t.title,
      artist: t.artist ?? t.albumArtist ?? "",
      album: t.album ?? t.release,
      artwork,
    });
  ms.metadata = meta(ARTWORK);
  // The release cover for the lock screen, Android Auto and Bluetooth displays. It is loaded here
  // first: a cover that does not exist (404) would leave them without any picture, and the real
  // size lets Android pick it (a wrong "sizes" can make it skip the image). The cover alone: Chrome
  // ranks the images by size and type and would prefer the 512 px PNG icon.
  const img = new Image();
  img.onload = () => {
    if (metaTrack !== t || !ms) return;
    const src = new URL(img.src, location.href).href;
    ms.metadata = meta([{ src, sizes: `${img.naturalWidth}x${img.naturalHeight}`, type: "image/jpeg" }]);
  };
  img.src = coverUrl(t.releaseId);
}

function setPosition() {
  if (!ms || !("setPositionState" in ms)) return;
  const duration = output.duration;
  const s = usePlayerStore.getState();
  const cur = currentItem(s)?.track;
  const isBook = Boolean(cur && inAudiobookLibrary(cur.libraryId));
  const playbackRate = isBook && !output.casting ? s.audiobookSpeed : 1;
  try {
    if (duration > 0) {
      ms.setPositionState({ duration, playbackRate, position: Math.min(output.currentTime, duration) });
    } else {
      ms.setPositionState();
    }
  } catch {
    /* position briefly > duration while switching */
  }
}

/** Player actions that need the engine (restart vs. previous track, seeking). */
export const playerControls = {
  togglePlay: () => usePlayerStore.getState().togglePlay(),
  next: () => usePlayerStore.getState().next(),
  prev: () => {
    if (output.currentTime > 3) playerControls.seek(0);
    else usePlayerStore.getState().prev();
  },
  seek: (t: number) => {
    const clamped = Math.max(0, output.duration > 0 ? Math.min(t, output.duration) : t);
    if (output.casting) castSeek(clamped);
    else audioEngine.seek(clamped);
    setPosition();
    flushProgress();
    if (output.casting) reportNowPlaying();
  },
  seekBy: (d: number) => playerControls.seek(output.currentTime + d),
  seekRelative: (deltaSec: number) => playerControls.seek(output.currentTime + deltaSec),
};

let errorsInRow = 0;

/**
 * Binds the player store to the dual-deck engine and the MediaSession API (lock screen,
 * media keys, Bluetooth). Mount once.
 */
export function useAudioController() {
  useEffect(() => {
    const store = usePlayerStore;
    audioEngine.attach({
      getUpcoming() {
        const s = store.getState();
        const i = upcomingIndex(s);
        if (i < 0) return null;
        const it = s.queue[i];
        return sourceFor(it.track, it.uid);
      },
      // while a device plays, late events of the paused local decks must not reach the store
      onAdvance(uid) {
        if (output.casting) return;
        errorsInRow = 0;
        showPlaying();
        store.getState().advance(uid);
      },
      onEnded() {
        if (output.casting) return;
        store.setState({ isPlaying: false });
      },
      onPlayState(playing) {
        if (output.casting) return;
        if (store.getState().isPlaying !== playing) store.setState({ isPlaying: playing });
        if (ms) ms.playbackState = playing ? "playing" : "paused";
      },
      onError() {
        if (output.casting) return;
        // file moved or share offline: skip after a moment, give up after 5 failures in a row
        if (++errorsInRow > 5) {
          store.setState({ isPlaying: false });
          return;
        }
        setTimeout(() => {
          const s = store.getState();
          const i = upcomingIndex(s, true);
          if (i >= 0) store.setState({ current: i });
          else store.setState({ isPlaying: false });
        }, 800);
      },
      onPosition() {
        if (output.casting) return;
        setPosition();
        reportNowPlaying(); // play/pause/seek: the chat shows where we are
      },
    });

    const apply = (s: PlayerState, prev?: PlayerState) => {
      if (!prev || s.volume !== prev.volume || s.muted !== prev.muted) audioEngine.setVolume(s.volume, s.muted);
      const cur = s.queue[s.current];
      if (output.casting) {
        // a device plays: the local decks stay quiet, the store changes go to the device
        if (!audioEngine.paused) audioEngine.pause();
        if (!prev || cur !== prev.queue[prev.current]) setMetadata(cur?.track);
        if (ms && (!prev || s.isPlaying !== prev.isPlaying)) ms.playbackState = s.isPlaying ? "playing" : "paused";
        syncCast(s, prev);
        return;
      }
      if (!cur) {
        if (audioEngine.activeUid) audioEngine.stop();
        if (audioEngine.playbackRate !== 1) audioEngine.setPlaybackRate(1);
        setMetadata(undefined);
        if (ms) ms.playbackState = "none";
        return;
      }
      // music protection: audiobookSpeed applies only to audiobook tracks; music always plays at 1.0x
      const isBook = inAudiobookLibrary(cur.track.libraryId);
      const targetRate = isBook ? s.audiobookSpeed : 1;
      if (audioEngine.playbackRate !== targetRate) {
        audioEngine.setPlaybackRate(targetRate);
        setPosition();
      }
      if (cur.uid !== audioEngine.activeUid) {
        // an audiobook that goes on where it stopped starts at its stored position (direct and transcoded)
        audioEngine.load(sourceFor(cur.track, cur.uid), s.isPlaying, takeStartAt(cur.track.id));
        showPlaying();
      } else if (!prev || s.isPlaying !== prev.isPlaying) {
        if (s.isPlaying && audioEngine.paused) audioEngine.play();
        else if (!s.isPlaying && !audioEngine.paused) audioEngine.pause();
      }
      if (!prev || cur !== prev.queue[prev.current]) {
        setMetadata(cur.track);
        setPosition();
      }
      if (ms && (!prev || s.isPlaying !== prev.isPlaying)) ms.playbackState = s.isPlaying ? "playing" : "paused";
      if (!prev || s.queue !== prev.queue || s.current !== prev.current || s.repeat !== prev.repeat) {
        audioEngine.syncStandby();
      }
    };
    // restore a saved queue without autoplay
    const initial = store.getState();
    if (initial.isPlaying) store.setState({ isPlaying: false });
    apply(store.getState());
    const unsub = store.subscribe((s, prev) => apply(s, prev));
    const unsubBooks = useAudiobooks.subscribe((bs, prevBs) => {
      if (bs.ids !== prevBs.ids) apply(store.getState());
    });

    if (ms) {
      const handlers: [MediaSessionAction, MediaSessionActionHandler][] = [
        ["play", () => store.getState().setPlaying(true)],
        ["pause", () => store.getState().setPlaying(false)],
        ["stop", () => store.getState().setPlaying(false)],
        ["previoustrack", () => playerControls.prev()],
        ["nexttrack", () => playerControls.next()],
        ["seekbackward", (d) => playerControls.seekRelative(-(d.seekOffset ?? 15))],
        ["seekforward", (d) => playerControls.seekRelative(d.seekOffset ?? 30)],
        ["seekto", (d) => d.seekTime !== undefined && playerControls.seek(d.seekTime)],
      ];
      for (const [a, h] of handlers) {
        try {
          ms.setActionHandler(a, h);
        } catch {
          /* action not supported by this browser */
        }
      }
    }
    return () => {
      unsub();
      unsubBooks();
      if (ms) for (const a of ["play", "pause", "stop", "previoustrack", "nexttrack", "seekbackward", "seekforward", "seekto"] as MediaSessionAction[]) {
        try {
          ms.setActionHandler(a, null);
        } catch {
          /* ignore */
        }
      }
    };
  }, []);
}
