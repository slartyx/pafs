# plain.audio.fs – architecture

Design notes for contributors. User documentation: [manual](manual.md).

## principles

| topic | decision |
|---|---|
| navigation | **directories first** ("commander"): libraries → dirs → releases with their full dir names |
| libraries | any number, e.g. `Labels` (`<Label>_(CODE)/<release>/`), `Months` (`2024/2024-09/<release>/`), `Artists` (`<artist>/<release>/`) |
| releases | a release is a dir; its name is parsed (artist, title, catalog number, source, year, group) – there is no album table |
| labels | own table; sources: label dir `Name_(CODE)`, `[ZS] - ( Label - X ) - [ZS]`, NFO, ID3 `TPUB` / Vorbis `LABEL` |
| cover art | release view, player and the cover grid of lists (a user switch, row lists have none); looked up lazily on first view (`GET /api/folders/{id}/cover`, `?s=thumb` for the 256 px grid tiles): best image in the dir (`cover`/`front` > `folder` > largest, never `proof`), else the picture in the first track, else online (`PAFS_COVER_ONLINE`, `internal/cover/online.go`): MusicBrainz by catalog number, then album/artist, front image of the release or its release group from the Cover Art Archive, then Deezer, iTunes, Discogs (with `PAFS_COVER_DISCOGS_TOKEN`); each API at its own rate, image URLs only from their known hosts, title and artist must match; `POST /api/folders/{id}/cover/online` asks again. The share slot is freed before the online search; scaled to 600 px JPEG in `PAFS_CACHE_DIR`, outcome kept in `folders.cover` (`file:`/`tag:`/`web:<mbid>`/`web:rg:<id>`/`web:deezer:<id>`/… = cover, `` = nothing on the share yet, `none` = nothing anywhere), reset when a scan sees the dir change. The list API says `cover: known / try / none` per folder so the grid asks only for what may exist. At most two lookups read from the shares at once. A known cover is served from the cache with one database read (a 304 without a file read when the browser has it); a release whose online search failed (busy, network) is not searched again for an hour (kept in memory). The grid queues tiles whose cover is `try`, three at a time, and a tile that scrolls away gives its place up, also while its request runs |
| playlists | `.m3u` / `.sfv` are ignored; the scan reads NFOs only for the label |
| release view extras | **NFO** (`GET /api/folders/{id}/nfo`): the `.nfo` files of the release dir read on request (one share slot of the cover lookups, IO timeout, 512 KB each), CP437 → UTF-8 with the DOS glyphs for control codes, SAUCE cut, cached in `PAFS_CACHE_DIR/nfo` per dir mtime; shown in the bundled VGA webfont (Ultimate Oldschool PC Font Pack, CC BY-SA 4.0, `frontend/public/fonts`), ANSI SGR colors parsed in the browser. **Facts** (`GET /api/folders/{id}/info`, `internal/cover/info.go`): MusicBrainz release (the cover's `web:<mbid>` if known, else the cover search's catalog number / title match) → release group, artist → Wikidata → English Wikipedia summary, else Last.fm; the same online client as the covers (shared rates), stored in `release_info` (30 days, a failure 1 day; old facts are shown at once and looked up again in the background). **Label facts** (`GET /api/labels/{id}/info`, `internal/cover/label.go`): the MusicBrainz label of a release found by one of the label's catalog numbers (digits alone get the code of the label folder: `SUPERSTITION 2905`), else the label that fits the name best (the same name, then the name without words like "records" alone – "Superstition" for "Superstition Recordings" – then with other such words, often a namesake; the same on Discogs, whose numbered namesakes "(3)" never count) → Wikidata (logo P154 on Wikimedia Commons, English Wikipedia summary); Discogs (with a token) adds profile, logo and parent label, and is asked by the exact name when MusicBrainz has no such label or one without summary and logo; stored in `label_info` (30 days, a failure 1 hour; old facts and logos are shown at once and looked up again in the background). **Label logos**: a label folder (first level of a library with label folders; its label is the label of its releases) answers `GET /api/folders/{id}/cover` with the logo of its label, also `GET /api/labels/{id}/logo`: downloaded once, centred on a white 600 px square, cached in `PAFS_CACHE_DIR/labels`; the folder lists say `cover: try/known/none` for label folders from `label_info`. A busy API (503, 429; MusicBrainz under load answers half of all requests so) is asked again after 2, 4, 8 and 16 s, 5 times in all; the pause holds every request to that API. **Other covers** (admin): `GET …/cover/candidates` lists the dir's images and the online candidates under random ids kept 30 min in memory, `GET /api/cover-picks/{id}` previews them through the server (CSP), `POST …/cover/pick` stores the pick like a found cover. **Covers by hand** (admin): `POST …/cover/upload` takes an image as the body or `{url}` (fetched with a client that only dials public addresses, 15 MB, 3 redirects), scaled and kept in `cover_uploads`; `folders.cover = upload:<n>` survives a cache miss (read back from the table) and a scan that sees the dir change |
| server settings | `internal/config/settings.go` lists every `PAFS_*` setting (group, help, secret, live: `now` / `next scan` / environment only); the admin's page `GET /api/admin/settings`, `PUT` / `DELETE /api/admin/settings/{key}` changes or resets a live one in `cfg` and keeps it in `server_settings`, applied over the environment at every start (`db.ApplySettings`). Code reads such settings from `cfg` per use: the online client is reconfigured (`Online.Configure`), the scan scheduler checks the intervals every minute, the scanner reads its brakes per run |
| ai analysis | `api/ai_index.go` runs `embed.Indexer` inside the server: `GET /api/admin/ai/index` (coverage: the total comes from `library_stats`, tracks are only counted when those are out of date; embedder health, state, last run), `POST … {start\|stop\|test}`; start / stop switch `EMBED_AUTO` (kept in `server_settings`), a minute ticker starts a run when it is on, inside `EMBED_HOURS` and work is left; an embedder error (unreachable, 5xx) is retried with the excerpt in memory for about 2 min (5 s, 15 s, 30 s, 1 min) before the run ends; a refused excerpt (4xx) or an answer that is no JSON (NaN from damaged audio) skips the track, kept in `emb_failures`, 20 unusable answers in a row end the run; a failed run pauses 15 min, a hanging share 6 h; the indexer holds the scan lock, so it never reads at the same time as a scan. `pafs embed` on the command line stays |
| ai atlas | `GET /api/ai/insights` (`api/ai_insights.go`): release vector = `avg()` of its track vectors (pgvector), a sample of 3,000 releases (ordered by `md5(id)`: the same ones each time), normalised; map = UMAP (`api/ai_layout.go`: 15 neighbours in the first 40 principal components, min_dist 0.1, 500 epochs, fixed seeds) of the sample, every other release placed between its 4 nearest sample releases (`GET /api/ai/map`, `api/ai_map.go`: all release vectors as `real[]`, placed on half the cores, sent in columns; names via `POST /api/ai/names`, name search `GET /api/ai/find`), clusters = k-means on cosine (k ≈ √(n/4), at most 12, fixed seeds), named by the CLAP text vectors of ~60 descriptions (score minus the mean over all clusters, so the telling ones win; `embed.Client.Texts`, 32 per request); bridges = most similar pairs of 1,500 releases with different genres and labels; genre coherence = mean cosine to the genre centre. Computed in the background 2 minutes after the start and again when 6 hours old (about 35 s for 100,000 releases, mostly the `avg()`), kept in memory, `?fresh=1` for admins |
| ai atlas: comparisons | `api/ai_sound.go`, from the same computation: every release vector in 40 principal components, kept in memory (about 125 MB for 250,000 releases). **Moods**: four axes of text prompts, a release's place on each as a percentile of the atlas sample (0..100; left out when the embedder does not answer). **Labels, artists** (`GET /api/ai/labels/{id}`, `/api/ai/artists/{id}`): mean vector of 4 or more releases, the most similar ones by cosine, signature = length of the mean. **Genre check** (`GET /api/ai/misfits`): 15 nearest releases of other labels and artists, looked for in the 6 nearest of k-means groups; 13 of them with one other genre = listed |
| ai atlas: duplicates | `GET /api/ai/duplicates` (`api/ai_duplicates.go`): tracks from 45 s with a cosine of 0.995 or more and the same length (± 2 s) are one recording; pairs of releases with the same recordings, or one inside the other. Computed in the background on a visit when missing or older than 24 h (about 1.5 minutes for 1.3 million tracks, one read through the vectors), `running` until then. Reads the database only and deletes nothing |
| ai atlas: listening | `GET /api/ai/listening` (`api/ai_listening.go`): the plays of a user by sound: moods, tastes (k-means of the played releases) and unplayed releases near each. `?user=` for admins only (`GET /api/ai/listeners` lists them); of others the answer leaves out which releases were played |
| downloads | `GET /api/tracks/{id}/download` (1:1, ranges), `GET /api/folders/{id}/download` (zip of the release dir under its own name with dir entries, stored, audio/sfv/nfo/m3u/images two levels deep, no hidden or site files); `users.can_download` (admins always), one slot on the whole server, reads braked (`PAFS_DOWNLOAD_MB_PER_SEC`, IO timeout per read), every download in `downloads`; past the hourly / daily limits `users.download_ban_until` is set. `GET /api/downloads/check` lets the browser show a refusal instead of saving an error as a file |
| users | several users (argon2id, session cookie), admin role, per-user favorites and history |
| transcoding | on request (`?quality=opus192\|opus128\|opus64\|mp3192&t=<s>` on the stream): ffmpeg pipes Opus/WebM or MP3 into the response, no files are written; the original stays the default |
| stack | **Go 1.27** (static binary, UI via `go:embed`), **PostgreSQL 17 + `pg_trgm`** (+ `pgvector` for ai search), tags via `go.senan.xyz/taglib` (WASM, no CGO); **React 19 + Vite + TypeScript + Tailwind 4 + lucide-react + zustand + @tanstack/react-virtual**, router `wouter` |

