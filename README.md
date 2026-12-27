# plain.audio.fs

`v0.7.4` · self-hosted audio streaming for very large MP3/FLAC collections

plain.audio.fs treats your music the way it is stored: **directories first**. Your folder tree and full release
names like `Bonobo-Migration-(ZEN195)-WEB-2017-GRP` come first, with an instant player, an optional **cover grid**
(list/covers switch on any list), and optional on-demand cover art and release/label facts (all toggleable off). It
is built for collections of hundreds of thousands to over a million tracks, including scene-style structures (label
dirs, month dirs, zipscript dirs, NFOs).

- **one binary:** `pafs` – Go server with the web UI embedded; PostgreSQL 17 (`pg_trgm`, optional `pgvector`) for the index
- **fast at scale:** keyset pagination everywhere, trigram search, virtualized lists; p95 < 50 ms on 1M tracks
- **gapless player & transcoding:** dual-deck engine, MediaSession (lock screen, media keys, bluetooth, Android Auto),
  original file or on-the-fly Opus (192k / 128k / 64k) and MP3 (192k) via ffmpeg; `auto` switches to Opus on mobile data
- **lowercase, minimal UI:** React + Vite + Tailwind, installable as a PWA; list view and cover grid, DOS-font `.nfo`
  viewer, optional release/artist/label facts, fifteen themes (12 dark, 3 light) synced per user across devices
- **audiobooks:** dedicated three-tab view with covers (`started`, `series`, `all`), cross-device resume, −15 s / +30 s
  jumps, 1.0x–2.0x playback speed, automatic genre classification and manual per-series overrides
- **Subsonic / OpenSubsonic API:** `/rest` for mobile apps (Symfonium, Tempus, Ultrasonic, DSub, …) with synced
  favorites, playlists, play queue, audiobooks/bookmarks and now-playing status
- **casting:** Google Cast (Chromecast, Google Home/Nest speakers & groups, Google TV) and UPnP/DLNA (Kodi, HEOS, TVs)
  in the server's network with automatic reconnect and restart recovery, plus Chrome browser casting from outside the LAN
- **playlists, generator & wanted list:** static and smart playlists, random track/release generator, copy-paste web
  list import, and a wanted list that tracks missing releases automatically
- **optional extras:** AI sound search & interactive **AI atlas** (CLAP + pgvector: sound map, moods, clusters,
  similar labels/artists, genre check, duplicates, listening profile), live chat with "now playing" & listen along,
  listening history, rate-limited downloads

## quick start (docker)

```bash
cp .env.example .env        # set PAFS_DB_PASSWORD, PAFS_MUSIC_ROOT, PAFS_LIBRARIES, PAFS_ADMIN_PASSWORD
docker compose up -d --build
docker compose logs -f app  # first scan runs; without PAFS_ADMIN_PASSWORD the generated password is printed here
```

Open `http://<host>:8080` and log in. Admins add users under **settings → users**.

## libraries

`PAFS_MUSIC_ROOT` is mounted **read-only** at `/music`. Libraries (the roots of the directory browser) are managed
by an admin under **settings → libraries**: create, rename, delete, add/remove/reorder paths, choose what the first
directory level means. **check** tells you up front whether the server can read a path. Every library can be
scanned on its own there (quick or full) without touching the others; on the command line: `pafs scan full Labels`.
New paths are read by the next scan; a removed path takes its tracks out of the index right away (files stay
untouched).

`PAFS_LIBRARIES` only seeds the libraries on the **very first start** (empty database); afterwards the settings
page is the source of truth:

```
PAFS_LIBRARIES=Labels=/music/labels|labels;Months=/music/mp3;Archive=/music/_archive/mp3
```

| layout | entry |
|---|---|
| `labels/Ninja_Tune_(ZEN)/Bonobo-Migration-(ZEN195)-WEB-2017-GRP/01-….mp3` | `Labels=/music/labels\|labels` – first level are label dirs `Name_(CODE)` |
| `mp3/2024/2024-09/Artist-Album-WEB-2024-GRP/01-….mp3` | `Months=/music/mp3` |
| `art/The_Doors/The_Doors-Strange_Days-2007-GRP/01-….mp3` | `Artists=/music/art\|artists` – first level are artist dirs |

With artist dirs, the dir is the artist (grouping under **artists**, spelled like the dir); the release name may
say more ("Ray Manzarek and The Doors") and is shown that way. A trailing `_CLOSED` (upload lock on the FTP) is
never part of a name; empty `_CLOSED_` dirs and zipscript dirs (`-[100%]-[… tracks - Rock 2007 …]-`) are not listed,
their genre is used. `pafs reparse [library]` reads the release names again without touching the shares (this
also happens automatically after switching the dir mode).

**several roots, one library:** `+` merges roots, e.g. `Labels=/music/labels+/music/labels_b|labels`. Label dirs
with the same name become one dir holding the releases of both; each track streams from the root it lives in. An
offline root never causes deletions. Append new roots at the end.

Without `PAFS_LIBRARIES` every directory directly below `/music` becomes a library. For more shares add volumes in
`docker-compose.yml` (`- /mnt/nas2:/music/nas2:ro`). NTFS junctions (e.g. a `vfs` dir whose subdirs point to other
drives) are always followed; real symlinks only with `PAFS_FOLLOW_SYMLINKS=true`. A junction pointing nowhere
(drive not mounted) counts as a read error, so the scan deletes nothing in that library. The container runs as
uid `65532` and only needs **read access** to the music.

