# plain.audio.fs – casting to network devices (plan)

Status: **phases 0, 1 and 2 implemented** (Google Cast; UPnP / DLNA for Kodi, HEOS and other renderers); see
sections 7 to 10 for what differs from the plan and what is still open. Decisions in section 6. Goal: play the queue on devices in the network – Chromecast, Google
Home / Nest speakers and speaker groups, Android TV / Google TV, TVs and speakers with Cast built in, and in a second
step UPnP/DLNA renderers: Kodi, Denon/Marantz HEOS, other DLNA devices. AirPlay from Safari is optional.

## 1. starting point

What the code does today and why it matters for casting:

| fact | where | consequence |
|---|---|---|
| playback is browser-only: dual-deck engine with two `<audio>` elements | `frontend/src/player/engine.ts` | a device must fetch the audio itself; the engine needs a second "output" next to the local decks |
| the queue lives only in the browser (`usePlayerStore`, localStorage) | `frontend/src/stores/player.ts` | when the phone locks or the tab closes, nobody advances the queue → the server must own the queue while it casts |
| `GET /api/stream/{id}` serves the original file with range requests, `audio/mpeg` or `audio/flac` | `backend/internal/api/stream.go` | ideal for Cast receivers (progressive download, seeking by range) – no new streaming code needed |
| the stream route requires the `pafs_session` cookie (`s.user`) | `backend/internal/api/server.go` | a Chromecast or Sonos cannot send that cookie → it needs signed stream URLs |
| no transcoding; `tracks.sample_rate` / `bit_depth` are stored | `0001_init.sql` | files a device cannot decode (e.g. FLAC > 96 kHz on Cast) must be detected and skipped, not converted (phase 1) |
| one SSE stream per tab (`/api/chat/events`: `presence`, `message`, `delete`) | `backend/internal/api/chat.go` | cast state (devices, position, play state) can travel on the same stream as new event types |
| "now playing" and "listen along" already exchange track id + position | `frontend/src/player/nowPlaying.ts` | the same handoff logic (same track, same position) works for "move playback to a device and back" |
| Docker: bridge network, `read_only`, `cap_drop: ALL`, distroless | `docker-compose.yml`, `Dockerfile` | mDNS/SSDP discovery does not cross the bridge network → host networking or a static device list |

## 2. options

| | A. server as cast controller | B. browser Cast SDK (Web Sender) | C. Remote Playback API / AirPlay in the browser |
|---|---|---|---|
| how | `pafs` discovers devices (mDNS, SSDP) and controls them (Cast protocol CASTV2, UPnP AVTransport) | the page loads Google's Cast sender library, the user picks a device in Chrome's dialog | `audio.remote.prompt()` (Chrome Android → Cast, Safari → AirPlay) or `webkitShowPlaybackTargetPicker()` |
| clients | **all** (iPhone, Firefox, desktop, any PWA) – the UI only calls the pafs API | Chrome desktop and Chrome Android only; needs HTTPS | Safari (AirPlay), Chrome Android (Cast) |
| devices | Cast + DLNA/UPnP (Sonos, TVs, AV receivers, Kodi) | Cast only | AirPlay / Cast |
| playback keeps going when the phone locks / the app closes | yes, the server advances the queue | yes for the queue handed to the receiver; the sender must stay open to add more | no – the page drives every track change |
| network requirement | server in the same LAN as the devices; discovery needs host networking (or static addresses) | device must reach the pafs URL; server can be anywhere (VPS) | same as B |
| gapless | Cast receiver queue with preloading; UPnP `SetNextAVTransportURI` | receiver queue with preloading | no (one element, `src` change per track) |
| work | large (protocols, session manager, API, UI) | medium | small |

**Decision: A.** C and B stay optional extras (phase 4). A is the only
way that works from every client, covers "all devices in the network" (Cast *and* UPnP) and keeps playing with the
phone in the pocket. It fits pafs: the server already owns the files and streams them, and it is self-hosted at home
in most setups.

## 3. design (option A)

