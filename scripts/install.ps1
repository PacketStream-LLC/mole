# Installs the mole client on Windows, from its releases (this repository's on GitHub, unless
# the tower serving the script says they are elsewhere):
#
#   irm <your tower>/install.ps1 | iex      (the tower fills in its own address)
#   irm https://raw.githubusercontent.com/PacketStream-LLC/mole/main/scripts/install.ps1 | iex
#
# Puts mole.exe in $env:MOLE_BIN_DIR (%LOCALAPPDATA%\Programs\mole), adds that folder to your
# PATH and signs it in to the tower ($env:MOLE_TOWER_URL to name another). Run it again to update.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$repo = 'PacketStream-LLC/mole'
# A tower serves this script with its own address here.
$defaultTower = ''
$tower = if ($env:MOLE_TOWER_URL) { $env:MOLE_TOWER_URL } else { $defaultTower }
$dir = if ($env:MOLE_BIN_DIR) { $env:MOLE_BIN_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\mole' }

# The only Windows build is amd64; Windows on ARM runs it too.
$asset = 'mole-windows-amd64.exe'
# A tower serves this script with where its releases are here, when not on GitHub.
$downloadBase = ''
$base = if ($downloadBase) { $downloadBase } else { "https://github.com/$repo/releases/latest/download" }
$exe = Join-Path $dir 'mole.exe'
$new = Join-Path $dir 'mole.exe.new'
$sums = Join-Path $dir 'SHA256SUMS.new'
New-Item -ItemType Directory -Force $dir | Out-Null

Write-Host "Downloading $asset"
try {
    Invoke-WebRequest -UseBasicParsing "$base/SHA256SUMS" -OutFile $sums
    Invoke-WebRequest -UseBasicParsing "$base/$asset" -OutFile $new
    $want = Get-Content $sums | ForEach-Object { $hash, $name = $_ -split '\s+', 2; if ($name.TrimStart('*') -eq $asset) { $hash } }
    if (-not $want) { throw "the release's SHA256SUMS does not list $asset" }
    if ((Get-FileHash -Algorithm SHA256 $new).Hash -ne $want) { throw "$asset does not match its SHA256SUMS entry; nothing was changed" }
    $had = Test-Path $exe
    # Windows will not replace a program that is running: stop mole daemon first if this fails.
    Move-Item -Force $new $exe
} finally {
    Remove-Item -Force -ErrorAction SilentlyContinue $sums, $new
}
Write-Host "Installed $(& $exe --version) in $dir."

$path = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($path -split ';') -notcontains $dir) {
    [Environment]::SetEnvironmentVariable('Path', (@($path, $dir) | Where-Object { $_ }) -join ';', 'User')
    $env:Path = "$env:Path;$dir"
    Write-Host "Added $dir to your PATH. Terminals opened from now on have it."
}

if ($had) {
    Write-Host 'This was an update: the sign-in is kept.'
    return
}
if (-not $tower) {
    Write-Host 'Next, sign it in:  mole login --tower URL   (URL: your tower''s address)'
    return
}
& $exe login --tower $tower
if ($LASTEXITCODE -ne 0) { throw "mole is installed, but signing in failed. Try again with: mole login --tower $tower" }
Write-Host 'Signed in. Run mole daemon to serve this machine''s tunnels.'