## 1. libraries and dir semantics

- every library is a root in the dir browser; several roots can be merged into one (`+`): the same relative path in
  two roots is one dir, each track remembers its root (`tracks.root_idx`).
- **release** = a dir that holds audio files directly. Disc dirs (`CD1`, `Disc 2`, `DVD1`, …) belong to the parent,
  which is then the release. A dir with discs *and* other music dirs is no release.
- **hidden** (`PAFS_HIDE_DIRS`, regex): zipscript status dirs `^\[`, `^\(incomplete\)`, `^\(no-`, dot dirs, `@eaDir`,
  `#recycle`; in label and artist libraries `_…` dirs on the first level; `_CLOSED_` marker dirs and zipscript dirs
  `-[100%]-[…]` (their genre is kept as `genre_hint`). Dirs without audio in their subtree are not shown.
- **links:** NTFS junctions (Go ≥ 1.23 reports them as `ModeIrregular`) are always followed (`internal/fsx`); symlinks
  only with `PAFS_FOLLOW_SYMLINKS`. A broken junction is a read error, so nothing below it is swept.
- **release names:** `Artist-Title-(CAT123)-WEB-2024-GROUP` → artist, title, catalog number (parentheses or an
  `ABC123` token), source (`WEB`, `CD`, `VINYL`, `CDM`, counted forms like `3CD`), year (also `(1998)`, `199x`,
  `CD1996`), group (also `INT-GRP`). Fallbacks for artists with a dash, `Artist_-_Title`, dotted names.
