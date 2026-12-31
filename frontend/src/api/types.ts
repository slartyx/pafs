export interface Folder {
  id: number;
  plays?: number; // most played releases
  series?: string | null; // audiobook series or author
  seriesKey?: string | null; // audiobook series or author key
  episode?: number | null; // audiobook episode number (> 0)
  libraryKind?: LibraryKind; // "music" or "audiobook" on detail view
  libraryId: number;
  library: string;
  parentId: number | null;
  path: string;
  name: string;
  mtime: string;
  addedAt: string;
  children: number;
  dirs: number; // subfolders that are not releases (for the tree)
  tracks: number;
  isRelease: boolean;
  isDisc: boolean;
  relTracks: number;
  durationMs: number;
  size: number;
  formats: number; // bitmask 1 = MP3, 2 = FLAC
  bitrate: number | null;
  sampleRate: number | null;
  bitDepth: number | null;
  artist: string | null;
  title: string | null;
  catno: string | null;
  source: string | null;
  year: number | null;
  group: string | null;
  genre: string | null;
  artistId: number | null;
  labelId: number | null;
  label: string | null;
  /** cover: "known" in the server cache, "try" not looked up yet (asking finds it), "none" no cover / not a release */
  cover: "known" | "try" | "none";
}

/** The genre of an audiobook series: the most common one of its books, or set by hand by an admin. */
export interface SeriesGenre {
  key: string;
  name: string;
  books: number;
  genre: string;
  manual: boolean;
}

export interface FolderDetail extends Folder {
  crumbs: { id: number; name: string }[];
  childReleases: number;
  childDurationMs: number;
}

export interface Count {
  name: string;
  count: number;
}

export interface Track {
  id: number;
  score?: number; // AI search: similarity 0..1
  playedAt?: string; // listening history
  plays?: number; // most played
  userId?: number; // listening history: who played it
  userName?: string; // listening history: username
  folderId: number;
  /** the library the track is in (audiobook libraries: see stores/audiobooks) */
  libraryId: number;
  releaseId: number;
  release: string;
  filename: string;
  title: string;
  artist: string | null;
  album: string | null;
  albumArtist: string | null;
  genre: string | null;
  label: string | null;
  year: number | null;
  trackNo: number | null;
  discNo: number | null;
  durationMs: number | null;
  bitrate: number | null;
  sampleRate: number | null;
  bitDepth: number | null;
  format: "mp3" | "flac";
  size: number;
  /** date of the release dir */
  date: string;
}

export interface Entity {
  id: number;
  name: string;
  code?: string | null;
  releases: number;
  /** dir date of the newest release */
  latest: string;
}

export interface Page<T> {
  items: T[];
  next: string | null;
  total?: number;
}

/** Folder tree filtered by name: the matches plus their ancestors. */
export interface TreeResult {
  items: Folder[];
  matches: number[];
  more: boolean; // only the first 500 matches are included
}

/** music, or audiobooks: those stay out of the music views and keep a listening position */
export type LibraryKind = "music" | "audiobook";

export interface Library {
  id: number;
  name: string;
  labelDirs: boolean;
  kind: LibraryKind;
  rootFolderId: number | null;
  children: number;
  dirs: number;
  releases: number;
}

/** AI search (CLAP). */
/** Where the user is in an audiobook (a release dir of an audiobook library). */
export interface BookProgress {
  folderId: number;
  /** the current track; null when it left the index (elapsedMs still says where) */
  trackId: number | null;
  positionMs: number;
  /** the tracks before the current one plus positionMs */
  elapsedMs: number;
  finished: boolean;
  updatedAt: string;
  /** 1-based number of the current track (continue listening and the player's reports) */
  trackIndex?: number;
}

/** An audiobook with the position in it. */
export interface Book extends Folder {
  progress: BookProgress;
}

/** A detected audiobook series or author (> 3 books) with the user's finished count. */
export interface BookSeries {
  key: string;
  name: string;
  count: number;
  finished: number;
  maxEpisode?: number;
  coverId?: number;
  cover: "known" | "try" | "none";
  coverIds?: number[];
}

export interface BookSeriesList {
  total: number;
  finished: number;
  singleCount: number;
  singleFinished: number;
  items: BookSeries[];
}

