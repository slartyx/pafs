# plain.audio.fs

> **Vibe-coded:** this project was built by vibe coding with **Claude** (Anthropic) and, in parts, **Gemini** (Google).

I tried a lot of things: Subsonic, Navidrome, Jellyfin, you name it. None of them ever really made me happy. Luckily,
we have AI now. 🙂 So I built my own music streaming service, and this is what came out of it. Have fun with it!

`v0.7.10` · self-hosted audio streaming for very large MP3/FLAC collections

plain.audio.fs treats your music the way it is stored: **directories first**. Your folder tree and full release names
like `Bonobo-Migration-(ZEN195)-WEB-2017-GRP` stay as they are, also with more than a million tracks and scene-style
structures (label dirs, month dirs, NFOs).

*Sorry, no screenshots and no demo – try it yourself, it is only a `docker compose up` away.*

## features

- **one binary:** Go server with the web UI embedded, PostgreSQL for the index; the music is only ever read
- **fast:** search and lists p95 < 50 ms with 1M tracks
- **player:** gapless, lock screen and media keys, original file or Opus / MP3 on the fly; installable as a PWA
- **browsing:** dirs, artists, labels, genres; lists or covers, `.nfo` viewer, facts about releases and labels, fifteen themes
- **playlists:** static and smart, random generator, import of lists from web pages, wanted list
- **audiobooks:** own view, resume on every device, playback speed
- **apps:** Subsonic / OpenSubsonic API (Symfonium, Tempus, Ultrasonic, DSub, …)
- **casting:** Google Cast and UPnP / DLNA (Kodi, HEOS, TVs)
- **users:** chat, listen along, history, downloads with limits
- **ai (optional):** search by sound, similar releases and an atlas of the collection, computed on your own CPU

## quick start

```bash
cp .env.example .env        # set PAFS_DB_PASSWORD, PAFS_MUSIC_ROOT, PAFS_LIBRARIES, PAFS_ADMIN_PASSWORD
docker compose up -d --build
docker compose logs -f app  # first scan runs; without PAFS_ADMIN_PASSWORD the generated password is printed here
```

Open `http://<host>:8080` and log in. The music is mounted read-only. Libraries and users are managed under
**settings**. Binaries for Windows and Linux are in the [releases](https://github.com/slartyx/pafs/releases); they
need PostgreSQL 17 with `pg_trgm` (`pgvector` for the ai search) and ffmpeg for transcoding.

Good to know:

- outside your LAN put it behind a reverse proxy with [HTTPS](docs/manual.md#https); the PWA needs it too
- missing covers and facts are looked up online by default (MusicBrainz, Deezer, iTunes, …): only artist, album, label
  and catalog number are sent; `PAFS_COVER_ONLINE=false` and `PAFS_INFO_ONLINE=false` turn it off

## configuration

Everything is set with `PAFS_*` variables, many also in the web UI:
[all variables](docs/manual.md#configuration).

## documentation

- [manual](docs/manual.md): libraries and scanner, usage, audiobooks, apps, transcoding, casting, ai search
- [development](docs/development.md): build, tests, versions · [architecture](docs/architecture.md) ·
  [native Windows install](docs/workflow.md)
- [release notes](docs/releases) · [security](SECURITY.md)

## license

Licensed under the [GNU General Public License v3.0](LICENSE).

Third-party assets:
- The NFO viewer font (`frontend/public/fonts/Web437_IBM_VGA_8x16.woff`) is from *The Ultimate Oldschool PC Font Pack* v2.2 by VileR, licensed under [CC BY-SA 4.0](frontend/public/fonts/LICENSE-Web437_IBM_VGA_8x16.txt) (used unmodified).
- The Docker image bundles static `ffmpeg` (`mwader/static-ffmpeg`) for optional on-the-fly transcoding.