- **label** (first source wins):
  1. label library → first-level dir `Name_(CODE)` → label `Name`, code `CODE` (a trailing `_CLOSED` is dropped)
  2. a subdir `[..] - ( Label - X ) - [..]`
  3. `*.nfo`: line `Label ...: X` (CP437, at most 64 KB read)
  4. tag `TPUB` / `LABEL` / `ORGANIZATION` / `PUBLISHER`

  Labels are deduplicated by a key (no "The", no "Records/Music/Recordings/…", only `a-z0-9`). An optional alias file
  maps names to label dirs.
- **kind:** a library is `music` or `audiobook` (`libraries.kind`). Audiobook releases stay out of the music
  views: every such query filters on the library kind (`musicOnly` in `internal/api/library.go`: releases, genres,
  artist and label releases, generator without a library, plays, ai). They get no label, and their artists
  (authors) are counted in `artists.book_count` instead of `release_count`, so the artist lists (`release_count >
  0`) stay music while Subsonic apps still browse by author. A change of kind is applied from the index
  (`Scanner.RecountKinds`).
- **audiobook genre:** a scan keeps `folders.genre` of an audiobook (`scanner/finalize.go`); the server works it
  out after every scan, at the start and after a library changed its kind (`api/metadata.go`,
  `refreshAudiobookGenres`): a genre set by hand for the series (`audiobook_series_genres`, `GET/PUT/DELETE
  /api/audiobooks/series/{key}/genre`, changes by admins), known series, the track genre tags and `genre_hint`, the series or author name, the
  series majority (weighted by how strong each book's cue is), a word in the title, the stored iTunes answer.
  Generic words only count in genre fields. The stored genre is never an input. Books that still need iTunes keep
  their genre until it answers; it is asked in the background once per series, only while online covers include
  `itunes`, with whole-word matching of author and title (`cover.AudiobookGenre`). Reading a folder writes nothing.
- **artist:** in artist libraries the first-level dir is the artist (`folders.artist_source = 1`; tags only change the
  shown name); elsewhere the parsed name, the album-artist tag or a single track artist.

## 2. database

The schema is defined by the migrations in [`backend/internal/db/migrations`](../backend/internal/db/migrations)
(applied in order on start; only the version number is recorded). Main tables:

| table | content |
|---|---|
| `libraries` | name, `roots[]`, `label_dirs`, `artist_dirs`, position, enabled |
| `folders` | the dir tree: path (relative, `COLLATE "C"`), name, natural `sort_name`, `search_text`, counters (`child_count`, `dir_count`, `track_count`), release fields (`is_release`, `is_disc`, `rel_*`, `catno`, `genre`, `genre_hint`, `artist_id`, `label_id`, `label_source`, `artist_source`, `lang`), `seen_scan` for mark & sweep |
| `tracks` | one row per audio file: `folder_id`, `root_idx`, filename, size, mtime, format, tags, `sort_key`, `search_text` |
| `artists`, `labels` | deduplicated names with `name_key`, `sort_name`, `search_text`, release counts |
| `users`, `sessions` | argon2id hashes; `users.token_epoch` is part of the signed links, a new password raises it; sessions keyed by sha256 of the cookie token; `users.prefs` (jsonb): theme, last dark theme, start quality for new browsers |
| `fav_folders`, `fav_tracks`, `fav_artists` | per-user favorites |
| `plays` | listening history (music only) |
| `audiobook_series_genres` | the genre an admin set by hand for an audiobook series (by series key) |
| `folders.genre_online`, `genre_online_at` | what iTunes said about the genre of an audiobook (`''` = nothing found), and when; `genre_online_at` NULL = not asked yet |
| `audiobook_progress` | per user and audiobook (release dir): current track, position in it, `elapsed_ms` (tracks before + position), finished, when and by which client |
| `wanted` | per-user missing releases/tracks (`entry_key` = artist key + title letters); open while `found_folder_id` and `found_track_id` are NULL (both `ON DELETE SET NULL`, so a vanished find reopens); `playlist_id` (`ON DELETE SET NULL`) ties an entry to the playlist its import made |
| `playlists`, `playlist_tracks` | per-user playlists: `rules` NULL = static (tracks by `position`), else the generator rules of a smart playlist (jsonb) |
| `backfills` | one-time data fills done in Go at startup (`lang`: the language of releases indexed before 0018) |
| `chat_messages` | the chat wall (last 1,000) |
| `secrets` | server keys created on first use (`stream_key`: signs the stream URLs of cast devices; `subsonic_key`: seals the app passwords) |
| `subsonic_keys` | one app password per user for Subsonic apps (chosen by the user, sealed), set and last used |
| `play_queues` | the play queue a Subsonic app saved, per user: track ids in order, current track, position, when and by which app |
| `cast_sessions` | running cast sessions per device: queue (jsonb), what the device was handed and where it was; picked up after a restart, gone when the session ends |
| `library_stats` | totals per library (dirs, releases, tracks, playtime, size), rewritten at the end of every scan |
| `scan_runs`, `scan_problems` | scan log, live progress for other processes, stop flag, unreadable paths |
| `emb_clap`, `emb_failures` | ai search vectors (`vector(512)`, HNSW cosine) and files that could not be analysed |

Search uses GIN trigram indexes on `search_text` (lowercase, no diacritics). All lists are keyset-paginated with
opaque cursors (`(sort_key, id) > (…)`), never `OFFSET`.

## 3. scanner

```
walker (N parallel) ──▶ per dir: upsert folder (RETURNING id) + diff against the db ──▶ tag readers (CPUs×2) ──▶ batch writer (COPY + ON CONFLICT)
                                                                                                          └▶ finalize: stats, release flags, has_audio, counts, sweep
```

- `quick` and `full` do not open a release the index knows (`is_release`) when the `stat` of its dir and disc dirs
  still shows the stored `dir_mtime` (the date in a dir listing is not used: on Windows it is stale). `quick` leaves out
  even that `stat` when the stored date is older than 30 days, so it reads little more than the dirs releases are in.
  It also leaves out dirs of that age that are named like a release but hold no audio (`oldLinks`: ioFTPD links).
  The release and its subtree are only marked seen (`seen_scan`, one range update on the byte-sorted path per parent).
  Other dirs whose `dir_mtime` did not change are not `stat`ed file by file (their subdirs are still visited).
  `complete`: every dir is visited and every file compared by size and mtime; only by hand.
- the dates are stored before the files are read, so `files_pending` marks the dirs a scan has not finished (stopped,
  killed, a file not readable: `scanner/pending.go`); every scan reads those again whatever their date, unreadable
  files at most twice more.
- merged libraries (`scanner/roots.go`): `folders` has one row per path, `tracks.root_idx` says which root a file is
  in. A release only counts as known in the root its tracks are in. When a dir turns up in another root and is gone
  from the old one, its tracks are pointed to the new root without reading tags. After the walk the tracks whose dir was
  not found in their root are removed; what refers to them moves to the same file in another root. With read errors or
  a root offline only those are removed whose file was found in another root.
- schedule: the intervals count from the last scan of all libraries in `scan_runs` (also one by hand or before a
  restart). A scan that is due while the ai analysis holds the scan lock waits and starts afterwards.
- a scan can cover selected libraries only; only those are swept. One scan at a time across processes (advisory
  lock); a scan in another process (`pafs scan`) reports progress through `scan_runs` and reads a stop flag there.
- **brakes for weak shares:** tag reads per second, a time limit per access, retries for transient SMB errors, an
  emergency stop after too many timeouts.
- **no data loss:** an empty or unreadable root, or any failed `ReadDir`, means nothing is deleted in that library.
  A stopped scan keeps what it read and deletes nothing.
- first import: the trigram indexes are built after the scan; interim refreshes every 90 s make a long first import
  visible early.
- `pafs reparse [library]` re-reads release names from the index (no share access).

## 4. api (excerpt; lists take `?cursor=&limit=`)

| path | purpose |
|---|---|
| `GET /healthz`, `/readyz`, `GET /api/version` | health (with version), readiness, version |
| `POST /api/auth/login\|logout\|password`, `GET /api/auth/me` (with `prefs`, `transcode`), `PUT /api/me/prefs` | session, per-user settings |
| `GET /api/libraries`, `GET /api/stats`, `GET /api/system` | libraries with root dir id, totals; settings > system & statistics (internals for admins) |
| `GET /api/folders/{id}` (+ `/children?sort=name\|date&genre=`, `/tracks`, `/all-tracks`, `/genres`, `/index`) | dirs |
| `GET /api/releases?sort=name\|recent`, `/api/artists[/{id}/releases]`, `/api/labels[/{id}/releases]`, `/api/genres[/releases]` | browse |
| `GET /api/search?q=`, `/api/search/{releases\|tracks}?q=` | search |
| `GET/PUT/DELETE /api/favorites/…`, `POST /api/tracks/batch` | favorites, restore the queue |
| `GET /api/stream/{id}` | audio with range requests (`206`); cast devices use `?st=<token>` instead of the cookie |
| `GET /api/generator/options`, `POST /api/generator/run` (rules), `POST /api/generator/tracks` (release ids) | generator: the choices that occur in the index (cached per scan), a random draw |
| `GET/POST /api/playlists`, `GET/PATCH/DELETE /api/playlists/{id}`, `GET/PUT /api/playlists/{id}/tracks`, `POST /api/playlists/{id}/draw` | playlists (own only); `draw` runs a smart playlist |
| `POST /api/playlists/import` | `{text}` pasted from a page: candidates (`Artist – Title` lines, line pairs) matched by artist key and cleaned title against releases, then their tracks; returns found / missing / track ids (`list_import.go`) |
| `GET/POST /api/wanted` (`?playlist=` / `playlistId`), `GET /api/wanted/count`, `DELETE /api/wanted/{id}`, `DELETE /api/wanted/found` | the user's wanted list; GET and count first check the open entries with the import's matcher (`wanted.go`) |
| `GET /api/audiobooks?series=&status=all\|progress\|unplayed\|finished&q=&sort=name\|added\|duration\|year`, `GET /api/audiobooks/series`, `GET /api/audiobooks/continue` | audiobook catalog (with detected `series` and `episode`), series & authors (> 3 books, sorted by count desc with finished counts), the books in progress (`audiobooks.go`) |
| `GET/POST /api/audiobooks/progress`, `GET/PUT/DELETE /api/folders/{id}/progress` | all positions of the user; the player's heartbeat `{trackId, positionMs, ended?}`; one book: read, mark finished, reset |
| `POST /api/plays`, `GET /api/plays/recent`, `GET /api/plays/top?scope=me\|all&days=7\|30\|365\|0&kind=tracks\|releases`, `DELETE /api/plays` | listening history |
| `GET /api/chat/events` (SSE: `presence`, `message`, `delete`), `GET/POST /api/chat/messages`, `DELETE /api/chat/messages/{id}`, `POST /api/chat/nowplaying` | online list, chat, now playing |
| `GET /api/search/semantic?q=`, `GET /api/{tracks\|folders}/{id}/similar`, `GET /api/ai/status` | ai search |
| `GET /api/cast/devices`, `POST /api/cast/devices/refresh`, `PUT /api/cast/{dev}/queue`, `POST /api/cast/{dev}/jump`, `POST /api/cast/{dev}/{play\|pause\|seek\|volume}`, `DELETE /api/cast/{dev}`; SSE `cast-devices`, `cast-status` | casting to the devices of the server's network – for clients in it only (`PAFS_CAST_CLIENTS`) |
| `POST /api/cast/links` | signed stream and cover links for casting from the browser (Chrome's Cast SDK, the devices of the client's own network) |
| `POST /api/scan` (`{mode, libraryId?}`), `POST /api/scan/cancel`, `GET /api/scan/status` | scanner (admin) |
| `/api/admin/libraries[…]`, `/api/admin/users[…]` | administration |

Lists of releases, dirs, artists, labels, search results and favorites take `?sort=name|date` (favorites also
`fav`, `/api/releases` also `added`): a–z, or the dir date newest first (`folders.dir_mtime`; tracks by their
release's, then in album order; artists and labels by `latest_at`, the date of their newest release, kept by the
scanner with the release counts). Each order is its own keyset (`internal/api/sort.go`).

`/rest/<method>[.view]` is the Subsonic / OpenSubsonic API (`internal/api/subsonic.go`, XML or `f=json`, also
as form posts): ids are `d<folder>` (a release is also its album), `t<track>`, `a<artist>`, `p<playlist>`; login with the app password the user set (`subsonic_keys`,
sealed with the server key `subsonic_key`; token + salt or `p=`; no API keys), failures lock out like the login, counted apart. Implemented: `ping`, `getLicense`, `getOpenSubsonicExtensions`, `getUser`, `getMusicFolders`, `getIndexes`,
`getMusicDirectory`, `stream` / `download` (through the stream handler; `maxBitRate` / `format` pick a profile),
`getCoverArt`, `scrobble`, `getRandomSongs` (generator), `getScanStatus`; in `subsonic_lib.go` `getArtists`,
`getArtist`, `getAlbum`, `getSong`, `getAlbumList[2]`, `getGenres`, `getSongsByGenre`, `search2/3` (an empty query
lists everything; tracks then page by id without joining the skipped ones), `star`/`unstar`/`getStarred[2]`
(pafs favorites, artists too) and the playlist methods (smart playlists read only); in `subsonic_play.go`
`getNowPlaying`, `getPlayQueue` / `savePlayQueue`. `getCoverArt` with `a<artist>` sends the cover of the artist's
newest release (`dir_mtime`; one cover lookup like any other, same brakes). `scrobble` with `submission=false`
puts the track into the chat hub as the app's now playing (keyed by the client name `c`; the user counts as
online while it runs: the rest of the track plus 30 s). Lists take the spec's `offset`/`size` (at most 1,000 per
page).