export interface AiStatus {
  enabled: boolean;
  model?: string;
  analyzed?: number;
  total?: number;
  failed?: number;
}

export interface AiResult {
  tracks: Track[];
  releases: Folder[];
  missing?: boolean;
}

export interface ChatMessage {
  id: number;
  userId: number | null;
  username: string;
  body: string;
  createdAt: string;
}

export interface NowPlaying {
  trackId: number;
  title: string;
  artist: string | null;
  releaseId: number;
  release: string;
  durationMs: number;
  playing: boolean;
  positionMs: number; // when the presence event was sent
  device?: string; // cast device it plays on
}

/** A device pafs can play on (Google Cast). */
export interface CastDevice {
  id: string;
  name: string;
  model?: string;
  /** browser: a Cast device of the browser's own network, driven by the Cast SDK in this tab */
  kind: "cast" | "cast-group" | "upnp" | "browser";
  static?: boolean;
}

/** Signed links for one track, for casting from the browser (paths on the pafs address the browser uses). */
export interface CastLink {
  trackId: number;
  url: string;
  cover: string;
  contentType: string;
  title: string;
  artist: string;
  album: string;
  durationMs: number;
  playable: boolean;
}

/** What a device plays; positionMs as of the moment the event was sent. */
export interface CastStatus {
  deviceId: string;
  device: string;
  userId: number;
  username: string;
  uid: string;
  trackId: number;
  state: "loading" | "playing" | "paused" | "buffering" | "idle" | "ended";
  positionMs: number;
  durationMs: number;
  volume: number;
  muted: boolean;
  error?: string;
  notice?: string;
  /** the server is restoring its connection to the device, which plays on meanwhile */
  connecting?: boolean;
  /** the last request this status takes into account */
  client?: string;
  seq?: number;
}

/** Numbers the requests of a tab: the server drops what a newer one overtook. */
export interface CastSender {
  client: string;
  seq: number;
}

export interface CastQueue {
  items: { uid: string; trackId: number }[];
  current: string;
  positionMs: number;
  playing: boolean;
  repeat: "off" | "all" | "one";
  takeover?: boolean;
  client?: string;
  seq?: number;
}

export interface OnlineUser {
  id: number;
  username: string;
  since: string;
  nowPlaying?: NowPlaying;
}

export interface AdminLibrary {
  id: number;
  name: string;
  roots: string[];
  labelDirs: boolean;
  artistDirs: boolean;
  kind: LibraryKind;
  position: number;
  enabled: boolean;
  folders: number;
  releases: number;
  tracks: number;
}

export interface PathCheck {
  path: string;
  ok: boolean;
  error?: string;
  folders: number;
  sample: string[];
}

export interface Stats {
  releases: number;
  tracks: number;
  durationMs: number;
  size: number;
  labels: number;
  artists: number;
}

export interface LibraryStats {
  id: number; // in totals: the number of libraries
  name: string;
  kind: LibraryKind | ""; // "" in the totals
  dirs: number;
  releases: number;
  tracks: number;
  durationMs: number;
  sizeBytes: number;
  updatedAt: string | null;
}

export interface SystemInfo {
  version: string;
  source: string;
  libraries: LibraryStats[];
  totals: LibraryStats;
  system?: {
    startedAt: string;
    uptimeSec: number;
    transcoder: string; // "" = not available
    dbSizeBytes: number;
    lastScan: string | null;
  };
}

export interface User {
  id: number;
  username: string;
  isAdmin: boolean;
  createdAt: string;
  canDownload: boolean; // allowed by the admin (admins may always)
  downloadBanUntil?: string; // too many downloads: none until then
  authMode?: "users" | "none";
  prefs?: Prefs;
  transcode?: boolean; // the server can transcode (ffmpeg)
}

/** Per-user settings kept on the server (users.prefs); see backend/internal/api/prefs.go. */
export interface Prefs {
  theme?: string;
  darkTheme?: string;
  quality?: string;
}

export interface SearchResult {
  query: string;
  releases: Page<Folder>;
  tracks: Page<Track>;
  artists: Entity[];
  labels: Entity[];
}

