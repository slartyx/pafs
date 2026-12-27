# Example: run plain.audio.fs natively (without docker for the app) on Windows. Copy to local\run.ps1
# (git-ignored) and adjust. PostgreSQL 17 with pgvector is expected, e.g. from db/Dockerfile:
#   docker build -t plainaudiofs-postgres:17-pgvector db
#   docker run -d --name plainaudiofs-db -p 55432:5432 -e POSTGRES_USER=pafs -e POSTGRES_PASSWORD=pafs `
#     -e POSTGRES_DB=plainaudiofs plainaudiofs-postgres:17-pgvector
# Build first: powershell -File scripts\build.ps1
$root = Split-Path -Parent $PSScriptRoot
$env:PAFS_DATABASE_URL   = "postgres://pafs:pafs@localhost:55432/plainaudiofs"
$env:PAFS_LIBRARIES      = "Labels=D:\music\labels|labels;Months=D:\music\mp3"   # first start only
$env:PAFS_LISTEN_ADDR    = "127.0.0.1:8080"
$env:PAFS_ADMIN_USER     = "admin"
$env:PAFS_ADMIN_PASSWORD = "change-me-please"
Set-Location $root
if ($args.Count -eq 0) { & "$root\tmp\pafs.exe" serve } else { & "$root\tmp\pafs.exe" @args }