Audiobooks (`subsonic_books.go`): `getBookmarks` / `createBookmark` / `deleteBookmark` read and write
`audiobook_progress`, `savePlayQueue` and `scrobble` move it, and songs carry `bookmarkPosition`. Every report,
from the web player or an app, is a track and maybe a position; `nextProgress` (`audiobooks.go`) turns it into the
new position by what the report knows (exact, started, scrobbled, rewind) and `saveProgress` derives the release,
`elapsed_ms` and finished. `musicFolderId` is followed by `getIndexes`, `getArtists`, `getAlbumList[2]`,
`getGenres`, `getSongsByGenre`, `getRandomSongs` and `search2/3`; without it `random` albums and random songs are
music only.

State-changing requests must carry the header `X-Pafs: 1` (CSRF); the session cookie is `pafs_session`
(`Secure` behind HTTPS, also detected through a trusted proxy).

### generator (`internal/api/generator.go`)

Every filter works on the release (`folders`, ~100k rows with a million tracks): genre is the release genre, year
the year in its name (`releases_year_idx`), language `folders.lang` (`releases_lang_idx`), artist / label the
release's (by id, or by name when the id changed), date `added_at`. Only the free text also reaches the tracks
(trigram index on `tracks.search_text`, at most 10,000 counted). The matching releases come back as (id,
`rel_tracks`) pairs, so the total needs no count over the tracks. `releases` shuffles them and returns `max` release
dirs (their tracks in album order come from `POST /api/generator/tracks`, at most 5,000; a smart playlist's `draw`
includes them); `tracks` draws `max` distinct positions over the summed track counts and only reads the picked
tracks (the k-th track of a release in album order). `folders.lang` is set by the scanner and the reparse from
`release.Lang`; releases indexed before are filled once at startup (`db.BackfillLang`, batches of 5,000, index only).

