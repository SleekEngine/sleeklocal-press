<#
.SYNOPSIS
    Builds SleekLocal Press release artifacts strictly inside .local/release/v<Version>/ (never committed).

.DESCRIPTION
    1. Generates pure-Go native Windows PE .syso resources (sleeklocal.ico + SleekEngine version metadata + manifest).
    2. Compiles stripped CGO_ENABLED=0 binaries (slpress.exe, slpressd.exe, slpress-desktop.exe) with -ldflags version injection.
    3. Enforces 0 SQLite / forbidden internal dependencies in slpress.exe and slpress-desktop.exe.
    4. Packages SleekLocal-Press-v<Version>-windows-amd64-portable.zip.
    5. Compiles zero-admin Inno Setup installer SleekLocal-Press-v<Version>-windows-amd64-setup.exe (if ISCC.exe is found).
    6. Writes SHA256SUMS.txt and signs SHA256SUMS.txt.minisig (if offline signing key or SLEEK_MINISIGN_KEY is available).
#>
[CmdletBinding()]
param(
    [string]$Version = "0.1.0",
    [string]$OutputDir = "",
    [string]$InnoCompiler = "",
    [switch]$SkipInstaller,
    [switch]$RequireInstaller,
    [switch]$SkipSign,
    [switch]$KeepSyso
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$cleanVersion = $Version.Trim().TrimStart("v", "V")
if ([string]::IsNullOrWhiteSpace($cleanVersion)) {
    throw "Version cannot be empty."
}

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $OutputDir = Join-Path $repoRoot ".local\release\v$cleanVersion"
}

# Prefer local self-contained toolchain inside .local/toolchain if present (keeps C: clean);
# otherwise fall back to PATH `go` (e.g. GitHub Actions windows-latest).
$localGo = Join-Path $repoRoot ".local\toolchain\go\bin\go.exe"
if (Test-Path $localGo) {
    $tc = Join-Path $repoRoot ".local\toolchain"
    $env:GOROOT = Join-Path $tc "go"
    $env:GOPATH = Join-Path $tc "gopath"
    $env:GOCACHE = Join-Path $tc "gocache"
    $env:GOMODCACHE = Join-Path $tc "gomodcache"
    $env:GOTMPDIR = Join-Path $tc "gotmp"
    $env:TEMP = $env:GOTMPDIR
    $env:TMP = $env:GOTMPDIR
    $env:GOTOOLCHAIN = "local"
    $goExe = $localGo
} else {
    $goCmd = Get-Command go -ErrorAction Stop
    $goExe = $goCmd.Source
}
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"

$binDir = Join-Path $OutputDir "bin"
$portableStage = Join-Path $OutputDir "portable-stage"

if (Test-Path $OutputDir) {
    Remove-Item -Recurse -Force $OutputDir
}
New-Item -ItemType Directory -Force -Path $binDir, $portableStage | Out-Null