```
browser (any)                    pafs                                      device (LAN)
─────────────                    ────                                      ────────────
device picker ── GET /api/cast/devices ──▶ discovery (mDNS _googlecast._tcp,
                                           SSDP MediaRenderer, static list)
"play on X"   ── PUT /api/cast/{dev}/queue ─▶ session manager ── CASTV2 / AVTransport ──▶ receiver
controls      ── POST /api/cast/{dev}/… ──▶   (queue, index, repeat)                        │
progress, ◀── SSE cast-status ──────────── status loop ◀── MEDIA_STATUS / events ─────────┘
play state                                                                                  │
                                           GET /api/stream/{id}?st=<signed token> ◀────────┘ (range requests)
```

### 3.1 signed stream URLs (`internal/api/stream.go`, new `internal/auth/streamtoken.go`)

- `GET|HEAD /api/stream/{id}?st=<token>` is accepted **instead of** the cookie. Token = base64url of
  `trackId · userId · expiresAt · HMAC-SHA256(key, …)`. It is bound to exactly one track; the user id goes into the
  history/audit, not into a session.
- key: 32 random bytes, generated on first start and kept in the database (new migration with a tiny `secrets`
  table), so tokens survive a restart and work across `pafs` processes.
- lifetime 24 h: a receiver re-requests ranges when seeking or after a long pause; the controller issues a new
  token per load anyway.
- responses to token requests send `Access-Control-Allow-Origin: *` (no credentials involved; custom/styled
  receivers need CORS, the default receiver does not care).
- tokens never reach logs: `logRequests` only logs `r.URL.Path` – keep it that way and add a test.
- the cover of the release goes to the device's display the same way: `GET /api/folders/{id}/cover?st=<token>`
  with a token of its own purpose (`SignCover`), so a cover token never opens a track and a stream token never a
  cover. A release known to have no cover sends the app icon.
- `PAFS_AUTH_MODE=none` needs no token, but the same code path stays in use so the receiver URL looks the same.

### 3.2 discovery (`internal/cast/discover.go`)

- **Google Cast:** mDNS browse `_googlecast._tcp.local`; TXT records give the friendly name (`fn`), model (`md`),
  id, and whether it is a group (groups announce their own service on a separate port). Speaker groups therefore
  work without extra code.
- **UPnP/DLNA (phase 2):** SSDP `M-SEARCH` for `urn:schemas-upnp-org:device:MediaRenderer:1`, read the device
  description, check `ConnectionManager.GetProtocolInfo` for `audio/mpeg` / `audio/flac`.
- **static list** for the bridge network: `PAFS_CAST_DEVICES=wohnzimmer=192.168.1.50;küche=192.168.1.51:8009`
  (connecting to a known address works without multicast; only discovery needs it).
- browse on start and every 60 s, plus on demand when the picker opens; a device not seen for 3 rounds drops out.
- device list is kept in memory; no table.

### 3.3 protocol clients

- **CASTV2** (`internal/cast/castv2`): TLS to port 8009 (devices use self-signed certs, so verification is off –
  device authentication is not needed to send media), 4-byte length-prefixed protobuf `CastMessage`, namespaces
  `connection`, `heartbeat` (PING/PONG every 5 s), `receiver` (LAUNCH app `CC1AD845` = Default Media Receiver,
  GET_STATUS, SET_VOLUME), `media` (LOAD, QUEUE_LOAD, QUEUE_INSERT, PLAY, PAUSE, SEEK, STOP, MEDIA_STATUS).
  The message is small enough to hand-code the protobuf (two dozen lines); evaluate `github.com/vishen/go-chromecast`
  first and take it only if its license and dependency tree fit the static binary.
- **UPnP AVTransport** (`internal/cast/upnp`, phase 2): SOAP `SetAVTransportURI` with DIDL-Lite metadata (title,
  artist, album, duration, `protocolInfo`), `SetNextAVTransportURI` for gapless where supported, `Play`, `Pause`,
  `Seek REL_TIME`, `Stop`, `RenderingControl.SetVolume`; status by polling `GetPositionInfo` / `GetTransportInfo`
  every second while playing (GENA events optional later).