### what the scanner understands

- **release** = a dir with audio files; `CD1`/`Disc 2`/… belong to the parent release.
- **release names** are split into artist, title, catalog number (`(ZEN195)` or `ZEN195`), source (`WEB`, `CD`,
  `VINYL`, …), year (also `(1998)`, `199x`, `CD1996`) and group (also `INT-GRP`). Artists with a dash
  (`Franky_Carbon-e_and_NaeTek-Title-(CAT)`) are handled.
- **label** (first source wins): label dir `Name_(CODE)` → `[ZS] - ( Label - X ) - [ZS]` → NFO line `Label....: X`
  → tag `TPUB`/`LABEL`. Spellings are merged (`Ninja Tune`, `ninja_tune`, `Ninja Tune Records` = one label).
- **label aliases** (optional, `PAFS_LABEL_ALIASES`): a text file with lines `label name=folder name or CODE`, `;`
  starts a comment, case and punctuation do not matter. Labels from zipscript dirs, NFOs and tags are mapped to a
  label dir this way: with `fabric Originals=FABRIC` and `fabric SELECTS=FABRIC` both land on `Fabric_(FABRIC)`.
  Without a matching dir the label is named like the target. The file is read on every scan; run a **full** scan
  after changes (a quick scan skips unchanged dirs).
- **hidden:** in label libraries dirs starting with `_` on the label level (`_incoming`, `_unsorted`), and
  (`PAFS_HIDE_DIRS`) `[…]` status dirs, `(incomplete)`, `(no-…)`, dot dirs, `@eaDir`, `#recycle`. Dirs without
  audio do not appear.
- **genre** comes from the tags (most common genre in the release), else from the status dir
  (`COMPLETE - House 2019`). It is shown on every row, filters label and month dirs (chips above the list) and has
  its own view **genres**.