## 5. frontend

- **state:** `usePlayerStore` (queue, index, play/pause, volume, repeat, shuffle) – **without** `currentTime`. Progress
  lives only in the engine; the progress bar and the time display subscribe to it in isolation
  (`useSyncExternalStore`, own rAF loop), so lists never re-render while playing.
- **lists:** one generic `VirtualList` (fixed row height) and `useCursorList` (appends the next cursor page near the
  end, `AbortController`).
- **commander view:** full dir names in monospace, columns tracks · length · format/bitrate · label · year · date,
  format badges, hover actions; keyboard: arrows, `Enter`, `Backspace`, `Space`, `a`, `f`, `p`, `/`.
- **style:** English, lowercase, terse; file system names keep their real spelling.
- **PWA:** `vite-plugin-pwa` (manifest, icons, app shell cache; audio is never cached). Settings live under
  `pafs.*` in localStorage.
- **themes:** six semantic variables per preset in `index.css` (`--bg-primary`, `--bg-secondary`, `--text-primary`,
  `--text-muted`, `--accent`, `--border`; the rest derived with `color-mix`), selected by `data-theme` on `<html>`.
  `public/theme.js` sets it before the first paint from `pafs.theme`; after login `users.prefs.theme` wins.
- **quality** (`player/quality.ts`): per browser in `pafs.quality`; resolves `auto` with the Network Information API
  (else `pafs.forceMobile` on touch devices) and falls back to mp3 192k without Opus support. `sourceFor()` turns a
  queue entry into an engine `Source`.