Push-Location $repoRoot
try {
    Write-Host "==> [1/6] Generating native Windows PE .syso resources (version $cleanVersion)..." -ForegroundColor Cyan
    & $goExe run ./tools/gen-syso -version $cleanVersion
    if ($LASTEXITCODE -ne 0) { throw "gen-syso failed with exit code $LASTEXITCODE" }

    Write-Host "==> [2/6] Building stripped CGO_ENABLED=0 Windows binaries..." -ForegroundColor Cyan
    $commonLdflags = "-s -w -X main.Version=$cleanVersion"
    $desktopLdflags = "-H=windowsgui -s -w -X main.Version=$cleanVersion"

    $sleekExe = Join-Path $binDir "slpress.exe"
    $sleekdExe = Join-Path $binDir "slpressd.exe"
    $desktopExe = Join-Path $binDir "slpress-desktop.exe"

    & $goExe build -trimpath "-ldflags=$commonLdflags" -o $sleekExe ./cmd/slpress
    if ($LASTEXITCODE -ne 0) { throw "build cmd/slpress failed" }

    & $goExe build -trimpath "-ldflags=$desktopLdflags" -o $sleekdExe ./cmd/slpressd
    if ($LASTEXITCODE -ne 0) { throw "build cmd/slpressd failed" }

    & $goExe build -tags "desktop,production" -trimpath "-ldflags=$desktopLdflags" -o $desktopExe ./cmd/slpress-desktop
    if ($LASTEXITCODE -ne 0) { throw "build cmd/slpress-desktop failed" }

    Write-Host "==> [3/6] Verifying thin-client 0-SQLite boundary..." -ForegroundColor Cyan
    $sleekDeps = & $goExe list -deps ./cmd/slpress
    if ($LASTEXITCODE -ne 0) { throw "go list -deps ./cmd/slpress failed" }
    $sleekForbidden = @($sleekDeps | Where-Object { $_ -match "modernc\.org/sqlite|github\.com/SleekEngine/sleeklocal-press/internal/state" })
    if ($sleekForbidden.Count -gt 0) {
        throw "Forbidden SQLite/state deps in cmd/slpress: $($sleekForbidden -join ', ')"
    }

    $desktopDeps = & $goExe list -tags "desktop,production" -deps ./cmd/slpress-desktop
    if ($LASTEXITCODE -ne 0) { throw "go list -deps ./cmd/slpress-desktop failed" }
    $desktopForbidden = @($desktopDeps | Where-Object { $_ -match "modernc\.org/sqlite|github\.com/SleekEngine/sleeklocal-press/internal/(state|sites|runtimes|daemon)" })
    if ($desktopForbidden.Count -gt 0) {
        throw "Forbidden deps in cmd/slpress-desktop: $($desktopForbidden -join ', ')"
    }

    # Copy standalone stripped binaries into OutputDir root for `slpress update` / GitHub Release assets.
    Copy-Item -Force $sleekExe (Join-Path $OutputDir "slpress.exe")
    Copy-Item -Force $sleekdExe (Join-Path $OutputDir "slpressd.exe")
    Copy-Item -Force $desktopExe (Join-Path $OutputDir "slpress-desktop.exe")

    Write-Host "==> [4/6] Packaging portable .zip..." -ForegroundColor Cyan
    Copy-Item -Force $sleekExe, $sleekdExe, $desktopExe $portableStage
    Copy-Item -Force (Join-Path $repoRoot "LICENSE") $portableStage
    Copy-Item -Force (Join-Path $repoRoot "README.md") $portableStage
    Copy-Item -Force (Join-Path $repoRoot "internal\tray\assets\sleeklocal.ico") $portableStage

    $portableZipName = "SleekLocal-Press-v$cleanVersion-windows-amd64-portable.zip"
    $portableZipPath = Join-Path $OutputDir $portableZipName
    Compress-Archive -Path (Join-Path $portableStage "*") -DestinationPath $portableZipPath -CompressionLevel Optimal -Force
    Remove-Item -Recurse -Force $portableStage

    Write-Host "==> [5/6] Building zero-admin Inno Setup installer..." -ForegroundColor Cyan
    $isccPath = $InnoCompiler
    if ([string]::IsNullOrWhiteSpace($isccPath)) {
        $candidates = @(
            (Join-Path $repoRoot ".local\tools\inno\ISCC.exe"),
            (Join-Path $repoRoot ".local\tools\inno\app\ISCC.exe"),
            "C:\Program Files (x86)\Inno Setup 6\ISCC.exe",
            "C:\Program Files\Inno Setup 6\ISCC.exe"
        )
        foreach ($c in $candidates) {
            if (Test-Path $c) { $isccPath = $c; break }
        }
        if ([string]::IsNullOrWhiteSpace($isccPath)) {
            $cmdIscc = Get-Command ISCC.exe -ErrorAction SilentlyContinue
            if ($cmdIscc) { $isccPath = $cmdIscc.Source }
        }
    }

    $setupExeName = "SleekLocal-Press-v$cleanVersion-windows-amd64-setup.exe"
    $setupExePath = Join-Path $OutputDir $setupExeName
    if (-not $SkipInstaller) {
        if (-not [string]::IsNullOrWhiteSpace($isccPath) -and (Test-Path $isccPath)) {
            Write-Host "    Using Inno Setup compiler: $isccPath"
            & $isccPath `
                "/Q" `
                "/DMyAppVersion=$cleanVersion" `
                "/DBinDir=$binDir" `
                "/DOutDir=$OutputDir" `
                "/DRepoRoot=$repoRoot" `
                (Join-Path $repoRoot "packaging\sleeklocal-press.iss")
            if ($LASTEXITCODE -ne 0) { throw "ISCC.exe failed with exit code $LASTEXITCODE" }
        } elseif ($RequireInstaller) {
            throw "ISCC.exe not found (checked .local\tools\inno and standard paths) and -RequireInstaller was set."
        } else {
            Write-Warning "ISCC.exe not found; skipping Inno Setup .exe build (portable .zip still generated)."
        }
    }

    Write-Host "==> [6/6] Generating SHA256SUMS.txt and minisign signature..." -ForegroundColor Cyan
    $artifactNames = @(
        $portableZipName,
        $setupExeName,
        "slpress.exe",
        "slpressd.exe",
        "slpress-desktop.exe"
    )
    $sumLines = New-Object System.Collections.Generic.List[string]
    foreach ($name in $artifactNames) {
        $p = Join-Path $OutputDir $name
        if (Test-Path $p) {
            $hash = (Get-FileHash -Algorithm SHA256 -Path $p).Hash.ToLowerInvariant()
            $sumLines.Add("$hash  $name")
        }
    }
    $sumsPath = Join-Path $OutputDir "SHA256SUMS.txt"
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($sumsPath, ($sumLines -join "`n") + "`n", $utf8NoBom)

    if (-not $SkipSign) {
        $localKey = Join-Path $repoRoot ".local\keys\minisign-current.key"
        if ((Test-Path $localKey) -or -not [string]::IsNullOrWhiteSpace($env:SLEEK_MINISIGN_KEY)) {
            & $goExe run ./tools/sign-manifest -sign-file $sumsPath
            if ($LASTEXITCODE -ne 0) { throw "sign-manifest -sign-file failed" }
        } else {
            Write-Warning "No local signing key (.local\keys\minisign-current.key) or SLEEK_MINISIGN_KEY env var found; skipping .minisig generation."
        }
    }

    # Remove internal bin staging folder (top-level OutputDir contains final release assets cleanly).
    Remove-Item -Recurse -Force $binDir

    Write-Host ""
    Write-Host "Release v$cleanVersion artifacts ready in: $OutputDir" -ForegroundColor Green
    Get-ChildItem -Path $OutputDir -File | Sort-Object Name | ForEach-Object {
        $mb = [math]::Round($_.Length / 1MB, 2)
        Write-Host ("  {0,-48} {1,7} MB" -f $_.Name, $mb)
    }
} finally {
    if (-not $KeepSyso) {
        & $goExe run ./tools/gen-syso -clean | Out-Null
    }
    Pop-Location
}