- **covers** show in the release view, the player and, when you switch a list to **covers**, as tiles (the switch
  next to a list's sort buttons is remembered; row lists stay without pictures). They are not part of the scan: the
  first time a release is shown, the server picks an image in its dir (names with `cover`/`front` first, then
  `folder`, then the largest; `proof` photos never), else the picture embedded in its first track, scales it to
  600 px (256 px for the tiles) and keeps it in `PAFS_CACHE_DIR` – the share is read once per cover, at most two
  at a time. A scan that sees the dir change looks again.
- **online cover search:** when a release has no cover on the share, the server asks the web (album and artist
  from the tags, else from the dir name, and the catalog number of the dir), one source after the other until one
  has it:
  1. **MusicBrainz** by catalog number, then by artist and title; the front image from the Cover Art Archive, of
     the release or else of another edition in its release group
  2. **Deezer** and 3. **iTunes** album search (no account needed)
  4. **Discogs** by catalog number, then by artist and title, then as free text – only with a personal token
     (`PAFS_COVER_DISCOGS_TOKEN`, discogs.com > settings > developers)

  The title is asked without what catalogues do not have in it: the label in brackets, the catalog number and
  format words (`Hydro-(Shitkatapult)`, `Hydro Vinyl` → `Hydro`).
  **Only the artist, album name and catalog number leave the server**, to these APIs only, each at most at the
  rate it allows (MusicBrainz and Discogs once a second, iTunes about 20 a minute). Keyword hits must match title
  and artist (accents and punctuation aside); a release named exactly like the dir wins over "(live)" or
  "(deluxe)". A hit is kept like any other cover, a miss is remembered (`none`); the **find cover online** button
  of a release asks again. Network trouble is not a miss: it is tried again later. `PAFS_COVER_ONLINE` picks the
  sources and their order (`musicbrainz,deezer`), `false` turns the search off.
- **labels:** a label folder shows the logo of its label as its tile in the cover view, and the label folder and
  the label page (`labels`) show an **about** line with the label's facts: type, country, founding year, label
  code, genres, an intro, the parent label and links. They come from MusicBrainz (found by a catalog number of the
  label's releases, else by name), Wikidata / Wikimedia Commons (logo) and the English Wikipedia, and from Discogs
  with a token (profile, logo, parent label; also labels MusicBrainz does not know, by the exact name). Asked the
  first time a label is shown, kept for 30 days (`PAFS_INFO_ONLINE`); only the label name and catalog numbers leave
  the server.
- **language** comes from the scene tag in the release name: `-DE-`, `-FI-`, `-SE-`, `-FR-`, … (a whole upper case
  token after artist and title, before the group). Format and source tags (`CD`, `EP`, `VA`, `FM`, `WEB`, …) and
  countries without a language (`UK`, `US`) are not languages. English releases and releases without vocals carry
  no tag; the generator offers them as `no tag · english / instrumental`.
- playlists (`.m3u`) and `.sfv` are ignored.

**scan modes:** *quick* finds new, moved and removed releases. A release that is already in the index is **not opened
again** – releases do not change once they are complete; only the date of its dir is checked (one `stat`), so a
release with files added to or removed from its dir since the last scan is read once more. *full* compares size
and modification date of every file of every release (also changed tags) – the repair tool, started by hand.
Default: quick on start and every 6 h, no scheduled full scan. A running scan can be stopped in the settings; what
it read so far stays.

**no data loss:** if a library root is empty or unreadable (share not mounted) or reading a dir fails, the scan
deletes **nothing** in that library.

## https

The PWA and its service worker need HTTPS (except on `localhost`). Put plain.audio.fs behind a reverse proxy (Caddy,
Traefik, nginx) and set `PAFS_TRUSTED_PROXIES` to the proxy address (secure cookies then follow automatically). If
the proxy runs on the same host, bind `127.0.0.1:${PAFS_PORT:-8080}:8080` in `docker-compose.yml` so port 8080 is not
exposed directly.
Example Caddy:

```
music.example.org {
    reverse_proxy app:8080
}
```

Behind nginx, turn buffering off (`proxy_buffering off;`) so chat messages arrive live.

## ai sound search (optional)

With [CLAP](https://huggingface.co/laion/larger_clap_music_and_speech) plain.audio.fs finds music by **sound**:
switch the search to **sound (ai)** and describe what you want to hear (`dark hypnotic techno`,
`deep house with soulful vocals`), or pick **similar releases / similar tracks** on a release or track.

- **design:** a separate container `embedder` (Python, PyTorch, CPU) computes the vectors; they are stored with
  **pgvector** in the same PostgreSQL (HNSW index; `db/Dockerfile` builds postgres:17-alpine with pgvector). The
  container never reads music itself: `pafs` reads one **30 s excerpt from the middle (~1 MB)** per track with a
  single read, throttled like the scanner, and sends only those bytes.
- **enable:** `docker compose --profile ai up -d`, set `PAFS_EMBED_URL=http://embedder:8000` in `.env`, then
  `docker compose exec app /pafs embed test` – analyses 200 random tracks and estimates the rest.
  `… /pafs embed` then works through all tracks without a vector (with `PAFS_EMBED_HOURS=1-7` only at night;
  running it again continues).
- **ai atlas** (sidebar, phone: library): what the sound says about the collection – a **sound map** (every analysed
  release a dot, alike sounds close: UMAP of a sample, the others beside their nearest), **sound clusters** the model names
  itself (`dark and hypnotic · dub techno · …`, by comparing each group with a list of descriptions) with their
  tagged genres and typical releases to play, **bridges** (releases of different genres and labels that sound most
  alike) and **genres by sound** (how alike a genre's releases sound, and what the model hears in it).
  More tabs: **genre check** (releases that sound like another genre than their tag; a hint, nothing is changed),
  **labels & artists** with a sound of their own or all kinds of sounds, **years** (how the sound changed, per genre),
  **duplicates** (the same recording on several releases, whatever the names say; only shown, nothing is deleted) and
  **listening** (what you play, by its sound, with unplayed releases for each taste; **admins see this profile of
  every user**, without the releases played). **Mood sliders** on the map (calm/energetic, bright/dark,
  instrumental/vocals, hypnotic/melodic) make a mix or a playlist; label and artist pages show who **sounds like**
  them. Clusters and
  layout from a fixed sample of 3,000 releases, the map shows all of them (drawn on a canvas, names when zoomed in);
  computed in the background and again every six hours, it fills as the analysis goes on. On the map: draw a
  **lasso** around an area to play, queue or keep a mix of it, take a **sound journey** from one release to another
  (a playlist that walks between them in small steps of sound), colour the dots by sound, genre, label, year or
  library, and play the **timeline** to see how the collection grew.
- **from the web UI:** settings → **ai search** (admins) shows how many tracks are analysed, whether the embedder
  answers, the last run and what is left (time and GB to read). **start** lets the server analyse the tracks
  without a vector by itself, only in `PAFS_EMBED_HOURS`, night after night until all are done (a scan goes first;
  after a hanging share it waits for the next night); **stop** ends it; **test 200** analyses 200 random tracks at
  once for an estimate. The switch (`PAFS_EMBED_AUTO`), `PAFS_EMBED_PER_SEC` and `PAFS_EMBED_HOURS` can be changed
  under settings → server and are kept over a restart.
- **cost:** on an 8-core desktop CPU (6 threads) ~0.7 s per track, ~40 h for 200,000 tracks; ~1 GB read per 1,000
  tracks. Changed files are redone on the next run, deleted ones drop out.
- **caching:** vectors are computed once and stored with file size, modification time and model; text queries are
  kept in a small LRU cache; unreadable files are remembered until they change.
- Do not use `laion/larger_clap_music`: its Hugging Face checkpoint has untrained projection layers (every text
  gets the same vector). The container checks this on start and refuses such a model.

## casting

The cast button in the player (`play on…`) lists the devices in the network: **Google Cast** (Chromecast, Google
Home / Nest speakers, speaker groups, Google TV, TVs with Cast built in) and **UPnP / DLNA renderers** (Kodi,
Denon / Marantz HEOS speakers and receivers, smart TVs; marked `dlna`). pafs itself controls the device: it hands it the
queue and signed stream URLs (valid for one track, 24 h), so the device plays on when the phone is locked or the
browser is closed, and casting works from every browser, iPhone included. The player shows `on <device>`, the volume
slider sets the device volume, `this device` takes playback back to the browser at the same position.
Cast devices get about 20 tracks ahead. When the connection breaks or pafs restarts, the device plays on and pafs picks
the session up again (`connecting to <device>…`); only after 3 minutes without the device it ends.

- **discovery** needs the server in the same network as the devices. Docker: start with the host network,
  `docker compose -f docker-compose.yml -f docker-compose.cast.yml up -d`. Without it, list the devices
  (`PAFS_CAST_DEVICES=wohnzimmer=192.168.1.50`) and set `PAFS_CAST_BASE_URL=http://<server LAN address>:8080`.
- **the devices fetch the audio themselves** from `PAFS_CAST_BASE_URL` (default: the server's LAN address). Plain
  `http` in the LAN is fine; a self-signed HTTPS certificate is not accepted by Cast devices.
- **Kodi:** switch on settings → services → UPnP / DLNA → *allow remote control via UPnP*. **HEOS** speakers and
  receivers need nothing; HEOS groups are not visible through UPnP (each speaker plays on its own).
- Cast plays MP3 and FLAC up to 96 kHz; a DLNA renderer what it lists as supported. Other files are skipped on the
  device (`not playable on …`). Gapless: Cast devices preload the next track, DLNA renderers too when they offer
  it (`SetNextAVTransportURI`), else the next track starts after a short gap. Plays count in the history like in
  the browser.
- everybody who is logged in **in the server's network** can cast to these devices; a device that plays for someone
  else is taken over after a question. Which clients count as in the network: `PAFS_CAST_CLIENTS` (default:
  private, loopback and link-local addresses; behind a reverse proxy set `PAFS_TRUSTED_PROXIES`, else every client
  looks local). Everybody else neither sees nor controls them.
- **outside the server's network** Chrome (Android, desktop) casts itself to the Cast devices of the own network:
  `play on…` → `cast device…` opens Chrome's device dialog. The device fetches audio and cover from the pafs address
  the browser uses (it must be reachable from there with a valid HTTPS certificate), with signed links. It sends up to
  50 entries per batch (capped at 48 KB per message to stay below Cast's 64 KB limit) and refills while the tab is
  open. Safari / iPhone and Firefox cannot cast from the browser, DLNA devices are reachable only from the server's
  network.
- native Windows install: allow `pafs.exe` inbound UDP in the firewall (mDNS and SSDP answers) and inbound TCP on
  the pafs port (the devices fetch the audio).

## usage

**desktop:** navigation and dir tree / artists / labels on the left, search on top (`/`), player at the bottom (with
a `[cp]` button on the release line to copy `/me is now playing <release>/<file>`), queue on the right.

| key | action |
|---|---|
| `↑` `↓` `PgUp` `PgDn` `Home` `End` | move selection |
| `Enter` | open dir / play track |
| `Backspace` | one level up |
| `Space` | play/pause |
| `a` | add to queue |
| `f` | favorite |
| `p` | play the whole dir |
| `/` | search |

**sorting:** every list – dirs, releases, genres, artists, labels, search results, favorites, history, ai results,
generator results, playlists – switches between **a–z** and **date** (the date of the dir, newest first; artists and
labels by their newest release). Some lists keep an order of their own as a third choice (favorites: when
favorited, history: when / how often played, ai: closeness, generator: as drawn, releases: when added to the index).
The choice is kept per kind of list in the browser. A playlist and the tracks of a release keep their own order.

**phone/tablet:** bottom navigation with the mini player above; tap it for the full screen player with the queue
(swipe down closes it). Playback can be controlled from the lock screen, media keys and bluetooth devices; the
lock screen and Android Auto show the release cover.

**release view:** a click on the cover shows it big; admins can pick another one there (**other covers**: the
images in the release dir and what MusicBrainz, Deezer, iTunes and Discogs offer, previewed through the server) or
add one by hand: **google images** opens the Google image search for `"artist" "album"` (large, square); an
image address pasted into the field, a copied image pasted with ctrl+v or a **file** becomes the cover. Covers added
by hand are kept in the database, so neither a cleared cache nor a changed release dir loses them; image addresses
are only fetched from public hosts. The
**`.nfo`** chip next to the name shows the release's NFO in the IBM VGA font of DOS (CP437, ANSI colors, fit to the
width or 1:1, DOS or theme colors), so the ASCII art lines up. **about** opens facts about the album and the artist
in English: date, label, genres and links from MusicBrainz, the intro from the English Wikipedia, else from Last.fm
(with `PAFS_LASTFM_KEY`); fetched once when a release is first shown, kept for 30 days.

**downloads:** admins allow them per user (settings → users, the download button; admins may always). A track
downloads 1:1, a release as an uncompressed zip of its dir (with its original name) holding its audio, `.sfv`,
`.nfo`, `.m3u` and pictures (also from `CD1`, `Covers`, … below it), without site files (`.message`, `.ioFTPD`, …)
or zipscript dirs. The shares are
spared: **one download at a time on the whole server**, read at `PAFS_DOWNLOAD_MB_PER_SEC`, every read with the IO
timeout. A user who downloads more than `PAFS_DOWNLOAD_MAX_TRACKS` tracks or `PAFS_DOWNLOAD_MAX_RELEASES` releases in an
hour, or more than `PAFS_DOWNLOAD_MAX_GB` in a day, gets no downloads for `PAFS_DOWNLOAD_BAN`; admins see the ban
in the user list and can lift it. The Subsonic `download` follows the same rules.

**history:** recently played (own last 50 tracks) and most played releases or tracks – own or everybody's, over
7 days, 30 days, 1 year or all time. A track counts after 30 s of real playback (half of a shorter track); pauses
and jumps do not count. Users can clear their own history.

**playlists:** **save as playlist** in the queue (or under a generator result) stores the tracks in their order as
a new playlist, or replaces / appends to an existing one (up to 5,000 tracks). A playlist can be played, appended
to the queue, renamed, deleted, and its tracks removed or moved. Playlists belong to their user. A track that leaves
the index (deleted, renamed, moved) leaves its playlists.

**import list** (playlists) turns a list from a web page – a year's best, a chart – into a playlist: copy the whole
page in the browser (ctrl+a, ctrl+c) and paste it. Lines like `Artist – Title` (or the artist on one line and the title
on the next) are matched against the collection's releases and their tracks; menus and other text drop out, entries
not found are listed. The name is taken from a heading like "Best Albums of 2024". Nothing is fetched from the page's
site: the text comes from the user's own browser.

**wanted** keeps what is missing: **add to wanted** under the entries of an import that are not in the collection, or
`Artist – Title` lines typed in. Each time the list (or its count in the sidebar, at start and every 10 minutes) is
asked for, the open entries are checked against the collection; those that arrived with a scan move to **found**,
marked **new** until the list was opened, with a link to the release. The list belongs to its user (up to 2,000
entries). Saving an import as a playlist keeps its missing entries with that playlist (on by default): the playlist
page shows them above its tracks, and a found one joins the playlist with **+**. In a playlist, the disc button or the
⋮ menu of a track opens its release.

**generator:** combines free text (release names and track titles) with filters on the release – library, genres,
year range, languages (only those in the index), artist, label, added within *n* days – and draws up to `max` (at
most 2,000) random single tracks (`tracks`) or random release dirs (`releases`: the list shows the releases; play,
append and save take their tracks in album order). **reshuffle** draws again; the result can be played, appended,
saved as a playlist, or the filters saved as a **smart playlist** (`[smart]`), which draws anew every time it is
played and can be opened in the generator again to change its rules.

**online & chat:** the top bar shows who is online; the chat (with an unread counter) receives messages live
(server-sent events, one stream per tab) and keeps the last 1,000. Everyone sees what the others are playing;
**listen along** plays the same release from the same position. Sharing can be switched off per browser.

**admins** set passwords for other users under settings → users (their sessions end). Settings → **server** lists
every server setting with its value and where it comes from (default, environment, set here; secrets only as
set / not set). The ones that work without a restart – download limits, cover sources and the Discogs token, the
facts and the Last.fm key, the scan intervals and brakes – can be changed there: they apply at once (the scan
brakes with the next scan), are kept in the database and win over the `PAFS_*` variable; **reset** brings the
variable's value back. Everything else (database, address, paths, login, devices) stays in the environment.

**appearance:** settings → appearance picks one of fifteen themes; it is saved with the user (and shown before the
first paint from the browser's copy, so nothing flashes). The sun / moon button in the top bar switches between the
last dark theme and `paper-light`.

**system & statistics** (settings): version, source link and the library totals – dirs, releases, tracks, total
playtime, storage size, overall and per library – for everybody; uptime, transcoder, database size and the last
scan for admins. The totals are counted at the end of every scan, so the page loads at once with a million tracks.

## audiobooks

A library is **music** or **audiobooks** (settings → libraries → kind, also when adding one). An audiobook is a
release dir of an audiobook library, whether it is one long file or 150 chapter files (MP3 and FLAC, like music).

- **kept apart:** audiobooks are not in releases, genres, artists, labels, the generator (and smart playlists and
  random songs drawn without a library), the listening history or the ai search, and their publishers are no
  labels. The search still finds them.
- **audiobooks** in the sidebar (as soon as there is an audiobook library), in three tabs with covers (two
  columns on a phone): **started** – the books you are in, last listened first, with the progress over the whole
  book, the time left, the current track, the series or author and a resume button on the cover; **series** –
  every series or author with > 3 audiobooks (by size or a–z, with a name filter, its `finished/total` counter and
  a `single / other` group); one opens its books with a status line (series progress, `[play next]` /
  `[resume]`), the episode jump and titles without the redundant series prefix; **all** – the whole catalog with a
  status filter (all, in progress, unplayed, finished), a text and genre filter, the a–z jump and the orders name
  (by episode number `#001` inside a series), recently added, duration and year. The dirs of the libraries are
  browsed as always; every list shows `[34% · 2h 10m left]` or `[done]` behind a book.
- **resume:** while a book plays, the player stores the position every 15 s, and at once on pause, seek, track
  change and when the tab closes. `play` on a started book (or `resume`) queues the whole book and goes on in the
  stored track, 3 s before the stored position – with the original file and with transcoding alike. The end of the
  last track finishes the book. `play from start`, `mark as finished` and `reset progress` are on the release and
  in its ⋮ menu.
- **player:** −15 s / +30 s buttons (also the lock screen and media keys) and a speed of 1.0x–2.0x for audiobooks
  (kept per browser; music always plays at 1.0x). A queue of an audiobook is never shuffled.
- **quality:** with `auto` a book is transcoded to opus 64k on mobile data (music: 128k).
- **genres:** ID3 tags of audiobooks rarely hold a genre ("Speech", "Hörbuch", a music genre by mistake), so the
  server works it out after every scan, from the index alone: first a few known series (built-in series and keyword
  cues are geared primarily toward German audiobooks), then the genre tags and the
  `[ZS]` genre, the series or author name ("Captain Future" → Sci-Fi), the majority of the other books of the
  series, a word in the title, and last the iTunes genre. Words that also occur in ordinary titles ("Wissen",
  "Gesellschaft") only count in genre tags. The genre stored before is never a source, so a wrong one does not
  stick. iTunes is asked once per series (or per book without a series) and only while the online cover search is
  on (`PAFS_COVER_ONLINE` with `itunes`); the answer is kept, so a later scan asks no more. The first run after an
  update can take hours in the background (iTunes allows about 20 requests a minute, shared with the covers); until
  a book's answer is in, it keeps the genre it had.
  An admin can set the genre of a series or author by hand (`genre: krimi [change]` on an audiobook and in the line
  of a selected series): it wins over everything else, for every book of the series, also the ones added later;
  `auto` goes back to the worked out one.
- **subsonic apps** share the position: see below.

A book that is moved or renamed on disk is a new dir and starts unplayed. Switching a library to audiobooks takes
effect at once (no scan); back to music, a full scan reads the labels again.

## subsonic apps

Android apps that speak the Subsonic / OpenSubsonic API (Symfonium, Tempus, Ultrasonic, DSub, …) connect to
`/rest`. Each user sets an **app password** of their choice under settings → subsonic apps (8+ characters, not the
login password: the Subsonic token login needs it retrievable on the server); it can be shown there again
(`[show]`), changed or removed. In the
app enter the server address (from outside the home network only over HTTPS), the username and that app password.

The apps browse **by folders** (the libraries, their top level dirs by letter, then dirs with their subdirs and
tracks) and **by tags**: an album is a release dir (its title from the release name), artists are the release
artists, plus album lists (newest, random, a–z, by year, by genre, starred, most and last played), genres,
search (also the full library sync of apps like Symfonium), favorites (the pafs favorites: releases, dirs, tracks
and artists – a heart starred in the app shows up in pafs and the other way round) and playlists (made and changed
in the app too; smart playlists are drawn anew on every load and only changed in pafs). Streaming plays the
original file (with seeking), or transcodes when the app sets a bitrate limit below the file's (opus 192k / 128k /
64k, mp3 192k when it asks for mp3; `timeOffset` is supported). Covers (an artist's picture is the cover of its
newest release), scrobbling (plays count in the history) and random songs work.

What an app plays shows up in the **online list and the chat** of pafs ("♪ title – artist · on Symfonium"), also
when no pafs tab is open: apps report a track when it starts, not a pause or a stop, so it is shown for the rest of
the track and 30 s more (the "share what i play" switch is per browser and does not cover apps). The **play queue**
an app saves (Symfonium: sync play queue) can be picked up in another app on another device. Artist info, lyrics,
podcasts, radio and shares answer empty.

**Audiobooks** go on where they stopped, in pafs or in any app. The **bookmarks** of the apps are the listening
positions: one per started book, on its current chapter (bookmarks of music tracks are accepted and not kept;
deleting a bookmark only goes back to the start of that chapter, since some apps delete it when a track has
played through). The saved play queue (current track and position) and scrobbles move the position too – a
scrobble has no position, so it only changes the chapter, and it finishes a book on its last track only when that
track is short (5 minutes) or the stored position is past 85 % of it. Songs carry `bookmarkPosition` on the
current chapter. Music and audiobook libraries are separate music folders: with `musicFolderId` the lists, genres,
artists and the search stay inside that library, "recently played" of an audiobook library lists the books in
progress first, and without a folder random albums and random songs are music only (everything else lists all, so
an app can sync the audiobooks).

Every audiobook in progress is also a **playlist** for the apps, `▶ <author – title>` with the book's cover, last
listened first and ahead of the user's own playlists. It starts at the current chapter (which carries
`bookmarkPosition`) and holds the rest of the book; it is made anew on every load, so a finished book drops out and
a started one comes in. It cannot be changed or deleted from an app. Apps without audiobook support (and Android
Auto) reach the books this way; they start at the beginning of the current chapter.

## playback quality and transcoding

settings → playback, per browser (a phone is no desktop; the last choice is the start value for a new browser):

| quality | |
|---|---|
| `original` | direct play, the file as it is (byte ranges, gapless) |
| `auto` | original on wifi / lan; opus 128k (audiobooks: opus 64k) on mobile data, with the data saver or on a slow connection |
| `opus 192k` / `opus 128k` / `opus 64k` | transcoded to Opus in WebM |
| `mp3 192k` | transcoded to MP3, for players without Opus |

- **auto** reads the Network Information API (Chrome, Android). Browsers without it (iOS Safari, Firefox) use the
  switch *force transcode on mobile*: touch devices then count as mobile.
- a browser that cannot play Opus in WebM gets mp3 192k. The player bar shows what plays: `flac [direct]` or
  `flac -> opus 128k`. A change applies from the next track; cast devices always get the original.
- **seeking** in a transcoded stream asks for it again from that second (`/api/stream/{id}?quality=opus128&t=73.5`;
  ffmpeg starts with `-ss` and reads only from there). The length comes from the index (also sent as
  `X-Content-Duration`). Transcoded tracks follow each other with a tiny gap; the original stays gapless.
- **ffmpeg** with libopus and libmp3lame: in the docker image; a native install finds it in `PATH` or
  `PAFS_FFMPEG` (Windows: `winget install Gyan.FFmpeg`). Without it only the original plays. `PAFS_TRANSCODE_MAX`
  limits the ffmpeg processes at once (they read from the shares; a request waits up to 10 s for a free one).

## configuration

Every variable has the prefix `PAFS_`. The ones marked live on the admin's settings → server page can also be changed
there (they then win over the variable).

| variable | default | meaning |
|---|---|---|
| `PAFS_DATABASE_URL` | – | PostgreSQL DSN (compose sets it) |
| `PAFS_LIBRARIES` | every dir below `/music` | libraries for the first start; afterwards managed in the settings |
| `PAFS_LISTEN_ADDR` | `:8080` | listen address |
| `PAFS_AUTH_MODE` | `users` | `none` = no login (LAN only!) |
| `PAFS_ADMIN_USER` / `PAFS_ADMIN_PASSWORD` | `admin` / random | first admin while no users exist |
| `PAFS_SECURE_COOKIES` | `false` | force secure cookies (automatic behind a trusted HTTPS proxy) |
| `PAFS_TRUSTED_PROXIES` | – | IP/CIDR of the reverse proxy; only then `X-Forwarded-For` counts (login lockout per real client) |
| `PAFS_SESSION_TTL` | `720h` | session lifetime (extended while used) |
| `PAFS_SCAN_ON_START` | `quick` | `off` \| `quick` \| `full` |
| `PAFS_SCAN_INTERVAL_QUICK` / `PAFS_SCAN_INTERVAL_FULL` | `6h` / `0` | `0` = off |
| `PAFS_SCAN_DIR_CONCURRENCY` | `16` | parallel dir reads (NFS/SMB: 16–32) |
| `PAFS_SCAN_TAG_WORKERS` | CPUs × 2 | parallel tag readers |
| `PAFS_SCAN_MAX_FILES_PER_SEC` | `0` | tag reads per second, `0` = unlimited (protects weak shares) |
| `PAFS_SCAN_IO_TIMEOUT` / `PAFS_SCAN_MAX_HUNG` | `1m` / `5` | per-access time limit; stop after this many timeouts |
| `PAFS_SCAN_BATCH_SIZE` | `1000` | tracks per database transaction |
| `PAFS_SCAN_PREFETCH` | `true` | prefetch tag regions into a local sparse copy to reduce small reads on network shares |
| `PAFS_HIDE_DIRS` | see above | regex of dirs to hide |
| `PAFS_FOLLOW_SYMLINKS` | `false` | follow symlinks (junctions are always followed) |
| `PAFS_SORT_ARTICLES` | `the,die,der,das,les,la,le` | articles ignored when sorting |
| `PAFS_LABEL_ALIASES` | – | path of the alias file in the container |
| `PAFS_CACHE_DIR` | user cache dir (`/cache` in docker) | scaled covers |
| `PAFS_COVER_ONLINE` | `true` | online cover search: `true` (all sources), `false`, or a list in order: `musicbrainz,deezer,itunes,discogs` (sends artist, album name and catalog number) |
| `PAFS_COVER_DISCOGS_TOKEN` | – | Discogs personal access token; without it Discogs is skipped |
| `PAFS_INFO_ONLINE` | `true` | facts about album and artist in the release view and about labels with their logo (MusicBrainz, Wikidata, English Wikipedia, Wikimedia Commons, Discogs with a token; sends artist, album name, label name and catalog number) |
| `PAFS_LASTFM_KEY` | – | Last.fm API key for intros Wikipedia has none of; without it Last.fm is not asked |
| `PAFS_DOWNLOAD_MB_PER_SEC` | `10` | read rate of a download from the share, `0` = unlimited |
| `PAFS_DOWNLOAD_MAX_TRACKS` / `PAFS_DOWNLOAD_MAX_RELEASES` | `100` / `10` | downloads per user and hour before the ban (`0` = no limit; not for admins) |
| `PAFS_DOWNLOAD_MAX_GB` | `20` | GB per user and day before the ban |
| `PAFS_DOWNLOAD_BAN` | `24h` | how long a user who went past a limit cannot download |
| `PAFS_FFMPEG` | `ffmpeg` (in `PATH`; in docker `/usr/local/bin/ffmpeg`) | ffmpeg for transcoding (needs libopus, libmp3lame) |
| `PAFS_TRANSCODE_MAX` | number of CPUs | ffmpeg processes at the same time |
| `PAFS_SOURCE_URL` | the official repository | source link in settings → system & statistics |
| `PAFS_EMBED_URL` / `PAFS_EMBED_PER_SEC` / `PAFS_EMBED_HOURS` / `PAFS_EMBED_EXCERPT` / `PAFS_EMBED_AUTO` | – / `2` / – / `30s` / `false` | ai search (`EMBED_AUTO`: run automatically during `EMBED_HOURS`) |
| `PAFS_CAST` | `true` | casting to Cast and DLNA devices |
| `PAFS_CAST_UPNP` | `true` | also look for UPnP / DLNA renderers (Kodi, HEOS, TVs) |
| `PAFS_CAST_BASE_URL` | the server's LAN address | URL the devices fetch the audio from, e.g. `http://192.168.1.10:8080` |
| `PAFS_CAST_CLIENTS` | private, loopback and link-local addresses | clients (IPs / CIDR, `,` separated) that see and control the devices of the server's network |
| `PAFS_CAST_DEVICES` | – | devices at fixed addresses, `;` separated (no discovery needed): Cast `name=host[:port]`, DLNA `name=http://…/description.xml` |
| `PAFS_LOG_LEVEL` | `info` | `debug` for more |
| `PAFS_SUBSONIC_LOG` | `false` | log every call of the Subsonic apps (`subsonic call`: method, user, app, parameters without credentials; not `getCoverArt`) to see what an app uses; also in settings → server (**debug only** – response log files stay on the server and may contain app credentials) |
| `PAFS_SUBSONIC_ARTISTS_MIN_RELEASES` | `1` | the artist lists of the Subsonic apps (`getArtists`, `search3` without words) hold only artists with at least this many releases (`1` = all); for apps that cannot cope with a very large artist list. A search with words still finds every artist; also in settings → server |

Command line in the container: `docker compose exec app /pafs scan full`, create a user:
`docker compose exec -e PAFS_PASSWORD=… app /pafs useradd NAME -admin`, version: `/pafs version`.
The version is also returned by `GET /healthz` and `GET /api/version`.

## development

Requirements: Go ≥ 1.27, Node ≥ 22, Docker (PostgreSQL with pgvector), ffmpeg (test library).

```bash
docker build -t plainaudiofs-postgres:17-pgvector db
docker run -d --name plainaudiofs-db -e POSTGRES_USER=pafs -e POSTGRES_PASSWORD=pafs -e POSTGRES_DB=plainaudiofs_dev -p 55432:5432 plainaudiofs-postgres:17-pgvector
node scripts/gen-testlibrary.mjs testmusic      # small test library (label and month layout)
powershell -File scripts/build.ps1              # web UI + tmp/pafs.exe with the version from VERSION
```

`scripts/dev.ps1` runs the server against the dev database and the test library; `scripts/run.example.ps1` is a
template for a native install (copy it to the git-ignored `local/`); `scripts/autostart.ps1 -Install` starts it at
Windows logon (see [docs/workflow.md](docs/workflow.md)). For frontend work run `npm run dev` in
`frontend/` (port 5173, proxies `/api` to `127.0.0.1:8080`). Native Windows updates and releases:
[docs/workflow.md](docs/workflow.md).

Tests:

```bash
cd backend
go test ./...                                                                              # unit tests
PAFS_TEST_DATABASE_URL=postgres://pafs:pafs@localhost:55432/plainaudiofs_test go test ./...   # + integration (wipes that database!)
```

Load test with 1M synthetic tracks: create an empty database, `pafs migrate`, then `psql -f scripts/seed-bench.sql`
(includes `seed-bench-tracks.sql`; copy both to `/tmp` in the postgres container) and
`node scripts/bench-api.mjs http://127.0.0.1:8081` against a server on that database. Result: all measured search
and list queries p95 < 50 ms – details in [docs/architecture.md](docs/architecture.md).

### versioning

Explicit version numbers (`0.5`, `0.5.1`, `0.6`, …). `powershell -File scripts/bump.ps1 [version]` sets the
specified version (or increments the patch number when called without an argument). Pushing the tag `v<VERSION>`
(e.g. `git tag v0.5 && git push origin v0.5`) makes a GitHub release with `pafs` for Windows and Linux
(`.github/workflows/release.yml`; notes from `docs/releases/<VERSION>.md` if it exists, else from the commits).
Starting the workflow by hand (Actions → release → run workflow, on `main`) does the same and creates the tag. `VERSION` is the single source of truth: builds
pass it to Go with `-ldflags "-X plainaudiofs/internal/version.Number=…"`, Vite reads it for the UI, and the
frontend build fails if `frontend/package.json` (`0.5.0` / `0.5.1`) does not match.

## architecture in short

- **scanner:** parallel walk (work queue, not one goroutine per dir), per-dir diff against the database, tag workers
  (`go.senan.xyz/taglib`, WASM, no CGO), **one** batch writer (`COPY` into a temp table, then
  `INSERT … ON CONFLICT`), then set-based counters, release flags and mark & sweep via `seen_scan`. On the first
  import the trigram indexes are built at the end.
- **search:** normalized `search_text` (lowercase, no diacritics) with a GIN trigram index; every word ≥ 3 characters
  becomes a `LIKE '%word%'`. Results are sorted by a fixed key and paged by cursor.
- **pagination:** keyset everywhere (`(sort_key, id) > (…)`), opaque cursors, never `OFFSET`.
- **streaming:** `http.ServeContent` – `206 Partial Content`, `If-Range`, `HEAD`, `416`; paths only come from the
  database. With `?quality=` ffmpeg transcodes into the response (`?t=` = start second); the player seeks by asking again.
- **player:** two `<audio>` elements. From 15 s before the end (25 % for short tracks) the standby deck preloads the
  next track; in the last 500 ms a 20 ms timer starts it when ≤ 40 ms are left. `ended` stays as a fallback for
  throttled background tabs. When the next track changes (reorder, shuffle, repeat, jump) the standby deck is
  dropped and reloaded.
- **state:** `currentTime` is **not** in the store – progress bar and time read from the engine, lists do not
  re-render while playing.

Details and the database schema: [docs/architecture.md](docs/architecture.md).

## security

See [SECURITY.md](SECURITY.md) for reporting vulnerabilities and deployment hardening notes.

## license

Licensed under the [GNU General Public License v3.0](LICENSE).

Third-party assets:
- The NFO viewer font (`frontend/public/fonts/Web437_IBM_VGA_8x16.woff`) is from *The Ultimate Oldschool PC Font Pack* v2.2 by VileR, licensed under [CC BY-SA 4.0](frontend/public/fonts/LICENSE-Web437_IBM_VGA_8x16.txt) (used unmodified).
- The Docker image bundles static `ffmpeg` (`mwader/static-ffmpeg`) for optional on-the-fly transcoding.
