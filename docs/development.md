# plain.audio.fs – development

Requirements: Go ≥ 1.27, Node ≥ 22, Docker (PostgreSQL with pgvector), ffmpeg (test library).

```bash
docker build -t plainaudiofs-postgres:17-pgvector db
docker run -d --name plainaudiofs-db -e POSTGRES_USER=pafs -e POSTGRES_PASSWORD=pafs -e POSTGRES_DB=plainaudiofs_dev -p 55432:5432 plainaudiofs-postgres:17-pgvector
node scripts/gen-testlibrary.mjs testmusic      # small test library (label and month layout)
powershell -File scripts/build.ps1              # web UI + tmp/pafs.exe with the version from VERSION
```

`scripts/dev.ps1` runs the server against the dev database and the test library; `scripts/run.example.ps1` is a
template for a native install (copy it to the git-ignored `local/`); `scripts/autostart.ps1 -Install` starts it at
Windows logon (see [docs/workflow.md](workflow.md)). For frontend work run `npm run dev` in
`frontend/` (port 5173, proxies `/api` to `127.0.0.1:8080`). Native Windows updates and releases:
[docs/workflow.md](workflow.md).

## tests

```bash
cd backend
go test ./...                                                                              # unit tests
PAFS_TEST_DATABASE_URL=postgres://pafs:pafs@localhost:55432/plainaudiofs_test go test ./...   # + integration (wipes that database!)
```

Load test with 1M synthetic tracks: create an empty database, `pafs migrate`, then `psql -f scripts/seed-bench.sql`
(includes `seed-bench-tracks.sql`; copy both to `/tmp` in the postgres container) and
`node scripts/bench-api.mjs http://127.0.0.1:8081` against a server on that database. Result: all measured search
and list queries p95 < 50 ms – details in [docs/architecture.md](architecture.md).

## versioning

Explicit version numbers (`0.5`, `0.5.1`, `0.6`, …). `powershell -File scripts/bump.ps1 [version]` sets the
specified version (or increments the patch number when called without an argument). Pushing the tag `v<VERSION>`
(e.g. `git tag v0.5 && git push origin v0.5`) makes a GitHub release with `pafs` for Windows and Linux
(`.github/workflows/release.yml`; notes from `docs/releases/<VERSION>.md` if it exists, else from the commits).
Starting the workflow by hand (Actions → release → run workflow, on `main`) does the same and creates the tag. `VERSION` is the single source of truth: builds
pass it to Go with `-ldflags "-X plainaudiofs/internal/version.Number=…"`, Vite reads it for the UI, and the
frontend build fails if `frontend/package.json` (`0.5.0` / `0.5.1`) does not match.