### 5.1 dual-deck engine (`AudioEngine` singleton + `useAudioController`)

- two `HTMLAudioElement`s, `active` / `standby`.
- **mobile unlock:** on the first play gesture the standby deck plays a silent WAV and pauses, so it may start later
  without a gesture.
- **preload:** less than 15 s left (25 % for short tracks) → the next track (respecting repeat/shuffle) is loaded on
  the standby deck.
- **switch:** in the last 500 ms a 20 ms interval checks; at ≤ 40 ms left and `readyState >= 3` the standby deck
  starts and the roles swap. `ended` stays as the fallback (throttled background tabs).
- **invalidation:** when the expected next track changes (reorder, shuffle, repeat, jump) the standby deck is cleared
  and reloaded.
- **MediaSession:** metadata, `playbackState`, `setPositionState` on every switch; play/pause/next/prev/seek handlers.
  Artwork (lock screen, Android Auto, Bluetooth displays): the app icon at once, then the release cover once it has
  loaded in the page, alone and with its real size (Chrome ranks images by size and type and would keep the PNG
  icon next to it; a cover URL that answers 404 would leave no picture at all).
- **live sources** (transcoded): no length, no byte ranges. A deck keeps an offset: time = offset + element time,
  duration from the index; a seek loads the stream again with `t=`. They switch on `ended` only (the index length is
  not exact to the millisecond), so transcoded tracks are not quite gapless.