export type ScanMode = "quick" | "full" | "complete";

export interface ScanStatus {
  current: {
    running: boolean;
    mode?: string;
    libraries?: string; // only these libraries; missing = all
    phase?: string;
    current?: string;
    startedAt?: string;
    dirs: number;
    files: number;
    added: number;
    updated: number;
    removed: number;
    dirsRemoved: number;
    errors: number;
    skipped?: number; // known releases that were not opened
  };
  runs: {
    id: number;
    mode: string;
    libraries: string | null; // null = all libraries
    startedAt: string;
    finishedAt: string | null;
    status: string;
    dirs: number;
    files: number;
    added: number;
    updated: number;
    removed: number;
    errors: number;
    message: string | null;
  }[];
  problems: { path: string; message: string; at: string }[];
}

/** An artist or label in generator rules: the id, and the name in case the id changed. */
export interface Ref {
  id: number;
  name: string;
}

/** Generator filters; a smart playlist stores them. Every filter works on the release. */
export interface Rules {
  v?: number;
  q?: string;
  library?: number;
  genres?: string[];
  yearFrom?: number;
  yearTo?: number;
  /** ISO 639-1 codes; "none" = releases without a language tag (english or no vocals) */
  langs?: string[];
  artist?: Ref;
  label?: Ref;
  addedDays?: number;
  max: number;
  mode: "tracks" | "releases";
}

export interface Draw {
  tracks: Track[];
  matchedTracks: number;
  matchedReleases: number;
  /** mode releases: the drawn release dirs (their tracks come from /api/generator/tracks) */
  releases: Folder[];
  capped: boolean;
  rules: Rules;
}

export interface GenOptions {
  libraries: Ref[];
  genres: Count[];
  langs: Count[];
  yearMin: number | null;
  yearMax: number | null;
}

/** A pasted list matched against the collection (POST /api/playlists/import). */
export interface ListImport {
  name: string;
  found: { line: number; entry: string; release?: Folder; track?: Track }[];
  missing: { artist: string; title: string }[];
  trackIds: number[];
}

/** An entry of the wanted list; found once release or track is set. */
export interface WantedItem {
  id: number;
  artist: string;
  title: string;
  source: string | null;
  createdAt: string;
  foundAt: string | null;
  new: boolean;
  playlistId: number | null;
  release?: Folder;
  track?: Track;
}

export interface Playlist {
  id: number;
  name: string;
  rules: Rules | null; // null: static
  tracks: number;
  durationMs: number;
  createdAt: string;
  updatedAt: string;
}

/** Facts about album and artist for the release view (MusicBrainz, Wikipedia, Last.fm). */
export interface InfoText {
  text: string;
  source: string;
  url?: string;
}
export interface InfoLink {
  name: string;
  url: string;
}
export interface ReleaseFacts {
  album?: { title: string; date?: string; firstDate?: string; type?: string; country?: string; labels?: string[]; genres?: string[]; summary?: InfoText; links?: InfoLink[] };
  artist?: { name: string; disambiguation?: string; type?: string; area?: string; begin?: string; end?: string; genres?: string[]; summary?: InfoText; links?: InfoLink[] };
}

/** Facts about a label (backend cover/label.go); {} when nothing is known. */
export interface LabelFacts {
  name?: string;
  disambiguation?: string;
  type?: string;
  area?: string;
  begin?: string;
  end?: string;
  labelCode?: number;
  parent?: string;
  genres?: string[];
  summary?: InfoText;
  links?: InfoLink[];
}

/** A server setting on the admin's settings page (see backend internal/config/settings.go). */
export interface ServerSetting {
  key: string; // the variable name without PAFS_
  group: string;
  help: string;
  value: string; // secrets: "set" or ""
  secret?: boolean;
  live?: "now" | "next scan" | "next run"; // missing: environment only
  source: "default" | "env" | "ui";
  kind: "text" | "int" | "bool" | "duration" | "list";
  details?: string; // the long explanation (on hover)
  test?: boolean; // an API key with a test button
}

