import { create } from "zustand";
import { api, type FavKind } from "../api/client";
import type { AiStatus, Folder, Prefs, Track, User } from "../api/types";
import { adoptUserQuality } from "../player/quality";
import { useAudiobooks } from "./audiobooks";
import { LIGHT_THEME, applyTheme, currentTheme, isDark, isTheme, lastDarkTheme, type ThemeName } from "../lib/themes";

/** The store field that holds the favorites of a kind. */
export const favKey = { folders: "favFolders", tracks: "favTracks", artists: "favArtists" } as const satisfies Record<FavKind, string>;

/** What the action sheet (long press / ⋮) is open for. */
export type SheetTarget = { kind: "folder"; folder: Folder } | { kind: "track"; track: Track; play?: () => void };

export type SidebarTab = "tree" | "artists" | "labels";
export type ViewMode = "list" | "grid";

interface AppState {
  user: User | null;
  authChecked: boolean;
  favFolders: Set<number>;
  favTracks: Set<number>;
  favArtists: Set<number>;
  theme: ThemeName;
  sidebarTab: SidebarTab;
  viewMode: ViewMode; // release lists: rows or cover grid
  sidebarFilter: Record<SidebarTab, string>; // quick filter per tab
  treeOpen: Set<number>; // expanded folders of the dirs tree (all collapsed by default)
  queueOpen: boolean;
  fullPlayer: boolean;
  toast: string | null;
  sheet: SheetTarget | null;
  ai: AiStatus | null; // AI search available? (and how much is analysed)

  loadAi(): void;
  setUser(u: User | null): void;
  loadFavorites(): Promise<void>;
  toggleFavorite(kind: FavKind, id: number): Promise<void>;
  setTheme(t: ThemeName): void;
  toggleTheme(): void;
  setSidebarTab(t: SidebarTab): void;
  setViewMode(m: ViewMode): void;
  setSidebarFilter(t: SidebarTab, q: string): void;
  toggleTreeFolder(id: number): void;
  setQueueOpen(open: boolean): void;
  setFullPlayer(open: boolean): void;
  notify(msg: string): void;
  openSheet(t: SheetTarget | null): void;
}

function readPref<T extends string>(key: string, allowed: readonly T[], def: T): T {
  try {
    const v = localStorage.getItem(key) as T | null;
    return v && allowed.includes(v) ? v : def;
  } catch {
    return def;
  }
}

function writePref(key: string, v: string) {
  try {
    localStorage.setItem(key, v);
  } catch {
    /* blocked */
  }
}

function readTreeOpen(): Set<number> {
  try {
    const v: unknown = JSON.parse(localStorage.getItem("pafs.tree") ?? "[]");
    return new Set(Array.isArray(v) ? v.filter((x): x is number => typeof x === "number") : []);
  } catch {
    return new Set();
  }
}

let toastTimer: ReturnType<typeof setTimeout> | null = null;

/**
 * After login: the theme saved with the user wins (it follows them to every device); a user who has
 * none yet gets the one this browser shows.
 */
function syncTheme(prefs: Prefs | undefined) {
  const st = useAppStore.getState();
  if (prefs?.darkTheme && isTheme(prefs.darkTheme) && isDark(prefs.darkTheme)) {
    try {
      localStorage.setItem("pafs.darkTheme", prefs.darkTheme);
    } catch {
      /* blocked */
    }
  }
  if (isTheme(prefs?.theme)) {
    if (prefs.theme !== st.theme) {
      applyTheme(prefs.theme);
      useAppStore.setState({ theme: prefs.theme });
    }
  } else {
    api.putPrefs(isDark(st.theme) ? { theme: st.theme, darkTheme: st.theme } : { theme: st.theme }).catch(() => {});
  }
}

export const useAppStore = create<AppState>()((set, get) => ({
  user: null,
  authChecked: false,
  favFolders: new Set(),
  favTracks: new Set(),
  favArtists: new Set(),
  theme: currentTheme(),
  sidebarTab: readPref("pafs.sidebar", ["tree", "artists", "labels"] as const, "tree"),
  viewMode: readPref("pafs.view", ["list", "grid"] as const, "list"),
  sidebarFilter: { tree: "", artists: "", labels: "" },
  treeOpen: readTreeOpen(),
  queueOpen: readPref("pafs.queue", ["open", "closed"] as const, "closed") === "open",
  fullPlayer: false,
  toast: null,
  sheet: null,
  ai: null,

  loadAi() {
    api.aiStatus().then((ai) => set({ ai }), () => set({ ai: null }));
  },

  setUser(user) {
    set({ user, authChecked: true });
    if (user) {
      syncTheme(user.prefs);
      adoptUserQuality(user.prefs, !!user.transcode);
      get().loadFavorites();
      get().loadAi();
      useAudiobooks.getState().load();
    } else {
      set({ favFolders: new Set(), favTracks: new Set(), favArtists: new Set() });
      useAudiobooks.getState().clear();
    }
  },

  async loadFavorites() {
    try {
      const ids = await api.favoriteIds();
      set({ favFolders: new Set(ids.folders), favTracks: new Set(ids.tracks), favArtists: new Set(ids.artists) });
    } catch {
      /* shown elsewhere */
    }
  },

  async toggleFavorite(kind, id) {
    const key = favKey[kind];
    const on = !get()[key].has(id);
    const update = (add: boolean) =>
      set((s) => {
        const next = new Set(s[key]);
        if (add) next.add(id);
        else next.delete(id);
        return { [key]: next } as Partial<AppState>;
      });
    update(on);
    try {
      await api.setFavorite(kind, id, on);
    } catch {
      update(!on);
      get().notify("could not save favorite");
    }
  },

  setTheme(theme) {
    applyTheme(theme);
    set({ theme });
    if (get().user) api.putPrefs(isDark(theme) ? { theme, darkTheme: theme } : { theme }).catch(() => {});
  },

  /** the quick switch: the last dark theme <-> paper-light */
  toggleTheme() {
    get().setTheme(isDark(get().theme) ? LIGHT_THEME : lastDarkTheme());
  },

  setViewMode(viewMode) {
    writePref("pafs.view", viewMode);
    set({ viewMode });
  },

  setSidebarTab(sidebarTab) {
    writePref("pafs.sidebar", sidebarTab);
    set({ sidebarTab });
  },

  setSidebarFilter(t, q) {
    set((s) => ({ sidebarFilter: { ...s.sidebarFilter, [t]: q } }));
  },

  toggleTreeFolder(id) {
    const treeOpen = new Set(get().treeOpen);
    if (treeOpen.has(id)) treeOpen.delete(id);
    else treeOpen.add(id);
    writePref("pafs.tree", JSON.stringify([...treeOpen]));
    set({ treeOpen });
  },

  setQueueOpen(queueOpen) {
    writePref("pafs.queue", queueOpen ? "open" : "closed");
    set({ queueOpen });
  },

  setFullPlayer(fullPlayer) {
    set({ fullPlayer });
  },

  openSheet(sheet) {
    set({ sheet });
  },

  notify(toast) {
    if (toastTimer) clearTimeout(toastTimer);
    set({ toast });
    toastTimer = setTimeout(() => set({ toast: null }), 2600);
  },
}));