- **Kodi:** offers a UPnP renderer (settings → services → UPnP/DLNA: "allow remote control via UPnP") and is
  handled by the same client. Kodi's JSON-RPC (`Player.Open` with the stream URL, discovered as
  `_xbmc-jsonrpc-h._tcp`) is the fallback if its UPnP renderer turns out unreliable; it needs Kodi's web server and,
  if set, its credentials.
- **HEOS** (Denon/Marantz): every HEOS speaker and receiver is a UPnP MediaRenderer, so it needs no own client.
  HEOS groups are not visible through UPnP (each speaker plays on its own); grouping through the HEOS CLI
  (TCP 1255) is a later option.
- both behind one interface:

```go
type Renderer interface {
	Load(ctx context.Context, items []Item, start int, posMs int64, play bool) error // window of the queue
	Append(ctx context.Context, items []Item) error
	Play(ctx context.Context) error
	Pause(ctx context.Context) error
	Seek(ctx context.Context, posMs int64) error
	SetVolume(ctx context.Context, v float64, muted bool) error
	Stop(ctx context.Context) error
	Status() <-chan Status // track uid, position, playing, idle reason (finished, error, interrupted)
	Close() error
}
```

### 3.4 session manager (`internal/cast/session.go`)

- one session per device: queue (track ids + uids), current index, repeat, shuffle order, owner user, started at.
- the server owns the queue while casting. It hands the receiver a **window** (current + next 2 items, Cast
  `preloadTime` 15 s like the local engine) and appends the next item whenever one finishes – no huge receiver
  queues, repeat/shuffle stay in pafs.
- advance on `FINISHED`; on `ERROR` skip after 800 ms and give up after 5 errors in a row (same rule as
  `useAudioController`).
- a device taken over by another app (`INTERRUPTED`, other app id) ends the session cleanly.
- **history:** the session records plays with the same rule as the browser (30 s or half the track) through the
  existing `plays` code.
- **now playing:** the casting tab reports it as before, with the device name, so the online list shows
  "… · on wohnzimmer".
- sessions are in memory; a restart of `pafs` loses them (the device keeps playing its current item). Persisting
  them is a later option.
- skip tracks the device cannot decode: Cast FLAC above 96 kHz (Google lists FLAC up to 24 bit / 96 kHz), UPnP
  formats missing from `GetProtocolInfo`. Skipped tracks show as `not playable on this device`.

### 3.5 api

| path | purpose |
|---|---|
| `GET /api/cast/devices` | `{enabled, devices, sessions}`: id, name, kind (`cast`, `cast-group`), model; status per device that plays |
| `POST /api/cast/devices/refresh` | browse again now |
| `PUT /api/cast/{dev}/queue` | `{tracks: [ids], current, positionMs, playing, repeat, shuffle}` – start or replace the session |
| `POST /api/cast/{dev}/{play\|pause\|seek\|volume}` | transport; `seek {positionMs}`, `volume {volume, muted}` (next, previous and jumps are a `PUT …/queue` with another `current`) |
| `DELETE /api/cast/{dev}` | stop and end the session; returns the last status (entry, position) for the handoff back |
| SSE `cast-devices`, `cast-status` on `/api/chat/events` | device list changes; per session: track, index, position + timestamp, playing, volume, error |

All `POST/PUT/DELETE` keep the `X-Pafs` CSRF header. Any logged-in user may cast; taking over a device another user
is casting to asks first (`wohnzimmer is playing for anna – take over?`). Admins can switch casting off
(`PAFS_CAST=off`).

### 3.6 frontend

- **output abstraction** (`frontend/src/player/output.ts`): `LocalOutput` wraps today's `audioEngine`, `CastOutput`
  talks to the API. `useAudioController` binds the store to the active output instead of `audioEngine` directly.
  The local engine stays untouched.