/** The ai analysis run by the server (settings > ai search). */
export interface AiIndexStatus {
  configured: boolean; // PAFS_EMBED_URL set
  embedderError?: string;
  auto: boolean; // the nightly analysis is on
  hours: string;
  perSec: number;
  inHours?: boolean;
  model: string;
  analysed?: number;
  total?: number;
  failed?: number;
  running: "" | "all" | "test";
  started?: string;
  pausedUntil?: string;
  last?: { mode: string; started: string; finished: string; done: number; failed: number; mb: number; perTrackMs: number; stopped?: string; error?: string };
}

/** The ai atlas: what the CLAP vectors say about the collection (see backend api/ai_insights.go). */
export interface AtlasRelease {
  id: number;
  name: string;
  genre?: string;
  label?: string;
}
/** A release on the sound map; month: of its dir (when it came), "2019-11". */
export interface AtlasPoint {
  id: number;
  x: number;
  y: number;
  c: number;
  name: string;
  genre?: string;
  label?: string;
  year?: number;
  month?: string;
  lib?: string;
}
/** Every release on the sound map, in columns (see backend api/ai_map.go); x, y: 0..65535. */
export interface AtlasMapData {
  computed: string;
  ids: number[];
  x: number[];
  y: number[];
  c: number[];
  genre: number[]; // index into genres, 0: none
  label: number[];
  lib: number[];
  year: number[]; // 0: unknown
  month: number[]; // index into months ("2019-11": when the dir came)
  genres: string[];
  labels: string[];
  libs: string[];
  months: string[];
  moods?: Record<MoodAxis, string>; // 0..100 per release, a byte each (base64); 50: the middle of the collection
}
/** The scales a sound is put on (see backend api/ai_sound.go); lists of moods come in this order. */
export type MoodAxis = "energy" | "dark" | "vocal" | "melodic";
/** A label or an artist by its sound; signature 0..1: how alike its releases sound. */
export interface SoundGroup {
  id: number;
  name: string;
  releases: number;
  signature: number;
  score?: number;
}
export interface GroupSound {
  releases: number; // analysed ones; 0: nothing to say
  signature: number;
  moods?: number[];
  similar: SoundGroup[];
}
/** Releases whose sound does not fit their genre: what the ones that sound like them are tagged. */
export interface Misfits {
  items: (AtlasRelease & { sounds: string; votes: number; of: number })[];
  next: string | null;
  total?: number;
  genres: Count[];
}
export type DuplicateKind = "same" | "inside" | "tracks";
/** The same recordings on several releases; running: still comparing, ask again. */
export interface Duplicates {
  running: boolean;
  error?: string;
  computed: string | null;
  counts: Partial<Record<DuplicateKind, number>>;
  bytes: number; // what the second copies take
  pairs: { a: AtlasRelease; b: AtlasRelease; tracks: number; bytes: number }[];
  groups: { count: number; tracks: Track[] }[];
  next: string | null;
}
/** What somebody listens to, by its sound. Of others (admins): without ids and releases. */
export interface Listening {
  user: string;
  plays: number;
  analysed: number;
  releases: number;
  since: string | null;
  enough: boolean;
  moods?: number[];
  genres: Count[];
  tastes: { share: number; moods?: number[]; genres: Count[]; releases: AtlasRelease[]; tips: AtlasRelease[] }[];
  ids: number[];
}
export interface Listener {
  id: number;
  name: string;
  plays: number;
  last: string;
}
/** A sound journey: one track per stop, from the first release to the last. */
export interface Journey {
  tracks: Track[];
  stops: (AtlasPoint & { track: number; placed: boolean })[];
}
export interface Atlas {
  model: string;
  computed: string;
  tracks: number; // analysed
  total: number;
  releases: number; // with at least one analysed track
  sample: number; // releases in the clusters and the layout
  mapped: number; // releases on the map (api.aiMap)
  labeled: boolean;
  clusters: { id: number; size: number; tags?: string[]; genres: Count[]; releases: AtlasRelease[] }[];
  bridges: { a: AtlasRelease; b: AtlasRelease; score: number }[];
  genres: { name: string; releases: number; coherence: number; sounds?: string }[];
  labels: { clear: SoundGroup[]; varied: SoundGroup[] };
  artists: { clear: SoundGroup[]; varied: SoundGroup[] };
}
