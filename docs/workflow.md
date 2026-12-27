# workflow: native Windows deployment and releases

Docker (`docker compose up -d --build`) is the recommended way to run plain.audio.fs. This document covers running
and updating a native Windows binary alongside PostgreSQL in Docker, plus creating tagged GitHub releases.

## updating a native Windows install

1. Pull the latest `main` and run typecheck and tests (including integration tests with `PAFS_TEST_DATABASE_URL`).
2. Optionally bump `VERSION` with `powershell -File scripts/bump.ps1 [version]`.
3. Build into a separate file while the server is running:
   ```powershell
   powershell -File scripts/build.ps1 -Out tmp/pafs-next.exe
   ```
4. Check that no scan is currently running (`scan_runs.status = 'running'`), stop the server, keep a backup
   (`tmp/pafs.prev.exe`), move `tmp/pafs-next.exe` to `tmp/pafs.exe` and start the server again.
5. Verify `GET /healthz` reports the expected version.
6. Optional – publish a GitHub release with Windows and Linux binaries:
   ```bash
   git tag v<VERSION>
   git push origin v<VERSION>
   ```
   (`.github/workflows/release.yml` builds and publishes the artifacts; notes come from `docs/releases/<VERSION>.md`
   if present, otherwise generated from commits.)

## autostart after a reboot (Windows)

Copy `scripts/run.example.ps1` to the git-ignored `local/run.ps1`, adjust your environment variables, and register
a scheduled task once:

```powershell
powershell -File scripts/autostart.ps1 -Install     # task "plain.audio.fs": runs local\run.ps1 at logon
powershell -File scripts/autostart.ps1 -Status      # state, last run, last result
powershell -File scripts/autostart.ps1 -Remove
```

At logon the task waits up to 5 minutes until the database port answers (Docker Desktop needs a while after reboot),
then runs the script; output goes to `tmp/pafs.log`. It restarts the server up to 3 times if it exits with an error.
Docker Desktop should start at logon and the database container should use `--restart unless-stopped`.

After swapping the binary, restart via `Stop-Process -Name pafs` and `Start-ScheduledTask -TaskName plain.audio.fs`
(verify no scan is running first).

## rolling back

Stop the server, copy `tmp/pafs.prev.exe` over `tmp/pafs.exe` and start again. Database migrations are additive, so
the previous binary keeps working with the newer schema.
