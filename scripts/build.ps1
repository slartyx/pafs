# Builds plain.audio.fs: the web UI into backend/internal/web/dist, then the pafs binary with the
# version from VERSION (the single source of truth).
#   powershell -File scripts\build.ps1                 -> tmp\pafs.exe
#   powershell -File scripts\build.ps1 -Out C:\x.exe   -> another path (e.g. while pafs.exe runs)
#   powershell -File scripts\build.ps1 -SkipWeb        -> backend only
# It refuses to build over the exe of a running server: go would quietly swap the file under it, and
# the next restart would start whatever was built last (a test build, with its migrations).
param([string]$Out = "", [switch]$SkipWeb)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$version = (Get-Content "$root\VERSION" -Raw).Trim()
if (-not $Out) { $Out = "$root\tmp\pafs.exe" }
# a relative -Out counts from where the script was called, not from backend\ where go runs
$Out = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Out)
if (Get-Process pafs -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $Out }) {
  throw "$Out is the running server: build with -Out <another.exe> and swap it in (docs/workflow.md)"
}
if (-not $SkipWeb) {
  Push-Location "$root\frontend"
  try { npm run build; if ($LASTEXITCODE) { throw "frontend build failed" } } finally { Pop-Location }
}
Push-Location "$root\backend"
try {
  go build -trimpath -ldflags "-s -w -X plainaudiofs/internal/version.Number=$version" -o $Out ./cmd/pafs
  if ($LASTEXITCODE) { throw "backend build failed" }
} finally { Pop-Location }
Write-Host "plain.audio.fs v$version -> $Out"