- **audiobooks:** `player/progress.ts` reports the position of a playing audiobook track (library kind from
  `stores/audiobooks.ts`, which also holds every position of the user for the state shown in lists) every 15 s and
  on pause, seek, track change and `pagehide` (`fetch` with `keepalive`). `player/resume.ts` queues a book and hands
  the start position to the controller as a one-shot value for the next load of that track (`engine.load(…,
  startAt)`: `currentTime` for a direct stream, `?t=` for a transcoded one), so the position stays out of the store.

### 5.2 outputs and casting

`player/output.ts` follows the active output: the local engine or a cast device (`castClock`: last reported
position, moved on while playing). Progress, time display, MediaSession and now playing read from it. While a device
plays, the local decks stay paused and `player/cast.ts` turns store changes into requests (new entry → `POST jump`
with its uid, or `PUT queue` when the server does not have this queue yet; edited queue → `PUT queue`,
play/pause/seek/volume → commands); `cast-status` events move the store along. The requests of a tab are numbered
(`client`, `seq`) and a status names the last one it takes into account, so a status from before the last click does
not turn it back. A tab that becomes visible again asks for the running session at once and reopens an old event
stream. The queue keeps its uids in localStorage, so a reloaded tab finds the device it was casting to.

## 6. casting (`internal/cast`)

pafs is the controller, the browser only sends the queue and commands; playback goes on without the browser.

- **discovery:** one mDNS question `_googlecast._tcp.local` and one SSDP `M-SEARCH` for `MediaRenderer:1` per
  interface from an ordinary UDP port (answers come by unicast), every minute and on demand; speaker groups are Cast
  services of their own, a UPnP answer leads to the device description (name, model, service URLs). Fixed devices
  from `PAFS_CAST_DEVICES` (Cast address or description URL).