- **queue in remote mode:** the store stays the UI's source of truth; while casting, queue changes (reorder,
  enqueue, remove, jump) are sent as one debounced `PUT …/queue`, and `cast-status` events update `current` /
  `isPlaying`. Track-level ids are enough; the server already has names.
- **progress:** still not in React state. `CastOutput` keeps the last `positionMs` + timestamp from `cast-status`
  and extrapolates while playing, behind the same `useSyncExternalStore` snapshot the progress bar uses now.
- **handoff:** "play on X" sends the current queue and the local position, then pauses the local decks;
  "this device" asks the server for the last position (`DELETE …`) and resumes locally – the same idea as listen
  along.
- **ui** (lowercase, terse): a cast icon (`lucide-react` `Cast`) in the player bar and the full screen player;
  the picker is an `ActionSheet`: `play on` · `this device` · devices with a speaker / tv / group icon ·
  `no devices found` · `searching…`. While casting the player shows `on wohnzimmer`, the volume slider sets the
  device volume, the keys (`Space`, arrows) keep working.
- **lock screen:** while casting there is no playing `<audio>` element, so the MediaSession controls disappear on
  iOS and partly on Android. Accept that in phase 1 (playback continues on the device); a silent looping element to
  keep MediaSession alive is a possible later experiment, not a default.

### 3.7 configuration and deployment

| variable | default | meaning |
|---|---|---|
| `PAFS_CAST` | `on` | `off` hides casting completely |
| `PAFS_CAST_BASE_URL` | first non-loopback IPv4 + listen port | the URL devices use to reach pafs, e.g. `http://192.168.1.10:8080`; must be reachable from the device, **not** the public HTTPS name behind a proxy unless the device can resolve and reach it |
| `PAFS_CAST_DEVICES` | – | static devices `name=host[:port]` (`;` separated) for networks without multicast |
| `PAFS_CAST_UPNP` | `on` | DLNA/UPnP discovery (phase 2) |

- the default receiver plays plain `http://` LAN URLs (tools like `go-chromecast` rely on that); self-signed HTTPS
  does **not** work on Cast devices. Confirm in the spike (phase 0).
- Docker: discovery needs `network_mode: host` (or macvlan). Ship it as an optional `docker-compose.cast.yml`
  override (`network_mode: host`, drop the `ports:` mapping, set `PAFS_CAST_BASE_URL`); `read_only`, `cap_drop: ALL`
  and the non-root user stay – multicast needs no capability. Without host networking, the static list still works.
- Windows native (`scripts/run.example.ps1`): the firewall must allow inbound UDP 5353 (mDNS) and 1900 (SSDP) for
  `pafs.exe`; document it.

## 4. phases

| phase | content | size | done when |
|---|---|---|---|
| **0 spike + base** | cast one pafs track by hand (`go-chromecast load <url>`) to an MP3 and a FLAC on a real device: http LAN URL, seeking, 24/96 FLAC; signed stream tokens + migration for the key; `PAFS_CAST*` config; frontend output abstraction with `LocalOutput` only (no behavior change) | ~3 days | token URL plays on a Chromecast; local playback unchanged (`tsc`, `go test`) |
| **1 Google Cast** | mDNS discovery + static list, CASTV2 client, session manager, cast api + SSE, `CastOutput`, picker ui, handoff, history + now playing from the session, `docker-compose.cast.yml`, README section | ~2–3 weeks | queue plays on Chromecast, Nest speaker, a speaker group and a Google TV from an iPhone and a desktop; keeps playing with the phone locked; skip rule for unsupported files |
| **2 UPnP/DLNA** | SSDP discovery, AVTransport/RenderingControl client, protocol-info check, gapless via `SetNextAVTransportURI` where offered; Kodi and HEOS as the reference devices | ~1–2 weeks | plays on Kodi, a HEOS speaker and one DLNA device; files a renderer does not list in `GetProtocolInfo` are skipped |
| **3 polish** | cast state in the online list, device names and icons, reconnect after a device or Wi-Fi drop, README and `docker-compose.cast.yml` final | ~3 days | a week of daily use without manual restarts |
| **4 optional** | Safari AirPlay (single-deck mode: the route belongs to one `<audio>` element), Remote Playback API, browser Cast SDK, HEOS groups through the HEOS CLI, persisted sessions | – | – |

