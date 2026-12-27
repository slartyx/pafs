# Sets the release version in VERSION (and the copies in frontend/package.json and README.md).
#   powershell -File scripts\bump.ps1 0.5        -> set version explicitly (e.g. 0.5, 0.5.1, 0.6)
#   powershell -File scripts\bump.ps1            -> increment patch (0.5 -> 0.5.1, 0.5.1 -> 0.5.2)
#   powershell -File scripts\bump.ps1 -Show      -> print the current and the next number, change nothing
param(
  [Parameter(Position = 0)][string]$To = "",
  [switch]$Show
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$utf8 = New-Object System.Text.UTF8Encoding($false)

$current = (Get-Content "$root\VERSION" -Raw).Trim()
if ($To) {
  $next = $To.Trim().TrimStart("v")
  if ($next -notmatch '^\d+\.\d+(?:\.\d+)?(?:-\d+)?$') {
    throw "Version '$To' must be X.Y or X.Y.Z (e.g. 0.5, 0.5.1, 0.6)"
  }
} else {
  if ($current -match '^(\d+\.\d+)\.(\d+)$') {
    $next = "$($Matches[1]).$([int]$Matches[2] + 1)"
  } elseif ($current -match '^(\d+\.\d+)$') {
    $next = "$($Matches[1]).1"
  } else {
    throw "Pass the target version explicitly: powershell -File scripts\bump.ps1 <version>"
  }
}

$base, $dash = $next -split '-', 2
$parts = $base -split '\.'
$npm = if ($parts.Count -eq 2) { "$base.$(if ($dash) { $dash } else { '0' })" } else { $next.Replace('-', '.') }

if ($Show) { Write-Host "current $current, next $next (npm $npm)"; return }

[IO.File]::WriteAllText("$root\VERSION", "$next`n", $utf8)

# npm wants three numeric parts: 0.5 becomes 0.5.0, 0.5.1 stays 0.5.1 (vite.config.ts checks this)
$pkgPath = "$root\frontend\package.json"
$pkg = [IO.File]::ReadAllText($pkgPath)
$re = [regex]'("version"\s*:\s*")[^"]*"'
if (-not $re.IsMatch($pkg)) { throw "no version in frontend/package.json" }
[IO.File]::WriteAllText($pkgPath, $re.Replace($pkg, { param($m) $m.Groups[1].Value + $npm + '"' }, 1), $utf8)

$readmePath = "$root\README.md"
$readme = [IO.File]::ReadAllText($readmePath)
[IO.File]::WriteAllText($readmePath, ([regex]'`v\d+\.\d+(?:[.-]\d+)*`').Replace($readme, "``v$next``", 1), $utf8)

Write-Host "$current -> $next"
