import { create } from "zustand";
import { LIBRARIES_CHANGED, api } from "../api/client";
import type { BookProgress, Library } from "../api/types";

/**
 * Audiobooks: which libraries are audiobook libraries, and where the user is in every audiobook
 * (by release dir). Kept here so any list shows the state of a book and the player knows which
 * tracks report their position. Like the favorites it is loaded once after login; the player's
 * heartbeat and the manual actions keep it current.
 */
interface AudiobookState {
  /** the audiobook libraries (dir tree roots for the audiobooks view) */
  libraries: Library[];
  /** their ids */
  ids: Set<number>;
  progress: Map<number, BookProgress>;
  /** bumped when a book was started, finished or reset: lists filtered by status load again */
  rev: number;
  /** bumped when an admin set or reset the genre of a series: genre lists and the release load again */
  genreRev: number;
  genresChanged(): void;
  load(): Promise<void>;
  setProgress(p: BookProgress): void;
  markFinished(folderId: number): Promise<void>;
  reset(folderId: number): Promise<void>;
  clear(): void;
}

const started = (p: BookProgress | undefined) => !!p && (p.finished || p.elapsedMs > 0);

export const useAudiobooks = create<AudiobookState>()((set, get) => ({
  libraries: [],
  ids: new Set(),
  progress: new Map(),
  rev: 0,
  genreRev: 0,

  genresChanged() {
    set((s) => ({ genreRev: s.genreRev + 1, rev: s.rev + 1 }));
  },

  async load() {
    try {
      const libraries = (await api.libraries()).filter((l) => l.kind === "audiobook");
      set({ libraries, ids: new Set(libraries.map((l) => l.id)) });
      if (!libraries.length) {
        set({ progress: new Map() });
        return;
      }
      const all = await api.allProgress();
      set((s) => ({ progress: new Map(all.map((p) => [p.folderId, p])), rev: s.rev + 1 }));
    } catch {
      /* shown elsewhere; the next load tries again */
    }
  },

  setProgress(p) {
    set((s) => {
      const old = s.progress.get(p.folderId);
      const progress = new Map(s.progress).set(p.folderId, p);
      // only a change of state reloads lists, not every heartbeat
      const changed = started(old) !== started(p) || old?.finished !== p.finished;
      return { progress, rev: changed ? s.rev + 1 : s.rev };
    });
  },

  async markFinished(folderId) {
    get().setProgress(await api.markFinished(folderId));
  },

  async reset(folderId) {
    await api.resetProgress(folderId);
    set((s) => {
      const progress = new Map(s.progress);
      progress.delete(folderId);
      return { progress, rev: s.rev + 1 };
    });
  },

  clear() {
    set({ libraries: [], ids: new Set(), progress: new Map() });
  },
}));

/** A track or dir of an audiobook library? */
export const inAudiobookLibrary = (libraryId: number | undefined) => libraryId !== undefined && useAudiobooks.getState().ids.has(libraryId);

if (typeof window !== "undefined") {
  window.addEventListener(LIBRARIES_CHANGED, () => {
    useAudiobooks.getState().load();
  });
}