## 5. tests

- unit: token signing/verification (expiry, wrong track, tampered MAC), `logRequests` never logs the query,
  CASTV2 framing and a session run against an in-process fake receiver (TLS listener speaking the namespaces above),
  UPnP SOAP against a fake `httptest` renderer, window/advance/error-skip logic of the session manager.
- integration (`PAFS_TEST_DATABASE_URL`): key migration, stream with `?st=` (200/206/403), plays recorded by a session.
- frontend: `tsc -b`, a small test for the position extrapolation.
- manual matrix per release: Chromecast / Google TV, a Nest or Google Home speaker, a speaker group, Kodi, a HEOS
  speaker, one DLNA device; clients iPhone PWA, Android Chrome, desktop Firefox/Chrome.

## 6. decisions

1. **network:** pafs runs at home in the same LAN as the devices. Default deployment for casting is the
   `docker-compose.cast.yml` override with `network_mode: host`; the static device list stays as the fallback.
2. **devices:** Google Cast first (phase 1), then UPnP with Kodi and HEOS as reference devices and plain DLNA as a
   bonus (phase 2). Sonos and AirPlay are not targets.
3. **formats:** FLAC hardly matters. No transcoding; files a device cannot play are skipped (`not playable on this
   device`).
4. **who may control a device:** every logged-in pafs user. A device in use by another user can be taken over after
   a confirmation that names the user (`wohnzimmer is playing for anna – take over?`); no owner or admin rule. This
   matches the devices themselves, which every phone in the LAN can control anyway (Google Home app, Kodi remote).

## 7. state after phase 1

Implemented as planned: signed stream URLs (`internal/auth/streamtoken.go`, migration `0013_secrets.sql`),
`PAFS_CAST*` config, `internal/cast` (mDNS, CASTV2, chromecast renderer, sessions), the cast API and SSE events, the
frontend output abstraction (`player/output.ts`, `player/cast.ts`, `stores/cast.ts`, `components/player/Cast.tsx`),
`docker-compose.cast.yml`, README section.

Differences from the plan:

- the go-chromecast spike was replaced by a protocol test against an in-process fake device
  (`internal/cast/cast_test.go`) and an end-to-end run (browser → pafs → a stand-in device that fetches the signed
  URLs); **a run against a real Chromecast / Nest speaker is still open**. Points to watch there: the device must
  reach `PAFS_CAST_BASE_URL`, plain `http` URLs on the default receiver, `QUEUE_*` behaviour at the end of the window.
- next/previous/jump are no own endpoints: the browser sends the queue with another `current`.
- busy-by shows other pafs users only, not other apps on the device.
- the queue keeps its uids in localStorage, so a reloaded tab picks the running session up again.
- in a Docker bridge network pafs logs a warning when the devices would get an unreachable 172.x URL.

## 8. state after phase 2

Implemented: SSDP discovery and device descriptions (nested renderers like Denon / Marantz receivers included),
fixed renderers by description URL in `PAFS_CAST_DEVICES`, `PAFS_CAST_UPNP`, the UPnP renderer
(`internal/cast/upnp.go`: AVTransport, RenderingControl, ConnectionManager sink list, polling), DLNA headers on
token streams, `dlna` devices in the picker.

Differences from the plan and open points:

- renderers differ in how many entries they hold ahead: Cast 20 (two until 0.6.26), UPnP with `SetNextAVTransportURI` one, without it
  none (the session loads the next entry when the device stops at the end of a track – a short gap).
- Kodi is driven through its UPnP renderer only; JSON-RPC stays the fallback if that proves unreliable.
- HEOS groups (HEOS CLI, TCP 1255) are not done: every HEOS speaker shows up and plays on its own.
- no GENA events: polling is simpler and works with every renderer.
- tested against fake renderers (gapless, one at a time, a device that never starts); **a run against a real Kodi,
  HEOS speaker and DLNA TV is still open**. Points to watch: `TrackURI` echoed unchanged, `SetNextAVTransportURI`
  really followed, the "finished" detection at the end of a track, the sink list of the device.

