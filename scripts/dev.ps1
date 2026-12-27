# Starts the backend against the dev database (docker container plainaudiofs-db on port 55432) and the
# generated test library (node scripts/gen-testlibrary.mjs). Dev-only credentials; never use them for a
# real install. PAFS_DEV_LISTEN_ADDR overrides the address (e.g. 127.0.0.1:8090 next to another instance).
$root = Split-Path -Parent $PSScriptRoot
$env:PAFS_DATABASE_URL   = "postgres://pafs:pafs@localhost:55432/plainaudiofs_dev"
$env:PAFS_LIBRARIES      = "Labels=$root\testmusic\labels|labels;Months=$root\testmusic\mp3"
$env:PAFS_LISTEN_ADDR    = if ($env:PAFS_DEV_LISTEN_ADDR) { $env:PAFS_DEV_LISTEN_ADDR } else { "127.0.0.1:8080" }
$env:PAFS_SCAN_ON_START  = "quick"
$env:PAFS_ADMIN_USER     = "admin"
$env:PAFS_ADMIN_PASSWORD = "dev-admin-pass-42"
Set-Location $root
& "$root\tmp\pafs.exe" serve