- **CASTV2:** TLS to port 8009 (self-signed device certificates), length-prefixed protobuf `CastMessage` (encoded by
  hand), heartbeats every 5 s, request/reply by `requestId`. The default media receiver (`CC1AD845`) gets a
  **window** of the queue: the current entry and the next 20, at most 8 h of music (`QUEUE_LOAD`, then
  `QUEUE_INSERT` / `QUEUE_REMOVE` after asking for the item ids the device really has), so it preloads, plays
  without a gap and goes on when pafs is away for a while; repeat one is `REPEAT_SINGLE`.
- **UPnP / DLNA** (`upnp.go`): SOAP on AVTransport (`SetAVTransportURI` with DIDL-Lite metadata, play, pause,
  `Seek REL_TIME`, stop) and RenderingControl (volume). Gapless with `SetNextAVTransportURI` when the service
  description lists it (one entry ahead), else the session hands over one entry at a time. No events: the
  transport state and position are polled (1 s while playing, 3 s otherwise); the `TrackURI` tells the entry,
  a stop near the end is "finished", a load that never starts (10 s) failed. After 5 polls without an answer the connection counts as lost. Formats: the sink list of
  `GetProtocolInfo`. Stream answers carry `contentFeatures.dlna.org` for TVs.
- **session** per device: requests and device events only change what the session *wants*; one goroutine (`work`)
  brings the device there. Of several quick jumps only the last is loaded, a refused edit is tried again and then
  loaded anew. Every hand-over of an entry has its own key (`<uid>.<n>`); a status about another one is ignored.
- **a lost connection does not end the session:** it connects again for up to 3 minutes (0.5 to 15 s apart) while the
  device plays on, and rejoins what is playing; the status says `connecting` meanwhile. Sessions are stored in
  `cast_sessions` and picked up the same way after a restart. The log says why a session ended.
- the session owns the queue (order from the browser, repeat), moves the window on, skips files the device cannot decode (Cast: FLAC > 96 kHz; DLNA: not in its sink list) and failed tracks (5 in a row: stop), counts plays like the browser (30 s or
  half), ends when another app takes the device or it stays unreachable. Another user takes a playing device over
  only after a question (HTTP 409).
- **stream URLs:** `/api/stream/{id}?st=<token>&q=<uid>.<n>`; the token is `track · user · expiry · HMAC-SHA256`
  (key in `secrets`), the `q` parameter tells which queue entry the device is on.

## 7. ai search

A Python container (`embedder/`, CLAP `laion/larger_clap_music_and_speech`, CPU) turns audio excerpts and text into
512-d vectors; it has no file access. `pafs` reads 30 s from the middle of each file with one read (FLAC: STREAMINFO
+ the chunk), throttled, and holds the scan lock while indexing. One table per model (`emb_clap`; e.g. `emb_maest`
could follow). Measured: 0.69 s per track on 6 threads, 80 ms read, ~1 MB per track.

## 8. project layout

```
plainaudiofs/
├── README.md · VERSION · Dockerfile · docker-compose.yml · .env.example
├── docs/                         # manual, development, architecture, workflow, releases/
├── backend/
│   ├── cmd/pafs/main.go          # serve | scan | migrate | reparse | embed | useradd | healthcheck | version
│   └── internal/ api · auth · cast · config · db (migrations/) · embed · fsx · normalize · release · scanner · version · web
├── frontend/src/ api/ · components/ · hooks/ · lib/ · player/ · stores/ · views/
├── embedder/                     # CLAP service (optional)
├── db/                           # postgres 17 + pgvector image
└── scripts/                      # build, dev, test library, benchmark
```

## 9. benchmark (1M tracks, 100,501 dirs, synthetic)

Measured through the HTTP API including JSON (`scripts/bench-api.mjs`, 30 runs after warm-up), PostgreSQL 17 in
Docker Desktop/WSL2, 16 cores. Database 1.3 GB, trigram index on `tracks` 130 MB.

| query | p50 | p95 |
|---|---|---|
| search 1 word, 9,177 title hits | 25 ms | 46 ms |
| search 2 words | 16 ms | 18 ms |
| search catalog number | 5 ms | 5 ms |
| search unspecific "kal" (10,000+ hits) | 17 ms | 20 ms |
| search hits page 2 | 19 ms | 23 ms |
| releases after 50,000 rows (keyset) | 6 ms | 7 ms |
| label dir, 200 subdirs | 4 ms | 6 ms |
| track list of a release | 2 ms | 3 ms |

Also: a re-scan without changes opens no file; app container 29 MB RAM, image 28 MB; the dual-deck switch started
~20 ms after the end of a 6 s track in the test (MP3 encoder padding not subtracted).
