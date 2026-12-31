import type { AdminLibrary, AiResult, AiStatus, Atlas, AtlasMapData, AtlasPoint, Book, BookProgress, SeriesGenre, BookSeriesList, CastDevice, CastLink, CastQueue, CastSender, CastStatus, ChatMessage, Count, Draw, DuplicateKind, Duplicates, Entity, Folder, FolderDetail, GenOptions, GroupSound, Journey, LabelFacts, Library, LibraryKind, ListImport, Listener, Listening, Misfits, Page, PathCheck, Playlist, Prefs, ReleaseFacts, Rules, ServerSetting, AiIndexStatus, ScanMode, ScanStatus, SearchResult, Stats, SystemInfo, Track, TreeResult, User, WantedItem } from "./types";

// fired after libraries were added, renamed, removed or reordered (the sidebar reloads)
export const LIBRARIES_CHANGED = "pafs:libraries";

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

let onUnauthorized: () => void = () => {};
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn;
}

async function request<T>(method: string, url: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(url, {
    method,
    signal,
    credentials: "same-origin",
    headers: body !== undefined || method !== "GET" ? { "Content-Type": "application/json", "X-Pafs": "1" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (!res.ok) {
    let msg = res.statusText;
    try {
      msg = (await res.json()).error ?? msg;
    } catch {
      /* not JSON */
    }
    if (res.status === 401 && !url.endsWith("/api/auth/login")) onUnauthorized();
    throw new ApiError(res.status, msg);
  }
  if (res.status === 204) return undefined as T;
  return res.json() as Promise<T>;
}

const get = <T>(url: string, signal?: AbortSignal) => request<T>("GET", url, undefined, signal);

function qs(params: Record<string, string | number | null | undefined>) {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== null && v !== undefined && v !== "") p.set(k, String(v));
  const s = p.toString();
  return s ? `?${s}` : "";
}

/** a–z or newest dir first; lists with an order of their own add it */
export type ListSort = "name" | "date";
/** The orders of the audiobook catalog. */
export type BookSort = "name" | "added" | "duration" | "year";
export type BookStatus = "all" | "progress" | "unplayed" | "finished";
/** What can be a favorite. */
export type FavKind = "folders" | "tracks" | "artists";

export type PageFetcher<T> = (cursor: string | null, signal: AbortSignal) => Promise<Page<T>>;

export const api = {
  me: () => get<User>("/api/auth/me"),
  login: (username: string, password: string) => request<User>("POST", "/api/auth/login", { username, password }),
  logout: () => request("POST", "/api/auth/logout", {}),
  changePassword: (current: string, next: string) => request("POST", "/api/auth/password", { current, new: next }),
  putPrefs: (p: Prefs) => request<Prefs>("PUT", "/api/me/prefs", p),
  subsonicInfo: () => get<{ enabled: boolean; createdAt: string | null; lastUsedAt: string | null }>("/api/me/subsonic"),
  subsonicPassword: () => get<{ password: string }>("/api/me/subsonic/password"),
  setSubsonicPassword: (password: string) => request("PUT", "/api/me/subsonic", { password }),
  deleteSubsonicPassword: () => request("DELETE", "/api/me/subsonic"),

  stats: () => get<Stats>("/api/stats"),
  system: () => get<SystemInfo>("/api/system"),
  libraries: () => get<Library[]>("/api/libraries"),
  folder: (id: number, signal?: AbortSignal) => get<FolderDetail>(`/api/folders/${id}`, signal),
  folderChildren: (id: number, sort: "name" | "date", genre: string | null = null, limit = 300): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/folders/${id}/children${qs({ sort, genre, cursor, limit })}`, signal),
  folderGenres: (id: number, signal?: AbortSignal) => get<Count[]>(`/api/folders/${id}/genres`, signal),
  folderIndex: (id: number, genre: string | null, signal?: AbortSignal) =>
    get<Count[]>(`/api/folders/${id}/index${qs({ genre })}`, signal),
  genres: () => get<Count[]>("/api/genres"),
  genreReleases: (name: string, sort: ListSort = "name"): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/genres/releases${qs({ name, sort, cursor, limit: 300 })}`, signal),
  folderDirs: (id: number, signal?: AbortSignal) => get<Page<Folder>>(`/api/folders/${id}/children?dirs=1&limit=1000`, signal),
  folderTracks: (id: number): PageFetcher<Track> => (cursor, signal) =>
    get(`/api/folders/${id}/tracks${qs({ cursor, limit: 500 })}`, signal),
  folderAllTracks: (id: number, genre: string | null = null) => get<Track[]>(`/api/folders/${id}/all-tracks${qs({ genre, limit: 5000 })}`),
  releases: (sort: ListSort | "added", limit = 300): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/releases${qs({ sort, cursor, limit })}`, signal),
  downloadCheck: (kind: "track" | "release") => get<void>(`/api/downloads/check${qs({ kind })}`),
  folderInfo: (id: number, signal?: AbortSignal) => get<ReleaseFacts>(`/api/folders/${id}/info`, signal),
  folderNfo: (id: number) => get<{ name: string; text: string }[]>(`/api/folders/${id}/nfo`),
  coverCandidates: (id: number) =>
    get<{ items: { id: string; source: string; title: string; current: boolean }[]; problems: string[] }>(`/api/folders/${id}/cover/candidates`),
  /** a cover added by hand: an image (file, pasted) or an image URL the server fetches */
  coverUpload: async (id: number, image: Blob | string): Promise<void> => {
    const res = await fetch(`/api/folders/${id}/cover/upload`, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": typeof image === "string" ? "application/json" : image.type || "application/octet-stream", "X-Pafs": "1" },
      body: typeof image === "string" ? JSON.stringify({ url: image }) : image,
    });
    if (!res.ok) throw new ApiError(res.status, ((await res.json().catch(() => null)) as { error?: string } | null)?.error ?? res.statusText);
  },
  coverQuery: (id: number) => get<{ artist: string; title: string; catno: string }>(`/api/folders/${id}/cover/query`),
  coverPick: (id: number, pick: string) => request<{ ok: boolean }>("POST", `/api/folders/${id}/cover/pick`, { pick }),
  coverOnline: (id: number) => request<{ found: boolean }>("POST", `/api/folders/${id}/cover/online`, {}),
  folderTree: (q: string, signal?: AbortSignal) => get<TreeResult>(`/api/folders/tree${qs({ q })}`, signal),
  artists: (q = "", sort: ListSort = "name"): PageFetcher<Entity> => (cursor, signal) =>
    get(`/api/artists${qs({ q, sort, cursor, limit: 500 })}`, signal),
  artist: (id: number) => get<Entity>(`/api/artists/${id}`),
  findArtist: (name: string, release: number) => get<{ id: number }>(`/api/artists/find${qs({ name, release })}`),
  artistReleases: (id: number, sort: ListSort = "name"): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/artists/${id}/releases${qs({ sort, cursor, limit: 300 })}`, signal),
  labels: (q = "", sort: ListSort = "name"): PageFetcher<Entity> => (cursor, signal) =>
    get(`/api/labels${qs({ q, sort, cursor, limit: 500 })}`, signal),
  label: (id: number) => get<Entity>(`/api/labels/${id}`),
  labelInfo: (id: number, signal?: AbortSignal) => get<LabelFacts>(`/api/labels/${id}/info`, signal),
  labelLogoUrl: (id: number) => `/api/labels/${id}/logo`,
  labelReleases: (id: number, sort: ListSort = "name"): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/labels/${id}/releases${qs({ sort, cursor, limit: 300 })}`, signal),
  tracksBatch: (ids: number[]) => request<Track[]>("POST", "/api/tracks/batch", { ids }),

  search: (q: string, signal?: AbortSignal) => get<SearchResult>(`/api/search${qs({ q, limit: 100 })}`, signal),
  searchReleases: (q: string, sort: ListSort = "name"): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/search/releases${qs({ q, sort, cursor, limit: 300 })}`, signal),
  searchTracks: (q: string, sort: ListSort = "name"): PageFetcher<Track> => (cursor, signal) =>
    get(`/api/search/tracks${qs({ q, sort, cursor, limit: 300 })}`, signal),

  aiStatus: () => get<AiStatus>("/api/ai/status"),
  aiInsights: (fresh = false) => get<Atlas>(`/api/ai/insights${fresh ? "?fresh=1" : ""}`),
  /** Releases off the atlas sample, placed on its map (those with sound vectors). */
  aiPlace: (ids: number[]) => request<AtlasPoint[]>("POST", "/api/ai/place", { ids }),
  aiJourney: (from: number, to: number, steps: number) => request<Journey>("POST", "/api/ai/journey", { from, to, steps }),
  aiMap: (signal?: AbortSignal) => get<AtlasMapData>("/api/ai/map", signal),
  aiNames: (ids: number[]) => request<{ id: number; name: string }[]>("POST", "/api/ai/names", { ids }),
  aiFind: (q: string, signal?: AbortSignal) => get<{ ids: number[] }>(`/api/ai/find${qs({ q })}`, signal),
  aiGroup: (kind: "labels" | "artists", id: number, signal?: AbortSignal) => get<GroupSound>(`/api/ai/${kind}/${id}`, signal),
  aiMisfits: (genre: string, cursor: string | null, signal?: AbortSignal) => get<Misfits>(`/api/ai/misfits${qs({ genre, cursor })}`, signal),
  aiDuplicates: (kind: DuplicateKind, cursor: string | null, fresh = false) => get<Duplicates>(`/api/ai/duplicates${qs({ kind, cursor, fresh: fresh ? 1 : undefined })}`),
  aiListening: (user?: number, signal?: AbortSignal) => get<Listening>(`/api/ai/listening${qs({ user })}`, signal),
  aiListeners: () => get<Listener[]>("/api/ai/listeners"),
  semantic: (q: string, signal?: AbortSignal) => get<AiResult>(`/api/search/semantic${qs({ q })}`, signal),
  similar: (kind: "folders" | "tracks", id: number, signal?: AbortSignal) => get<AiResult>(`/api/${kind}/${id}/similar`, signal),

  generatorOptions: () => get<GenOptions>("/api/generator/options"),
  generatorRun: (rules: Rules) => request<Draw>("POST", "/api/generator/run", rules),
  generatorTracks: (releaseIds: number[]) => request<Track[]>("POST", "/api/generator/tracks", { releaseIds }),
  playlists: (): PageFetcher<Playlist> => (cursor, signal) => get(`/api/playlists${qs({ cursor })}`, signal),
  playlist: (id: number, signal?: AbortSignal) => get<Playlist>(`/api/playlists/${id}`, signal),
  playlistTracks: (id: number): PageFetcher<Track> => (cursor, signal) => get(`/api/playlists/${id}/tracks${qs({ cursor })}`, signal),
  createPlaylist: (p: { name: string; rules?: Rules; trackIds?: number[] }) => request<Playlist>("POST", "/api/playlists", p),
  updatePlaylist: (id: number, p: { name?: string; rules?: Rules }) => request<Playlist>("PATCH", `/api/playlists/${id}`, p),
  setPlaylistTracks: (id: number, trackIds: number[], append = false) =>
    request<Playlist>("PUT", `/api/playlists/${id}/tracks`, { trackIds, append }),
  deletePlaylist: (id: number) => request("DELETE", `/api/playlists/${id}`),
  drawPlaylist: (id: number) => request<Draw>("POST", `/api/playlists/${id}/draw`, {}),
  importList: (text: string) => request<ListImport>("POST", "/api/playlists/import", { text }),
  wanted: (playlist?: number) => request<{ items: WantedItem[] }>("GET", playlist ? `/api/wanted?playlist=${playlist}` : "/api/wanted"),
  wantedCount: () => request<{ open: number; found: number; new: number }>("GET", "/api/wanted/count"),
  addWanted: (items: { artist: string; title: string }[], source?: string, playlistId?: number) =>
    request<{ added: number }>("POST", "/api/wanted", { items, source, playlistId }),
  deleteWanted: (id: number) => request<{ ok: boolean }>("DELETE", `/api/wanted/${id}`),
  clearFoundWanted: () => request<{ removed: number }>("DELETE", "/api/wanted/found"),

  audiobooks: (f: { series: string; status: BookStatus; genre?: string; q: string; sort: BookSort; jump?: string; jumpEp?: number }): PageFetcher<Folder> => (cursor, signal) => {
    const p = new URLSearchParams({ sort: f.sort, limit: "300" });
    if (f.series) p.set("series", f.series);
    if (f.status !== "all") p.set("status", f.status);
    if (f.genre) p.set("genre", f.genre);
    if (f.q) p.set("q", f.q);
    if (f.jump) p.set("jump", f.jump);
    if (f.jumpEp && f.jumpEp > 1) p.set("jumpEp", String(f.jumpEp));
    if (cursor) p.set("cursor", cursor);
    return get(`/api/audiobooks?${p}`, signal);
  },
  audiobookSeries: () => get<BookSeriesList>("/api/audiobooks/series"),
  seriesGenre: (key: string) => get<SeriesGenre>(`/api/audiobooks/series/${encodeURIComponent(key)}/genre`),
  setSeriesGenre: (key: string, genre: string) => request<SeriesGenre>("PUT", `/api/audiobooks/series/${encodeURIComponent(key)}/genre`, { genre }),
  resetSeriesGenre: (key: string) => request<SeriesGenre>("DELETE", `/api/audiobooks/series/${encodeURIComponent(key)}/genre`),
  audiobookGenres: () => get<Count[]>("/api/audiobooks/genres"),
  /** letter counts of the filtered catalog (jump navigation) */
  audiobookIndex: (f: { series: string; status: BookStatus; genre?: string; q: string }, signal?: AbortSignal) =>
    get<{ total: number; letters: Count[]; maxEpisode: number }>(
      `/api/audiobooks/index${qs({ series: f.series, status: f.status === "all" ? null : f.status, genre: f.genre, q: f.q })}`,
      signal,
    ),
  continueListening: () => get<Book[]>("/api/audiobooks/continue"),
  allProgress: () => get<BookProgress[]>("/api/audiobooks/progress"),
  folderProgress: (id: number) => get<BookProgress | null>(`/api/folders/${id}/progress`),
  markFinished: (id: number) => request<BookProgress>("PUT", `/api/folders/${id}/progress`, { finished: true }),
  resetProgress: (id: number) => request("DELETE", `/api/folders/${id}/progress`),
  /** the heartbeat of the player; keepalive lets it leave while the tab closes */
  reportProgress: async (trackId: number, positionMs: number, ended: boolean, keepalive = false): Promise<BookProgress | null> => {
    const res = await fetch("/api/audiobooks/progress", {
      method: "POST",
      credentials: "same-origin",
      keepalive,
      headers: { "Content-Type": "application/json", "X-Pafs": "1" },
      body: JSON.stringify({ trackId, positionMs, ended }),
    });
    if (!res.ok) throw new ApiError(res.status, res.statusText);
    return res.json() as Promise<BookProgress | null>;
  },

  recordPlay: (trackId: number) => request("POST", "/api/plays", { trackId }),
  recentPlays: (scope: "me" | "all" = "me") => get<Track[]>(`/api/plays/recent${qs({ scope, limit: 500 })}`),
  topTracks: (scope: "me" | "all", days: number) => get<Track[]>(`/api/plays/top${qs({ scope, days, kind: "tracks" })}`),
  topReleases: (scope: "me" | "all", days: number) => get<Folder[]>(`/api/plays/top${qs({ scope, days, kind: "releases" })}`),
  clearPlays: () => request("DELETE", "/api/plays"),

  favoriteIds: () => get<{ folders: number[]; tracks: number[]; artists: number[] }>("/api/favorites/ids"),
  favoriteFolders: (sort: ListSort | "fav" = "fav"): PageFetcher<Folder> => (cursor, signal) =>
    get(`/api/favorites/folders${qs({ sort, cursor })}`, signal),
  favoriteTracks: (sort: ListSort | "fav" = "fav"): PageFetcher<Track> => (cursor, signal) =>
    get(`/api/favorites/tracks${qs({ sort, cursor })}`, signal),
  favoriteArtists: (sort: "name" | "date" | "fav" = "fav"): PageFetcher<Entity> => (cursor, signal) =>
    get(`/api/favorites/artists${qs({ sort, cursor })}`, signal),
  setFavorite: (kind: FavKind, id: number, on: boolean) =>
    request(on ? "PUT" : "DELETE", `/api/favorites/${kind}/${id}`),

  chatMessages: (before?: number) => get<ChatMessage[]>(`/api/chat/messages${qs({ before, limit: 50 })}`),
  postChat: (body: string) => request<ChatMessage>("POST", "/api/chat/messages", { body }),
  deleteChat: (id: number) => request("DELETE", `/api/chat/messages/${id}`),
  clearChat: () => request<{ ok: boolean }>("DELETE", "/api/chat/messages"),
  nowPlaying: (tab: string, trackId: number | null, playing: boolean, positionMs: number, device?: string) =>
    request("POST", `/api/chat/nowplaying${qs({ tab })}`, { trackId, playing, positionMs, device }),

  /** local: the client is in the server's network (only then devices and sessions are listed) */
  castDevices: () => get<{ enabled: boolean; local?: boolean; devices: CastDevice[]; sessions: CastStatus[] }>("/api/cast/devices"),
  castLinks: (tracks: number[]) => request<CastLink[]>("POST", "/api/cast/links", { tracks }),
  castRefresh: () => request("POST", "/api/cast/devices/refresh", {}),
  castQueue: (dev: string, q: CastQueue) => request("PUT", `/api/cast/${encodeURIComponent(dev)}/queue`, q),
  castJump: (dev: string, j: { uid: string; positionMs: number; playing: boolean } & CastSender) => request("POST", `/api/cast/${encodeURIComponent(dev)}/jump`, j),
  castControl: (dev: string, action: "play" | "pause" | "seek" | "volume", body: { positionMs?: number; volume?: number; muted?: boolean } & Partial<CastSender> = {}) =>
    request("POST", `/api/cast/${encodeURIComponent(dev)}/${action}`, body),
  castStop: (dev: string) => request<CastStatus>("DELETE", `/api/cast/${encodeURIComponent(dev)}`),

  scanStatus: () => get<ScanStatus>("/api/scan/status"),
  startScan: (mode: ScanMode, libraryId?: number) => request("POST", "/api/scan", { mode, libraryId }),
  cancelScan: () => request("POST", "/api/scan/cancel", {}),
  adminLibraries: () => get<AdminLibrary[]>("/api/admin/libraries"),
  createLibrary: (lib: { name: string; roots: string[]; labelDirs: boolean; artistDirs: boolean; kind: LibraryKind }) =>
    request<{ id: number }>("POST", "/api/admin/libraries", lib),
  updateLibrary: (id: number, patch: { name?: string; roots?: string[]; labelDirs?: boolean; artistDirs?: boolean; kind?: LibraryKind }) =>
    request("PATCH", `/api/admin/libraries/${id}`, patch),
  deleteLibrary: (id: number) => request("DELETE", `/api/admin/libraries/${id}`),
  orderLibraries: (ids: number[]) => request("POST", "/api/admin/libraries/order", { ids }),
  checkPath: (path: string) => request<PathCheck>("POST", "/api/admin/libraries/check", { path }),
  users: () => get<User[]>("/api/admin/users"),
  aiIndex: () => get<AiIndexStatus>("/api/admin/ai/index"),
  aiIndexAction: (action: "start" | "stop" | "test") => request<AiIndexStatus>("POST", "/api/admin/ai/index", { action }),
  serverSettings: () => get<{ settings: ServerSetting[] }>("/api/admin/settings"),
  setServerSetting: (key: string, value: string) => request<{ ok: boolean }>("PUT", `/api/admin/settings/${key}`, { value }),
  testServerSetting: (key: string, value: string) => request<{ ok: boolean; message: string }>("POST", `/api/admin/settings/${key}/test`, { value }),
  resetServerSetting: (key: string) => request<{ ok: boolean }>("DELETE", `/api/admin/settings/${key}`),
  createUser: (username: string, password: string, isAdmin: boolean) =>
    request<User>("POST", "/api/admin/users", { username, password, isAdmin }),
  updateUser: (id: number, patch: { password?: string; isAdmin?: boolean; canDownload?: boolean; liftDownloadBan?: boolean }) => request("PATCH", `/api/admin/users/${id}`, patch),
  deleteUser: (id: number) => request("DELETE", `/api/admin/users/${id}`),
};

