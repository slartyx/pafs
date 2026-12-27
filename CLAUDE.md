# CLAUDE.md – notes for AI assistants and contributors

plain.audio.fs: directory-first audio streaming server. Display name `plain.audio.fs`; package/repo/database/image
name `plainaudiofs`; CLI, env prefix and internal prefixes `pafs` / `PAFS_`. Version: `VERSION` (e.g. `0.5`,
`0.5.1`, `0.6`, set as specified by the owner). It is bumped with `scripts/bump.ps1 [version]` only when a release
is deployed – never in feature branches or pull requests (avoids conflicts).

## conventions

- **English only** in code, comments, logs, API errors and docs.
- **UI text is lowercase and terse** (`search…`, `no results`, `quick scan`); real file system names (dirs, releases,
  paths) keep their spelling. Covers in the release view, the player and the cover grid (the list/covers
  switch; row lists stay without pictures), no decorative filler.
- Config through `PAFS_*` environment variables (`internal/config`, names given there without the prefix). Settings
  that work without a restart can also be changed by the admin in the web UI (`internal/config/settings.go`, kept in
  `server_settings`, they win over the variable); code that uses such a setting reads it from `cfg` each time.
- Never change an applied migration's SQL; add a new numbered migration instead (comments may be edited – only the
  version number is recorded).
- Scans, the ai indexer and the cover lookup read from possibly fragile network shares: keep the brakes (rate
  limits, timeouts, no deletion after read errors) when touching `internal/scanner`, `internal/embed` or
  `internal/api/cover.go`.
- Keep lists keyset-paginated; keep `currentTime` out of React state.
- Dates from dir listings are not reliable on Windows (NTFS updates them in the parent lazily, SMB clients cache
  listings): a decision to skip or keep something takes the date from a `stat` of the entry itself.
- Scanner changes should be tested on Windows before they are merged (all tests including the integration tests).
  CI runs on Linux only; note in a pull request if Windows-specific tests (`junction_windows_test.go`) were not run.

## build and test

```bash
powershell -File scripts/build.ps1            # web UI + tmp/pafs.exe with the version from VERSION
powershell -File scripts/build.ps1 -Out tmp/pafs-dev.exe   # while a server runs from tmp/pafs.exe (building over it is refused)
cd frontend && npx tsc -b --noEmit            # typecheck
cd backend && go vet ./... && go test ./...   # unit tests
PAFS_TEST_DATABASE_URL=postgres://pafs:pafs@localhost:55432/plainaudiofs_test go test ./...   # + integration (wipes that db)
```

The integration tests need PostgreSQL with `pg_trgm` and `pgvector` (`db/Dockerfile`). Without
`PAFS_TEST_DATABASE_URL` they are **skipped silently** – say so when reporting results instead of calling the
change tested. On GitHub, `.github/workflows/ci.yml` runs the web UI build, vet and all tests including the
integration tests (Linux) and builds the docker images for every pull request and push to `main`. `scripts/*.ps1` need PowerShell; on Linux use `npm run build` (in `frontend`) and `go build ./cmd/pafs`
directly. `junction_windows_test.go` only runs on Windows.

`local/` (machine-specific run scripts), `tmp/` (binaries, backups), `testmusic/`, `.env`, `.claude/` and
`CLAUDE.local.md` are git-ignored.

## safety and deployment

- Never start scans, `pafs embed` runs or anything else that reads a user's music shares without being asked.
- See [docs/workflow.md](docs/workflow.md) for the native Windows build, autostart and release routine.
- No private details (addresses, host names, passwords, tokens) in tracked files of this repo.

See [docs/architecture.md](docs/architecture.md) for the design.