## 9. clients outside the server's network

The server only finds the devices of its own network. Listing them to every user showed outside users the
devices of the server's home – and let them play there. Now:

- **server's devices for its network only:** `GET /api/cast/devices` lists devices and sessions only to clients
  in the server's network (`PAFS_CAST_CLIENTS`, default private, loopback and link-local addresses; the client
  address behind a proxy from `PAFS_TRUSTED_PROXIES`). Everybody else gets `local: false` and empty lists, the
  control routes answer 403, and the `cast-devices` / `cast-status` events reach only streams from the network.
- **browser casting (option B) for everybody else:** Chrome loads Google's Cast sender SDK
  (`www.gstatic.com`, allowed in the CSP) and offers `cast device…` in the picker, which opens Chrome's device
  dialog. `player/browserCast.ts` plays on the Default Media Receiver: `POST /api/cast/links` signs stream and
  cover links (the same tokens as above), the device fetches them from the address the browser uses. It gets the
  queue up to 50 entries at a time; while it plays the last 5, the next 50 follow – so the queue goes on only while the
  tab is open (the loaded entries play to the end without it). Repeat one maps to the device's repeat, repeat all
  appends from the start. A reload picks the session up again (`ORIGIN_SCOPED`).
- not possible this way: Safari / iPhone and Firefox (no Cast SDK; AirPlay from Safari stays a phase-4 option),
  DLNA devices outside the server's network. Not yet tried on a real device.

## 10. stability

What made casting fragile up to 0.6.26, and what is done now (this replaces the statements about the window of two
entries, sessions in memory and next/previous as `PUT queue` in the sections above):

| problem | now |
|---|---|
| any broken connection ended the session | the session connects again for up to 3 minutes and rejoins the running playback; `connecting` in the status |
| a restart of pafs lost all sessions | `cast_sessions` (migration `0035`): stored on every change, picked up on start |
| the device had two entries ahead | 20 entries (at most 8 h, the stream links are valid for 24 h); titles are cut to 160 characters, so a message stays below the 64 KB a device takes |
| links could run out, or lead to an address pafs no longer has | entries handed over more than 20 h ago or with another address get new links |
| a slow start (a TV that wakes up) counted as failed | a load succeeds with the direct answer or as soon as the device reports one of the new entries; 40 s |
| quick next/next/next was carried out one by one | only the latest wish is loaded; an overtaken load gets 0.3 s (DLNA 1.5 s) to finish and is then dropped |
| late statuses turned the display back | a key per hand-over (`<uid>.<n>` in the stream URL) and numbered requests (`client`, `seq`) |
| a refused queue change was reported as done | the item ids are asked from the device first; refused: again, then loaded anew |
| every next sent the whole queue | `POST /api/cast/{dev}/jump` with the uid; 404 = send the queue |
| the display was behind after unlocking the phone | the tab asks for the session when it becomes visible |
| one failed track was skipped twice, only failing tracks could crash the server | a failed entry is matched by its key; 5 in a row stop the session |
| DLNA: five missed polls ended the session | they count as a lost connection, see above; one refused `SetNextAVTransportURI` does not switch gapless off |
| browser casting: removed entries stayed on the device | `browserCast.ts` keeps its own list of what the device has; entries it cannot remove by id lead to a new load at the same position; after a change the device is filled up at once (at most 50 entries ahead, 48 KB a message) |
| muting sent the volume pafs knew along | only what was changed is sent |

The log has a line for every connect, lost connection, reconnect, failed load and for the end of a session with its
reason (`cast: …`).

Limits: a reconnect works while the device keeps its receiver app open; a session whose device stays away longer
than 3 minutes ends. Browser casting ends its refills with the tab. Tested against fake devices and a browser with
a stand-in Cast device and a stand-in for Google's library; **not yet on real devices**.
